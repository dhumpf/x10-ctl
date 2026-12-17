package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dhumpf/x10-ctl/internal/pb"
)

// Characterization tests: what the parsers make of a fixed input today. A
// change in output is a change in what the page and MOTIFY see.

func goldJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const twoRoomSlot = `%YAML:1.0
---
schedule_id: 5
status_valid: 1
status_opened: 0
status_ignore_once: 1
desc_trigger: 1
desc_timing_user_tz: 0
desc_timing_summer: 0
desc_timing_hours: 8
desc_timing_minutes: 30
desc_cycle_week_bits: 65
addition_create_time: "1767225600000"
addition_create_user_id: "u"
addition_renew_time: "1767225600123"
addition_renew_user_id: "v"
action_schedule_type: 1
action_schedule_mode: 1
action_schedule_suction: 2
action_schedule_mop_water: 1
action_schedule_map_id: 77
action_schedule_scene_id: 0
smart_mode_sw: 0
rooms_order:
   room7: 1
   room3: 0
rooms_custom_0:
   room: 3
   room_order: 0
   clean_type: 1
   fan_suction: 3
   clean_extent: 2
   mop_water: 2
   corner_clean: 1
   clean_times: 2
rooms_custom_1:
   room: 7
   room_order: 1
   clean_type: 0
   fan_suction: 0
   clean_extent: 0
   mop_water: 0
   corner_clean: 0
   clean_times: 1
`

const emptySlot = "schedule_id: 0\nstatus_valid: 0\n"

func TestScheduleParseGolden(t *testing.T) {
	scheduleFixture(t, map[string]string{
		"schedule_clean_2.yaml": vendorSlot2,
		"schedule_clean_5.yaml": twoRoomSlot,
		"schedule_clean_9.yaml": emptySlot,
	})
	list, err := readSchedules()
	if err != nil {
		t.Fatal(err)
	}
	full, err := readScheduleFull(5)
	if err != nil {
		t.Fatal(err)
	}
	if got := goldJSON(t, list); got != goldScheduleList {
		t.Errorf("readSchedules:\n got %s\nwant %s", got, goldScheduleList)
	}
	if got := goldJSON(t, full); got != goldScheduleFull {
		t.Errorf("readScheduleFull:\n got %s\nwant %s", got, goldScheduleFull)
	}
}

// A TimerResponse carrying two records for seq 321. INQUIRY replies to other
// sequences share the channel and must not be taken as ours.
func TestTimerResponseGolden(t *testing.T) {
	old := plausibleAfter
	plausibleAfter = time.Now().Add(time.Hour)
	defer func() { plausibleAfter = old }()
	a := goldSchedule()
	b := &ScheduleFull{ID: 8, Valid: true, Hour: 22, WeekBits: 1, ActionType: 1, MapID: 12,
		Rooms: []ScheduleRoom{{ID: 2, RoomParams: RoomParams{Fan: 1, CleanTimes: 1}}}}
	resp := pb.FieldVarint(2, 321)
	resp = append(resp, pb.FieldBytes(4, encodeTimerInfo(a))...)
	resp = append(resp, pb.FieldBytes(4, encodeTimerInfo(b))...)
	rec := pb.FieldBytes(2, resp)

	got, ok := parseTimerResponse(rec, 321)
	if !ok {
		t.Fatal("own seq not matched")
	}
	if s := goldJSON(t, got); s != goldTimerResponse {
		t.Errorf("parseTimerResponse:\n got %s\nwant %s", s, goldTimerResponse)
	}
	if _, ok := parseTimerResponse(rec, 322); ok {
		t.Error("matched another seq")
	}
}

// Shape of the live file: names unquoted, an empty map written as an
// indented {}, rooms_index beside rooms_order, a room with no custom block.
const roomsParamYAML = `%YAML:1.0
---
custom_enable: 0
smart_mode_sw: 0
rooms_order:
   {}
rooms_index:
   room9: 1
rooms_name:
   room1: Kitchen
   room4: Study
rooms_custom:
   room1:
      clean_type: 2
      fan: 1
      mop_water: 1
      corner_clean: 0
      clean_extent: 0
      clean_times: 1
`

func TestRoomsNestedGolden(t *testing.T) {
	p := filepath.Join(t.TempDir(), "rooms_param.yaml")
	if err := os.WriteFile(p, []byte(roomsParamYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readRoomsNested(p)
	if err != nil {
		t.Fatal(err)
	}
	if s := goldJSON(t, got); s != goldRoomsNested {
		t.Errorf("readRoomsNested:\n got %s\nwant %s", s, goldRoomsNested)
	}
}

const (
	goldScheduleList  = `[{"id":2,"enabled":true,"valid":true,"hour":19,"minute":0,"at":"19:00","days":["Mon","Wed","Fri"],"week_bits":42,"mode":1,"map_id":77,"rooms":[4],"suction":0,"mop_water":0,"file":"schedule_clean_2.yaml","create_time":1767225600000},{"id":5,"enabled":false,"valid":true,"hour":8,"minute":30,"at":"08:30","days":["Sun","Sat"],"week_bits":65,"mode":1,"map_id":77,"rooms":[3,7],"suction":2,"mop_water":1,"file":"schedule_clean_5.yaml","create_time":1767225600000}]`
	goldScheduleFull  = `{"id":5,"valid":true,"opened":false,"ignore_once":true,"trigger":1,"user_tz":0,"summer":false,"hour":8,"minute":30,"week_bits":65,"action_type":1,"action_mode":1,"map_id":77,"smart_mode":false,"scene_id":0,"rooms":[{"id":3,"order":0,"clean_type":1,"fan":3,"mop_water":2,"corner_clean":1,"clean_extent":2,"clean_times":2},{"id":7,"order":1,"clean_type":0,"fan":0,"mop_water":0,"corner_clean":0,"clean_extent":0,"clean_times":1}],"file":"schedule_clean_5.yaml","create_time":1767225600000,"create_user_id":"u","renew_time":1767225600123,"renew_user_id":"v"}`
	goldTimerResponse = `[{"id":3,"valid":true,"opened":true,"ignore_once":false,"trigger":1,"user_tz":0,"summer":false,"hour":7,"minute":45,"week_bits":42,"action_type":1,"action_mode":1,"map_id":12,"smart_mode":true,"scene_id":0,"rooms":[{"id":4,"order":0,"clean_type":0,"fan":2,"mop_water":1,"corner_clean":1,"clean_extent":2,"clean_times":2},{"id":6,"order":1,"clean_type":3,"fan":0,"mop_water":0,"corner_clean":0,"clean_extent":0,"clean_times":1}],"file":"","create_time":1765800000000,"create_user_id":"u1","renew_time":1765800000001,"renew_user_id":"u2"},{"id":8,"valid":true,"opened":false,"ignore_once":false,"trigger":0,"user_tz":0,"summer":false,"hour":22,"minute":0,"week_bits":1,"action_type":1,"action_mode":0,"map_id":12,"smart_mode":false,"scene_id":0,"rooms":[{"id":2,"order":0,"clean_type":0,"fan":1,"mop_water":0,"corner_clean":0,"clean_extent":0,"clean_times":1}],"file":"","create_time":0,"create_user_id":"","renew_time":0,"renew_user_id":""}]`
	goldRoomsNested   = `{"custom_enable":{"":{"":"0"}},"rooms_custom":{"room1":{"clean_extent":"0","clean_times":"1","clean_type":"2","corner_clean":"0","fan":"1","mop_water":"1"}},"rooms_index":{"":{"room9":"1"}},"rooms_name":{"":{"room1":"Kitchen","room4":"Study"}},"rooms_order":{},"smart_mode_sw":{"":{"":"0"}}}`
)
