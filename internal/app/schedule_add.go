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
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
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
	// MapID, when set, is the map the room ids were picked from. The add is
	// refused if the active map has changed since, so a room id is never
	// resolved against a different map.
	MapID *int `json:"map_id"`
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
		rooms = append(rooms, ScheduleRoom{ID: id, Order: i,
			RoomParams: RoomParams{CleanType: ct, Fan: fan, MopWater: mop, CleanTimes: 1}})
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
// before is the newest reply read ahead of the send. seq restarts at 101 with
// every x10-ctl start, so that reply can carry our seq and is never the answer.
// A new reply never equals it: the record header carries the publisher's
// counter and a timestamp.
func awaitTimerResult(ctx context.Context, read func() ([]byte, error), before []byte, seq uint64, within time.Duration) (success, found bool) {
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if rec, err := read(); err == nil && !bytes.Equal(rec, before) {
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

// timerSlot takes the one slot every TimerRequest sender shares, because the
// reply channel keeps only the newest answer. release gives it back.
func (s *server) timerSlot(ctx context.Context) (release func(), err error) {
	if s.addSem == nil {
		return nil, fmt.Errorf("timer slot not set up")
	}
	select {
	case s.addSem <- struct{}{}:
		return func() { <-s.addSem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// errMDSEmpty is a channel that exists but holds no record yet.
var errMDSEmpty = errors.New("no record yet")

// snapshotReply reads the newest reply before a send. A torn read is retried.
// A channel that does not exist yet is empty. Any other failure leaves the
// snapshot unknown: an ADD is then not sent, other methods go out unconfirmed.
func snapshotReply(ctx context.Context, read func() ([]byte, error)) ([]byte, error) {
	b, err := read()
	for i := 0; err != nil && i < 3; i++ {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
		b, err = read()
	}
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errMDSEmpty) {
		return nil, nil
	}
	return b, err
}

// sendTimer sends a delete, open, close or modify and keeps the slot until
// the reply to its own seq lands, at most 2 s. That narrows, but cannot close,
// the window for a late reply to push an ADD refusal off the channel: after
// 2 s the slot goes back with the reply still outstanding. answered reports
// whether the robot replied in time, success whether it accepted.
func (s *server) sendTimer(ctx context.Context, method uint64, payload []byte) (success, answered bool, err error) {
	return s.sendTimerIf(ctx, method, payload, nil)
}

// sendTimerIf is sendTimer with a check that runs under the slot, right before
// the send. A check error stops the send and is returned. With the reply
// channel unreadable the request still goes out, unanswered: a broken reply
// side must not block a delete or a disable.
func (s *server) sendTimerIf(ctx context.Context, method uint64, payload []byte, check func() error) (success, answered bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, false, err
	}
	release, err := s.timerSlot(ctx)
	if err != nil {
		return false, false, err
	}
	defer release()
	if check != nil {
		if err := check(); err != nil {
			return false, false, err
		}
	}
	read := func() ([]byte, error) { return mdsNewest(mdsTimerResponse) }
	before, snapErr := snapshotReply(ctx, read)
	if err := ctx.Err(); err != nil {
		return false, false, err
	}
	seq := s.nextSeq()
	if err := s.local.Timer(ctx, method, seq, payload); err != nil {
		return false, false, err
	}
	if snapErr != nil {
		// Hold the slot as long as an answered send would, so a late reply
		// cannot displace the next ADD's answer.
		log.Printf("timer: method %d seq %d sent, reply channel unreadable: %v", method, seq, snapErr)
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
		return false, false, nil
	}
	success, answered = awaitTimerResult(ctx, read, before, seq, 2*time.Second)
	return success, answered, nil
}

// errScheduleReplaced is an edit for a record that is no longer the one the
// caller saw: deleted, or its slot id reused by a new schedule.
var errScheduleReplaced = errors.New("this schedule changed since the list was loaded, reload and try again")

// sameRecord checks that slot id still holds the record created at
// createTime. Zero skips the check, for callers that do not send one.
func sameRecord(id int, createTime uint64) func() error {
	if createTime == 0 {
		return nil
	}
	return func() error {
		cur, err := readScheduleFull(id)
		if err != nil || cur.CreateTime != createTime {
			return errScheduleReplaced
		}
		return nil
	}
}

// sendAdd sends one ADD and waits for its answer. One add at a time: the
// channel keeps only the newest reply. before is read first, and a read error
// there means no reply exists yet, so nothing stale can match.
func (s *server) sendAdd(ctx context.Context, rec *ScheduleFull) (success, answered bool, err error) {
	release, err := s.timerSlot(ctx)
	if err != nil {
		return false, false, err
	}
	defer release()
	// Under the slot, make this record's create_time unique. Two adds in the
	// same millisecond would otherwise share it, and addedID could then name
	// the wrong new slot.
	rec.CreateTime = bumpCreateTime(s.lastAddCT, rec.CreateTime)
	rec.RenewTime = rec.CreateTime
	s.lastAddCT = rec.CreateTime
	read := func() ([]byte, error) { return mdsNewest(mdsTimerResponse) }
	before, err := snapshotReply(ctx, read)
	if err != nil {
		return false, false, fmt.Errorf("not sent, reply channel unreadable: %w", err)
	}
	seq := s.nextSeq()
	if err := s.local.Timer(ctx, timerAdd, seq, encodeTimerInfo(rec)); err != nil {
		return false, false, err
	}
	success, answered = awaitTimerResult(ctx, read, before, seq, 4*time.Second)
	return success, answered, nil
}

func (s *server) scheduleAdd(w http.ResponseWriter, r *http.Request, req scheduleAddRequest) {
	view, err := readRoomDetails()
	if err != nil {
		replyErr(w, http.StatusServiceUnavailable, err)
		return
	}
	if req.MapID != nil && *req.MapID != view.MapID {
		replyErr(w, http.StatusConflict, fmt.Errorf("the active map is now #%d, not the #%d the room list was picked from: reopen the room picker and confirm the rooms", view.MapID, *req.MapID))
		return
	}
	user := ""
	if d := s.disc.Last(); d != nil {
		user = d.UserID
	}
	rec, err := buildAddRecord(req, view, time.Now(), user)
	if err != nil {
		replyErr(w, http.StatusBadRequest, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	// Without the list before the send, no record can be named as the new one.
	had, hadOK := map[int]bool{}, false
	if sch, err := readSchedules(); err == nil {
		hadOK = true
		for _, sc := range sch {
			had[sc.ID] = true
		}
	}
	ok, answered, err := s.sendAdd(ctx, rec)
	if err != nil {
		replyErr(w, http.StatusOK, err)
		return
	}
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
	sch, err := readSchedules()
	if err == nil {
		out["schedules"] = sch
		if id, found := addedID(had, sch, rec); hadOK && found {
			out["id"] = id
		}
	}
	if _, found := out["id"]; !answered && !found {
		out["warning"] = "sent, but the robot did not answer and no new schedule is on disk yet: check the list before you add it again"
	}
	writeJSON(w, http.StatusOK, out)
}

// addedID finds the record an ADD created: a slot id not in had whose
// create_time is the one this ADD sent. The robot keeps our create_time, so it
// names the record even when another ADD shares the time and days. With no
// create_time to match, the caller keeps its warning rather than guess.
func addedID(had map[int]bool, sch []Schedule, rec *ScheduleFull) (int, bool) {
	if rec.CreateTime == 0 {
		return 0, false
	}
	for _, sc := range sch {
		if !had[sc.ID] && sc.CreateTime == rec.CreateTime {
			return sc.ID, true
		}
	}
	return 0, false
}

// bumpCreateTime keeps create_time strictly increasing across adds, so two in
// the same millisecond never share one. Called under the timer slot.
func bumpCreateTime(last, want uint64) uint64 {
	if want <= last {
		return last + 1
	}
	return want
}
