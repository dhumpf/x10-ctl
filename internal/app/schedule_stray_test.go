package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A backup copy left in the schedule dir is not inert. robotapp loads every
// file it finds there, so schedule_clean_2.yaml.pre-timertest-20260817 - the
// July record, 17:30 on bits 36 - fired on Tue and Fri alongside the real
// 19:00 slot for five days. x10-ctl's own listing hid it: the old filter took
// anything ending in .yaml, which the backups do not.
func scheduleFixture(t *testing.T, files map[string]string) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old, oldQ := scheduleDir, scheduleQuarantine
	scheduleDir, scheduleQuarantine = dir, filepath.Join(t.TempDir(), "backups")
	t.Cleanup(func() { scheduleDir, scheduleQuarantine = old, oldQ })
}

const slot1 = "schedule_id: 1\nstatus_valid: 1\nstatus_opened: 1\n" +
	"desc_timing_hours: 9\ndesc_timing_minutes: 0\ndesc_cycle_week_bits: 42\n"

const strayJuly = "schedule_id: 2\nstatus_valid: 1\nstatus_opened: 1\n" +
	"desc_timing_hours: 17\ndesc_timing_minutes: 30\ndesc_cycle_week_bits: 36\n"

func TestReadSchedulesIgnoresBackupCopies(t *testing.T) {
	scheduleFixture(t, map[string]string{
		"schedule_clean_1.yaml":                        slot1,
		"schedule_clean_2.yaml.pre-timertest-20260817": strayJuly,
		"schedule_clean_1.yaml.pre-bitprobe-20260827":  slot1,
	})

	got, err := readSchedules()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != 1 || got[0].At != "09:00" {
		t.Fatalf("want only slot 1 at 09:00, got %+v", got)
	}
}

func TestStrayScheduleFilesNamesTheBackups(t *testing.T) {
	scheduleFixture(t, map[string]string{
		"schedule_clean_1.yaml":                        slot1,
		"schedule_clean_2.yaml.pre-timertest-20260817": strayJuly,
	})

	strays, err := strayScheduleFiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(strays) != 1 || strays[0] != "schedule_clean_2.yaml.pre-timertest-20260817" {
		t.Fatalf("want the backup copy listed, got %v", strays)
	}
}

func TestQuarantineMovesStraysAndKeepsSlots(t *testing.T) {
	scheduleFixture(t, map[string]string{
		"schedule_clean_1.yaml":                        slot1,
		"schedule_clean_2.yaml.pre-timertest-20260817": strayJuly,
	})

	moved, err := quarantineStraySchedules([]string{"schedule_clean_2.yaml.pre-timertest-20260817"})
	if err != nil {
		t.Fatal(err)
	}
	if len(moved) != 1 {
		t.Fatalf("want 1 file moved, got %v", moved)
	}
	if _, err := os.Stat(filepath.Join(scheduleDir, moved[0])); !os.IsNotExist(err) {
		t.Fatalf("stray still in the schedule dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(scheduleQuarantine, moved[0])); err != nil {
		t.Fatalf("stray not in quarantine: %v", err)
	}
	if _, err := os.Stat(filepath.Join(scheduleDir, "schedule_clean_1.yaml")); err != nil {
		t.Fatalf("slot file moved: %v", err)
	}
	again, err := quarantineStraySchedules([]string{"schedule_clean_2.yaml.pre-timertest-20260817"})
	if err != nil || len(again) != 0 {
		t.Fatalf("second run should be a no-op, got %v %v", again, err)
	}
}

// Quarantine only fixes the next boot. The running robotapp keeps the stray
// armed under its schedule_id, so the id is read before the move and deleted
// over the bus.
func TestStrayScheduleTimersReadsIDs(t *testing.T) {
	scheduleFixture(t, map[string]string{
		"schedule_clean_1.yaml":                        slot1,
		"schedule_clean_2.yaml.pre-timertest-20260817": strayJuly,
		"notes.txt": "no id here\n",
		// The live backups include a copy of an empty slot. id 0 is no timer.
		"schedule_clean_0.yaml.pre-timertest-20260817": "schedule_id: 0\nstatus_valid: 0\n",
	})

	got, err := strayScheduleTimers()
	if err != nil {
		t.Fatal(err)
	}
	var withID []strayTimer
	for _, st := range got {
		if st.ID > 0 {
			withID = append(withID, st)
		}
	}
	if len(withID) != 1 || withID[0].ID != 2 || withID[0].File != "schedule_clean_2.yaml.pre-timertest-20260817" {
		t.Fatalf("want the July backup as id 2, got %+v", got)
	}
	if len(got) != 3 {
		t.Fatalf("want the id-less strays listed too, so quarantine moves them, got %+v", got)
	}
}

func okDel(sent *[]uint64) func(context.Context, uint64) (bool, bool, error) {
	return func(_ context.Context, id uint64) (bool, bool, error) {
		*sent = append(*sent, id)
		return true, true, nil
	}
}

func TestDisarmDeletesOnlyIDsNoSlotHolds(t *testing.T) {
	// slot 1 is live. A backup of slot 1 shares its id, so deleting it would
	// delete the real schedule. id 2 has no slot and is safe to delete.
	scheduleFixture(t, map[string]string{"schedule_clean_1.yaml": slot1})
	strays := []strayTimer{
		{File: "schedule_clean_2.yaml.pre-timertest-20260817", ID: 2},
		{File: "schedule_clean_1.yaml.pre-bitprobe-20260827", ID: 1},
		{File: "schedule_clean_2.yaml.old", ID: 2},
	}

	var sent []uint64
	res := disarmStrayTimers(context.Background(), strays, okDel(&sent))
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if len(sent) != 1 || sent[0] != 2 {
		t.Fatalf("want exactly one DELETE for id 2, got %v", sent)
	}
	if len(res.Disarmed) != 1 || res.Disarmed[0] != 2 {
		t.Fatalf("want id 2 disarmed, got %v", res.Disarmed)
	}
	if len(res.Kept) != 1 || res.Kept[0] != 1 {
		t.Fatalf("want id 1 kept for its live slot, got %v", res.Kept)
	}
}

func TestDisarmReportsBusErrors(t *testing.T) {
	scheduleFixture(t, map[string]string{})
	del := func(context.Context, uint64) (bool, bool, error) { return false, false, errors.New("mds_pub down") }
	res := disarmStrayTimers(context.Background(), []strayTimer{{ID: 4}, {ID: 5}}, del)
	if res.Err == nil || len(res.Disarmed) != 0 || len(res.Failed) != 2 {
		t.Fatalf("want an error, nothing disarmed, both failed, got %+v", res)
	}
}

// A slot file that cannot be read might hold a stray's id. Deleting then could
// take the real schedule, so nothing is deleted.
func TestDisarmSkipsAllOnIncompleteSlotScan(t *testing.T) {
	scheduleFixture(t, map[string]string{"schedule_clean_1.yaml": slot1})
	if err := os.Chmod(filepath.Join(scheduleDir, "schedule_clean_1.yaml"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(filepath.Join(scheduleDir, "schedule_clean_1.yaml")); err == nil {
		t.Skip("running as root, cannot make the slot unreadable")
	}
	var sent []uint64
	res := disarmStrayTimers(context.Background(), []strayTimer{{File: "b", ID: 1}}, okDel(&sent))
	if len(sent) != 0 || res.Err == nil || len(res.Failed) != 1 {
		t.Fatalf("want no DELETE and id 1 failed, got sent=%v %+v", sent, res)
	}
}

// Sent with no answer, or refused, is not disarmed.
func TestDisarmSplitsUnansweredAndRefused(t *testing.T) {
	scheduleFixture(t, map[string]string{})
	del := func(_ context.Context, id uint64) (bool, bool, error) {
		switch id {
		case 4:
			return false, false, nil // no reply
		case 5:
			return false, true, nil // refused
		}
		return true, true, nil
	}
	res := disarmStrayTimers(context.Background(), []strayTimer{{ID: 4}, {ID: 5}, {ID: 6}}, del)
	if len(res.Unconfirmed) != 1 || res.Unconfirmed[0] != 4 {
		t.Errorf("unconfirmed: %v", res.Unconfirmed)
	}
	if len(res.Refused) != 1 || res.Refused[0] != 5 {
		t.Errorf("refused: %v", res.Refused)
	}
	if len(res.Disarmed) != 1 || res.Disarmed[0] != 6 {
		t.Errorf("disarmed: %v", res.Disarmed)
	}
}

// Past the deadline no new DELETE starts.
func TestDisarmStopsAtDeadline(t *testing.T) {
	scheduleFixture(t, map[string]string{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var sent []uint64
	res := disarmStrayTimers(ctx, []strayTimer{{ID: 4}, {ID: 5}}, okDel(&sent))
	if len(sent) != 0 || len(res.Failed) != 2 || res.Err == nil {
		t.Fatalf("want nothing sent after the deadline, got sent=%v %+v", sent, res)
	}
}

// Quarantine moves only the names it is given, and skips one that is gone.
// Files that discovery did not classify stay where they are.
func TestQuarantineMovesOnlyNamedStrays(t *testing.T) {
	scheduleFixture(t, map[string]string{
		"schedule_clean_1.yaml": slot1,
		"a.bak":                 strayJuly,
		"late.bak":              strayJuly,
	})
	moved, err := quarantineStraySchedules([]string{"a.bak", "gone.bak"})
	if err != nil || len(moved) != 1 || moved[0] != "a.bak" {
		t.Fatalf("want only a.bak moved, got %v %v", moved, err)
	}
	if _, err := os.Stat(filepath.Join(scheduleDir, "late.bak")); err != nil {
		t.Fatalf("unclassified file moved: %v", err)
	}
}

// A slot can take the id between the scan and the DELETE. del reports that,
// and the id is kept, not deleted and not failed.
func TestDisarmKeepsIDTakenBeforeTheSend(t *testing.T) {
	scheduleFixture(t, map[string]string{})
	del := func(context.Context, uint64) (bool, bool, error) { return false, false, errSlotTaken }
	res := disarmStrayTimers(context.Background(), []strayTimer{{ID: 4}}, del)
	if len(res.Kept) != 1 || len(res.Failed) != 0 || res.Err != nil {
		t.Fatalf("want id 4 kept, got %+v", res)
	}
}

func TestTimerByIDIsDeleteFrame(t *testing.T) {
	// TimerInfo { Id id = 1 { value = 1 } } for id 7: 0a 02 08 07.
	if got := fmt.Sprintf("% x", timerByID(7)); got != "0a 02 08 07" {
		t.Fatalf("timerByID(7) = %s", got)
	}
}

// An unread stray has an unknown id: no DELETE, but it still moves, because a
// file left in scheduleDir is armed again at every boot.
func TestUnreadStrayMovesWithoutDelete(t *testing.T) {
	scheduleFixture(t, map[string]string{"schedule_clean_1.yaml": slot1, "x.bak": strayJuly})
	if err := os.Chmod(filepath.Join(scheduleDir, "x.bak"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(filepath.Join(scheduleDir, "x.bak")); err == nil {
		t.Skip("running as root, cannot make the stray unreadable")
	}
	strays, err := strayScheduleTimers()
	if err != nil || len(strays) != 1 || !strays[0].Unread {
		t.Fatalf("want x.bak listed as unread, got %+v %v", strays, err)
	}
	var sent []uint64
	disarmStrayTimers(context.Background(), strays, okDel(&sent))
	if len(sent) != 0 {
		t.Fatalf("DELETE sent for an unknown id: %v", sent)
	}
	quarantineStrays(strays)
	if _, err := os.Lstat(filepath.Join(scheduleDir, "x.bak")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unread stray left in the boot input: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(scheduleQuarantine, "x.bak")); err != nil {
		t.Fatalf("unread stray not in quarantine: %v", err)
	}
}

// A readable stray whose schedule_id cannot be parsed has an unknown id too.
func TestUnparsedStrayIDIsUnread(t *testing.T) {
	long := "note: " + strings.Repeat("x", 70<<10) + "\nschedule_id: 7\n"
	scheduleFixture(t, map[string]string{"schedule_clean_1.yaml": slot1, "y.bak": long})
	strays, err := strayScheduleTimers()
	if err != nil || len(strays) != 1 || !strays[0].Unread {
		t.Fatalf("want y.bak unread, got %+v %v", strays, err)
	}
}

// The check runs under the slot and before anything is sent: a failing check
// returns its error and the send never happens (local is nil here).
func TestSendTimerIfCheckStopsTheSend(t *testing.T) {
	s := &server{addSem: make(chan struct{}, 1)}
	_, _, err := s.sendTimerIf(context.Background(), timerDelete, timerByID(4), func() error { return errSlotTaken })
	if !errors.Is(err, errSlotTaken) {
		t.Fatalf("got %v, want errSlotTaken", err)
	}
	if len(s.addSem) != 0 {
		t.Fatal("slot not released")
	}
}

// What startup cleanup could not disarm is reported: every id but a confirmed
// DELETE, and every unread file. Off the robot nothing was sent, so all ids are.
func TestArmedAfterListsWhatMayStillFire(t *testing.T) {
	strays := []strayTimer{{File: "a.bak", ID: 3}, {File: "b.bak", ID: 4},
		{File: "c.bak", ID: 5}, {File: "x.bak", Unread: true}, {File: "n.bak"}}
	res := disarmResult{Disarmed: []int{3}, Unconfirmed: []int{5}, Kept: []int{4}}
	got := armedAfter(strays, res, true)
	if fmt.Sprint(got.IDs) != "[4 5]" || fmt.Sprint(got.Files) != "[x.bak]" {
		t.Fatalf("on robot: got %+v", got)
	}
	got = armedAfter(strays, disarmResult{}, false)
	if fmt.Sprint(got.IDs) != "[3 4 5]" || fmt.Sprint(got.Files) != "[x.bak]" {
		t.Fatalf("off robot: got %+v", got)
	}
	if !armedAfter(strays[:1], disarmResult{Disarmed: []int{3}}, true).empty() {
		t.Fatal("a confirmed DELETE leaves nothing armed")
	}
}

// What a start leaves armed survives an x10-ctl restart in the same boot and
// is dropped once the robot reboots, which is when robotapp drops the timers.
func TestArmedSurvivesARestartNotAReboot(t *testing.T) {
	scheduleFixture(t, map[string]string{"schedule_clean_1.yaml": slot1})
	boot := filepath.Join(t.TempDir(), "boot_id")
	old := bootIDPath
	bootIDPath = boot
	t.Cleanup(func() { bootIDPath = old })
	if err := os.WriteFile(boot, []byte("aaaa\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	first := strayArmed{IDs: []int{4}, Files: []string{"x.bak"}}
	if err := saveArmed(first); err != nil {
		t.Fatal(err)
	}
	got := loadArmed().merge(strayArmed{IDs: []int{2, 4}})
	if fmt.Sprint(got.IDs) != "[2 4]" || fmt.Sprint(got.Files) != "[x.bak]" {
		t.Fatalf("same boot: got %+v", got)
	}
	if err := os.WriteFile(boot, []byte("bbbb\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if a := loadArmed(); !a.empty() {
		t.Fatalf("after a reboot: got %+v", a)
	}
}
