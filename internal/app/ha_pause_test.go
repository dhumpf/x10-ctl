package app

import "testing"

// The pause is forgotten only on evidence the run is over. A mid-run recharge
// reads docked while below full, so it keeps the pause and start resumes.
func TestPauseClearsOnlyWhenTheRunIsOver(t *testing.T) {
	low := Battery{Valid: true, ChargeState: 1, Level: 40}
	full := Battery{Valid: true, ChargeState: 2, Level: 100}
	for _, c := range []struct {
		raw  string
		bat  Battery
		want bool
	}{
		{"paused", full, true},
		{"cleaning", low, true},   // recharging mid-run, or paused without field 6
		{"cleaning", full, false}, // stale state from a finished run, full on the dock
		{"docked", low, false},    // the robot says the run is over
	} {
		h := &haBridge{srv: &server{local: &Local{available: true, workState: c.raw, battery: c.bat}}}
		h.setPaused(true)
		if got := h.wasPaused(); got != c.want {
			t.Errorf("raw %q at %d%%: wasPaused = %v, want %v", c.raw, c.bat.Level, got, c.want)
		}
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
