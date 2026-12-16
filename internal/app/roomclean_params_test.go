package app

import (
	"testing"

	"github.com/dhumpf/x10-ctl/internal/cloud"
)

func ip(v int) *int { return &v }

// A room clean used to rebuild DP 170 from the global settings for every room.
// The robot persists DP 170, so each clean overwrote the per-room values.
func TestRoomCleanParamsKeepsStoredValues(t *testing.T) {
	stored := &RoomsView{Rooms: []RoomDetail{
		{ID: 3, Params: &RoomParams{CleanType: 1, Fan: 4, MopWater: 2, CornerClean: 1, CleanExtent: 2, CleanTimes: 2}},
		{ID: 5}, // on the map, nothing stored
	}}
	global := &CleanSettings{CleanType: ip(0), Fan: ip(1), MopWater: ip(0), Extent: ip(0)}

	got := roomCleanParams([]int{3, 5, 9}, stored, global)
	want := []cloud.RoomParam{
		{ID: 3, CleanType: 1, Suction: 4, Water: 2, CornerClean: 1, Intensity: 2, CleanTimes: 2},
		{ID: 5, CleanType: 0, Suction: 1, Water: 0, Intensity: 0, CleanTimes: 1},
		{ID: 9, CleanType: 0, Suction: 1, Water: 0, Intensity: 0, CleanTimes: 1},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("room %d: got %+v, want %+v", want[i].ID, got[i], want[i])
		}
	}
}

// No stored values and no global settings: nothing true to send, so the room
// is left out rather than sent as all zeros (sweep_only, quiet).
func TestRoomCleanParamsSkipsRoomsWithNoSource(t *testing.T) {
	got := roomCleanParams([]int{3, 4}, nil, nil)
	if len(got) != 0 {
		t.Fatalf("want nothing, got %+v", got)
	}
}

// DP 170 goes out only for the map that is live now. Stored values belong to
// it, and the robot persists DP 170, so a clean on any other map, or with the
// live map unknown, sends nothing rather than global values over that map's own.
func TestCleanParamsOnlyForTheLiveMap(t *testing.T) {
	stored := &RoomsView{MapID: 77, Rooms: []RoomDetail{{ID: 3, Params: &RoomParams{Fan: 4}}}}
	global := &CleanSettings{Fan: ip(1)}
	if got := cleanParamsForMap(77, 77, true, []int{3}, stored, global); len(got) != 1 || got[0].Suction != 4 {
		t.Errorf("live map: got %+v, want the stored fan 4", got)
	}
	if got := cleanParamsForMap(77, 77, true, []int{3}, nil, global); len(got) != 1 || got[0].Suction != 1 {
		t.Errorf("live map, stored unreadable: got %+v, want the global fan 1", got)
	}
	if got := cleanParamsForMap(12, 77, true, []int{3}, nil, global); got != nil {
		t.Errorf("other map, stored unreadable: got %+v, want nothing sent", got)
	}
	if got := cleanParamsForMap(77, 0, false, []int{3}, nil, global); got != nil {
		t.Errorf("live map unknown: got %+v, want nothing sent", got)
	}
	if got := cleanParamsForMap(77, 77, true, []int{3}, &RoomsView{MapID: 12}, global); got != nil {
		t.Errorf("stored view for another map: got %+v, want nothing sent", got)
	}
}

// The run's repeat count never reaches DP 170: it persists, so the count
// would become the room's default. Stored and default counts stay.
func TestCleanParamsCarryNoRunCount(t *testing.T) {
	stored := &RoomsView{MapID: 77, Rooms: []RoomDetail{{ID: 3, Params: &RoomParams{CleanTimes: 2}}}}
	got := cleanParamsForMap(77, 77, true, []int{3, 4}, stored, &CleanSettings{Fan: ip(1)})
	if len(got) != 2 || got[0].CleanTimes != 2 || got[1].CleanTimes != 1 {
		t.Fatalf("got %+v, want stored 2 and default 1", got)
	}
}
