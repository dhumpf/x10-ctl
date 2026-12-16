package app

import (
	"testing"
	"time"
)

// The pause is forgotten only on evidence, newer than the pause, that the run
// is over. A mid-run recharge reads docked while below full, so it keeps the
// pause and start resumes.
func TestPauseClearsOnlyWhenTheRunIsOver(t *testing.T) {
	low := Battery{Valid: true, ChargeState: 1, Level: 40}
	full := Battery{Valid: true, ChargeState: 2, Level: 100}
	later := time.Now().Add(time.Hour)
	earlier := time.Now().Add(-time.Hour)
	for _, c := range []struct {
		name string
		raw  string
		at   time.Time
		bat  Battery
		want bool
	}{
		{"paused", "paused", later, full, true},
		{"recharging mid-run", "cleaning", later, low, true},
		{"finished, full on the dock", "cleaning", later, full, false},
		{"robot says docked", "docked", later, low, false},
		{"docked report from before the pause", "docked", earlier, low, true},
		{"full battery read before the pause", "cleaning", earlier, full, true},
	} {
		l := &Local{available: true, workState: c.raw, workAt: c.at, battery: c.bat, seen: c.at}
		checkPause(t, c.name, l, c.want)
	}
	// The battery time decides the full-on-dock case, not the status time.
	checkPause(t, "fresh status, battery read before the pause",
		&Local{available: true, workState: "cleaning", workAt: later, battery: full, seen: earlier}, true)
	// Readings inside the 30 s after the pause do not count.
	checkPause(t, "full battery read 10 s after the pause",
		&Local{available: true, workState: "cleaning", workAt: later, battery: full, seen: time.Now().Add(10 * time.Second)}, true)
}

func checkPause(t *testing.T, name string, l *Local, want bool) {
	t.Helper()
	h := &haBridge{srv: &server{local: l}}
	h.setPaused(true)
	if got := h.wasPaused(); got != want {
		t.Errorf("%s: wasPaused = %v, want %v", name, got, want)
	}
}

// Off the robot there is no report, so the remembered pause is all there is.
func TestPauseOffRobotKeepsTheFlag(t *testing.T) {
	h := &haBridge{srv: &server{local: &Local{}}}
	h.setPaused(true)
	if !h.wasPaused() {
		t.Fatal("pause forgotten with no robot report to go on")
	}
}

func TestTimerSlotFailsFastUnset(t *testing.T) {
	if _, err := (&server{}).timerSlot(t.Context()); err == nil {
		t.Fatal("unset slot should fail, not block")
	}
}
