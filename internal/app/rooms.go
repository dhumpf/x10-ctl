package app

// Rooms, and cleaning a named subset of them.
//
// The names and per-room settings live in the map directory as
// rooms_param.yaml, so no cloud round trip is needed to know that room 2 is
// "Living Room". DP 165 carries the same list over MQTT as an opaque blob.

import (
	"bufio"
	"github.com/dhumpf/x10-ctl/internal/cloud"
	"github.com/dhumpf/x10-ctl/internal/dp"
	"github.com/dhumpf/x10-ctl/internal/pb"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type Room struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Index int    `json:"index"`
}

// readRoomsParam parses the nested sections of rooms_param.yaml.
//
// scanKey cannot do this one: `rooms_index` and `rooms_name` both contain keys
// called room1..room8, so a flat first-match scan returns the wrong section's
// value. Section-aware, indentation-driven, and small enough not to want a YAML
// dependency for it.
func readRoomsParam(path string) (map[string]map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	out := map[string]map[string]string{}
	section := ""
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "%YAML") || trimmed == "---" {
			continue
		}
		indented := line != trimmed
		key, val, found := strings.Cut(trimmed, ":")
		if !found {
			continue
		}
		key, val = strings.TrimSpace(key), strings.TrimSpace(val)
		if !indented {
			section = key
			if out[section] == nil {
				out[section] = map[string]string{}
			}
			if val != "" && val != "{}" {
				out[section][""] = val
			}
			continue
		}
		if section == "" {
			continue
		}
		out[section][key] = val
	}
	return out, sc.Err()
}

func readRooms() ([]Room, string, error) {
	meta, err := readMapMeta()
	if err != nil {
		return nil, "", err
	}
	sections, err := readRoomsParam(filepath.Join(meta.Dir, "rooms_param.yaml"))
	if err != nil {
		return nil, "", err
	}
	mapName := ""
	if n, ok := scanKey(filepath.Join(meta.Dir, "map_name.yaml"), "map_name"); ok {
		mapName = strings.Trim(n, `"`)
	}

	names, idx := sections["rooms_name"], sections["rooms_index"]
	var rooms []Room
	for k, name := range names {
		if !strings.HasPrefix(k, "room") {
			continue
		}
		id, err := strconv.Atoi(strings.TrimPrefix(k, "room"))
		if err != nil {
			continue
		}
		r := Room{ID: id, Name: strings.Trim(name, `"`)}
		if v, ok := idx[k]; ok {
			r.Index, _ = strconv.Atoi(v)
		}
		rooms = append(rooms, r)
	}
	sort.Slice(rooms, func(i, j int) bool { return rooms[i].ID < rooms[j].ID })
	return rooms, mapName, nil
}

func (s *server) handleRooms(w http.ResponseWriter, r *http.Request) {
	rooms, mapName, err := readRooms()
	if err != nil {
		replyErr(w, http.StatusServiceUnavailable, err)
		return
	}
	meta, _ := readMapMeta()
	id := 0
	if meta != nil {
		id = meta.ID
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "map_id": id, "map_name": mapName, "rooms": rooms,
	})
}

// roomsParam encodes SelectRoomsClean, field 4 of ModeCtrlRequest.
//
//	repeated Room { id = 1, order = 2 }  in field 1
//	clean_times = 2
//	map_id      = 3
//
// Order is the cleaning order, one-based, in the order given. The encoding
// matches the frames the app sends.
func roomsParam(rooms []int, mapID, cleanTimes uint64) []byte {
	var body []byte
	for i, id := range rooms {
		room := append(pb.FieldVarint(1, uint64(id)), pb.FieldVarint(2, uint64(i+1))...)
		body = append(body, pb.FieldBytes(1, room)...)
	}
	body = append(body, pb.FieldVarint(2, cleanTimes)...)
	return append(body, pb.FieldVarint(3, mapID)...)
}

// handleRoomClean starts a room-selective clean over whichever channel is up.
func (s *server) handleRoomClean(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Rooms      []int  `json:"rooms"`
		MapID      uint64 `json:"map_id"`
		CleanTimes uint64 `json:"clean_times"`
	}
	if !postJSON(w, r, &body) {
		return
	}
	if len(body.Rooms) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "no rooms given"})
		return
	}
	if body.MapID == 0 {
		meta, err := readMapMeta()
		if err != nil {
			replyErr(w, http.StatusServiceUnavailable, err)
			return
		}
		body.MapID = uint64(meta.ID)
	}
	if body.CleanTimes == 0 {
		body.CleanTimes = 1
	}

	// Parameters first, then the start. The robot persists DP 170, so each
	// room goes out with its own stored values. See roomCleanParams.
	s.sendRoomCleanParams(body.MapID, body.Rooms)

	param := roomsParam(body.Rooms, body.MapID, body.CleanTimes)
	via, err := s.modeCtrlParam(r, dp.MethodRoomClean, param)
	if err != nil {
		replyErr(w, http.StatusOK, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "command": "roomclean", "bus": via,
		"rooms": body.Rooms, "map_id": body.MapID, "clean_times": body.CleanTimes,
	})
}

// roomCleanParams builds the DP 170 rooms for a room clean. A room with
// stored per-room values keeps them, because the robot persists what is sent.
// A room without any gets the global settings, and a room with neither is
// left out. The run's own repeat count is not part of it, see sendRoomCleanParams.
func roomCleanParams(rooms []int, stored *RoomsView, set *CleanSettings) []cloud.RoomParam {
	own := map[int]*RoomParams{}
	if stored != nil {
		for _, r := range stored.Rooms {
			if r.Params != nil {
				own[r.ID] = r.Params
			}
		}
	}
	out := make([]cloud.RoomParam, 0, len(rooms))
	for _, id := range rooms {
		p := cloud.RoomParam{ID: id, CleanTimes: 1}
		if rp, ok := own[id]; ok {
			p.CleanType, p.Suction, p.Water = rp.CleanType, rp.Fan, rp.MopWater
			p.CornerClean, p.Intensity = rp.CornerClean, rp.CleanExtent
			if rp.CleanTimes > 0 {
				p.CleanTimes = rp.CleanTimes
			}
		} else if set != nil {
			if set.CleanType != nil {
				p.CleanType = *set.CleanType
			}
			if set.Fan != nil {
				p.Suction = *set.Fan
			}
			if set.MopWater != nil {
				p.Water = *set.MopWater
			}
			if set.Extent != nil {
				p.Intensity = *set.Extent
			}
		} else {
			continue
		}
		out = append(out, p)
	}
	return out
}

// cleanParamsForMap builds DP 170 for a clean on mapID. Stored values belong to
// the live map. For any other map, or with the live map unknown, nothing is
// sent: the robot persists DP 170, so global values would overwrite that
// map's own.
func cleanParamsForMap(mapID, liveID uint64, liveKnown bool, rooms []int, stored *RoomsView, set *CleanSettings) []cloud.RoomParam {
	if !liveKnown || mapID != liveID {
		return nil
	}
	if stored != nil && uint64(stored.MapID) != mapID {
		return nil
	}
	return roomCleanParams(rooms, stored, set)
}

// sendRoomCleanParams reads both sources and sends DP 170. A failure is
// logged only: a clean with stale parameters still cleans.
// The run's own repeat count goes only in the start command: DP 170 persists,
// so a count sent here would become the room's default.
func (s *server) sendRoomCleanParams(mapID uint64, rooms []int) {
	// No map edit of ours is sent between the read and the send. DP 170 goes
	// over MQTT and edits over mds, so the robot's own order is not ours to set.
	s.roomMu.Lock()
	defer s.roomMu.Unlock()
	stored, err := readRoomDetails()
	if err != nil {
		stored = nil
	}
	set, err := readSettings()
	if err != nil {
		set = nil
	}
	live, err := currentMapID()
	rp := cleanParamsForMap(mapID, uint64(live), err == nil && live > 0, rooms, stored, set)
	if len(rp) == 0 {
		return
	}
	if err := s.cloud.SendRoomParams(mapID, rp); err != nil {
		log.Printf("roomclean: per-room params not sent (%v)", err)
	}
}
