package app

// The command list the page renders, and the generic command endpoints.

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dhumpf/x10-ctl/internal/client"
	"github.com/dhumpf/x10-ctl/internal/dp"
)

// Buttons rendered in the UI. move marks the ones that physically drive the
// robot, so the page can warn before someone taps one on a phone.
//
// bus is the channel that actually carries it on this device. Movement and
// beep now ride the internal eros::mds bus, so they need no broker and no
// cloud. Only the station actions still have to go out as MQTT data points.
// Untested marks an action never fired on this hardware. The dock actions come
// from a proto shared across models, and detergent_sw proves a field can exist
// there with no mechanism behind it.
var Buttons = []struct {
	Cmd      string `json:"cmd"`
	Label    string `json:"label"`
	Move     bool   `json:"move"`
	Bus      string `json:"bus"`
	Untested bool   `json:"untested"`
}{
	{"gohome", "Dock", true, "bus", false},
	{"gowash", "Wash mop", true, "bus", false},
	{"resume", "Resume", true, "bus", false},
	{"pause", "Pause", false, "bus", false},
	{"stop", "Stop", false, "bus", false},
	{"autoclean", "Auto clean", true, "bus", false},
	{"fastmap", "Fast map", true, "bus", false},
	{"rcclean", "Manual mode", true, "bus", false},
	{"stoprcclean", "Exit manual", false, "bus", false},
	{"beep", "Find robot", false, "bus", false},
	{"beep-off", "Stop beeping", false, "bus", false},
	{"dry", "Dry mop", false, "bus", false},
	{"dust", "Empty dustbin", false, "bus", false},
	{"wash", "Station wash", false, "mqtt", true},
	{"cut-hair", "Cut hair", false, "mqtt", true},
	{"descale", "Descale", false, "mqtt", true},
	{"self-maintain", "Self maintain", false, "mqtt", true},
}

// dpCommands are the buttons that do not go over 9668. Keyed the same way as
// Methods in client.go so handleCommand can route on the name alone.
//
// beep prefers the on-device path: audio_cli reaches dev.audio directly, with
// no broker, no cloud and no data point in between. The rest have no local
// equivalent yet and still go out as MQTT data points.
var dpCommands = map[string]func(*server, context.Context) (string, error){
	"beep":          func(s *server, ctx context.Context) (string, error) { return s.beep(ctx, true) },
	"beep-off":      func(s *server, ctx context.Context) (string, error) { return s.beep(ctx, false) },
	"dry":           func(s *server, ctx context.Context) (string, error) { return s.station(ctx, "dry") },
	"dust":          func(s *server, ctx context.Context) (string, error) { return s.station(ctx, "dust") },
	"wash":          func(s *server, ctx context.Context) (string, error) { return s.station(ctx, "wash") },
	"descale":       func(s *server, ctx context.Context) (string, error) { return s.station(ctx, "descale") },
	"cut-hair":      func(s *server, ctx context.Context) (string, error) { return s.station(ctx, "cut-hair") },
	"self-maintain": func(s *server, ctx context.Context) (string, error) { return s.station(ctx, "self-maintain") },
}

func (s *server) handleCommand(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST only"})
		return
	}
	var body struct {
		Cmd string `json:"cmd"`
		Seq uint64 `json:"seq"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "bad json"})
		return
	}

	// Data-point commands leave over MQTT or the on-device path; movement
	// leaves over 9668. The name alone decides, so the page does not have to
	// know which channel it is on.
	if fn, ok := dpCommands[strings.ToLower(body.Cmd)]; ok {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		via, err := fn(s, ctx)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error(), "bus": via})
			return
		}
		// Fire and forget either way: the robot answers with a protocol 1 report
		// on its own schedule, not with an ack on this topic.
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "command": body.Cmd, "bus": via})
		return
	}

	// Movement, in order of preference: the on-device mds channel first because
	// it needs no broker and no cloud, then MQTT, then 9668 last.
	//
	// 9668 is last because it is broken, not because it is least preferred in
	// principle. Confirmed 2026-07-30: cloud_cli logs
	// `SSL RECV: 080801120408061001` for a gohome frame and then does nothing -
	// no dispatch, no response, robot stationary. The same method as DP 152
	// runs the full chain and drove the robot to its dock.
	if method, ok := client.Methods[strings.ToLower(body.Cmd)]; ok {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()

		via, err := s.runMethod(ctx, body.Cmd, method)
		if err == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok": true, "command": body.Cmd, "bus": via, "method": method,
			})
			return
		}
		if via != "" {
			// A real channel was tried and failed. Report that rather than
			// masking it with the broken 9668 route below. Only when no mds or
			// broker is configured (via empty) does the legacy path apply.
			writeJSON(w, http.StatusOK, map[string]any{
				"ok": false, "command": body.Cmd, "error": err.Error(), "bus": via,
			})
			return
		}
	}

	res, err := s.client.Command(body.Cmd, body.Seq)
	if err != nil {
		replyErr(w, http.StatusOK, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleMQTT reports the bus, the learned topics and every data point the robot
// has reported this run.
func (s *server) handleMQTT(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.cloud.State())
}

// handleDP sends one arbitrary data point. Raw DPs take hex (a protobuf body, wrapped and
// base64ed here); Bool, Value, Enum and String DPs take a bare JSON value.
func (s *server) handleDP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST only"})
		return
	}
	var body struct {
		DP    int             `json:"dp"`
		Hex   string          `json:"hex"`
		Value json.RawMessage `json:"value"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "bad json"})
		return
	}
	if body.DP <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "dp is required"})
		return
	}

	var value any
	switch {
	case len(body.Value) > 0:
		if err := json.Unmarshal(body.Value, &value); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "bad value"})
			return
		}
	default:
		raw, err := hex.DecodeString(body.Hex)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "bad hex"})
			return
		}
		value = dp.DPValue(raw)
	}

	if err := s.cloud.SendDP(map[string]any{strconv.Itoa(body.DP): value}); err != nil {
		replyErr(w, http.StatusOK, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "dp": body.DP, "name": dp.DPName(body.DP), "value": value,
	})
}
