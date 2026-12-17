package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The map-edit reply confirms the edit. The readback only has to wait for the
// robot's write of rooms_param.yaml, so it returns as soon as that lands.
func TestAwaitRewriteReturnsOnWrite(t *testing.T) {
	p := filepath.Join(t.TempDir(), "rooms_param.yaml")
	if err := os.WriteFile(p, []byte("a: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := stampFile(p)
	go func() {
		time.Sleep(60 * time.Millisecond)
		_ = os.WriteFile(p, []byte("a: 12\n"), 0o600)
	}()
	start := time.Now()
	if !awaitRewrite(context.Background(), p, before, 3*time.Second) {
		t.Fatal("rewrite not seen")
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("took %v, want well under the 3 s cap", d)
	}
}

func TestAwaitRewriteCapsTheWait(t *testing.T) {
	p := filepath.Join(t.TempDir(), "rooms_param.yaml")
	if err := os.WriteFile(p, []byte("a: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if awaitRewrite(context.Background(), p, stampFile(p), 120*time.Millisecond) {
		t.Fatal("saw a rewrite that never happened")
	}
	if d := time.Since(start); d < 120*time.Millisecond {
		t.Fatalf("returned after %v, before the cap", d)
	}
}

// No map, no path: the wait is the old fixed delay, never shorter.
func TestAwaitRewriteMissingFileWaitsTheCap(t *testing.T) {
	start := time.Now()
	awaitRewrite(context.Background(), "", stampFile(""), 80*time.Millisecond)
	if d := time.Since(start); d < 80*time.Millisecond {
		t.Fatalf("returned after %v", d)
	}
}

func TestAwaitRewriteHonoursContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	awaitRewrite(ctx, "", fileStamp{}, 2*time.Second)
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("ignored a cancelled context for %v", d)
	}
}

// A rewrite by another writer ends awaitRewrite early. settleView keeps
// reading until the requested values show, and says so when they never do.
func TestSettleViewChecksTheValues(t *testing.T) {
	want := []RoomDetail{{ID: 2, Name: "Kitchen"}}
	reads := 0
	read := func() (*RoomsView, error) {
		reads++
		name := "Old"
		if reads >= 3 {
			name = "Kitchen"
		}
		return &RoomsView{Rooms: []RoomDetail{{ID: 2, Name: name}}}, nil
	}
	// A file whose stamp already differs from before: awaitRewrite returns at once.
	p := filepath.Join(t.TempDir(), "rooms_param.yaml")
	if err := os.WriteFile(p, []byte("a: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	view, ok := settleView(context.Background(), p, fileStamp{}, 900*time.Millisecond, read, namesApplied(want))
	if !ok || view.Rooms[0].Name != "Kitchen" {
		t.Fatalf("want the new name verified, got %v %+v after %d reads", ok, view, reads)
	}
	stale := func() (*RoomsView, error) {
		return &RoomsView{Rooms: []RoomDetail{{ID: 2, Name: "Old"}}}, nil
	}
	if _, ok := settleView(context.Background(), "", fileStamp{}, 150*time.Millisecond, stale, namesApplied(want)); ok {
		t.Fatal("stale readback reported as verified")
	}
	if r := editReply(nil, false); r["warning"] != unverifiedWarning || r["ok"] != true {
		t.Fatalf("unverified edit reply: %v", r)
	}
}

func TestParamsApplied(t *testing.T) {
	on := true
	p := &RoomParams{CleanType: 2, Fan: 1, MopWater: 1, CleanExtent: 0}
	want := []RoomDetail{{ID: 3, Params: p}, {ID: 4}}
	view := &RoomsView{CustomEnable: true, Rooms: []RoomDetail{{ID: 3, Params: &RoomParams{CleanType: 2, Fan: 1, MopWater: 1, CleanTimes: 2}}}}
	if !paramsApplied(want, &on, nil)(view) {
		t.Fatal("matching values not accepted")
	}
	view.Rooms[0].Params.Fan = 3
	if paramsApplied(want, &on, nil)(view) {
		t.Fatal("different fan accepted")
	}
	view.Rooms[0].Params.Fan, view.CustomEnable = 1, false
	if paramsApplied(want, &on, nil)(view) {
		t.Fatal("custom_enable off accepted")
	}
}

// A room clean reads and sends DP 170 only while no map edit holds roomMu.
func TestRoomCleanParamsWaitForAnEdit(t *testing.T) {
	s := &server{}
	s.roomMu.Lock()
	done := make(chan struct{})
	go func() { s.sendRoomCleanParams(1, []int{1}); close(done) }()
	select {
	case <-done:
		t.Fatal("room clean read the settings while an edit held the lock")
	case <-time.After(100 * time.Millisecond):
	}
	s.roomMu.Unlock()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("room clean never ran after the edit")
	}
}
