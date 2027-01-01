package chat

import (
	"context"
	"time"
)

// ToolPolicy is an optional mandatory veto. A non-nil error denies execution;
// nil continues ordinary approval and never grants permission. Errors are not
// exposed to the model or logged: nib returns a fixed denial message instead.
// Calls may be concurrent, including detached children. Implementations must be
// concurrency-safe. Approval locks are not held while the policy runs.
// Return an error on evaluation failure to fail closed. Panics are not recovered.
type ToolPolicy func(ToolCallRequest) error

// AgentStatus mirrors cogito's sub-agent lifecycle states for UI consumption,
// decoupling the UI from the cogito type.
type AgentStatus string

const (
	AgentStatusRunning   AgentStatus = "running"
	AgentStatusCompleted AgentStatus = "completed"
	AgentStatusFailed    AgentStatus = "failed"
)

// AgentEvent is emitted on sub-agent lifecycle changes (spawn/complete/fail).
type AgentEvent struct {
	// ObservationScope is optional consumer-owned origin metadata. Chat leaves
	// it zero; a run-bound AgentCallbacks sink may stamp it before queueing.
	ObservationScope ObservationScope
	ID               string
	Type             string // agent type name (e.g. "explore"); empty for generic
	Task             string
	Worktree         string // absolute Git worktree root, empty when sharing the parent directory
	Status           AgentStatus
	// Background is true for a sub-agent that runs detached from the turn:
	// spawned in the background. One the user detached stays false here;
	// the UI records that itself.
	Background bool
	Result     string
	Err        error
	// Populated on completion/failure events (zero otherwise):
	ToolCount   int           // tools the sub-agent executed
	TotalTokens int           // cumulative tokens consumed across the run
	Elapsed     time.Duration // wall-clock from spawn to completion
	// OutputTokens is the part of TotalTokens the sub-agent generated. The
	// session fills it from measured usage. A UI that counts the sub-agent's
	// stream may fill it with that count when the backend reports no usage,
	// and then sets OutputEstimated.
	OutputTokens    int
	OutputEstimated bool
	// TokensPerSec is the sub-agent's generation rate. The session cannot
	// time generation, so it leaves this 0; a UI that meters the sub-agent's
	// stream fills it.
	TokensPerSec float64
}

// StreamEvent is a single live delta during generation, forwarded only when a
// consumer sets Callbacks.OnStream (which opts the session into cogito's
// streaming path). It lets a UI render reasoning/answer/tool-selection as the
// model produces them, instead of only at step boundaries. Kind is one of
// "reasoning", "content", "tool_call", "tool_result", "status", "done", "error".
type StreamEvent struct {
	Kind     string // delta kind
	Content  string // text delta, for reasoning/content
	ToolName string // tool name, for tool_call (first chunk only)
	ToolArgs string // streamed argument fragment, for tool_call
	// AgentID is the sub-agent that produced the delta, "" for the main
	// agent. A foreground sub-agent keeps its delta's Kind; a background
	// one arrives with Kind "sub_agent".
	AgentID string
}

// Message represents a chat message.
type Message struct {
	Role    string
	Content string
}

// ToolCallRequest contains information about a tool the agent wants to run.
type ToolCallRequest struct {
	// FromRunCode marks an SDK call. Approval applies only to this operation.
	FromRunCode bool
	Name        string
	Arguments   string
	Reasoning   string
	AgentID     string // non-empty when the requesting caller is a sub-agent
	// ExternalSources identifies untrusted data still present in the active
	// conversation. A non-empty value forces consequential calls through the
	// approval gate unless session-wide auto-approval is active.
	ExternalSources []string
	// Change is the predicted effect of a write or edit call on its file, for
	// showing the call as a diff before it runs. Nil for other tools and for
	// files that cannot be diffed.
	Change *FileChange
	// Verdict is the classifier's opinion of the call in approval_mode
	// "classify", e.g. "destructive (0.82)" or "unavailable". Empty when no
	// classifier judged it.
	Verdict string
}

// ToolImage carries raw image bytes produced by a tool (e.g. computer_use
// screenshots, browser_vision captures). The TUI renders them inline when
// the terminal supports a graphics protocol; otherwise they degrade to a
// text placeholder.
type ToolImage struct {
	// ID is a stable identifier assigned at extraction time, used as the
	// kitty image ID for transmit-once tracking. Must not change across
	// render passes.
	ID int
	// Data is the raw image bytes.
	Data []byte
	// MIME is the MIME type (e.g. "image/png").
	MIME string
}

// ToolResult is the outcome of a tool execution, surfaced to the UI after the
// tool runs.
type ToolResult struct {
	Outcome   string // authoritative terminal outcome, empty for legacy producers
	ID        string // upstream tool call identity; empty for legacy producers
	Name      string
	Result    string
	Arguments string // marshaled JSON of the call's arguments, for display
	AgentID   string // non-empty when the tool was run by a sub-agent
	// Change is what a successful write or edit did to its file, for showing
	// the result as a diff. Nil for other tools, failed calls, and files that
	// cannot be diffed.
	Change *FileChange
	// Images carries image bytes produced by the tool (e.g. computer_use
	// screenshots, browser_vision captures). The TUI renders them inline
	// when the terminal supports a graphics protocol; otherwise they are
	// shown as a text placeholder.
	Images []ToolImage
}

// ToolStart announces an approved root-agent tool call that is about to run,
// so a UI can show it while it runs. Its ToolResult follows when it finishes.
type ToolStart struct {
	ID        string // upstream tool call identity; empty for legacy producers
	Name      string
	Arguments string // marshaled JSON of the call's arguments
}

// ToolCallResponse represents the user's decision on a tool call.
type ToolCallResponse struct {
	Approved    bool
	Adjustment  string
	AlwaysAllow bool
	// AlwaysPrefix narrows an AlwaysAllow grant for the bash tool to scripts
	// whose first word matches (e.g. "git" → simple `git …` commands run
	// without prompting). Empty means the grant covers the whole tool.
	// Ignored unless AlwaysAllow is set.
	AlwaysPrefix string
	// AllowAllTurn, when set together with Approved, approves every remaining
	// tool call for the rest of the current turn (incl. sub-agents) w/o prompting.
	AllowAllTurn bool
}

// AskRequest is a question the agent wants to ask the user.
type AskRequest struct {
	Question string
	Options  []string // optional multiple-choice options
	// MultiSelect, when true, lets the user pick several options (checkbox);
	// otherwise it's a single choice (radio). Only meaningful with Options.
	MultiSelect bool
}

// CronRequest is a recurring/one-shot job the agent registers (cron tool).
type CronRequest struct {
	Expr          string
	Prompt        string
	Recurring     bool
	Durable       bool
	MonitorScript string
	MonitorURL    string
	// MonitorNotifyFirst also runs the prompt on the first successful monitor
	// check. By default that check only records the baseline.
	MonitorNotifyFirst bool
}

// WaitRequest is a condition the agent wants to be woken for (wait_for tool).
// Exactly one of Script, URL, Tool and Job is set. Tool, Arguments, Field,
// Equals and Reason are set only when Callbacks.HostWaits is on, and Items,
// Where, WakeOn and the Until value "all" only when Callbacks.HostWaitAll is
// on too. With
// HostWaits, Script is set only when Callbacks.HostWaitScripts is on too, and
// Job, Idle and the Until values "exit" and "stall" only when
// Callbacks.HostWaitJobs is on.
type WaitRequest struct {
	Script string
	URL    string
	// Job is the id of a background job the host started earlier, to watch.
	Job string
	// Idle is the silence of a job that ends an Until == "stall" wait. It is
	// between one minute and one hour, and 10 minutes when the model gave
	// none. It is zero for any other Until.
	Idle time.Duration
	// Tool is a read-only tool of the host to poll, with Arguments.
	Tool      string
	Arguments map[string]any
	// Until is "change", "match", "exit_zero" or (with HostWaits) "json_equals".
	// With HostWaits, "exit_zero" needs HostWaitScripts and a Script. "exit"
	// (the job has exited) and "stall" (the job is running but silent for
	// Idle) need HostWaitJobs and a Job.
	// An empty value means change.
	Until string
	// Field and Equals are the condition of Until == "json_equals": the field
	// of the JSON output (dots for depth, numbers for list items) and the
	// value it must equal.
	Field  string
	Equals any
	// Items, Where and WakeOn belong to Until == "all": every selected item
	// of a list in the JSON output has Field equal to one of Equals (a value
	// or a list). Items is the dot path of the list, empty when the output is
	// the list. Where maps an item field to a value or a list of values and
	// selects the items that count. WakeOn is a value or a list of values of
	// Field that end the wait at once, with the condition not met.
	Items  string
	Where  map[string]any
	WakeOn any
	// Reason is one short line about what is awaited, for the person.
	Reason string
	// Pattern is the regular expression of Until == "match".
	Pattern string
	// Then is what to tell the model to do once the wait ends.
	Then string
	// Timeout ends the wait. IntervalSeconds is the time between checks. With
	// HostWaits both are zero when the model did not set them, and the host
	// applies its own defaults and bounds.
	Timeout         time.Duration
	IntervalSeconds int
	// MaxErrors is how many failed checks in a row end the wait. Zero means
	// the default.
	MaxErrors int
}

// WaitAgentsRequest is a call of wait_agents when the host answers it
// (Callbacks.OnWaitAgents).
type WaitAgentsRequest struct {
	// IDs are the sub-agents to wait for. Empty means all that run now.
	IDs []string
	// Mode is "all" or "any_failed_or_all". An empty value means all.
	Mode string
	// Timeout is how long to block at most. Zero when the model did not set it.
	Timeout time.Duration
}

// GoalPausedNotice reports a guard-triggered pause without replacing the final
// response. The goal and conversation remain available for explicit resume.
type GoalPausedNotice struct {
	MaxReprompts int
	Window       time.Duration
	Paused       bool
}

// Callbacks defines the interface for UI interactions.
type Callbacks struct {
	// OnGoalPaused fires once per guard-triggered pause, outside session locks.
	OnGoalPaused func(GoalPausedNotice)
	// ObservationCallbacks is optional and captured once per SendMessage.
	// It must return a nonblocking metadata sink bound to the originating run.
	// It does not enable streaming or replace existing content/lifecycle paths.
	// The sink is serialized per run, must not re-enter the emitter, and remains
	// captured across retries and park/resume. A new SendMessage captures a new
	// sink; callbacks retained by children keep their original sink and RunID.
	// Chat leaves Observation.Scope zero: the lifecycle consumer owns generation
	// and foreground epochs. Ordered "parked"/"resumed" receipts precede the
	// corresponding public callbacks and let that consumer close/reopen a segment
	// at receipt (not UI drain) time. Do not freeze one epoch for the whole sink,
	// or stamp old queued receipts with a new epoch. RunID never changes on resume.
	// Boundary reasoning/status ownership is unknown. Untyped child streams and
	// parent tool results cannot prove child model-text receipt; missing callbacks
	// must remain unknown. Unmapped tool results also have unknown ownership.
	ObservationCallbacks func() func(Observation)
	OnStatus             func(status string)
	OnReasoning          func(reasoning string)
	// OnStream, when set, receives live token-level deltas during generation
	// (reasoning/answer/tool-selection) so a UI can render progress as it
	// happens. Setting it opts the session into cogito's streaming path; the
	// existing step-boundary callbacks (OnReasoning/OnStatus/OnToolResult) still
	// fire afterwards. Optional — leave nil for the non-streaming path.
	//
	// Caveat worth knowing before you opt in: it currently zeroes token
	// accounting. cogito accumulates streaming usage from StreamEvent.Usage on
	// the done event, and its bundled clients never populate that field, so
	// Session.Usage reports 0 tokens for every streamed turn. nib's own CLI and
	// TUI do not set this, so the shipped binary is unaffected; an embedder that
	// sets it trades the token counter for live deltas until cogito's clients
	// request usage from the API.
	//
	// This is the only under-count an embedder opts into, not the only one the
	// counter has: SessionUsage's doc carries the known list, and all of them
	// under-report rather than invent spend.
	OnStream   func(ev StreamEvent)
	OnToolCall func(req ToolCallRequest) ToolCallResponse
	// ToolPolicy runs before hooks, grants, read-only or classifier approvals,
	// and OnToolCall, for root and child calls. AgentID is execution-stamped,
	// not inferred from arguments (direct ToolCallDenied callers supply it).
	// The policy is session-scoped, including detached children; configure it
	// when creating the session. Nil preserves existing behavior.
	ToolPolicy ToolPolicy
	// OnAutoApproved, when set, is told about each call the classifier
	// approved without asking, so a UI can show what it let through.
	OnAutoApproved func(req ToolCallRequest, v Verdict)
	// OnStepContent is called with the assistant text that accompanied a tool
	// selection ("I'll search for X now…") at the step boundary, before the
	// selected tools run — so a UI can commit the commentary in chronological
	// order relative to OnToolResult. This is a complete snapshot, not a delta;
	// it can repeat content already delivered through OnStream. Goal supervisor
	// check-ins also arrive here without streamed deltas. Never fires with
	// empty content. The turn's final reply arrives via OnResponse. Optional.
	OnStepContent func(content string)
	OnResponse    func(response string)
	OnError       func(err error)
	// OnToolStart is called when an approved root-agent tool call is about
	// to run. OnToolResult reports the same call when it ends. Optional.
	OnToolStart func(ts ToolStart)
	// ToolCallbacks, when set, snapshots tool callbacks once per SendMessage.
	// Consumers can bind a run identity here so callbacks retained by background
	// work cannot be mistaken for events from a later run.
	ToolCallbacks func() (func(ToolStart), func(ToolResult))
	// OnToolQueued reports root calls awaiting approval or dispatch, without a timer.
	OnToolQueued func(ToolStart)
	// QueuedToolCallback binds queued events to the same run as ToolCallbacks.
	QueuedToolCallback func() func(ToolStart)
	// OnToolResult is called after a tool finishes, with its output. Optional.
	OnToolResult func(res ToolResult)
	// AgentCallbacks optionally captures OnAgentEvent once per SendMessage.
	// Detached children retain that callback across foreground run turnover.
	AgentCallbacks func() func(AgentEvent)
	// OnAgentEvent is called on sub-agent lifecycle changes. Optional.
	OnAgentEvent func(ev AgentEvent)
	// OnAskUser is called when the agent asks the user a question (ask_user tool).
	// It blocks until the user answers and returns the answer.
	OnAskUser func(req AskRequest) string
	// OnScheduleWakeup is called when the agent schedules an in-session wake-up
	// (schedule_wakeup tool). It returns immediately with a confirmation; the
	// host re-engages the agent with the note once the delay elapses.
	OnScheduleWakeup func(req WakeupRequest) string
	// OnCronCreate registers a cron job and returns a confirmation (incl. its id).
	OnCronCreate func(req CronRequest) string
	// OnWaitFor arms a wait: the host checks the source on a timer, off the
	// agent's turn, and wakes the model when the wait ends. It returns a
	// confirmation (incl. the job id), or the reason the wait was rejected.
	OnWaitFor func(req WaitRequest) string
	// HostWaits makes wait_for the tool of a host that runs its own checks:
	// the source is a url or a read-only tool of the host (no script), until
	// can be json_equals, and nib applies no default or bound to the times.
	// It has no effect without OnWaitFor.
	HostWaits bool
	// HostWaitScripts lets wait_for take a shell command as the source, and
	// until=exit_zero. The host runs the command itself; nib never does for
	// a host wait. WaitRequest.Script then reaches OnWaitFor. A command that
	// exits with a non-zero status is an observation, not a failed check:
	// see watch.Runner.Exec. It has no effect without HostWaits.
	HostWaitScripts bool
	// HostWaitJobs lets wait_for watch a background job of the host by its
	// id: the source job, until=exit and until=stall with idle. The host runs
	// the jobs and the checks; WaitRequest.Job, Idle and Until reach
	// OnWaitFor. match runs over the output the job wrote since the last
	// check. See watch.Result.Exited and watch.UntilStall. It has no effect
	// without HostWaits.
	HostWaitJobs bool
	// HostWaitAll lets wait_for take until=all with items, where and wake_on,
	// which the host evaluates. It has no effect without HostWaits.
	HostWaitAll bool
	// OnWaitAgents answers wait_agents when the sub-agents are the host's, not
	// nib's own. It blocks for at most the timeout and returns the statuses.
	// Without it wait_agents reads nib's own sub-agents.
	OnWaitAgents func(ctx context.Context, req WaitAgentsRequest) string
	// OnArmedCount returns how many scheduled jobs the host holds (cron jobs,
	// monitors and waits). It is also the switch for the promise guard: when it
	// is nil the host cannot arm a later check, so the guard stays off. See
	// promise_guard.go.
	OnArmedCount func() int
	// OnCronList returns a human-readable listing of active cron jobs.
	OnCronList func() string
	// OnCronDelete cancels a cron job by id and returns a confirmation.
	OnCronDelete func(id string) string
	// OnCronPause, OnCronResume and OnCronTrigger pause, resume, or run now
	// the cron job with the given id, and return a confirmation.
	OnCronPause   func(id string) string
	OnCronResume  func(id string) string
	OnCronTrigger func(id string) string
	// OnCompactDone is called after the conversation is compacted, with the
	// approximate token counts before and after. Optional.
	OnCompactDone func(before, after int)
	// OnAgentTitle is called, from a background goroutine, with a short
	// title the model wrote for sub-agent id's task. It may never come: the
	// UI keeps the task's first sentence until it does. Optional; without
	// it no title is requested.
	OnAgentTitle func(id, title string)
	// OnCompactFailed is called instead of OnCompactDone when a compaction
	// that was announced with OnStatus("Compacting conversation…") does not
	// shrink the conversation: the summary failed, or there was nothing new
	// to summarize. The conversation is kept as it was. Optional.
	OnCompactFailed func(err error)
	// OnPruneDone is called when tool-output pruning stubs results it had not
	// stubbed before, with how many results were replaced on this pass and the
	// approximate tokens that freed. It fires on the transition, not on every
	// LLM call: a call that re-applies existing stubs is silent. Optional.
	OnPruneDone func(results, freed int)
	// OnParked is called when the live run parks: the assistant has produced a
	// reply but cogito keeps the loop alive because background work (sub-agents
	// or shell jobs) is still pending or because the user may inject a follow-up.
	// reply is the assistant's text at the park point (may be empty). The host
	// can finalize the assistant turn in the transcript and unlock the composer
	// so the user can keep chatting (their input is injected into this same run).
	// May fire multiple times across one run. Optional.
	OnParked func(reply string)
	// OnResumed is called when an injected message wakes a parked run. The host
	// can re-lock the composer and show the working indicator again. May fire
	// multiple times across one run. Optional.
	OnResumed func()
}
