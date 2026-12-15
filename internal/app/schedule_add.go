package app

// Creating a schedule: TimerRequest ADD.
//
// How robotapp handles it, firmware 3.4.85:
//
//   - The Id in the request is ignored. robotapp hands out the lowest free id
//     from 1 up to the slot limit and writes it into the stored copy. No free
//     id answers FAILED.
//   - A record with the same hour and minute as an existing one and at least
//     one effective day in common is refused ("schedule clean id:%d exist").
//   - Everything else in TimerInfo is copied as sent, Status and Addition
//     included, so the request has to carry valid/opened and the create time
//     itself, the same way a MOTIFY does.
//   - The answer is a TimerResponse with method ADD, our seq and Result
//     SUCCESS or FAILED. On success the record goes to schedule_clean/ like a
//     MOTIFY.
//
// The new record is a rooms schedule in CUSTOMIZE mode with one set of
// cleaning parameters for every room, which is the shape the vendor app wrote
// for both schedules this robot ever had.

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/dhumpf/x10-ctl/internal/pb"
)

// scheduleAddRequest is the JSON body for action "add" on /api/schedule.
// Pointers so an absent field takes the default rather than 0.
type scheduleAddRequest struct {
	Hour      int   `json:"hour"`
	Minute    int   `json:"minute"`
	WeekBits  int   `json:"week_bits"`
	Rooms     []int `json:"rooms"`
	CleanType *int  `json:"clean_type"`
	Fan       *int  `json:"fan"`
	MopWater  *int  `json:"mop_water"`
	Enabled   *bool `json:"enabled"`
}

// Defaults match the two records the vendor app wrote: vacuum and mop,
// standard suction, middle water.
const (
	addDefaultCleanType = 2
	addDefaultFan       = 1
	addDefaultMopWater  = 1
)

// buildAddRecord validates the request against the rooms on the current map
// and returns the record to send. map is the active map, now the clock, user
// the account id the robot is bound to (may be empty).
func buildAddRecord(req scheduleAddRequest, view *RoomsView, now time.Time, user string) (*ScheduleFull, error) {
	if req.Hour < 0 || req.Hour > 23 || req.Minute < 0 || req.Minute > 59 {
		return nil, fmt.Errorf("hour must be 0..23 and minute 0..59")
	}
	if req.WeekBits < 0 || req.WeekBits > 0x7f {
		return nil, fmt.Errorf("week_bits must be 0..127, bit 0 is Sunday")
	}
	if now.Before(plausibleAfter) {
		return nil, fmt.Errorf("clock not set, sync it on the settings page first")
	}
	if view == nil || len(view.Rooms) == 0 {
		return nil, fmt.Errorf("no rooms on the map")
	}
	if len(req.Rooms) == 0 {
		return nil, fmt.Errorf("pick at least one room")
	}
	pick := func(p *int, def int, names []string, what string) (int, error) {
		if p == nil {
			return def, nil
		}
		if *p < 0 || *p >= len(names) {
			return 0, fmt.Errorf("%s must be 0..%d", what, len(names)-1)
		}
		return *p, nil
	}
	ct, err := pick(req.CleanType, addDefaultCleanType, typeNames, "clean_type")
	if err != nil {
		return nil, err
	}
	fan, err := pick(req.Fan, addDefaultFan, suctionNames, "fan")
	if err != nil {
		return nil, err
	}
	mop, err := pick(req.MopWater, addDefaultMopWater, mopNames, "mop_water")
	if err != nil {
		return nil, err
	}

	have := map[int]bool{}
	for _, r := range view.Rooms {
		have[r.ID] = true
	}
	seen := map[int]bool{}
	rooms := make([]ScheduleRoom, 0, len(req.Rooms))
	for i, id := range req.Rooms {
		if !have[id] {
			return nil, fmt.Errorf("no room %d on this map", id)
		}
		if seen[id] {
			return nil, fmt.Errorf("room %d listed twice", id)
		}
		seen[id] = true
		rooms = append(rooms, ScheduleRoom{
			ID: id, Order: i, CleanType: ct, Fan: fan, MopWater: mop, CleanTimes: 1,
		})
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	ms := uint64(now.UnixMilli())
	rec := &ScheduleFull{
		Valid: true, Opened: enabled,
		Hour: req.Hour, Minute: req.Minute, WeekBits: req.WeekBits,
		ActionType: 1, // SCHEDULE_ROOMS_CLEAN
		ActionMode: 1, // CUSTOMIZE
		MapID:      view.MapID,
		SmartMode:  view.SmartMode,
		Rooms:      rooms,
		CreateTime: ms, CreateUser: user,
		RenewTime: ms, RenewUser: user,
	}
	if req.WeekBits != 0 {
		rec.Trigger = 1 // CYCLE; 0 is SINGLE, a one-off at the next match
	}
	return rec, nil
}

// timerResult reads TimerResponse.result for our seq. found is false until the
// robot has answered this request; the channel keeps the last reply of anyone.
func timerResult(rec []byte, wantSeq uint64) (success, found bool) {
	for _, f := range pb.ParseFields(rec) {
		if f.Num != 2 || f.Wire != 2 {
			continue
		}
		var seq uint64
		var haveSeq bool
		success = true // Result absent or empty means SUCCESS (0)
		for _, g := range pb.ParseFields(f.Data) {
			switch {
			case g.Num == 2 && g.Wire == 0:
				seq, haveSeq = g.Val, true
			case g.Num == 3 && g.Wire == 2:
				for _, h := range pb.ParseFields(g.Data) {
					if h.Num == 1 && h.Wire == 0 {
						success = h.Val == 0
					}
				}
			}
		}
		if haveSeq && seq == wantSeq {
			return success, true
		}
	}
	return false, false
}

// awaitTimerResult polls the response channel until the robot answers seq.
func awaitTimerResult(ctx context.Context, seq uint64, within time.Duration) (success, found bool) {
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if rec, err := mdsNewest(mdsTimerResponse); err == nil {
			if ok, got := timerResult(rec, seq); got {
				return ok, true
			}
		}
		select {
		case <-ctx.Done():
			return false, false
		case <-time.After(150 * time.Millisecond):
		}
	}
	return false, false
}

func (s *server) scheduleAdd(w http.ResponseWriter, r *http.Request, req scheduleAddRequest) {
	view, err := readRoomDetails()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	user := ""
	if d := s.disc.Last(); d != nil {
		user = d.UserID
	}
	rec, err := buildAddRecord(req, view, time.Now(), user)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	seq := s.nextSeq()
	if err := s.local.Timer(ctx, timerAdd, seq, encodeTimerInfo(rec)); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	ok, answered := awaitTimerResult(ctx, seq, 4*time.Second)
	if answered && !ok {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":    false,
			"error": "robot refused: a schedule at that time already runs on one of those days, or every slot is taken",
		})
		return
	}
	// The YAML lands a moment after the answer.
	select {
	case <-ctx.Done():
	case <-time.After(700 * time.Millisecond):
	}
	out := map[string]any{"ok": true, "action": "add", "bus": "local"}
	if !answered {
		out["warning"] = "sent, but the robot did not answer in time"
	}
	if sch, err := readSchedules(); err == nil {
		out["schedules"] = sch
	}
	writeJSON(w, http.StatusOK, out)
}
