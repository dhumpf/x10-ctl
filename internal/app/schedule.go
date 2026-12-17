package app

// Cleaning schedules, read from the robot's own config.
//
// DP 164 carries these over the cloud channel as an opaque Raw blob we never
// decoded. On the device they are plain files, one per schedule, in the same
// OpenCV FileStorage dialect as the map metadata - so this is another case
// where the local copy is both easier to read and always present.
//
// Reads only. Writes go through app.TimerRequest - see timer.go - because the
// running stack caches these files and a write would need a reload the format
// does not document.
//
// The room selection lives here too, which saves a round trip: a rooms schedule
// stores its order as `rooms_order` and its per-room parameters as a run of
// `rooms_custom_N` blocks.
//
//	rooms_order:
//	   room5: 0
//	   room1: 1
//	   room7: 2
//	rooms_custom_0:
//	   room: 5
//	   room_order: 0

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// var, not const, so the tests can point them at a temp dir.
var (
	scheduleDir        = "/userdata/user_config/schedule_clean"
	scheduleQuarantine = "/userdata/user_config/schedule_backups"
)

// scheduleSlotFile matches the only names that belong in scheduleDir.
// robotapp arms every file it finds there, so a backup copy left beside the
// slots - schedule_clean_2.yaml.pre-timertest-20260817 - runs as a real timer
// on whatever days that old record carried.
var scheduleSlotFile = regexp.MustCompile(`^schedule_clean_[0-9]+\.yaml$`)

type Schedule struct {
	ID       int      `json:"id"`
	Enabled  bool     `json:"enabled"`
	Valid    bool     `json:"valid"`
	Hour     int      `json:"hour"`
	Minute   int      `json:"minute"`
	At       string   `json:"at"`
	Days     []string `json:"days"`
	WeekBits int      `json:"week_bits"`
	Mode     int      `json:"mode"`
	MapID    int      `json:"map_id"`
	Rooms    []int    `json:"rooms"` // room ids, in cleaning order
	Suction  int      `json:"suction"`
	Water    int      `json:"mop_water"`
	File     string   `json:"file"`
	// CreateTime names the record, not the slot: an edit sends it back, so a
	// slot id reused by a new schedule is not edited by mistake.
	CreateTime uint64 `json:"create_time"`
}

// weekdays is indexed by bit position. Bit 0 is Sunday: the two live schedules
// are 18 (0b0010010) and 36 (0b0100100), which read as Mon+Thu and Tue+Fri -
// consistent with a Sunday-first week and with a robot that cleans twice a week.
// Not confirmed against the app.
var weekdays = []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}

func daysFromBits(bits int) []string {
	var out []string
	for i, d := range weekdays {
		if bits&(1<<i) != 0 {
			out = append(out, d)
		}
	}
	return out
}

func readSchedules() ([]Schedule, error) {
	entries, err := os.ReadDir(scheduleDir)
	if err != nil {
		return nil, err
	}
	out := []Schedule{} // [] not null: the page reads .length
	for _, e := range entries {
		if e.IsDir() || !scheduleSlotFile.MatchString(e.Name()) {
			continue
		}
		p := filepath.Join(scheduleDir, e.Name())
		id, err := scanInt(p, "schedule_id")
		if err != nil {
			continue
		}
		opened, _ := scanInt(p, "status_opened")
		valid, _ := scanInt(p, "status_valid")
		// status_valid 0 is an empty slot, not a schedule. The robot writes
		// these out as all-zero records and ignores them; listing them shows a
		// phantom "#0 00:00" with no days and no rooms.
		if valid == 0 {
			continue
		}
		hour, _ := scanInt(p, "desc_timing_hours")
		min, _ := scanInt(p, "desc_timing_minutes")
		bits, _ := scanInt(p, "desc_cycle_week_bits")
		mode, _ := scanInt(p, "action_schedule_mode")
		mapID, _ := scanInt(p, "action_schedule_map_id")
		rooms := readScheduleRooms(p)
		suction, _ := scanInt(p, "action_schedule_suction")
		water, _ := scanInt(p, "action_schedule_mop_water")
		var created uint64
		if v, ok := scanKey(p, "addition_create_time"); ok {
			created, _ = strconv.ParseUint(strings.Trim(v, `"`), 10, 64)
		}
		out = append(out, Schedule{
			ID: id, Enabled: opened != 0, Valid: valid != 0,
			Hour: hour, Minute: min, At: fmt.Sprintf("%02d:%02d", hour, min),
			Days: daysFromBits(bits), WeekBits: bits,
			Mode: mode, Suction: suction, Water: water, File: e.Name(),
			MapID: mapID, Rooms: rooms, CreateTime: created,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// strayScheduleFiles lists everything in scheduleDir that is not a slot file.
// Each one is an extra armed timer, so this is a fault list, not a listing.
func strayScheduleFiles() ([]string, error) {
	entries, err := os.ReadDir(scheduleDir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || scheduleSlotFile.MatchString(e.Name()) {
			continue
		}
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out, nil
}

// quarantineStraySchedules moves the named strays into scheduleQuarantine.
// robotapp reads the directory once at boot, so the move only fixes the boot
// after. disarmStrayTimers stops the running one. A name gone by now is skipped.
func quarantineStraySchedules(names []string) ([]string, error) {
	var moved []string
	for _, name := range names {
		src := filepath.Join(scheduleDir, name)
		if _, err := os.Lstat(src); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := os.MkdirAll(scheduleQuarantine, 0o700); err != nil {
			return moved, err
		}
		if err := os.Rename(src, filepath.Join(scheduleQuarantine, name)); err != nil {
			return moved, err
		}
		moved = append(moved, name)
	}
	return moved, nil
}

// quarantineStrays moves every classified stray, unread ones included: a file
// left in scheduleDir is armed again at every boot. An unread file keeps its
// unknown id, gets no DELETE, and stays readable in scheduleQuarantine.
func quarantineStrays(strays []strayTimer) {
	var move, unread []string
	for _, st := range strays {
		move = append(move, st.File)
		if st.Unread {
			unread = append(unread, st.File)
		}
	}
	moved, err := quarantineStraySchedules(move)
	if err != nil {
		log.Printf("schedule: quarantine failed: %v", err)
	}
	if len(moved) > 0 {
		log.Printf("schedule: moved %d stray file(s) to %s: %s",
			len(moved), scheduleQuarantine, strings.Join(moved, ", "))
	}
	if len(unread) > 0 {
		log.Printf("schedule: stray file(s) %s could not be read, id unknown, no DELETE sent",
			strings.Join(unread, ", "))
	}
}

// strayTimer is a stray file and the schedule id robotapp armed it under.
type strayTimer struct {
	File string
	ID   int
	// ID 0 is a file with no schedule id. Unread is a file that could not be
	// read, so its id is unknown and no DELETE goes out for it.
	Unread bool
}

// strayScheduleTimers reads the schedule id out of each stray. Read it before
// quarantine: once moved, nothing on disk says which timer is still armed.
func strayScheduleTimers() ([]strayTimer, error) {
	names, err := strayScheduleFiles()
	if err != nil {
		return nil, err
	}
	var out []strayTimer
	for _, name := range names {
		path := filepath.Join(scheduleDir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			out = append(out, strayTimer{File: name, Unread: true})
			continue
		}
		id, err := scanInt(path, "schedule_id")
		if err != nil && bytes.Contains(data, []byte("schedule_id")) {
			out = append(out, strayTimer{File: name, Unread: true}) // id there, not parsed
			continue
		}
		if err != nil || id <= 0 {
			id = 0
		}
		out = append(out, strayTimer{File: name, ID: id})
	}
	return out, nil
}

// slotScheduleIDs returns the ids the slot files hold. Any listing or read
// error is returned: an incomplete scan cannot prove an id is free.
func slotScheduleIDs() (map[int]bool, error) {
	entries, err := os.ReadDir(scheduleDir)
	if err != nil {
		return nil, err
	}
	ids := map[int]bool{}
	for _, e := range entries {
		if e.IsDir() || !scheduleSlotFile.MatchString(e.Name()) {
			continue
		}
		id, err := scanInt(filepath.Join(scheduleDir, e.Name()), "schedule_id")
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		if id > 0 {
			ids[id] = true
		}
	}
	return ids, nil
}

// disarmResult sorts the stray ids by outcome. Each id gets one DELETE: the
// files are already moved, so nothing retries at the next start.
type disarmResult struct {
	Disarmed, Kept, Unconfirmed, Refused, Failed []int
	Err                                          error
}

// strayArmed is what may still fire in this boot after startup cleanup: ids
// whose DELETE did not land and files whose id is unknown. It is set once,
// before anything serves, and the next reboot clears it.
type strayArmed struct {
	IDs   []int    `json:"ids,omitempty"`
	Files []string `json:"files,omitempty"`
}

func (a strayArmed) empty() bool { return len(a.IDs) == 0 && len(a.Files) == 0 }

// merge is the union of a and b, sorted.
func (a strayArmed) merge(b strayArmed) strayArmed {
	ids := map[int]bool{}
	files := map[string]bool{}
	var out strayArmed
	for _, id := range append(append([]int{}, a.IDs...), b.IDs...) {
		if !ids[id] {
			ids[id] = true
			out.IDs = append(out.IDs, id)
		}
	}
	for _, f := range append(append([]string{}, a.Files...), b.Files...) {
		if !files[f] {
			files[f] = true
			out.Files = append(out.Files, f)
		}
	}
	sort.Ints(out.IDs)
	sort.Strings(out.Files)
	return out
}

// without drops the ids and files resolved this run, so a confirmed DELETE or a
// re-read unread file is not carried back into the saved armed set by a merge.
func (a strayArmed) without(b strayArmed) strayArmed {
	drop := map[int]bool{}
	for _, id := range b.IDs {
		drop[id] = true
	}
	dropF := map[string]bool{}
	for _, f := range b.Files {
		dropF[f] = true
	}
	var out strayArmed
	for _, id := range a.IDs {
		if !drop[id] {
			out.IDs = append(out.IDs, id)
		}
	}
	for _, f := range a.Files {
		if !dropF[f] {
			out.Files = append(out.Files, f)
		}
	}
	return out
}

// bootIDPath names the running boot. The kernel draws a new one at every boot,
// which is when robotapp drops the stray timers.
var bootIDPath = "/proc/sys/kernel/random/boot_id"

func currentBoot() string {
	b, err := os.ReadFile(bootIDPath)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// armedFile keeps strayArmed across x10-ctl restarts within one robot boot.
func armedFile() string { return filepath.Join(scheduleQuarantine, ".x10-ctl-armed.json") }

type armedRecord struct {
	Boot  string     `json:"boot"`
	Armed strayArmed `json:"armed"`
}

// loadArmed is what an earlier start in this boot left armed.
func loadArmed() strayArmed {
	boot := currentBoot()
	b, err := os.ReadFile(armedFile())
	if boot == "" || err != nil {
		return strayArmed{}
	}
	var r armedRecord
	if json.Unmarshal(b, &r) != nil || r.Boot != boot {
		return strayArmed{}
	}
	return r.Armed
}

// saveArmed records a for later starts in this boot. With no boot id there
// is nothing to tie it to, so nothing is written.
func saveArmed(a strayArmed) error {
	boot := currentBoot()
	if boot == "" {
		return nil
	}
	b, err := json.Marshal(armedRecord{Boot: boot, Armed: a})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(scheduleQuarantine, 0o700); err != nil {
		return err
	}
	// Write a temp file, flush it, then rename, so a partial write never
	// replaces a good record with one that fails to parse on the next start,
	// and a power cut cannot leave the renamed file unflushed and empty.
	tmp := armedFile() + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, armedFile())
}

// armedAfter lists what disarm left armed. With no robot bus, every id is.
func armedAfter(strays []strayTimer, res disarmResult, onRobot bool) strayArmed {
	var a strayArmed
	if onRobot {
		for _, ids := range [][]int{res.Kept, res.Unconfirmed, res.Refused, res.Failed} {
			a.IDs = append(a.IDs, ids...)
		}
	}
	seen := map[int]bool{}
	for _, id := range a.IDs {
		seen[id] = true
	}
	for _, st := range strays {
		switch {
		case st.Unread:
			a.Files = append(a.Files, st.File)
		case !onRobot && st.ID > 0 && !seen[st.ID]:
			seen[st.ID] = true
			a.IDs = append(a.IDs, st.ID)
		}
	}
	sort.Ints(a.IDs)
	return a
}

// errSlotTaken is a stray id that a slot holds by the time its DELETE goes out.
var errSlotTaken = errors.New("a slot holds this id now")

// disarmStrayTimers sends DELETE for each stray id, so the running boot stops
// firing it. An id a slot file holds is kept: DELETE goes by id, and would take
// the real schedule with it. del checks the slots again right before it sends,
// under the timer slot, and returns errSlotTaken when one holds the id by then.
func disarmStrayTimers(ctx context.Context, strays []strayTimer,
	del func(context.Context, uint64) (success, answered bool, err error)) disarmResult {
	var res disarmResult
	var ids []int
	seen := map[int]bool{}
	for _, st := range strays {
		if st.ID > 0 && !seen[st.ID] {
			seen[st.ID] = true
			ids = append(ids, st.ID)
		}
	}
	live, err := slotScheduleIDs()
	if err != nil {
		res.Failed = ids
		res.Err = fmt.Errorf("slot scan incomplete, nothing deleted: %w", err)
		return res
	}
	var errs []error
	for _, id := range ids {
		if live[id] {
			res.Kept = append(res.Kept, id)
			continue
		}
		if err := ctx.Err(); err != nil {
			res.Failed = append(res.Failed, id)
			errs = append(errs, fmt.Errorf("delete %d not started: %w", id, err))
			continue
		}
		success, answered, err := del(ctx, uint64(id))
		switch {
		case errors.Is(err, errSlotTaken):
			res.Kept = append(res.Kept, id)
		case err != nil:
			res.Failed = append(res.Failed, id)
			errs = append(errs, fmt.Errorf("delete %d: %w", id, err))
		case !answered:
			res.Unconfirmed = append(res.Unconfirmed, id)
		case !success:
			res.Refused = append(res.Refused, id)
			errs = append(errs, fmt.Errorf("delete %d: %w", id, errTimerRefused))
		default:
			res.Disarmed = append(res.Disarmed, id)
		}
	}
	res.Err = errors.Join(errs...)
	return res
}

var errTimerRefused = errors.New("the robot refused it")

// handleSchedules serves the YAML. Disk is the fresher of the two sources: the
// robot rewrites it on every accepted edit, INQUIRY answers the boot snapshot.
func (s *server) handleSchedules(w http.ResponseWriter, r *http.Request) {
	sch, err := readSchedules()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"ok": false, "error": fmt.Sprintf("no schedules on disk: %v", err),
		})
		return
	}
	out := map[string]any{"ok": true, "schedules": sch,
		// labels for the new-schedule form; index is the wire value
		"names": map[string]any{"clean_type": typeNames, "fan": suctionNames, "mop_water": mopNames},
	}
	var warn []string
	if strays, err := strayScheduleFiles(); err == nil && len(strays) > 0 {
		out["strays"] = strays
		warn = append(warn, fmt.Sprintf(
			"%d stray file(s) in %s are armed as extra timers until the next reboot",
			len(strays), scheduleDir))
	}
	if !s.strayArmed.empty() {
		out["stray_armed"] = s.strayArmed
		warn = append(warn, fmt.Sprintf(
			"stray timer(s) moved at startup may still fire until the next reboot: ids %v, unread files %v",
			s.strayArmed.IDs, s.strayArmed.Files))
	}
	if len(warn) > 0 {
		out["warning"] = strings.Join(warn, ". ")
	}
	writeJSON(w, http.StatusOK, out)
}

// readScheduleRooms returns the schedule's rooms in cleaning order.
//
// The file gives the order as a map of room -> position rather than a list, so
// it has to be sorted back into one. Positions are zero-based and contiguous in
// every schedule seen, but sorting by position rather than trusting that costs
// nothing.
func readScheduleRooms(path string) []int {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	type slot struct{ id, order int }
	var slots []slot
	inOrder := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if line == trimmed {
			// A new top-level key ends the rooms_order block.
			inOrder = trimmed == "rooms_order:"
			continue
		}
		if !inOrder {
			continue
		}
		key, val, ok := strings.Cut(trimmed, ":")
		if !ok || !strings.HasPrefix(key, "room") {
			continue
		}
		id, err1 := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(key), "room"))
		order, err2 := strconv.Atoi(strings.TrimSpace(val))
		if err1 != nil || err2 != nil {
			continue
		}
		slots = append(slots, slot{id: id, order: order})
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i].order < slots[j].order })
	out := make([]int, 0, len(slots))
	for _, s := range slots {
		out = append(out, s.id)
	}
	return out
}

// ScheduleRoom is one room in a schedule, with the parameters it will be
// cleaned with. Mirrors a rooms_custom_N block.
type ScheduleRoom struct {
	ID    int `json:"id"`
	Order int `json:"order"`
	RoomParams
}

// ScheduleFull is everything MOTIFY needs to send back.
//
// The whole record has to be rebuilt for an edit, because MOTIFY replaces
// rather than merges - so anything not read here is anything silently dropped.
type ScheduleFull struct {
	ID         int            `json:"id"`
	Valid      bool           `json:"valid"`
	Opened     bool           `json:"opened"`
	IgnoreOnce bool           `json:"ignore_once"`
	Trigger    int            `json:"trigger"`
	UserTZ     int            `json:"user_tz"`
	Summer     bool           `json:"summer"`
	Hour       int            `json:"hour"`
	Minute     int            `json:"minute"`
	WeekBits   int            `json:"week_bits"`
	ActionType int            `json:"action_type"`
	ActionMode int            `json:"action_mode"`
	MapID      int            `json:"map_id"`
	SmartMode  bool           `json:"smart_mode"`
	SceneID    int            `json:"scene_id"`
	Rooms      []ScheduleRoom `json:"rooms"`
	File       string         `json:"file"`

	// Addition (TimerInfo field 4). MOTIFY replaces the record, so dropping
	// these blanks the robot's own identity for the schedule.
	CreateTime uint64 `json:"create_time"`
	CreateUser string `json:"create_user_id"`
	RenewTime  uint64 `json:"renew_time"`
	RenewUser  string `json:"renew_user_id"`
}

// readScheduleFull reads one schedule file in full.
func readScheduleFull(id int) (*ScheduleFull, error) {
	entries, err := os.ReadDir(scheduleDir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() || !scheduleSlotFile.MatchString(e.Name()) {
			continue
		}
		p := filepath.Join(scheduleDir, e.Name())
		got, err := scanInt(p, "schedule_id")
		if err != nil || got != id {
			continue
		}
		s := &ScheduleFull{ID: id, File: e.Name()}
		geti := func(k string) int { v, _ := scanInt(p, k); return v }
		s.Valid = geti("status_valid") != 0
		s.Opened = geti("status_opened") != 0
		s.IgnoreOnce = geti("status_ignore_once") != 0
		s.Trigger = geti("desc_trigger")
		s.UserTZ = geti("desc_timing_user_tz")
		s.Summer = geti("desc_timing_summer") != 0
		s.Hour = geti("desc_timing_hours")
		s.Minute = geti("desc_timing_minutes")
		s.WeekBits = geti("desc_cycle_week_bits")
		s.ActionType = geti("action_schedule_type")
		s.ActionMode = geti("action_schedule_mode")
		s.MapID = geti("action_schedule_map_id")
		s.SceneID = geti("action_schedule_scene_id")
		s.SmartMode = geti("smart_mode_sw") != 0
		getu := func(k string) uint64 {
			v, ok := scanKey(p, k)
			if !ok {
				return 0
			}
			n, _ := strconv.ParseUint(strings.Trim(v, `"`), 10, 64)
			return n
		}
		gets := func(k string) string {
			v, _ := scanKey(p, k)
			return strings.Trim(v, `"`)
		}
		s.CreateTime = getu("addition_create_time")
		s.CreateUser = gets("addition_create_user_id")
		s.RenewTime = getu("addition_renew_time")
		s.RenewUser = gets("addition_renew_user_id")
		s.Rooms = readScheduleRoomBlocks(p)
		return s, nil
	}
	return nil, fmt.Errorf("no schedule %d", id)
}

// readScheduleRoomBlocks parses the rooms_custom_N blocks.
func readScheduleRoomBlocks(path string) []ScheduleRoom {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	var out []ScheduleRoom
	var cur *ScheduleRoom
	flush := func() {
		if cur != nil {
			out = append(out, *cur)
			cur = nil
		}
	}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if line == trimmed {
			flush()
			if strings.HasPrefix(trimmed, "rooms_custom_") {
				cur = &ScheduleRoom{RoomParams: RoomParams{CleanTimes: 1}}
			}
			continue
		}
		if cur == nil {
			continue
		}
		key, val, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil {
			continue
		}
		switch strings.TrimSpace(key) {
		case "room":
			cur.ID = n
		case "room_order":
			cur.Order = n
		case "clean_type":
			cur.CleanType = n
		case "fan_suction":
			cur.Fan = n
		case "mop_water":
			cur.MopWater = n
		case "corner_clean":
			cur.CornerClean = n
		case "clean_extent":
			cur.CleanExtent = n
		case "clean_times":
			cur.CleanTimes = n
		}
	}
	flush()
	sort.Slice(out, func(i, j int) bool { return out[i].Order < out[j].Order })
	return out
}
