package loop

import (
	"testing"
	"time"

	"github.com/mudler/nib/watch"
)

// A wait registered with an interval must fire every interval after the
// previous fire, independent of wall-clock alignment. This is the regression
// test for the mis-scheduled watcher: cron step fields only divide their
// field, so a "*/40" wait_for interval used to check at wall-clock minutes 0
// and 40 of every hour instead of every 40 minutes.
func TestWaitIntervalFiresOnTrueCadence(t *testing.T) {
	now := tms("2026-06-06 10:00:07")
	clock := now
	r := NewRegistry()
	r.SetClock(func() time.Time { return clock })

	interval := 40 * time.Minute
	j, err := r.AddWaitInterval("", interval, watch.Wait{
		Source:  watch.Source{Script: "x"},
		Mode:    watch.UntilChange,
		Timeout: 6 * time.Hour,
	}, "report")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := j.next, now.Add(interval); !got.Equal(want) {
		t.Fatalf("first check due at %s, want %s", got, want)
	}

	// Not due a minute later.
	clock = now.Add(time.Minute)
	if due := r.Due(); len(due) != 0 {
		t.Fatalf("fired early: %v", due)
	}

	// Due exactly interval after registration.
	clock = now.Add(interval)
	due := r.Due()
	if len(due) != 1 {
		t.Fatalf("not due at %s: %v", clock, due)
	}

	// After firing, the next check is interval after the fire — not aligned to
	// any wall-clock slot.
	clock = clock.Add(time.Minute)
	_ = r.Observe(j.ID, okRes("a"), clock)
	clock = now.Add(2*interval + time.Minute)
	due = r.Due()
	if len(due) != 1 {
		t.Fatalf("second check not due: %v", due)
	}
}

// The cron path keeps its existing semantics for divisors.
func TestAddWaitCronPathUnchanged(t *testing.T) {
	now := tms("2026-06-06 10:00:07")
	r := NewRegistry()
	r.SetClock(func() time.Time { return now })
	j, err := r.AddWait("*/10 * * * * *", watch.Wait{
		Source:  watch.Source{Script: "x"},
		Mode:    watch.UntilChange,
		Timeout: time.Hour,
	}, "report")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := j.next, tms("2026-06-06 10:00:10"); !got.Equal(want) {
		t.Fatalf("first check due at %s, want %s", got, want)
	}
}