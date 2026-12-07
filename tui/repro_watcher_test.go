package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/mudler/nib/chat"
)

// Reproducer for the broken-watcher report from the DGX benchmark session.
// Uses only the public surface that exists in both trees (armWait,
// loops.Due) so it compiles and runs against the buggy code and fails there,
// then passes once the interval fix lands. The durationToCron mapping itself
// is pinned by TestDurationToCronRejectsNonDivisors, which needs the fixed
// two-value signature.
//
// wait_for checks must happen every IntervalSeconds after the previous check.
// The buggy code mapped the interval to a cron expression, and cron step
// fields only divide their field: a 20m interval became "*/20 * * * *"
// (wall-clock slots :00/:20/:40) and a 40m interval became "*/40 * * * *"
// (slots :00/:40 only). A wait armed off-slot then stalled until the next
// wall-clock slot — the "watcher grows instead of firing" symptom.
func TestReproWaitForIntervalCadence(t *testing.T) {
	cadences := []int{13 * 60, 20 * 60, 40 * 60, 45 * 60} // the session used 20-45m
	for _, secs := range cadences {
		secs := secs
		t.Run(time.Duration(secs).String(), func(t *testing.T) {
			m := newLoopTestModel()
			m.ensureScheduleOwner()
			// Arm off-slot: 10:07:00, so wall-clock slots do not align.
			start := time.Date(2026, 6, 6, 10, 7, 0, 0, time.Local)
			clock := start
			m.loops.SetClock(func() time.Time { return clock })
			f := &fakeSource{}
			f.out.Store("running")
			m.runCheck = f.run

			out := m.armWait(chat.WaitRequest{
				Script: "x", Until: "match", Pattern: "done",
				Then: "report", Timeout: 24 * time.Hour, IntervalSeconds: secs,
			})
			if !strings.Contains(out, "Armed ") {
				t.Fatalf("arm: %q", out)
			}

			// One second short of the interval: no check may fire.
			clock = start.Add(time.Duration(secs)*time.Second - time.Second)
			if due := m.loops.Due(); len(due) != 0 {
				t.Fatalf("checked early at %s (wait must fire on its own cadence, not wall-clock slots)", clock)
			}

			// Exactly at the interval: the first check is due.
			clock = start.Add(time.Duration(secs) * time.Second)
			if due := m.loops.Due(); len(due) != 1 {
				t.Fatalf("not checked at the interval: %v", due)
			}

			// After the first check the next one is a full interval later,
			// independent of wall-clock alignment.
			clock = start.Add(2 * time.Duration(secs) * time.Second)
			if due := m.loops.Due(); len(due) != 1 {
				t.Fatalf("second check not due: %v", due)
			}
		})
	}
}
