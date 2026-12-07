package chat

import (
	"encoding/json"
	"strings"
	"testing"
)

// Reproducer for the "watcher fires 5s instead of the requested delay" bug:
// cogito decodes tool arguments with json.Decoder.UseNumber, so a live
// schedule_wakeup call delivers delay_seconds as json.Number, not float64.
// The type switch used to miss it, the delay stayed 0, and the clamp turned
// every wake-up into 5s — a 25-minute wait fired after 5 seconds.
func TestScheduleWakeupAcceptsJsonNumber(t *testing.T) {
	var got WakeupRequest
	tool := &scheduleWakeupTool{schedule: func(r WakeupRequest) string {
		got = r
		return "ok"
	}}

	// The shape a live provider call produces: decode with UseNumber, as the
	// tool loop does.
	var args map[string]any
	dec := json.NewDecoder(strings.NewReader(`{"delay_seconds":1500,"prompt":"check build","reason":"wait"}`))
	dec.UseNumber()
	if err := dec.Decode(&args); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tool.Run(args); err != nil {
		t.Fatal(err)
	}
	if got.DelaySeconds != 1500 {
		t.Fatalf("json.Number delay: got %d, want 1500 (clamped to 5 means the type was missed)", got.DelaySeconds)
	}

	// json.Number directly, and a numeric string from a hand-rolled caller.
	_, _, _ = tool.Run(map[string]any{"delay_seconds": json.Number("900"), "prompt": "x"})
	if got.DelaySeconds != 900 {
		t.Fatalf("json.Number: got %d, want 900", got.DelaySeconds)
	}
	_, _, _ = tool.Run(map[string]any{"delay_seconds": "60", "prompt": "x"})
	if got.DelaySeconds != 60 {
		t.Fatalf("string delay: got %d, want 60", got.DelaySeconds)
	}
}


func TestScheduleWakeupClampsAndCalls(t *testing.T) {
	var got WakeupRequest
	tool := &scheduleWakeupTool{schedule: func(r WakeupRequest) string {
		got = r
		return "ok"
	}}

	// Below the floor → clamped up to 5; prompt + reason carried.
	if out, _, _ := tool.Run(map[string]any{"delay_seconds": float64(2), "prompt": "/foo", "reason": "poll build"}); out != "ok" {
		t.Fatalf("Run returned %q", out)
	}
	if got.DelaySeconds != 5 {
		t.Fatalf("min clamp: got %d, want 5", got.DelaySeconds)
	}
	if got.Prompt != "/foo" || got.Reason != "poll build" {
		t.Fatalf("prompt/reason not passed: %+v", got)
	}

	// `note` is accepted as a back-compat alias for prompt.
	tool.Run(map[string]any{"delay_seconds": float64(10), "note": "check bg-2"})
	if got.Prompt != "check bg-2" {
		t.Fatalf("note alias: got prompt %q", got.Prompt)
	}

	// Above the ceiling → clamped down to a day.
	tool.Run(map[string]any{"delay_seconds": float64(99999999), "prompt": "x"})
	if got.DelaySeconds != 86400 {
		t.Fatalf("max clamp: got %d, want 86400", got.DelaySeconds)
	}

	// No scheduler wired → graceful message, no panic.
	if out, _, _ := (&scheduleWakeupTool{}).Run(map[string]any{"delay_seconds": float64(10)}); out == "" {
		t.Fatal("expected a message when scheduling is unavailable")
	}
}

func TestScheduleWakeupPollDefaultAndOverride(t *testing.T) {
	var got WakeupRequest
	record := func(r WakeupRequest) string { got = r; return "ok" }

	// No pending predicate and no explicit flag → not a poll.
	(&scheduleWakeupTool{schedule: record}).Run(map[string]any{"delay_seconds": float64(10), "prompt": "x"})
	if got.Poll {
		t.Fatal("default with no pending work should not be a poll")
	}

	// Background work running → defaults to poll.
	busy := &scheduleWakeupTool{schedule: record, pending: func() bool { return true }}
	busy.Run(map[string]any{"delay_seconds": float64(10), "prompt": "x"})
	if !got.Poll {
		t.Fatal("default while background work runs should be a poll")
	}

	// Explicit polling=false overrides the busy default (a reminder during work).
	busy.Run(map[string]any{"delay_seconds": float64(10), "prompt": "x", "polling": false})
	if got.Poll {
		t.Fatal("explicit polling=false should override the busy default")
	}

	// Explicit polling=true wins even with no pending work.
	(&scheduleWakeupTool{schedule: record}).Run(map[string]any{"delay_seconds": float64(10), "prompt": "x", "polling": true})
	if !got.Poll {
		t.Fatal("explicit polling=true should force a poll")
	}
}

// The tool definition must build AND its schema must generate without panicking
// (cogito reflects the arg struct lazily in Tool()); a map field would blow up here.
func TestScheduleWakeupDefinitionBuilds(t *testing.T) {
	def := scheduleWakeupToolDefinition(func(WakeupRequest) string { return "" }, nil)
	if def == nil {
		t.Fatal("nil definition")
	}
	tool := def.Tool()
	if tool.Function == nil || tool.Function.Name != "schedule_wakeup" {
		t.Fatalf("unexpected tool: %+v", tool)
	}
}
