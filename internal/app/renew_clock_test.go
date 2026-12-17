package app

import (
	"testing"
	"time"
)

// Before the clock is set UnixMilli is negative; the uint64 cast wrapped it.
func TestEncodeKeepsRenewTimeWhenClockUnset(t *testing.T) {
	old := plausibleAfter
	plausibleAfter = time.Now().Add(time.Hour) // pretend the clock is not set
	defer func() { plausibleAfter = old }()
	rec := &ScheduleFull{ID: 1, Valid: true, CreateTime: 1000, RenewTime: 2000, Rooms: []ScheduleRoom{{ID: 4}}}
	got := parseTimerInfo(encodeTimerInfo(rec))
	if got == nil || got.RenewTime != 2000 {
		t.Fatalf("renew_time = %v, want the record's own 2000", got)
	}
}
