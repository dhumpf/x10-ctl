package app

import (
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"
)

// Golden bytes for the two room encoders. They share one Custom message at
// different field offsets, so a refactor that merges them must not move a byte.
func goldSchedule() *ScheduleFull {
	return &ScheduleFull{
		ID: 3, Valid: true, Opened: true, Trigger: 1, UserTZ: 0, Hour: 7, Minute: 45, WeekBits: 0x2a,
		ActionType: 1, ActionMode: 1, MapID: 12, SmartMode: true,
		CreateTime: 1765800000000, CreateUser: "u1", RenewTime: 1765800000001, RenewUser: "u2",
		Rooms: []ScheduleRoom{
			{ID: 4, Order: 0, RoomParams: RoomParams{CleanType: 0, Fan: 2, MopWater: 1, CornerClean: 1, CleanExtent: 2, CleanTimes: 2}},
			{ID: 6, Order: 1, RoomParams: RoomParams{CleanType: 3, CleanTimes: 1}},
		},
	}
}

func goldRooms() []RoomDetail {
	return []RoomDetail{
		{ID: 4, Order: 1, Params: &RoomParams{CleanType: 0, Fan: 2, MopWater: 1, CornerClean: 1, CleanExtent: 2, CleanTimes: 2}},
		{ID: 6, Order: 2, Params: &RoomParams{CleanType: 3}},
		{ID: 9, Order: 0},
	}
}

const (
	goldTimerHex = "0a0208031204080110011a0e0801120608001807202d1a02082a22160880f4868fb233120275311881f4868fb233220275322a360801223208011a2e080c120208011a14080432003a0208024204080110014a02080250021a1008061001320208033a0042004a005001"
	goldRCHex    = "0a020801120c0a04080410010a04080610021a280a16080412120a00120208021a04080110012202080228020a0e0806120a0a02080312001a0022002200"
)

func TestEncodeTimerInfoGolden(t *testing.T) {
	old := plausibleAfter
	plausibleAfter = time.Now().Add(time.Hour) // clock unset: renew time stays the record's own
	defer func() { plausibleAfter = old }()
	if got := hex.EncodeToString(encodeTimerInfo(goldSchedule())); got != goldTimerHex {
		t.Errorf("encodeTimerInfo moved:\n got %s\nwant %s", got, goldTimerHex)
	}
}

func TestRoomsCustomGolden(t *testing.T) {
	on, smart := true, false
	if got := hex.EncodeToString(roomsCustom(goldRooms(), &on, &smart)); got != goldRCHex {
		t.Errorf("roomsCustom moved:\n got %s\nwant %s", got, goldRCHex)
	}
}

// The page reads these keys. Embedding RoomParams must keep them flat.
func TestScheduleRoomJSONFlat(t *testing.T) {
	b, err := json.Marshal(goldSchedule().Rooms[0])
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":4,"order":0,"clean_type":0,"fan":2,"mop_water":1,"corner_clean":1,"clean_extent":2,"clean_times":2}`
	if string(b) != want {
		t.Errorf("got %s\nwant %s", b, want)
	}
}
