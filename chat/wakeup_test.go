package chat

import (
	"encoding/json"
	"strings"
	"testing"
)

// Reproducer for the "watcher fires 5s instead of the requested delay" bug,
// driven through the production entry point: scheduleWakeupToolDefinition →
// cogito ToolDefinition.Execute, which marshals the argument map and decodes
// it with json.Decoder.UseNumber (cogito tools.go). A live provider call
// delivers delay_seconds as json.Number, not float64. The type switch used to
// miss it, the delay stayed 0, and the clamp turned every wake-up into 5s — a
// 25-minute wait fired after 5 seconds, re-armed, and spun.
func TestScheduleWakeupThroughToolDefinitionKeepsDelay(t *testing.T) {
	for _, delay := range []int64{1500, 900, 60} {
		t.Run(itoa(int(delay)), func(t *testing.T) {
			var got WakeupRequest
			def := scheduleWakeupToolDefinition(func(r WakeupRequest) string {
				got = r
				return "ok"
			}, nil)

			// Arguments as the tool loop delivers them: decoded with UseNumber.
			var args map[string]any
			dec := json.NewDecoder(strings.NewReader(`{"delay_seconds":` + itoa(int(delay)) + `,"prompt":"check build","reason":"wait"}`))
			dec.UseNumber()
			if err := dec.Decode(&args); err != nil {
				t.Fatal(err)
			}
			if _, _, err := def.Execute(args); err != nil {
				t.Fatal(err)
			}
			if got.DelaySeconds != int(delay) {
				t.Fatalf("json.Number delay through Execute: got %d, want %d (clamped to 5 means the type was missed)",
					got.DelaySeconds, delay)
			}
		})
	}
}

// Every numeric shape a caller can produce must map to the same delay, and the
// clamps still apply to json.Number inputs.
func TestScheduleWakeupDelayNumericShapes(t *testing.T) {
	cases := []struct {
		name string
		arg  any
		want int
	}{
		{"float64", float64(600), 600},
		{"int", 600, 600},
		{"json.Number", json.Number("600"), 600},
		{"numeric string", "600", 600},
		{"json.Number below floor clamps", json.Number("2"), 5},
		{"json.Number above ceiling clamps", json.Number("99999999"), 86400},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got WakeupRequest
			tool := &scheduleWakeupTool{schedule: func(r WakeupRequest) string {
				got = r
				return "ok"
			}}
			if _, _, err := tool.Run(map[string]any{"delay_seconds": c.arg, "prompt": "x"}); err != nil {
				t.Fatal(err)
			}
			if got.DelaySeconds != c.want {
				t.Fatalf("delay_seconds=%v: got %d, want %d", c.arg, got.DelaySeconds, c.want)
			}
		})
	}
}

// The scheduler's answer is what the agent acts on: it must carry the delay it
// was asked for. A clamp to 5s is silent to the model, which is why the bug
// survived a whole session.
func TestScheduleWakeupPassesDelayToScheduler(t *testing.T) {
	tool := &scheduleWakeupTool{schedule: func(r WakeupRequest) string {
		return "Scheduled a wake-up in " + itoa(r.DelaySeconds) + "s: " + r.Reason
	}}
	out, _, _ := tool.Run(map[string]any{
		"delay_seconds": json.Number("1500"),
		"prompt":        "check build",
		"reason":        "poll the build job",
	})
	if !strings.Contains(out, "1500") {
		t.Fatalf("result %q does not mention the requested 1500s delay", out)
	}
	if !strings.Contains(out, "poll the build job") {
		t.Fatalf("result %q drops the reason", out)
	}
}

// Poll-ness defaults from what is in flight, and the model can override either
// way. A missed override would silently re-schedule polls that spin.
func TestScheduleWakeupPollingOverride(t *testing.T) {
	cases := []struct {
		name    string
		pending func() bool
		arg     any
		want    bool
	}{
		{"default true when work pending", func() bool { return true }, nil, true},
		{"default false when idle", func() bool { return false }, nil, false},
		{"override off", func() bool { return true }, false, false},
		{"override on", func() bool { return false }, true, true},
		{"string override off", func() bool { return true }, "false", false},
		{"string override on", func() bool { return false }, "true", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got WakeupRequest
			tool := &scheduleWakeupTool{pending: c.pending, schedule: func(r WakeupRequest) string {
				got = r
				return "ok"
			}}
			args := map[string]any{"delay_seconds": json.Number("60"), "prompt": "x"}
			if c.arg != nil {
				args["polling"] = c.arg
			}
			if _, _, err := tool.Run(args); err != nil {
				t.Fatal(err)
			}
			if got.Poll != c.want {
				t.Fatalf("Poll = %v, want %v", got.Poll, c.want)
			}
		})
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	if neg {
		return "-" + string(b)
	}
	return string(b)
}
