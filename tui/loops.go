package tui

import (
	"fmt"
	"github.com/mudler/nib/chat"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mudler/nib/loop"
	"github.com/mudler/nib/slash"
)

// durationToCron maps a /loop interval to a cron expression. Sub-minute
// intervals emit a 6-field (seconds) expression (e.g. 5s → "*/5 * * * * *"),
// honoured to within the ~1s scheduler poll; hour-aligned intervals use the
// hour field; minute intervals that divide their field exactly use the minute
// field. A step that does not divide the field ("*/40" in the minute field
// means minutes 0 and 40 of every hour, NOT every 40 minutes) cannot be
// expressed in cron and yields false — callers must use an interval-based
// job instead of silently mis-scheduling.
func durationToCron(d time.Duration) (string, bool) {
	switch {
	case d < time.Minute:
		secs := int(d / time.Second)
		if secs < 1 {
			secs = 1
		}
		return fmt.Sprintf("*/%d * * * * *", secs), true
	case d%time.Hour == 0:
		h := int(d / time.Hour)
		if 24%h == 0 {
			return fmt.Sprintf("0 */%d * * *", h), true
		}
		return "", false
	default:
		m := int(d / time.Minute)
		if 60%m == 0 {
			return fmt.Sprintf("*/%d * * * *", m), true
		}
		return "", false
	}
}

// dispatchLoop runs a due loop payload, routing by run-state: inject into a
// parked run, queue while a run is live or starting, or start a fresh turn when
// idle. Returns a Cmd to run (the fresh-turn send) or nil.
func (m *Model) dispatchLoop(payload string) tea.Cmd {
	action := slash.Resolve(payload, m.cfg.Commands, m.cfg.Skills, m.cfg.Agents)
	text := action.Text
	if action.Kind != slash.KindSend || text == "" {
		text = payload
	}
	// A run is in flight (or about to be: m.loading is set the instant we return
	// a send Cmd, before the goroutine flips RunLive). Treat both as "live" so
	// multiple jobs due in one tick don't launch concurrent turns.
	live := m.session != nil && (m.session.RunLive() || m.loading)
	switch {
	case live && m.parked:
		if m.injectStatus(text, chat.InputAutomatic) {
			m.appendMessage(ChatMessage{Role: "user", Content: payload})
			m.parked = false
			m.loading = true
			m.interruptArmed = false
			m.syncActivityPhase(time.Now())
			m.startThinking()
			m.updateViewport()
		} else {
			m.queue = append(m.queue, queuedInput{text: payload, delivery: chat.InputAutomatic})
			m.updateViewport()
		}
		return nil
	case live:
		// Run live or starting: queue; drains at the next boundary.
		m.queue = append(m.queue, queuedInput{text: payload, delivery: chat.InputAutomatic})
		m.updateViewport()
		return nil
	case m.sessionReady && m.session != nil && !m.awaitingApproval && !m.awaitingAsk:
		m.appendMessage(ChatMessage{Role: "user", Content: payload})
		m.loading = true
		m.interruptArmed = false
		m.syncActivityPhase(time.Now())
		m.startThinking()
		m.updateViewport()
		return m.sendMessageDelivery(text, chat.InputAutomatic)
	}
	return nil
}

// startLoop begins a fixed-interval or self-paced loop and returns a Cmd that
// runs the first iteration.
func (m *Model) startLoop(a slash.Action) tea.Cmd {
	// Validate the payload up front so a bad command fails loudly, not silently.
	pa := slash.Resolve(a.Payload, m.cfg.Commands, m.cfg.Skills, m.cfg.Agents)
	if pa.Kind == slash.KindError {
		m.appendMessage(ChatMessage{Role: "error", Content: "loop payload: " + pa.Err})
		m.updateViewport()
		return nil
	}
	first := a.Payload
	if pa.Kind == slash.KindSend && pa.Text != "" {
		first = pa.Text
	}

	if a.Interval == 0 {
		// Self-paced: run once + inject the convention; the model re-arms.
		m.selfPaced++
		m.appendMessage(ChatMessage{Role: "user", Content: a.Payload})
		m.loading = true
		m.interruptArmed = false
		m.syncActivityPhase(time.Now())
		m.startThinking()
		m.updateViewport()
		return m.sendMessageDelivery(selfPacedPreamble(a.Payload)+first, chat.InputAutomatic)
	}

	// Fixed interval: register a (non-durable) job + run the first now.
	// Intervals cron cannot express (not a divisor of the minute/hour field)
	// fall back to an interval-scheduled job, fired every Interval after the
	// previous fire rather than on misaligned wall-clock slots.
	var (
		j   loop.Job
		err error
	)
	if expr, ok := durationToCron(a.Interval); ok {
		j, err = m.loops.Add(expr, a.Payload, true, false, loop.MonitorConfig{})
	} else {
		j, err = m.loops.AddInterval(a.Interval, "", a.Payload, true, false, loop.MonitorConfig{})
	}
	if err != nil {
		m.appendMessage(ChatMessage{Role: "error", Content: "loop: " + err.Error()})
		m.updateViewport()
		return nil
	}
	m.appendMessage(ChatMessage{Role: "agent", Content: fmt.Sprintf("Looping %q %s (%s). Stop with /loop stop %s.", a.Payload, a.Interval, j.ID, j.ID)})
	m.appendMessage(ChatMessage{Role: "user", Content: a.Payload})
	m.loading = true
	m.interruptArmed = false
	m.syncActivityPhase(time.Now())
	m.startThinking()
	m.updateViewport()
	return m.sendMessageDelivery(first, chat.InputAutomatic)
}

// stopLoop cancels one cron loop (by id) or all loops + self-paced.
func (m *Model) stopLoop(id string) string {
	if id != "" {
		if m.loops.Delete(id) {
			_ = m.loops.Save(m.loopsPath)
			return "Stopped " + id
		}
		return "No such loop: " + id
	}
	// Stop everything: clear cron jobs and disarm self-paced re-arms.
	n := len(m.loops.List())
	for _, j := range m.loops.List() {
		m.loops.Delete(j.ID)
	}
	_ = m.loops.Save(m.loopsPath)
	sp := m.selfPaced
	// Only bump the wake-up generation when a self-paced loop is actually
	// active, so we don't invalidate an unrelated agent-armed wake-up tick.
	if sp > 0 {
		m.wakeupGen++
		m.invalidateWakeups(false)
		m.selfPaced = 0
		if m.session != nil && m.session.RunLive() {
			m.session.Inject("The user stopped the loop. Do not schedule another wake-up; finish the current iteration and reply normally.")
		}
	}
	return fmt.Sprintf("Stopped %d loop(s).", n+sp)
}

// loopLine renders one cron job as "id · expr · prompt", marking a paused one.
func loopLine(j loop.Job) string {
	paused := ""
	if j.Paused {
		paused = " (paused)"
	}
	if l := j.Label(); l != "" {
		return fmt.Sprintf("%s · %s%s · %s · %q", j.ID, j.Expr, paused, l, j.Prompt)
	}
	return fmt.Sprintf("%s · %s%s · %q", j.ID, j.Expr, paused, j.Prompt)
}

// listLoops renders active loops for the user.
func (m *Model) listLoops() string {
	jobs := m.loops.List()
	if len(jobs) == 0 && m.selfPaced == 0 {
		return "No active loops."
	}
	var b strings.Builder
	for _, j := range jobs {
		b.WriteString(loopLine(j) + "\n")
	}
	if m.selfPaced > 0 {
		fmt.Fprintf(&b, "%d self-paced loop(s) (model-driven)\n", m.selfPaced)
	}
	return strings.TrimRight(b.String(), "\n")
}

// selfPacedPreamble is prepended to the first iteration of a self-paced loop to
// teach the model the re-arm convention.
func selfPacedPreamble(task string) string {
	return "You are in a self-paced loop. Your task each iteration is below. " +
		"After finishing, decide whether the work is complete. To run another " +
		"iteration, call schedule_wakeup with delay_seconds (choose based on what " +
		"you are waiting for) and prompt set to the exact task text. If the task " +
		"is complete, reply normally and do NOT call schedule_wakeup — the loop " +
		"ends. The user can stop the loop anytime with /loop stop.\n\nTASK:\n" +
		task + "\n\n--- begin first iteration ---\n"
}
