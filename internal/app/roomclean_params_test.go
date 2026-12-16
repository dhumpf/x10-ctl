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

	got := roomCleanParams([]int{3, 5, 9}, stored, global, 0)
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

// An explicit clean_times is the caller's choice for this run and wins.
func TestRoomCleanParamsExplicitTimes(t *testing.T) {
	stored := &RoomsView{Rooms: []RoomDetail{{ID: 3, Params: &RoomParams{CleanTimes: 1}}}}
	got := roomCleanParams([]int{3}, stored, nil, 3)
	if len(got) != 1 || got[0].CleanTimes != 3 {
		t.Fatalf("want clean_times 3, got %+v", got)
	}
}

// No stored values and no global settings: nothing true to send, so the room
// is left out rather than sent as all zeros (sweep_only, quiet).
func TestRoomCleanParamsSkipsRoomsWithNoSource(t *testing.T) {
	got := roomCleanParams([]int{3, 4}, nil, nil, 0)
	if len(got) != 0 {
		t.Fatalf("want nothing, got %+v", got)
	}
}
