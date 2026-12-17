package app

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dhumpf/x10-ctl/internal/pb"
)

var addView = &RoomsView{MapID: 77, SmartMode: true, Rooms: []RoomDetail{{ID: 1}, {ID: 4}, {ID: 5}}}

var addNow = time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)

func intp(v int) *int { return &v }

func TestBuildAddRecordRejects(t *testing.T) {
	ok := scheduleAddRequest{Hour: 9, WeekBits: 42, Rooms: []int{4}}
	cases := []struct {
		name string
		mod  func(*scheduleAddRequest)
		now  time.Time
		want string
	}{
		{"hour", func(r *scheduleAddRequest) { r.Hour = 24 }, addNow, "hour"},
		{"minute", func(r *scheduleAddRequest) { r.Minute = -1 }, addNow, "minute"},
		{"bits", func(r *scheduleAddRequest) { r.WeekBits = 128 }, addNow, "week_bits"},
		{"no rooms", func(r *scheduleAddRequest) { r.Rooms = nil }, addNow, "at least one room"},
		{"unknown room", func(r *scheduleAddRequest) { r.Rooms = []int{9} }, addNow, "no room 9"},
		{"twice", func(r *scheduleAddRequest) { r.Rooms = []int{4, 4} }, addNow, "twice"},
		{"clean_type", func(r *scheduleAddRequest) { r.CleanType = intp(len(typeNames)) }, addNow, "clean_type"},
		{"fan", func(r *scheduleAddRequest) { r.Fan = intp(-1) }, addNow, "fan"},
		{"clock", func(r *scheduleAddRequest) {}, time.Unix(6, 0), "clock"},
	}
	for _, c := range cases {
		req := ok
		c.mod(&req)
		_, err := buildAddRecord(req, addView, c.now, "u")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want it to mention %q", c.name, err, c.want)
		}
	}
	if _, err := buildAddRecord(ok, addView, addNow, "u"); err != nil {
		t.Fatalf("valid request refused: %v", err)
	}
}

// The robot ignores the request Id on ADD and assigns its own, so the frame
// must not claim one. MOTIFY keeps sending it.
func TestAddFrameCarriesNoID(t *testing.T) {
	rec, err := buildAddRecord(scheduleAddRequest{Hour: 9, WeekBits: 42, Rooms: []int{4}}, addView, addNow, "u")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range pb.ParseFields(encodeTimerInfo(rec)) {
		if f.Num == 1 {
			t.Fatal("ADD frame carries an Id field")
		}
	}
	rec.ID = 3
	if f := pb.ParseFields(encodeTimerInfo(rec)); len(f) == 0 || f[0].Num != 1 {
		t.Fatal("MOTIFY frame lost its Id field")
	}
}

// vendorSlot2 is the 19:00 room-4 record the vendor app wrote (user ids
// replaced). An ADD built from the same choices must decode to the same
// record, apart from the id the robot assigns and the timestamps.
const vendorSlot2 = `%YAML:1.0
---
schedule_id: 2
status_valid: 1
status_opened: 1
status_ignore_once: 0
desc_trigger: 1
desc_timing_user_tz: 0
desc_timing_summer: 0
desc_timing_hours: 19
desc_timing_minutes: 0
desc_cycle_week_bits: 42
addition_create_time: "1767225600000"
addition_create_user_id: "u"
addition_renew_time: "1767225600000"
addition_renew_user_id: "u"
addition_create_type: 0
action_schedule_type: 1
action_schedule_mode: 1
action_schedule_clean_type: 0
action_schedule_suction: 0
action_schedule_mop_water: 0
action_schedule_corner_clean: 0
action_schedule_extent_level: 0
action_schedule_smart_mode_sw: 0
action_schedule_map_id: 77
action_schedule_scene_id: 0
action_schedule_scene_name: ""
smart_mode_sw: 1
rooms_order:
   room4: 0
rooms_custom_0:
   room: 4
   room_order: 0
   clean_type: 2
   fan_suction: 1
   clean_extent: 0
   mop_water: 1
   corner_clean: 0
   clean_times: 1
`

func TestAddMatchesVendorRecord(t *testing.T) {
	scheduleFixture(t, map[string]string{"schedule_clean_2.yaml": vendorSlot2})
	vendor, err := readScheduleFull(2)
	if err != nil {
		t.Fatal(err)
	}
	view := *addView
	view.SmartMode = vendor.SmartMode
	ours, err := buildAddRecord(scheduleAddRequest{Hour: 19, WeekBits: 42, Rooms: []int{4}}, &view, addNow, "u")
	if err != nil {
		t.Fatal(err)
	}

	decode := func(s *ScheduleFull) *ScheduleFull {
		// parseTimerInfo drops a record without an id, so give both the same one.
		frame := append(pb.FieldBytes(1, pb.FieldVarint(1, 2)), encodeTimerInfo(s)...)
		got := parseTimerInfo(frame)
		if got == nil {
			t.Fatal("frame did not decode")
		}
		got.ID, got.CreateTime, got.RenewTime, got.File = 0, 0, 0, ""
		return got
	}
	v := *vendor
	v.ID = 0
	if a, b := decode(&v), decode(ours); !reflect.DeepEqual(a, b) {
		t.Fatalf("ADD differs from the vendor record\nvendor %+v\nours   %+v", a, b)
	}
}

func TestTimerResult(t *testing.T) {
	resp := func(seq uint64, result []byte) []byte {
		body := append(pb.FieldVarint(1, timerAdd), pb.FieldVarint(2, seq)...)
		if result != nil {
			body = append(body, pb.FieldBytes(3, result)...)
		}
		return append(pb.FieldBytes(1, nil), pb.FieldBytes(2, body)...)
	}
	if ok, found := timerResult(resp(7, nil), 7); !found || !ok {
		t.Errorf("empty Result: ok=%v found=%v, want SUCCESS", ok, found)
	}
	if ok, found := timerResult(resp(7, pb.FieldVarint(1, 1)), 7); !found || ok {
		t.Errorf("FAILED: ok=%v found=%v", ok, found)
	}
	if _, found := timerResult(resp(6, nil), 7); found {
		t.Error("matched someone else's seq")
	}
}

// /api/schedules used to send "schedules": null for an empty dir, and the
// page's .length on it threw, so the list read "unavailable".
func TestReadSchedulesEmptyIsList(t *testing.T) {
	scheduleFixture(t, map[string]string{})
	got, err := readSchedules()
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("empty schedule dir gave nil, which encodes as null")
	}
}

func timerReply(seq uint64, result uint64) []byte {
	var res []byte
	if result != 0 {
		res = pb.FieldVarint(1, result)
	}
	body := append(pb.FieldVarint(1, timerAdd), pb.FieldVarint(2, seq)...)
	body = append(body, pb.FieldBytes(3, res)...)
	return pb.FieldBytes(2, body)
}

// After a restart seq starts at 101 again. The reply left from before the
// restart carries the same seq and must not count as this request's answer.
func TestAwaitIgnoresReplyFromBeforeTheSend(t *testing.T) {
	stale := timerReply(101, 0)
	read := func() ([]byte, error) { return stale, nil }
	if _, found := awaitTimerResult(context.Background(), read, stale, 101, 400*time.Millisecond); found {
		t.Fatal("the reply already there before the send was taken as the answer")
	}

	fresh := timerReply(101, 1)
	n := 0
	read = func() ([]byte, error) {
		n++
		if n < 3 {
			return stale, nil
		}
		return fresh, nil
	}
	ok, found := awaitTimerResult(context.Background(), read, stale, 101, 2*time.Second)
	if !found || ok {
		t.Fatalf("new refusal: found=%v ok=%v, want found and refused", found, ok)
	}
}

// Two refusals for the same seq differ in the record header (publisher counter
// and timestamp, as read from the robot), so a fresh one is never mistaken for
// the snapshot taken before the send.
func TestAwaitTakesFreshRefusalWithSameSeq(t *testing.T) {
	hdr := func(n uint64) []byte {
		return pb.FieldBytes(1, append(pb.FieldBytes(2, []byte("cloud schedule")), pb.FieldVarint(3, n)...))
	}
	stale := append(hdr(1), timerReply(101, 1)...)
	fresh := append(hdr(2), timerReply(101, 1)...)
	n := 0
	read := func() ([]byte, error) {
		n++
		if n < 2 {
			return stale, nil
		}
		return fresh, nil
	}
	ok, found := awaitTimerResult(context.Background(), read, stale, 101, 2*time.Second)
	if !found || ok {
		t.Fatalf("fresh refusal behind an identical body: found=%v ok=%v", found, ok)
	}
}

// A snapshot that cannot be read is unknown, not empty: the add must not go
// out, or a stale reply with the same seq could be taken as its answer. Only a
// channel that does not exist yet counts as empty.
func TestSnapshotReplyUnknownIsAnError(t *testing.T) {
	fail := func() ([]byte, error) { return nil, errors.New("torn ring") }
	if _, err := snapshotReply(context.Background(), fail); err == nil {
		t.Fatal("unreadable channel accepted as an empty snapshot")
	}
	missing := func() ([]byte, error) { return nil, fmt.Errorf("mds x: %w", syscall.ENOENT) }
	if b, err := snapshotReply(context.Background(), missing); err != nil || b != nil {
		t.Fatalf("missing channel: got %v %v, want empty snapshot", b, err)
	}
	n := 0
	flaky := func() ([]byte, error) {
		n++
		if n < 3 {
			return nil, errors.New("torn ring")
		}
		return []byte{1}, nil
	}
	if b, err := snapshotReply(context.Background(), flaky); err != nil || len(b) != 1 {
		t.Fatalf("retry: got %v %v", b, err)
	}
}

// A ring that exists but holds no record is an empty snapshot, not an error,
// or the first add after a robot boot would always be refused.
func TestSnapshotReplyEmptyRingIsEmpty(t *testing.T) {
	empty := func() ([]byte, error) { return nil, fmt.Errorf("mds x: %w", errMDSEmpty) }
	if b, err := snapshotReply(context.Background(), empty); err != nil || b != nil {
		t.Fatalf("empty ring: got %v %v, want empty snapshot", b, err)
	}
}

// An edit names the record by its create time, so a slot id reused by a new
// schedule, or a deleted one, is refused before the send.
func TestSameRecordRefusesAReusedSlot(t *testing.T) {
	scheduleFixture(t, map[string]string{
		"schedule_clean_1.yaml": slot1 + "addition_create_time: \"1765000000000\"\n",
	})
	if err := sameRecord(1, 1765000000000)(); err != nil {
		t.Fatalf("same record refused: %v", err)
	}
	if err := sameRecord(1, 1700000000000)(); !errors.Is(err, errScheduleReplaced) {
		t.Fatalf("reused slot: want errScheduleReplaced, got %v", err)
	}
	if err := sameRecord(2, 1765000000000)(); !errors.Is(err, errScheduleReplaced) {
		t.Fatalf("deleted record: want errScheduleReplaced, got %v", err)
	}
	if sameRecord(1, 0) != nil {
		t.Fatal("no create time given: no check")
	}
	sch, err := readSchedules()
	if err != nil || len(sch) != 1 || sch[0].CreateTime != 1765000000000 {
		t.Fatalf("list does not carry create_time: %+v %v", sch, err)
	}
}

// An unanswered ADD is matched on disk: a new slot id at the requested time.
// Two adds in the same millisecond still get distinct create_times.
func TestBumpCreateTimeStaysUnique(t *testing.T) {
	cases := []struct{ last, want, out uint64 }{
		{0, 100, 100},
		{100, 100, 101},
		{100, 50, 101},
		{100, 200, 200},
	}
	for _, c := range cases {
		if got := bumpCreateTime(c.last, c.want); got != c.out {
			t.Errorf("bumpCreateTime(%d,%d) = %d, want %d", c.last, c.want, got, c.out)
		}
	}
}

// An unanswered ADD is matched on disk by its create_time, not its time slot.
func TestAddedIDFindsTheNewRecord(t *testing.T) {
	rec := &ScheduleFull{Hour: 9, Minute: 30, WeekBits: 42, CreateTime: 1765000000123}
	had := map[int]bool{1: true}
	sch := []Schedule{{ID: 1, CreateTime: 1765000000001}, {ID: 2, CreateTime: 1765000000123}}
	if id, ok := addedID(had, sch, rec); !ok || id != 2 {
		t.Fatalf("want id 2, got %d %v", id, ok)
	}
	if _, ok := addedID(had, sch[:1], rec); ok {
		t.Fatal("found a new record where there is none")
	}
	// A concurrent ADD at the same time and days, but with its own create_time,
	// is not mistaken for this one.
	other := []Schedule{{ID: 3, Hour: 9, Minute: 30, WeekBits: 42, CreateTime: 1765000000999}}
	if _, ok := addedID(had, other, rec); ok {
		t.Fatal("matched another ADD's record")
	}
	// With no create_time to match, the warning is kept.
	if _, ok := addedID(had, sch, &ScheduleFull{Hour: 9, Minute: 30, WeekBits: 42}); ok {
		t.Fatal("matched without a create_time")
	}
}
