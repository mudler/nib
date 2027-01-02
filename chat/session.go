package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/nib/auth"
	_ "github.com/mudler/nib/classify/systemone" // the SystemOne classifier API
	configpkg "github.com/mudler/nib/config"
	"github.com/mudler/nib/endpoint"
	"github.com/mudler/nib/hooks"
	"github.com/mudler/nib/internal"
	"github.com/mudler/nib/llmprovider"
	"github.com/mudler/nib/llmprovider/catalog"
	"github.com/mudler/nib/llmprovider/copilot"
	"github.com/mudler/nib/lsp"
	"github.com/mudler/nib/manage"
	wizmcp "github.com/mudler/nib/mcp"
	"github.com/mudler/nib/plugin"
	"github.com/mudler/nib/provenance"
	"github.com/mudler/nib/provider"
	"github.com/mudler/nib/specialist"
	"github.com/mudler/nib/trace"
	"github.com/mudler/nib/types"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/mudler/cogito"
	"github.com/mudler/xlog"
	openai "github.com/sashabaranov/go-openai"
)

// Session represents a chat session with the AI assistant
type Session struct {
	ctx                 context.Context
	turnMu              sync.Mutex
	turnCancel          context.CancelFunc
	llm                 cogito.LLM                      // guarded by modelMu
	inputSource         func() ([]string, func(error))  // host texts for the next request; nil when unused
	keptMu              sync.Mutex                      // guards kept
	kept                []string                        // batches of inputSource the model saw, not yet in the history
	modelLimitsProvider llmprovider.ModelLimitsProvider // native capability hidden by tracing wrappers; guarded by modelMu
	clients             []*mcp.ClientSession
	filesystem          *mcp.ClientSession
	hostClients         map[*mcp.ClientSession]bool // sessions of HostTransport
	hostNames           map[string]bool             // tools they serve; they replace built-ins of the same name
	mcpClient           *mcp.Client
	cfgClients          map[string]*mcp.ClientSession // config/plugin MCP servers, by name
	cfgServers          map[string]types.MCPServer    // desired set, for diffing
	skillsClient        *mcp.ClientSession            // the load_skill server
	artifactClient      *mcp.ClientSession            // the server of the artifact tools; nil when nib's filesystem server covers them
	// historyMu guards the parallel conversation state — fragment (the real
	// model context handed to cogito) and messages (the {role,content} log
	// surfaced to the UI). SendMessage mutates both as a turn progresses; the
	// lock lets ExportHistory take a consistent copy from another goroutine
	// while a turn is running.
	historyMu            sync.Mutex
	fragment             cogito.Fragment
	messages             []openai.ChatCompletionMessage
	callbacks            Callbacks
	systemPrompt         string
	sentSystemPrompt     string // the system prompt as ensureSystemPrompt last put it in the fragment; guarded by historyMu
	stampedModel         string // the model systemPrompt names (modelIdentity); guarded by historyMu
	loadedSkills         string // eager-loaded /skill instructions, re-applied across reloads
	hookContext          string // SessionStart hook context, re-applied across reloads
	skills               []types.Skill
	cogitoOptions        types.AgentOptions
	compaction           types.CompactionConfig
	allowedTools         map[string]bool // Tools that don't need approval this session
	runCode              bool
	toolAllow            map[string]bool    // if non-empty, the only built-in tools exposed to the model
	allowedBashPrefixes  map[string]bool    // bash first-word grants ("git" → simple `git …` auto-approved)
	autoApprove          atomic.Bool        // approval_mode: auto, or the /yolo toggle — approve every tool call
	approvalTurn         *turnApproval      // current turn for direct ToolCallDenied calls; guarded by grantsMu
	grantsMu             sync.Mutex         // guards approvalTurn, turn grants, and both session grant maps
	approvalMode         types.ApprovalMode // raw approval_mode, "" meaning prompt; guarded by approvalMu
	approvalMu           sync.RWMutex       // guards approvalMode: /settings changes it while a turn reads it
	readOnlyCommands     readOnlyCommands   // bash commands auto-approved in prompt mode
	hooks                *hooks.Dispatcher
	provenanceMu         sync.Mutex
	externalSources      map[string]provenance.Envelope
	externalToolNames    map[string]bool // tools supplied by configured/plugin MCP servers
	provenanceClassifier provenance.Classifier
	// cls is the small classification model (classifier:) and what is
	// built on it; nil when none is configured. See classifierState.
	cls atomic.Pointer[classifierState]

	agentMu    sync.Mutex
	agentStart map[string]time.Time // sub-agent ID -> spawn time, for elapsed
	// agentTitled records the sub-agents a title was requested for.
	agentTitled map[string]bool

	// inject is the per-session message-injection channel handed to cogito. While
	// a run parks (background work pending, or simply waiting for the user), the
	// loop blocks on this channel; sending a message wakes it and continues the
	// SAME run. Shell-job completions, scheduled wake-ups, and mid-run user
	// follow-ups all flow through here. Buffered so non-blocking sends rarely drop.
	wakeups wakeupTracker // wake-ups the model scheduled; see promise_guard.go
	inject  chan openai.ChatCompletionMessage
	// runLive is set while ExecuteTools is in flight (between SendMessage start
	// and return), so Inject can tell whether there is a live run to inject into.
	runMu   sync.Mutex
	runLive bool
	// userInjected tracks payload identities delivered via InjectUser during the current
	// run; undelivered collects the ones still sitting in the injection
	// channel when the run returned — the model never saw them, so the
	// end-of-run drain hands them back via TakeUndelivered instead of
	// discarding them. Both guarded by runMu.
	userInjected map[string]struct{}
	injectionID  uint64 // guarded by runMu; identifies deliveries, not text
	undelivered  []string

	// pendingNotices holds background-job notices that arrived while no run was
	// live, for the next turn. Guarded by runMu.
	pendingNotices []string

	// goal is the active session goal (the /goal stop-gate). While non-empty,
	// SendMessage re-runs the turn until the model calls goal_done. goalDone is
	// set by that tool within a run. goalPaused keeps the goal text but stops
	// the pursuit: an interrupt pauses the goal instead of clearing it, so
	// Ctrl+C does not silently throw away what the user asked for. All guarded
	// by runMu.
	goal          string
	goalDone      bool
	goalPaused    bool
	goalReprompts goalRepromptGuard
	goalSerial    uint64

	// todoList is the ephemeral in-memory todo list (todo_write tool). It is
	// not persisted — it lives for the session and is cleared when the session
	// ends. Mirrors maki's design: the model sends the full list on every call.
	todoList *TodoList

	// shellJobs lets the pending-work predicate keep the run parked while a
	// backgrounded shell command is still running (cogito only knows about
	// sub-agents). May be nil (e.g. headless CLI without a job registry).
	shellJobs *wizmcp.ShellJobs
	// shellStallAfter is how long a background shell job may be silent before
	// the model is told. Zero means defaultShellStallAfter.
	shellStallAfter time.Duration
	background      *backgroundState
	goalSupervisor  *goalSupervisor
	goalWake        chan struct{}
	stopShellEvents func()
	shellEventsMu   sync.Mutex
	shellEventsDone bool

	// schemaTools records the tool definitions toolOptions registers, for
	// SchemaBudget. Guarded by schemaToolsMu. See schema_budget.go.
	schemaTools   []cogito.ToolDefinitionInterface
	schemaToolsMu sync.Mutex

	// schemaCosts caches mcpSchemaCosts until the set of MCP servers changes;
	// schemaNoticeLevel is the highest SchemaBudget level (1 warn, 2 error)
	// already reported to the user. Both guarded by schemaCostsMu.
	schemaCosts       []ServerSchemaCost
	schemaCostsValid  bool
	schemaNoticeLevel int
	schemaCostsMu     sync.Mutex

	agentManager       *cogito.AgentManager
	agentDefs          []cogito.AgentDefinition
	agentModels        map[string]bool // models configured per agent type (for the LLM-model guard)
	endpointModels     []string        // models the endpoint advertises (lazy-fetched on first spawn_agent)
	endpointModelsOnce sync.Once       // guards the one-time lazy fetch in allowedAgentModels
	agentLogs          *agentLogStore  // per-sub-agent activity log (for the agent_logs tool)

	// live carries the prompt-token count of the turn in flight, so the
	// context gauge advances with each call of a multi-step turn instead of
	// jumping once at the end. See liveUsage.
	live liveUsage

	// modelMu guards the (llm, llmModel) pair, which SetModel replaces together
	// when the user switches model mid-session. Not turnMu: that one is held
	// only across beginTurn/endTurn/Interrupt (it guards turnCancel, not the
	// turn), so taking it here would order nothing against a running request.
	// Readers snapshot the pair through currentLLM/Model, which is what keeps a
	// turn on one client from start to finish while the switch applies from the
	// next one. The rest of the endpoint state below (apiKey, baseURL,
	// metadata, reasoningEffort) is fixed at construction and read lock-free.
	modelMu         sync.RWMutex
	modelGeneration uint64                    // incremented whenever the active provider/client is replaced
	llmModel        string                    // guarded by modelMu
	mainProvider    types.ModelProviderConfig // guarded by modelMu
	endpointID      string                    // guarded by modelMu; endpoint.DefaultID until switched
	// configProvider is the endpoint config.yaml describes, kept so the
	// provider picker can switch back to it after using a named endpoint or a
	// /login provider.
	configProvider types.ModelProviderConfig
	// endpoints is the resolvable set of endpoints for this config: the
	// config.yaml default, its named endpoints, and the provider registry.
	endpoints *endpoint.Set
	// configErrs are the config.yaml endpoints rejected while building
	// endpoints, for the boot log.
	configErrs []error
	// startupNote is set by restoreStartupEndpoint when a saved pick could
	// not be honored at startup, for the boot log.
	startupNote string
	// savedPath is where the picked endpoint is kept (ProviderStateFile),
	// next to credentials.json. NewSession always sets it (plugin.BaseDirIn
	// never resolves to ""); only a Session built directly within this
	// package's own tests can leave it unset.
	savedPath string
	// ignoreSavedEndpoint is types.Config.IgnoreSavedEndpoint: start on the
	// config and never read or rewrite savedPath at startup.
	ignoreSavedEndpoint bool
	// configRoot is types.Config.BaseDir, the raw root override the config
	// was loaded from ("" for standalone nib). See writeSaved.
	configRoot string
	credStore  *auth.Store // credential store for /login-managed providers

	// learnedWindow is the context window a backend stated in an overflow
	// error, and learnedWindowModel is the model it was learned for. They are
	// guarded by modelMu because they are only ever meaningful as a pair with
	// llmModel, and reading them under a different lock would let a model
	// switch land between the two reads.
	learnedWindow      int
	learnedWindowModel string
	apiKey             string
	baseURL            string
	transcribeModel    string
	visionModel        string
	videoModel         string
	workingDir         string
	metadata           map[string]string // global per-request metadata; merged with per-agent overrides
	reasoningEffort    string            // OpenAI reasoning_effort sent on every request (e.g. "none")

	// lspManager owns the LSP server processes, one per language. It is
	// nil when no servers are configured, which suppresses the lsp tool.
	// Set once in NewSession; read-only afterwards. Closed in Close().
	lspManager *lsp.Manager

	// changes holds pre-call file snapshots of in-flight write/edit calls,
	// so their results can be shown as diffs.
	changes changeTracker

	configurator  *manage.Configurator
	reloadMu      sync.Mutex
	pendingReload bool

	// computerEnabled records whether desktop control (computer_use) was armed
	// for this session. It gates cogito's Phase-A tool-image forwarding so
	// screenshots are only fed back to the model when a computer transport is
	// actually registered. Fixed at construction (Computer config is runtime-only).
	computerEnabled bool

	// prefixWarm records whether this session has actually issued a request that
	// prefilled its prompt prefix (system prompt + tool schemas) on the server.
	// On CPU hardware that prefill costs tens of seconds on the first request and
	// nothing afterwards, so a UI reads this to label the cold turn rather than
	// leaving the user staring at a silent minute.
	//
	// An atomic rather than a mutex-guarded bool on purpose: PrefixWarm is read
	// from the UI goroutine while a turn holds runMu/historyMu, and Warm
	// deliberately avoids holding runMu across its network call.
	prefixWarm atomic.Bool

	// usage is this session's running token total. See chat/usage.go for why it
	// carries its own lock rather than sharing historyMu.
	usage sessionUsage

	// compactionAutoDetected records whether MaxContextTokens was auto-detected
	// (from the endpoint probe or static table) rather than explicitly set by
	// the user. When true, SetModel re-runs detection for the new model; when
	// false, the user's explicit value is preserved across model switches.
	compactionAutoDetected bool

	// limitsFor is the model whose context window and output cap have already
	// been asked of the endpoint; guarded by modelMu. Empty means the probes
	// are still owed, which is the state a model switch returns it to. See
	// modellimits.go.
	limitsFor string

	// outputCap is the output-token cap the current model's client sends,
	// as resolved for it (config, catalog, then discovery); guarded by
	// modelMu. 0 means unknown, or a client that carries no cap. The turn's
	// LLM wrapper clamps each request's reservation against it (see
	// clampOutputTokens).
	outputCap int
	// turnOutputCap, when above 0, lowers outputCap for the current turn
	// only; guarded by modelMu. A budget overflow sets it from the figures
	// the backend stated (see budgetRetryOutput), and each turn clears it.
	turnOutputCap int

	// prunedMu guards the tool-output pruning state below. The manipulator reads
	// it from inside cogito's loop, and nothing here should assume which
	// goroutine that is; Reload writes the policy from the turn goroutine.
	prunedMu sync.Mutex
	// pruning is the tool-output pruning policy for this session.
	pruning types.ToolOutputPruningConfig
	// prunedIDs maps each tool_call_id already replaced by a stub to the clause
	// that stub carries. It is what makes pruning monotonic across calls, and it
	// is why a prune notice fires on a transition rather than on every LLM call.
	//
	// The clause is stored rather than re-derived because the reason a result
	// was dropped can change under the policy's feet — a result swept for budget
	// becomes a stale read as soon as the model edits the file it had read — and
	// a stub whose wording changed between calls would move the prompt prefix
	// just as un-stubbing it would.
	prunedIDs map[string]string
	// compressed maps each tool_call_id progressivePrune compressed to its
	// level and the text it was rendered as. Like prunedIDs it only grows in
	// level, so an already-sent result keeps its bytes. compressBand is the
	// pressure band of the previous call; levels are assigned only when the
	// band rises above it.
	compressed   map[string]compressedResult
	compressBand int

	// outputLimitsMu guards the tool-output limits policy (budget, per-line
	// truncation, artifact spill). SetToolOutputLimits writes it from the UI
	// goroutine; the MCP tool handlers read it from inside cogito's loop.
	outputLimitsMu sync.RWMutex
	outputLimits   types.ToolOutputLimitsConfig
	// artifacts is the session-scoped store for spilled tool output. When a
	// tool result exceeds the spill threshold, the full output is saved here
	// and the model gets a head+tail slice plus an artifact://N reference.
	artifacts     *wizmcp.ArtifactStore
	ownsArtifacts bool
	// replacedTools are the artifact tools that another server offers under
	// the same name; guarded by provenanceMu.
	replacedTools map[string]bool
	// artifactToolsListed is whether a run was offered the tools of
	// artifactClient.
	artifactToolsListed atomic.Bool
	// resumed is whether the session was seeded from a recorded one, which
	// tells UseArtifactStore to replace the shared store's contents.
	resumed bool

	// overflowRetried counts context-overflow recoveries in the CURRENT turn.
	// It exists so a retry can never become a loop, and so tests can assert on
	// attempts rather than on a raw completion-call count that cogito's own
	// internal retries make unstable.
	overflowMu      sync.Mutex
	overflowRetried int

	// turnRetryTotal counts the times the CURRENT turn was run again after
	// a rate-limited or transient backend error. See retry.go.
	turnRetryMu    sync.Mutex
	turnRetryTotal int

	// agentBackoff tells the stall detector when sub-agents wait on the
	// backend. See agentretry.go.
	agentBackoff agentBackoff

	tracer *trace.Recorder // non-nil when session tracing is enabled

	// memoryStore persists notes written via the memory tool. Rooted at the
	// per-user BaseDir (like the session store) so notes survive across
	// sessions and compaction.
	memoryStore *MemoryStore

	// traceDir is where usage.json is written on Close. Empty = tracing off, so
	// an untraced session leaves nothing behind. Kept separate from tracer
	// because usage.json is written beside the transcript rather than through
	// the recorder: it shares no state with it, and holding the directory here
	// keeps the report reachable independently of the recorder's lifetime.
	traceDir string

	// contextNudgePending is set when end-of-turn compaction succeeds, and
	// cleared once the model re-reads a detected context file (AGENTS.md etc.)
	// or the nudge fires — whichever comes first. When true, the next tool
	// call in the following turn injects a one-time user-role nudge to
	// re-read context files before acting. Guarded by historyMu.
	contextNudgePending bool
}

// PrefixWarm reports whether this session has already issued a request that
// SHOULD have prefilled its prompt prefix on the server — not that the server's
// cache still holds it. A LocalAI restart or a KV eviction leaves this
// stale-true. That direction is deliberate: a stale true costs a missing
// "preparing" label, while a false negative would only cost a redundant one, so
// callers should treat it as a hint for labelling and never as a guarantee.
//
// It is set only where the model was genuinely reached — a completed
// SendMessage turn or a successful Warm — and never by the paths that bail
// before that (an attachments failure, or an all-blocked attachment set with no
// text). It is safe to call from another goroutine while a turn is running.
//
// SetModel resets it to false: unlike a restart or an eviction, a switch is a
// cold prefix the session knows about. Nothing else resets it, and a rebuilt
// session is a new *Session that starts false.
func (s *Session) PrefixWarm() bool {
	return s.prefixWarm.Load()
}

// AgentLog returns the captured activity log for a sub-agent (for the
// agent_logs tool / UI inspection).
func (s *Session) AgentLog(agentID string) string {
	if s.agentLogs == nil {
		return ""
	}
	return s.agentLogs.dump(agentID)
}

// resolveAgentModel picks the model for a sub-agent: the requested model when
// wiz actually serves it (the main model, one configured for an agent type, or
// one advertised by the endpoint's model list), otherwise the main model. This
// honors per-agent model overrides from config and endpoint-served models while
// ignoring model names the LLM invents via the spawn_agent `model` arg.
func resolveAgentModel(requested, main string, allowed map[string]bool) string {
	if requested != "" && (requested == main || allowed[requested]) {
		return requested
	}
	return main
}

// allowedAgentModels returns the set of models a sub-agent may use: those
// configured per agent type (config `agents:`) plus those the endpoint
// advertises via /v1/models. The main model is always implicitly allowed
// (checked separately in resolveAgentModel).
//
// The endpoint model list is fetched lazily on the first call (i.e. the first
// spawn_agent), not during NewSession, so session init never makes an HTTP
// call. On a successful fetch the session is marked for reload so the next
// turn's system prompt carries the guidance listing. Tests that pre-set
// endpointModels bypass the fetch.
func (s *Session) allowedAgentModels() map[string]bool {
	s.endpointModelsOnce.Do(func() {
		if s.endpointModels == nil && s.baseURL != "" {
			s.fetchEndpointModels(context.Background())
			if len(s.endpointModels) > 0 {
				s.requestReload()
			}
		}
	})
	allowed := make(map[string]bool, len(s.agentModels)+len(s.endpointModels))
	for m := range s.agentModels {
		allowed[m] = true
	}
	for _, m := range s.endpointModels {
		allowed[m] = true
	}
	return allowed
}

// newAgentLLM builds the LLM client for a spawned sub-agent. mainModel is the
// session model this turn runs against; requested is what the spawn_agent tool
// asked for, which the LLM may fill with a name the endpoint doesn't serve
// (e.g. "sonar") and 404 the sub-agent. Honor a requested model only when wiz
// actually serves it (the main model, a configured agent-type model, or one
// advertised by the endpoint), otherwise fall back to the main model. This keeps
// per-agent model overrides from config working while ignoring invented names.
func (s *Session) newAgentLLM(mainModel, requested string, temperature float32, metadata map[string]string) cogito.LLM {
	chosen := resolveAgentModel(requested, mainModel, s.allowedAgentModels())
	if requested != "" && chosen != requested {
		xlog.Warn("sub-agent requested an unserved model; using the main model",
			"requested", requested, "model", chosen)
	}
	// metadata is this agent type's override; overlay it on the global
	// session metadata (per-key: agent wins, global-only keys inherited).
	provider := s.resolvedSessionProvider()
	provider.Model = chosen
	provider.Metadata = mergeMetadata(s.metadata, metadata)
	provider.ReasoningEffort = s.reasoningEffort
	agentLLM, err := llmprovider.NewWithTemperatureAndStore(provider, temperature, s.credStore)
	if err != nil {
		xlog.Warn("could not create sub-agent LLM; using the current main LLM", "error", err)
		agentLLM, _ = s.currentLLM()
	}
	return guideChildLLM(retryForAgent(agentLLM, &s.agentBackoff))
}

func (s *Session) resolvedSessionProvider() types.ModelProviderConfig {
	s.modelMu.RLock()
	defer s.modelMu.RUnlock()
	if s.mainProvider.Configured() {
		return s.mainProvider
	}
	return types.ModelProviderConfig{
		Provider:        "openai",
		Model:           s.llmModel,
		APIKey:          s.apiKey,
		BaseURL:         s.baseURL,
		Metadata:        s.metadata,
		ReasoningEffort: s.reasoningEffort,
	}
}

// mergeMetadata overlays per-agent metadata on top of the global metadata,
// returning a new map (or nil when both are empty). Per-agent keys win; keys
// present only in the global map are inherited. Inputs are never mutated.
func mergeMetadata(global, override map[string]string) map[string]string {
	if len(global) == 0 && len(override) == 0 {
		return nil
	}
	merged := make(map[string]string, len(global)+len(override))
	for k, v := range global {
		merged[k] = v
	}
	for k, v := range override {
		merged[k] = v
	}
	return merged
}

// agentModelSet collects the non-empty per-agent-type model overrides so the
// agent LLM factory can tell a configured model apart from an invented one.
func agentModelSet(defs []cogito.AgentDefinition) map[string]bool {
	m := make(map[string]bool, len(defs))
	for _, d := range defs {
		if d.Model != "" {
			m[d.Model] = true
		}
	}
	return m
}

// toCogitoDefinitions converts wiz agent-type config into cogito definitions.
func toCogitoDefinitions(cfgs []types.AgentTypeConfig) []cogito.AgentDefinition {
	defs := make([]cogito.AgentDefinition, 0, len(cfgs))
	for _, t := range cfgs {
		defs = append(defs, cogito.AgentDefinition{
			Name:         t.Name,
			Description:  t.Description,
			SystemPrompt: t.SystemPrompt,
			Tools:        t.Tools,
			Model:        t.Model,
			Temperature:  t.Temperature,
			Metadata:     t.Metadata,
			Iterations:   t.Iterations,
			MaxAttempts:  t.MaxAttempts,
			MaxRetries:   t.MaxRetries,
		})
	}
	return defs
}

// NewSession creates a new chat session.
//
// If cfg.TraceDir is set and the recorder cannot be opened, NewSession fails
// rather than returning a session that quietly records nothing — a caller that
// asked for a trace should not have to discover later that it never got one.
// app.Run preflights the directory, so in practice only embedders calling this
// directly reach the failure.
func NewSession(ctx context.Context, cfg types.Config, callbacks Callbacks, transports ...mcp.Transport) (*Session, error) {
	goalMax, goalWindow, err := configpkg.ParseGoalRepromptGuard(cfg.Goal)
	if err != nil {
		return nil, err
	}
	goalDelays, err := configpkg.ParseGoalCheckInDelays(cfg.Goal.CheckInDelays)
	if err != nil {
		return nil, err
	}
	// LocalAIClient, not OpenAIClient: LocalAI (and vLLM) put reasoning/thinking
	// text in a "reasoning" response field, which go-openai's SDK — and so
	// OpenAIClient — doesn't know about (it only binds the older, now-deprecated
	// "reasoning_content" key). LocalAIClient parses both.
	credStore := auth.NewStore(filepath.Join(plugin.BaseDirIn(cfg.BaseDir), "credentials.json"))
	mainProvider := cfg.ResolvedMainModel()
	var llm cogito.LLM
	if cfg.LLM != nil {
		// The host serves the model itself (in process), so no provider is built.
		llm = cfg.LLM
	} else {
		var err error
		llm, err = llmprovider.NewWithStore(mainProvider, credStore)
		if err != nil {
			return nil, fmt.Errorf("create main LLM: %w", err)
		}
	}
	// Read capabilities before tracing wraps the client and hides them.
	outCap := factoryOutputCap(llm, mainProvider, credStore)
	limitsProvider, _ := llm.(llmprovider.ModelLimitsProvider)
	endpoints, configErrs := endpoint.New(cfg, credStore)
	classifier, err := provenance.ClassifierForConfig(cfg)
	if err != nil {
		return nil, err
	}
	// A broken classifier block costs the features built on it, not the
	// session: it is reported with the rejected endpoints.
	smallClassifier, err := buildClassifier(cfg)
	if err != nil {
		configErrs = append(configErrs, err)
	}

	// Session tracing: wrap the LLM so every call is appended to the transcript.
	// Tracing is only ever on because someone asked for it, so a recorder that
	// cannot open is a failure rather than a downgrade. This used to be an
	// xlog.Warn, which the default "error" log level discarded — the session
	// then ran untraced and said nothing, which is exactly what was reported.
	// app.Run preflights this so the usual failure never reaches here; what is
	// left is the dir vanishing between check and open, and embedders calling
	// NewSession directly.
	var tracer *trace.Recorder
	if cfg.TraceDir != "" {
		rec, err := trace.NewRecorder(cfg.TraceDir)
		if err != nil {
			return nil, fmt.Errorf("cannot write trace to %s: %w", cfg.TraceDir, err)
		}
		tracer = rec
		llm = trace.NewRecordingLLM(llm, rec, mainProvider.Model, "")
	}

	agentManager := cogito.NewAgentManager()

	client := mcp.NewClient(&mcp.Implementation{Name: "aish", Version: "v1.0.0"}, nil)
	clients := []*mcp.ClientSession{}
	var filesystem *mcp.ClientSession
	hostClient := mcp.NewClient(&mcp.Implementation{Name: "nib-host", Version: "v1.0.0"}, nil)
	hostClients := map[*mcp.ClientSession]bool{}
	hostNames := map[string]bool{}

	for _, transport := range transports {
		_, isHost := transport.(hostTransport)
		connector := client
		if isHost {
			connector = hostClient
		}
		session, err := connector.Connect(ctx, transport, nil)
		if err != nil {
			// A single MCP server that fails to start (e.g. a plugin whose
			// binary isn't on PATH) must not prevent the whole session from
			// coming up. Skip it and continue with the rest.
			xlog.Warn("Skipping MCP server that failed to connect", "error", err)
			continue
		}
		clients = append(clients, session)
		if wizmcp.IsFilesystemTransport(transport) {
			filesystem = session
		}
		if isHost {
			hostClients[session] = true
			for _, n := range hostToolNames(ctx, session) {
				hostNames[n] = true
			}
		}
	}

	background := newBackgroundState()
	goalWake := make(chan struct{}, 1)
	s := &Session{
		ctx:                  ctx,
		llm:                  llm,
		modelLimitsProvider:  limitsProvider,
		modelGeneration:      1,
		clients:              clients,
		filesystem:           filesystem,
		hostClients:          hostClients,
		hostNames:            hostNames,
		fragment:             cogito.NewEmptyFragment(),
		messages:             []openai.ChatCompletionMessage{},
		callbacks:            callbacks,
		inject:               make(chan openai.ChatCompletionMessage, 16),
		cogitoOptions:        cfg.AgentOptions,
		inputSource:          cfg.InputSource,
		compaction:           cfg.Compaction,
		pruning:              cfg.ToolOutputPruning,
		outputLimits:         cfg.ToolOutputLimits,
		artifacts:            wizmcp.NewArtifactStoreIn(filepath.Join(plugin.BaseDirIn(cfg.BaseDir), "sessions")),
		ownsArtifacts:        true,
		allowedTools:         make(map[string]bool),
		runCode:              cfg.RunCode,
		toolAllow:            make(map[string]bool),
		allowedBashPrefixes:  make(map[string]bool),
		agentStart:           make(map[string]time.Time),
		agentManager:         agentManager,
		background:           background,
		goalWake:             goalWake,
		goalSupervisor:       newGoalSupervisor(background, goalDelays, realGoalTimerFactory{}, goalWake),
		agentLogs:            newAgentLogStore(),
		llmModel:             mainProvider.Model,
		mainProvider:         mainProvider,
		outputCap:            outCap,
		configProvider:       mainProvider,
		endpoints:            endpoints,
		configErrs:           configErrs,
		savedPath:            filepath.Join(plugin.BaseDirIn(cfg.BaseDir), ProviderStateFile),
		ignoreSavedEndpoint:  cfg.IgnoreSavedEndpoint,
		configRoot:           cfg.BaseDir,
		endpointID:           endpoint.DefaultID,
		credStore:            credStore,
		apiKey:               mainProvider.APIKey,
		baseURL:              mainProvider.BaseURL,
		transcribeModel:      cfg.TranscribeModel,
		visionModel:          cfg.VisionModel,
		videoModel:           cfg.VideoModel,
		workingDir:           cfg.WorkingDir,
		metadata:             mainProvider.Metadata,
		reasoningEffort:      mainProvider.ReasoningEffort,
		mcpClient:            client,
		computerEnabled:      cfg.Computer.Enabled,
		cfgClients:           map[string]*mcp.ClientSession{},
		cfgServers:           map[string]types.MCPServer{},
		configurator:         manage.NewIn(cfg.BaseDir),
		memoryStore:          NewMemoryStore(filepath.Join(plugin.BaseDirIn(cfg.BaseDir), "memory")),
		todoList:             NewTodoList(),
		tracer:               tracer,
		traceDir:             cfg.TraceDir,
		provenanceClassifier: classifier,
	}

	// Build the LSP server set: explicit config first, then auto-detect
	// any servers on PATH that aren't already explicitly configured.
	lspConfigs := make(map[string]lsp.ServerConfig)
	for lang, s := range cfg.LSP {
		lspConfigs[lang] = lsp.ServerConfig{
			Command: s.Command,
			Args:    s.Args,
			Env:     s.Env,
		}
	}
	autoDetect := true
	if cfg.LSPAutoDetect != nil {
		autoDetect = *cfg.LSPAutoDetect
	}
	if autoDetect {
		explicit := make(map[string]bool, len(lspConfigs))
		for lang := range lspConfigs {
			explicit[lang] = true
		}
		detected := lsp.AutoDetect(explicit)
		for lang, dc := range detected {
			lspConfigs[lang] = dc
		}
		if len(detected) > 0 {
			for _, line := range lsp.DetectedServers(explicit) {
				xlog.Info("Language server detected: " + line)
			}
		}
	}
	if len(lspConfigs) > 0 {
		s.lspManager = lsp.NewManager(lspConfigs, cfg.WorkingDir)
	}
	// Resume/rehydration: seed a prior conversation so the very next SendMessage
	// continues with full memory of it, behaving identically to a session that
	// organically reached this state. We seed BOTH parallel fields:
	//   - s.messages: the {role,content} log the UI reads back.
	//   - s.fragment: the real model context handed to cogito on the next turn.
	// The seeded history MUST NOT contain the system prompt (ExportHistory never
	// emits one, and Config documents the contract). SendMessage prepends the
	// current system prompt at the START of every turn via
	// s.fragment.AddMessage("system", …) — so we deliberately seed the fragment
	// WITHOUT a system message and let that per-turn add supply exactly one. That
	// is what makes a resumed turn structurally identical to a fresh multi-turn
	// session (whose fragment likewise carries no leading system message before
	// the turn's own add), and it avoids a duplicated or missing system prompt on
	// the first resumed turn. Token counters reset to zero and are recomputed from
	// the first resumed request's usage, which reflects the full seeded context.
	//
	// A record that kept the model context (InitialContext) seeds the fragment
	// from it: that is the summary a compaction left, plus the tool calls and
	// results the display copy never had. An older record has only the
	// display copy, so both come from it, as before.
	if len(cfg.InitialHistory) > 0 {
		s.messages = slices.Clone(cfg.InitialHistory)
		s.fragment = cogito.NewFragment(slices.Clone(cfg.InitialHistory)...)
	}
	if len(cfg.InitialContext) > 0 {
		s.fragment = cogito.NewFragment(slices.Clone(cfg.InitialContext)...)
		// The pruning state names tool_call_ids in that context, so it is
		// restored only with it. An id the context no longer holds is
		// harmless: forgetAbsentIDs and forgetAbsentCompressed drop it on
		// the first request.
		s.restorePruning(cfg.InitialPruning)
	}
	if len(cfg.InitialArtifacts) > 0 {
		s.artifacts.Restore(fromTypesArtifacts(cfg.InitialArtifacts))
	}
	s.resumed = len(cfg.InitialHistory) > 0 || len(cfg.InitialContext) > 0
	// A resumed session carries on with its goal, paused or not. Paused
	// means nothing without a goal, as in PauseGoal.
	s.goalReprompts = goalRepromptGuard{max: goalMax, window: goalWindow}
	s.goal = cfg.InitialGoal
	s.goalPaused = cfg.InitialGoalPaused && cfg.InitialGoal != ""
	for _, name := range cfg.AllowedTools {
		s.allowedTools[name] = true
	}
	for _, name := range cfg.BuiltinTools {
		s.toolAllow[name] = true
	}
	s.startArtifactServer()
	if s.toolEnabled("spill_read") {
		hostClient.AddSendingMiddleware(s.limitHostResults)
	}
	s.cls.Store(smallClassifier)
	if err := validateAutoApprove(cfg.AutoApprove); err != nil {
		s.configErrs = append(s.configErrs, err)
	}
	s.autoApprove.Store(cfg.ApprovalMode == types.ApprovalAuto)
	s.approvalMode = cfg.ApprovalMode
	if cfg.ApprovalMode == types.ApprovalClassify && smallClassifier == nil {
		s.configErrs = append(s.configErrs, fmt.Errorf("approval_mode: classify needs a classifier block; using prompt"))
		s.approvalMode = types.ApprovalPrompt
	}
	s.readOnlyCommands = newReadOnlyCommands(cfg.ReadOnlyCommands)
	// Wire reloadable state (skills server, config MCP clients, agents, hooks,
	// system prompt) through the same path used for live reloads.
	if err := s.Reload(cfg); err != nil {
		xlog.Warn("self-config: initial reload", "error", err)
	}
	s.applySessionStartHooks(ctx)

	// An endpoint picked in an earlier session is the default. A resumed
	// session then goes back to the endpoint and model it was using.
	s.restoreStartupEndpoint()
	s.restoreResumedModel(cfg.InitialEndpoint, cfg.InitialModel)

	// A zero MaxContextTokens means "unset" (config.go no longer defaults it).
	// The default applies immediately so compaction and the gauge always have
	// a figure; the endpoint is asked for the model's real window at the start
	// of the first turn, in ensureModelLimits, rather than here. Building a
	// session makes no request, so nib starts on a machine with no network.
	if s.compaction.MaxContextTokens == 0 {
		s.compactionAutoDetected = true
		s.compaction.MaxContextTokens = fallbackContextSize(s.mainProvider)
	}
	setConfigOverflowPatterns(cfg.Compaction.OverflowPatterns)

	// Bind only after construction succeeds. The getter snapshots the validated
	// active provider under modelMu; web tools create their own independent client.
	for _, transport := range transports {
		if web, ok := transport.(interface {
			BindWebModel(func() types.ModelProviderConfig)
		}); ok {
			web.BindWebModel(s.resolvedSessionProvider)
		}
	}
	return s, nil
}

// applySessionStartHooks fires the SessionStart hooks and appends the
// context they return to the system prompt, where Reload keeps it.
func (s *Session) applySessionStartHooks(ctx context.Context) {
	ds := s.hooks.Fire(ctx, hooks.EventSessionStart, "startup", map[string]any{"event": "SessionStart", "source": "startup"})
	parts := hooks.Contexts(ds)
	if len(parts) == 0 {
		return
	}
	suffix := "\n\n" + hookContextMessage(parts)
	s.historyMu.Lock()
	s.hookContext += suffix
	s.systemPrompt += suffix
	s.historyMu.Unlock()
}

// hookContextMessage wraps the context hooks returned.
func hookContextMessage(parts []string) string {
	return "<hook-context>\n" + strings.Join(parts, "\n\n") + "\n</hook-context>"
}

// LoadSkill appends a named skill's instructions to the session system prompt
// (eager load via /skill), so subsequent turns include it without a load_skill
// tool call. Returns a short notice for the transcript.
func (s *Session) LoadSkill(name string) (string, error) {
	if sk, ok := types.FindSkill(s.skills, name); ok {
		suffix := "\n\n# Skill: " + sk.Name + "\n" + sk.Instructions
		s.loadedSkills += suffix
		s.systemPrompt += suffix
		return fmt.Sprintf("Loaded skill %q: %s", sk.Name, sk.Description), nil
	}
	return "", fmt.Errorf("unknown skill %q", name)
}

// SetAutoApprove turns the session-wide approve-everything switch on or off at
// runtime (the /yolo toggle). It is deliberately atomic rather than guarded by
// historyMu, which is held across whole tool calls.
//
// It does not touch allowedTools or allowedBashPrefixes: those are narrower
// grants the user minted explicitly, and revoking them as a side effect of
// flipping this switch would be a surprise. While active, it bypasses the
// external-influence approval prompt but still permits PreToolUse hooks to
// enforce their policies.
func (s *Session) SetAutoApprove(on bool) { s.autoApprove.Store(on) }

// AutoApprove reports whether every tool call is currently auto-approved.
func (s *Session) AutoApprove() bool { return s.autoApprove.Load() }

// emitSubAgentToolLine surfaces a sub-agent's tool call as a compact inline
// thread line via OnToolResult, from the tool-CALL callback where the AgentID is
// reliable. cogito propagates the tool-call callback into spawned sub-agents
// (with state.AgentID set) but NOT the tool-result callback, so OnToolResult
// never fires for a sub-agent's tools on its own — keying the thread off the
// result callback would show nothing. It is a no-op for the root agent
// (agentID == "", whose tools stream with their output via the result
// callback), for denied calls, and when no callback is registered.
func (c Callbacks) emitSubAgentToolLine(approved bool, agentID, name, args string) {
	if !approved || agentID == "" || c.OnToolResult == nil {
		return
	}
	c.OnToolResult(ToolResult{Name: name, Arguments: args, AgentID: agentID})
}

// emitToolStart tells the UI that an approved root-agent call is about to
// run. A sub-agent's call is not announced here (emitSubAgentToolLine covers
// it), and a denied call never runs.
func (c Callbacks) emitToolStart(approved bool, agentID, name, args string, ids ...string) {
	if !approved || agentID != "" || c.OnToolStart == nil {
		return
	}
	id := ""
	if len(ids) > 0 {
		id = ids[0]
	}
	c.OnToolStart(ToolStart{ID: id, Name: name, Arguments: args})
}

// turnApproval belongs to one execution, including its detached descendants.
// Its identity never changes inside an execution callback; grantsMu guards all.
type turnApproval struct {
	allowAll bool
}

func (s *Session) currentApprovalTurn() *turnApproval {
	s.grantsMu.Lock()
	defer s.grantsMu.Unlock()
	if s.approvalTurn == nil {
		s.approvalTurn = &turnApproval{}
	}
	return s.approvalTurn
}

func (s *Session) newApprovalTurn() *turnApproval {
	s.grantsMu.Lock()
	defer s.grantsMu.Unlock()
	s.approvalTurn = &turnApproval{}
	return s.approvalTurn
}

// decideToolCall applies mandatory policy before ordinary approval decisions.
func (s *Session) decideToolCall(req ToolCallRequest) cogito.ToolCallDecision {
	return s.decideToolCallForTurn(req, s.currentApprovalTurn())
}

func (s *Session) decideToolCallForTurn(req ToolCallRequest, turn *turnApproval) cogito.ToolCallDecision {
	req.ExternalSources = s.activeExternalSourceIDs()
	// Mandatory embedder policy precedes every approval path. Never expose
	// the error: it may contain sensitive call data. No approval lock is held.
	if policy := s.callbacks.ToolPolicy; policy != nil {
		if err := policy(req); err != nil {
			return cogito.ToolCallDecision{Approved: false, Adjustment: "tool call denied by embedder policy"}
		}
	}
	// Once external data has entered the conversation, consequential actions
	// need a fresh human decision unless session-wide auto-approval is active.
	// Turn-wide and narrower grants cannot silently widen trust granted by
	// external text. PreToolUse hooks still run in yolo mode below.
	externallyInfluenced := len(req.ExternalSources) > 0 &&
		!s.isReadOnly(req)
	if externallyInfluenced && !s.autoApprove.Load() {
		note := fmt.Sprintf("Security: this action follows %d untrusted external source(s); review it independently. Turn-wide and narrower grants do not bypass this boundary.", len(req.ExternalSources))
		if req.Reasoning != "" {
			req.Reasoning = note + "\nModel rationale: " + req.Reasoning
		} else {
			req.Reasoning = note
		}
		if s.callbacks.OnToolCall == nil {
			return cogito.ToolCallDecision{Approved: false, Adjustment: "external content influenced a consequential tool call; explicit approval is required"}
		}
		resp := s.callbacks.OnToolCall(req)
		return cogito.ToolCallDecision{Approved: resp.Approved, Adjustment: resp.Adjustment}
	}

	if s.hooks != nil {
		decisions := s.hooks.Fire(s.ctx, hooks.EventPreToolUse, req.Name, map[string]any{
			"event":     "PreToolUse",
			"tool":      req.Name,
			"arguments": req.Arguments,
			"reasoning": req.Reasoning,
			"agent_id":  req.AgentID,
		})
		td := hooks.CombineToolDecisions(decisions)
		if td.Decided {
			adjustment := td.Adjustment
			if !td.Approve && adjustment == "" {
				adjustment = td.Reason
			}
			return cogito.ToolCallDecision{Approved: td.Approve, Adjustment: adjustment}
		}
		if td.Ask {
			// A hook asked for the user's decision: no mode, grant or
			// classifier may approve the call in their place.
			if s.callbacks.OnToolCall == nil {
				return cogito.ToolCallDecision{Approved: false, Adjustment: "a hook asked for user approval and no one can approve"}
			}
			if td.Reason != "" {
				req.Verdict = "hook: " + td.Reason
			}
			resp := s.callbacks.OnToolCall(req)
			return cogito.ToolCallDecision{Approved: resp.Approved, Adjustment: resp.Adjustment}
		}
	}

	s.grantsMu.Lock()
	granted := turn.allowAll || s.allowedTools[req.Name]
	if req.Name == "bash" {
		if p, ok := BashGrantPrefix(req.Arguments); ok {
			granted = granted || s.allowedBashPrefixes[p]
		}
	}
	s.grantsMu.Unlock()
	if s.autoApprove.Load() || granted {
		return cogito.ToolCallDecision{Approved: true}
	}
	// In the default prompt mode, auto-approve calls that only observe state.
	// Not applied in allowlist (explicitly restrictive), strict (prompt for
	// everything), or auto (already approved above). Hooks above still win.
	// classify mode is prompt mode with a classifier in front of the prompt.
	mode := s.currentApprovalMode().OrDefault()
	if (mode == types.ApprovalPrompt || mode == types.ApprovalClassify) &&
		s.isReadOnly(req) {
		return cogito.ToolCallDecision{Approved: true}
	}
	// The classifier can only spare the user a prompt: a call it does not
	// approve, or cannot judge, is asked about as usual, with its verdict.
	if st := s.classifier(); mode == types.ApprovalClassify && st != nil {
		v := st.approver.Judge(s.ctx, req)
		if v.Approved {
			if s.callbacks.OnAutoApproved != nil {
				s.callbacks.OnAutoApproved(req, v)
			}
			return cogito.ToolCallDecision{Approved: true}
		}
		req.Verdict = v.String()
	}
	if s.callbacks.OnToolCall == nil {
		return cogito.ToolCallDecision{Approved: true}
	}
	resp := s.callbacks.OnToolCall(req)
	if req.FromRunCode {
		// Nested approvals cannot mint grants for subsequent operations.
		return cogito.ToolCallDecision{Approved: resp.Approved, Adjustment: resp.Adjustment}
	}
	s.grantsMu.Lock()
	defer s.grantsMu.Unlock()
	// An approval of the script cannot authorize its nested calls.
	if resp.Approved && resp.AllowAllTurn && !(s.runCode && s.toolEnabled("run_code") && req.Name == "run_code") {
		turn.allowAll = true
	}
	if resp.Approved && resp.AlwaysAllow {
		switch {
		case resp.AlwaysPrefix == "":
			if s.allowedTools == nil {
				s.allowedTools = make(map[string]bool)
			}
			s.allowedTools[req.Name] = true
		case req.Name == "bash":
			// Mint a prefix grant only when the approved request itself
			// derives that prefix — the response string is presentation-only
			// and cannot widen the grant. A non-bash request or a mismatched
			// prefix mints nothing at all: the call stays approved, but we
			// deliberately do not fall back to a whole-tool grant the user
			// never saw offered.
			if p, ok := BashGrantPrefix(req.Arguments); ok && p == resp.AlwaysPrefix {
				if s.allowedBashPrefixes == nil {
					s.allowedBashPrefixes = make(map[string]bool)
				}
				s.allowedBashPrefixes[p] = true
			}
		}
	}
	return cogito.ToolCallDecision{Approved: resp.Approved, Adjustment: resp.Adjustment}
}

func (s *Session) isExternalResultTool(name string) bool {
	if strings.HasPrefix(name, "web_") || strings.HasPrefix(name, "browser_") {
		return true
	}
	s.provenanceMu.Lock()
	defer s.provenanceMu.Unlock()
	return s.externalToolNames[name]
}

func (s *Session) recordExternalResult(name, result string) {
	if s.provenanceClassifier == nil || !s.isExternalResultTool(name) || strings.TrimSpace(result) == "" {
		return
	}
	e := provenance.NewExternal(s.ctx, "", "tool-result", name, result, s.provenanceClassifier)
	s.recordExternalEnvelope(e)
}

func (s *Session) recordExternalEnvelope(e provenance.Envelope) {
	s.provenanceMu.Lock()
	if s.externalSources == nil {
		s.externalSources = make(map[string]provenance.Envelope)
	}
	s.externalSources[e.ID] = e
	s.provenanceMu.Unlock()
}

func (s *Session) activeExternalSourceIDs() []string {
	s.provenanceMu.Lock()
	defer s.provenanceMu.Unlock()
	ids := make([]string, 0, len(s.externalSources))
	for id := range s.externalSources {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// ToolCallDenied reports whether the given tool call would be denied (used to
// verify PreToolUse hook gating end-to-end). It snapshots the current turn at
// entry (or a pre-turn scope before the first SendMessage). AgentID is attribution,
// not a turn selector. Concurrent calls are safe; callbacks may run concurrently.
// Execution callbacks instead retain their spawning turn, including detached agents.
func (s *Session) ToolCallDenied(req ToolCallRequest) bool {
	return !s.decideToolCall(req).Approved
}

// AgentManager exposes the sub-agent registry so the UI can list and detach agents.
func (s *Session) AgentManager() *cogito.AgentManager {
	return s.agentManager
}

// KillAgent cancels a running sub-agent by id (its context is cancelled, which
// stops the agent and any LLM call it has in flight). Returns false when the id
// is unknown. Safe to call on an already-finished agent.
func (s *Session) KillAgent(id string) bool {
	if s.agentManager == nil {
		return false
	}
	a, ok := s.agentManager.Get(id)
	if !ok {
		return false
	}
	if a.Cancel != nil {
		a.Cancel()
	}
	return true
}

// ErrAgentFinished is returned by SendToAgent for a sub-agent that is no
// longer running. The main agent can still resume it (send_agent_message).
var ErrAgentFinished = errors.New("the sub-agent has finished")

var (
	errSessionInterrupted = errors.New("session turn interrupted")
	errSessionClosed      = errors.New("session closed")
)

// SendToAgent sends the user's message to a running sub-agent, which reads it
// at its next step, and records it in the agent's log. It never blocks: it
// fails for an unknown or finished agent (ErrAgentFinished) and for one that
// has not yet read the messages already sent to it.
func (s *Session) SendToAgent(id, message string) error {
	message = strings.TrimSpace(message)
	if message == "" {
		return errors.New("the message is empty")
	}
	if s.agentManager == nil {
		return fmt.Errorf("no sub-agent %s", id)
	}
	// The sub-agent's "user" is the agent that spawned it, so the message
	// says who it is from.
	err := s.agentManager.Inject(id, "Message from the user, sent while you work:\n\n"+message)
	switch {
	case errors.Is(err, cogito.ErrAgentNotRunning):
		return ErrAgentFinished
	case errors.Is(err, cogito.ErrInjectQueueFull):
		return errors.New("the sub-agent has not read your previous messages yet")
	case err != nil:
		return err
	}
	if s.agentLogs != nil {
		s.agentLogs.append(id, "› you: "+message)
	}
	return nil
}

// StopAgents cancels every sub-agent, running or detached. Cancelling one that
// already finished does nothing.
//
// It is for quitting. Detached sub-agents run on a context that a turn's
// cancel does not reach, so without it they stopped only when the process
// exited, mid-call.
func (s *Session) StopAgents() {
	if s.agentManager == nil {
		return
	}
	for _, a := range s.agentManager.List() {
		if a.Cancel != nil {
			a.Cancel()
		}
	}
}

// emitAgentEvent maps a cogito sub-agent state into a chat.AgentEvent and
// forwards it to the registered OnAgentEvent callback (if any). It is shared by
// the spawn (Status=running) and completion callbacks so the mapping lives in
// one place. s.callbacks.OnAgentEvent is set once in NewSession and never
// reassigned, so reading it from cogito's spawn goroutines is safe.
func (s *Session) emitAgentEvent(a *cogito.AgentState) {
	s.emitAgentEventTo(a, s.callbacks.OnAgentEvent)
}

func (s *Session) emitAgentEventTo(a *cogito.AgentState, emit func(AgentEvent)) {
	s.background.childActivity(a.ID, a.Status == cogito.AgentStatusRunning, a.Background)
	ev := AgentEvent{
		ID:         a.ID,
		Type:       a.Type,
		Task:       a.Task,
		Status:     AgentStatus(a.Status),
		Background: a.Background,
		Result:     a.Result,
		Err:        a.Error,
	}
	switch ev.Status {
	case AgentStatusRunning:
		s.agentMu.Lock()
		if s.agentStart == nil {
			s.agentStart = make(map[string]time.Time)
		}
		s.agentStart[a.ID] = time.Now()
		s.agentMu.Unlock()
		if s.agentLogs != nil {
			s.agentLogs.started(a.ID, time.Now())
		}
		s.titleAgent(a.ID, a.Task)
	case AgentStatusCompleted, AgentStatusFailed:
		if s.agentLogs != nil {
			s.agentLogs.forget(a.ID)
		}
		var au cogito.LLMUsage
		ev.ToolCount, au = agentUsageFull(a)
		ev.TotalTokens = au.TotalTokens
		ev.OutputTokens = au.CompletionTokens
		// Sub-agent tokens are spent on the same bill as the main loop, so the
		// session total owns them too.
		//
		// Counting here rather than in the main loop is what makes this correct
		// exactly once: cogito hands sub-agents the UNWRAPPED parent LLM (see
		// prepareAgentTools, which captures agentLLM before ExecuteTools wraps
		// it in a counting LLM), so a sub-agent's spend never lands in the
		// parent run's CumulativeUsage that SendMessage adds. Without this the
		// tokens are invisible; adding it in both places would double them.
		//
		// The failed branch is counted deliberately, but today it contributes
		// exactly zero, and this is the one place that is easy to misread:
		// cogito assigns agent.Fragment only on the success branch and drops
		// the fragment on error, so for a real failure agentUsageFull reads
		// through a nil fragment and returns an empty LLMUsage (which is why
		// its doc says a failed agent never gets one). The call stays because
		// the intent is honest — tokens burned before a failure were still
		// billed — and it starts reporting the moment cogito preserves a failed
		// agent's fragment, with no change needed here. Until then a failed
		// sub-agent's spend is under-reported, which is the safe direction for
		// a figure a benchmark harness reads: too low never invents spend.
		s.addUsage(au)
		s.agentMu.Lock()
		if start, ok := s.agentStart[a.ID]; ok {
			ev.Elapsed = time.Since(start)
			delete(s.agentStart, a.ID)
		}
		s.agentMu.Unlock()
	}
	if emit != nil {
		emit(ev)
	}
	if s.hooks != nil {
		s.hooks.Fire(s.ctx, hooks.EventAgentEvent, string(a.Status), map[string]any{
			"event":  "AgentEvent",
			"id":     a.ID,
			"type":   a.Type,
			"status": string(a.Status),
		})
	}
}

// agentUsageFull extracts a finished sub-agent's executed-tool count and full
// cumulative token usage. Safe against a nil agent, fragment or status — a
// failed agent never gets a fragment.
//
// The full LLMUsage (not just the total) exists because the session counter
// tracks prompt and completion tokens separately: folding a sub-agent in with
// only its total would leave the two component figures silently short of it.
func agentUsageFull(a *cogito.AgentState) (toolCount int, usage cogito.LLMUsage) {
	if a == nil || a.Fragment == nil || a.Fragment.Status == nil {
		return 0, cogito.LLMUsage{}
	}
	return len(a.Fragment.Status.ToolsCalled), a.Fragment.Status.CumulativeUsage
}

func (s *Session) ClearHistory() {
	s.historyMu.Lock()
	s.messages = []openai.ChatCompletionMessage{}
	s.fragment = cogito.NewEmptyFragment()
	s.historyMu.Unlock()
}

// ExportHistory returns a copy of the display copy: the user and assistant
// text of the whole conversation, with a notice where each compaction ran
// (see compactedDisplay). Compaction never removes from it, so it is the full
// transcript a resume shows. It is NOT the model context: it has no tool calls
// and no compaction summary. Persist ExportContext beside it and feed the two
// back via types.Config.InitialHistory and InitialContext to resume without
// loss.
//
// The returned slice is a copy, so mutating it (or its serialization) never
// touches the live session. It has no system prompt: s.messages only ever
// records user/assistant turns. Safe to call from another goroutine while a
// turn is running; it takes the same lock SendMessage holds while appending.
func (s *Session) ExportHistory() []openai.ChatCompletionMessage {
	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	return slices.Clone(s.messages)
}

// ExportContext returns a copy of the model context: the messages the next
// turn sends, which after a compaction start with its summary, with every
// tool call and result. System messages are left out: the system prompt is
// regenerated per model and locale and added again on the next turn (see
// ensureSystemPrompt), so a stored copy would only go stale. Feed the result
// back via types.Config.InitialContext.
func (s *Session) ExportContext() []openai.ChatCompletionMessage {
	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	out := make([]openai.ChatCompletionMessage, 0, len(s.fragment.Messages))
	for _, m := range s.fragment.Messages {
		if m.Role != openai.ChatMessageRoleSystem {
			out = append(out, m)
		}
	}
	return out
}

// ExportArtifacts returns a copy of the artifact:// store: spilled tool output
// and the full text each compaction summarized. The model context refers to
// them by URI, so a resume restores them via types.Config.InitialArtifacts.
func (s *Session) ExportArtifacts() []types.Artifact {
	items := s.artifacts.Snapshot()
	out := make([]types.Artifact, len(items))
	for i, a := range items {
		out[i] = types.Artifact{ID: a.ID, Tool: a.Tool, Created: a.CreatedAt, Content: a.Content}
	}
	return out
}

// ExportPruning returns a copy of which tool results the requests stubbed
// (pruneMessages) or shortened (progressivePrune), and the pressure band of
// the last request. A resume restores it via types.Config.InitialPruning.
// Without it the first resumed request starts pruning from nothing: it
// measures every stubbed result in full, so the context looks near the
// threshold, and the sweep stubs results the model was still using.
func (s *Session) ExportPruning() types.PruningState {
	s.prunedMu.Lock()
	defer s.prunedMu.Unlock()
	st := types.PruningState{CompressBand: s.compressBand}
	if len(s.prunedIDs) > 0 {
		st.Pruned = maps.Clone(s.prunedIDs)
	}
	if len(s.compressed) > 0 {
		st.Compressed = make(map[string]types.CompressedResult, len(s.compressed))
		for id, c := range s.compressed {
			st.Compressed[id] = types.CompressedResult{Level: int(c.level), Content: c.content}
		}
	}
	return st
}

// restorePruning installs a state ExportPruning returned.
func (s *Session) restorePruning(st types.PruningState) {
	s.prunedMu.Lock()
	defer s.prunedMu.Unlock()
	if len(st.Pruned) > 0 {
		s.prunedIDs = maps.Clone(st.Pruned)
	}
	if len(st.Compressed) > 0 {
		s.compressed = make(map[string]compressedResult, len(st.Compressed))
		for id, c := range st.Compressed {
			s.compressed[id] = compressedResult{level: CompressionLevel(c.Level), content: c.Content}
		}
	}
	s.compressBand = st.CompressBand
}

func fromTypesArtifacts(items []types.Artifact) []wizmcp.Artifact {
	out := make([]wizmcp.Artifact, len(items))
	for i, a := range items {
		out[i] = wizmcp.Artifact{ID: a.ID, Tool: a.Tool, CreatedAt: a.Created, Content: a.Content}
	}
	return out
}

// Session goal mutations and their supervisor transitions share runMu so an
// older transition cannot overwrite a newer lifecycle. Lock order is historyMu
// (when needed), runMu, then backgroundState.mu. Supervisor lifecycle methods
// never acquire session locks or invoke host callbacks; timer Stop does not wait
// for a timer callback. Host callbacks must run after releasing these locks.
//
// SetGoal sets (or replaces) the active session goal. While a goal is set, a
// turn re-runs until the model calls goal_done or the user interrupts. Call
// between turns, not during a live run: the goal_done tool is wired at the
// start of a turn, so arming a goal mid-run would not expose goal_done.
func (s *Session) SetGoal(goal string) {
	s.runMu.Lock()
	s.goal = goal
	s.goalPaused = false
	s.goalReprompts.timestamps = nil
	s.goalSerial++
	serial := s.goalSerial
	if s.goalSupervisor != nil {
		s.goalSupervisor.goalSet(serial)
	}
	s.runMu.Unlock()
}

// Goal returns the session goal, or "" if none. A paused goal is still
// returned; see GoalPaused.
func (s *Session) Goal() string {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	return s.goal
}

// ClearGoal removes the session goal, paused or not.
func (s *Session) ClearGoal() {
	s.runMu.Lock()
	s.goal = ""
	s.goalPaused = false
	s.goalReprompts.timestamps = nil
	if s.goalSupervisor != nil {
		s.goalSupervisor.goalClear()
	}
	s.runMu.Unlock()
}

// PauseGoal stops pursuing the goal but keeps its text. Turns run as if no
// goal were set until ResumeGoal. It does nothing when there is no goal.
func (s *Session) PauseGoal() {
	s.runMu.Lock()
	s.goalPaused = s.goal != ""
	paused := s.goalPaused
	if paused && s.goalSupervisor != nil {
		s.goalSupervisor.goalPause()
	}
	s.runMu.Unlock()
}

// ResumeGoal pursues a paused goal again from the next turn. It reports
// whether there was a paused goal to resume.
func (s *Session) ResumeGoal() bool {
	s.runMu.Lock()
	if s.goal == "" || !s.goalPaused {
		s.runMu.Unlock()
		return false
	}
	s.goalPaused = false
	s.goalReprompts.timestamps = nil
	serial := s.goalSerial
	if s.goalSupervisor != nil {
		s.goalSupervisor.goalSet(serial)
	}
	s.runMu.Unlock()
	return true
}

// GoalPaused reports whether the goal is paused.
func (s *Session) GoalPaused() bool {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	return s.goalPaused
}

// activeGoalLocked returns the goal a turn pursues: "" when there is none or
// it is paused. The caller holds runMu.
func (s *Session) activeGoalLocked() string {
	if s.goalPaused {
		return ""
	}
	return s.goal
}

// activeGoal is activeGoalLocked for callers that do not hold runMu.
func (s *Session) activeGoal() string {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	return s.activeGoalLocked()
}

// TodoList returns the session's ephemeral todo list (may be nil if the session
// was constructed without one, though in practice it is always set).
func (s *Session) TodoList() *TodoList {
	return s.todoList
}

// beginTurn starts a per-turn cancellable context derived from the session
// context and stores its cancel func so Interrupt can cancel just this turn.
func (s *Session) beginTurn() context.Context {
	s.turnMu.Lock()
	defer s.turnMu.Unlock()
	ctx, cancel := context.WithCancel(s.ctx)
	s.turnCancel = cancel
	return ctx
}

// endTurn releases the current turn context.
func (s *Session) endTurn() {
	if s.background != nil {
		s.background.setRoot(false, false, false)
	}
	s.turnMu.Lock()
	defer s.turnMu.Unlock()
	if s.turnCancel != nil {
		s.turnCancel()
		s.turnCancel = nil
	}
}

// Interrupt cancels the in-flight turn (and any sub-agents spawned within it),
// leaving the session alive. Safe to call when no turn is running.
func (s *Session) Interrupt() {
	s.turnMu.Lock()
	defer s.turnMu.Unlock()
	if s.turnCancel != nil {
		if s.background != nil {
			s.background.interrupt()
		}
		s.turnCancel()
	}
}

// UseArtifactStore makes the session use st, the store the tool servers were
// started with (mcp.StartTransports), instead of its own. Without it the two
// stores are separate: compaction saves the summarized conversation where
// read and search_artifacts never look, both number from artifact://1, and a
// recorded session keeps only half of what its context refers to.
//
// A resumed session moves the artifacts it was seeded with (InitialArtifacts)
// into st, replacing whatever the previous session in this process left
// there. A new session leaves st as it is. Call it before the first turn.
func (s *Session) UseArtifactStore(st *wizmcp.ArtifactStore) {
	if st == nil || st == s.artifacts {
		return
	}
	if s.resumed {
		st.Replace(s.artifacts.Snapshot())
	}
	if s.ownsArtifacts {
		_ = s.artifacts.Close()
	}
	s.ownsArtifacts = false
	s.artifacts = st
}

// SetShellJobs wires the shared shell-job registry into the session so the
// pending-work predicate keeps a run parked while a backgrounded shell command
// is still running, and so finished shell jobs inject a completion notice into
// the live run. Registers the completion hook. Call once at setup.
func (s *Session) SetShellJobs(jobs *wizmcp.ShellJobs) {
	s.shellEventsMu.Lock()
	defer s.shellEventsMu.Unlock()
	if s.shellEventsDone {
		return
	}
	// A ShellJobs observer is a Session-lifetime binding. Ignore nil after a
	// registry is attached rather than disabling the registry's one observer
	// slot, which cannot be re-registered safely.
	if jobs == nil {
		return
	}
	if s.shellJobs == jobs && s.stopShellEvents != nil {
		return
	}
	if s.stopShellEvents != nil {
		s.stopShellEvents()
		s.stopShellEvents = nil
	}
	s.shellJobs = jobs
	if s.background == nil {
		s.background = newBackgroundState()
	}
	s.stopShellEvents = jobs.ObserveLifecycle(func(event wizmcp.ShellJobLifecycleEvent) {
		if !event.Job.Backgrounded {
			return
		}
		id := event.Job.ID
		if event.Kind == wizmcp.ShellJobLifecycleStart {
			if s.background.startBackground(backgroundShell, id) && s.goalSupervisor != nil {
				s.goalSupervisor.backgroundEvent()
			}
			return
		}
		publisher := "shell:" + id
		if !s.background.beginPublisher(publisher) {
			return
		}
		defer s.background.endPublisher(publisher)
		notice := "shell job " + id + " " + string(event.Kind)
		if so, se, ok := jobs.Output(id); ok {
			if tail := jobTail(so + se); tail != "" {
				notice += ":\n" + tail
			}
		}
		s.background.completeBackground(backgroundShell, id, notice, event.Kind == wizmcp.ShellJobLifecycleSuccess)
		if s.goalSupervisor != nil {
			s.goalSupervisor.backgroundEvent()
		}
		// Wake the live root. Durable model delivery is owned by the ledger.
		s.Inject(notice)
	})
}

// maxPendingNotices caps the notices kept for the next turn. A burst of jobs
// finishing while the user is away must not flood the next prompt; the newest
// notices are the ones kept.
const maxPendingNotices = 16

const agentCompletionMessageName = "cogito_agent_completion"

// deliverNotice injects a background-job notice into the live run, or keeps
// it for the next turn when no run is live.
//
// Without the second half a job that finished after an interrupt ended the
// run, or between turns, reached the model never: Inject had no run to
// deliver to and dropped it.
func (s *Session) deliverNotice(notice string) {
	if s.Inject(notice) {
		return
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	s.pendingNotices = append(s.pendingNotices, notice)
	if n := len(s.pendingNotices); n > maxPendingNotices {
		s.pendingNotices = slices.Clone(s.pendingNotices[n-maxPendingNotices:])
	}
}

// takePendingNotices returns and clears the notices kept for the next turn.
func (s *Session) takePendingNotices() []string {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	out := s.pendingNotices
	s.pendingNotices = nil
	return out
}

// restorePendingNotices puts notices back ahead of any that arrived since, for
// a turn that failed before the model saw them.
func (s *Session) restorePendingNotices(notices []string) {
	if len(notices) == 0 {
		return
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	s.pendingNotices = append(slices.Clone(notices), s.pendingNotices...)
}

// pendingNoticesMessage renders kept non-durable notices as the one message
// that goes before the user's message in the next turn. Background agent and
// shell completions use backgroundState instead and are never capped here.
func pendingNoticesMessage(notices []string) string {
	return "Background jobs finished while no turn was running:\n\n" + strings.Join(notices, "\n\n")
}

// durableNoticesMessage renders one request-local user message. The source and
// stable identity are explicit so mixed agent/shell completions remain
// attributable after they have been combined at a request boundary.
func durableNoticesMessage(notices []sequencedNotice) string {
	var b strings.Builder
	b.WriteString("Background work completed since the previous model request:\n")
	for _, notice := range notices {
		source := "unknown"
		switch notice.source {
		case backgroundAgent:
			source = "agent"
		case backgroundShell:
			source = "shell"
		}
		fmt.Fprintf(&b, "\n- sequence=%d source=%s id=%s\n%s\n", notice.sequence, source, notice.identity, notice.content)
	}
	return strings.TrimSpace(b.String())
}

// filterLegacyAgentCompletions removes Cogito's completion injection from the
// wire context. It remains useful as a wake-up for a parked loop, but the
// durable background ledger is the sole source of completion content.
func filterLegacyAgentCompletions(messages []openai.ChatCompletionMessage) []openai.ChatCompletionMessage {
	out := make([]openai.ChatCompletionMessage, 0, len(messages))
	for _, message := range messages {
		if message.Name != agentCompletionMessageName {
			out = append(out, message)
		}
	}
	return out
}

// noticeDeliveryLLM reserves durable notices at the last possible request
// boundary. This keeps retries and multi-step tool turns from depending on
// SendMessage recursion: each immutable request receives exactly the notices
// queued when that request is handed to the provider.
type noticeDeliveryLLM struct {
	cogito.LLM
	background *backgroundState
}

type noticeDeliveryStreamingLLM struct {
	*noticeDeliveryLLM
	stream cogito.StreamingLLM
}

func withNoticeDelivery(llm cogito.LLM, background *backgroundState) cogito.LLM {
	base := &noticeDeliveryLLM{LLM: llm, background: background}
	if stream, ok := llm.(cogito.StreamingLLM); ok {
		return &noticeDeliveryStreamingLLM{noticeDeliveryLLM: base, stream: stream}
	}
	return base
}

func (l *noticeDeliveryLLM) includeMessages(messages []openai.ChatCompletionMessage) ([]openai.ChatCompletionMessage, uint64) {
	if l.background == nil {
		return messages, 0
	}
	reservation, notices, observed := l.background.reserveNoticesForRoot(0)
	if len(notices) == 0 {
		l.background.markRootObserved(observed)
		return slices.Clip(messages), 0
	}
	// Clip before append so the request handed down owns an immutable slice and
	// cannot overwrite Cogito's fragment backing array.
	messages = append(slices.Clip(messages), openai.ChatCompletionMessage{
		Role:    openai.ChatMessageRoleUser,
		Content: durableNoticesMessage(notices),
	})
	l.background.markRootObserved(observed)
	return messages, reservation
}

func (l *noticeDeliveryLLM) finish(reservation uint64, err error) {
	if reservation == 0 {
		return
	}
	if err != nil {
		l.background.rollbackNotices(reservation)
		return
	}
	l.background.consumeNotices(reservation)
}

func (l *noticeDeliveryLLM) Ask(ctx context.Context, fragment cogito.Fragment) (cogito.Fragment, error) {
	var reservation uint64
	fragment.Messages, reservation = l.includeMessages(fragment.Messages)
	out, err := l.LLM.Ask(ctx, fragment)
	l.finish(reservation, err)
	return out, err
}

func (l *noticeDeliveryLLM) CreateChatCompletion(ctx context.Context, request openai.ChatCompletionRequest) (cogito.LLMReply, cogito.LLMUsage, error) {
	var reservation uint64
	request.Messages, reservation = l.includeMessages(request.Messages)
	reply, usage, err := l.LLM.CreateChatCompletion(ctx, request)
	l.finish(reservation, err)
	return reply, usage, err
}

func (l *noticeDeliveryStreamingLLM) CreateChatCompletionStream(ctx context.Context, request openai.ChatCompletionRequest) (<-chan cogito.StreamEvent, error) {
	var reservation uint64
	request.Messages, reservation = l.includeMessages(request.Messages)
	events, err := l.stream.CreateChatCompletionStream(ctx, request)
	if err != nil {
		l.finish(reservation, err)
		return nil, err
	}
	if reservation == 0 {
		return events, nil
	}
	out := make(chan cogito.StreamEvent)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				l.background.rollbackNotices(reservation)
				return
			case event, ok := <-events:
				if !ok {
					l.background.rollbackNotices(reservation)
					return
				}
				select {
				case out <- event:
				case <-ctx.Done():
					l.background.rollbackNotices(reservation)
					return
				}
				switch event.Type {
				case cogito.StreamEventDone:
					l.background.consumeNotices(reservation)
					return
				case cogito.StreamEventError:
					l.background.rollbackNotices(reservation)
					return
				}
			}
		}
	}()
	return out, nil
}

// InjectUser delivers a user-typed follow-up into the live run (see Inject),
// and additionally tracks it: if the run returns before consuming it (the
// model never saw it), the text is reported by TakeUndelivered so the caller
// can re-dispatch it as a fresh turn instead of losing it to the end-of-run
// drain. System notices (shell-job completions, wake-ups) keep using Inject —
// re-running a stale notice as a fresh turn would re-trigger finished work.
func (s *Session) InjectUser(msg string) bool {
	return s.InjectWithDelivery(msg, InputHuman)
}

// TakeUndelivered returns (and clears) user-typed follow-ups that were
// injected into a run that ended before consuming them. Call after a run
// returns to re-dispatch them with InputAccepted, without accepting them again.
func (s *Session) TakeUndelivered() []string {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	out := s.undelivered
	s.undelivered = nil
	return out
}

// Inject delivers msg into the live run's message-injection channel, waking a
// parked loop so the assistant continues in the SAME run. Non-blocking: returns
// false when there is no live run, the channel is full, or msg is empty. Used
// for mid-run user follow-ups, shell-job completions, and scheduled wake-ups.
func (s *Session) Inject(msg string) bool {
	return s.InjectWithDelivery(msg, InputAutomatic)
}

// InjectWithDelivery atomically accepts and tracks a successful injection under
// runMu, the same boundary used by the stop gate and end-of-run drain. Failed
// injections never accept input. InputAccepted retains human undelivered
// ownership without resetting again; InputAutomatic has neither effect.
func (s *Session) InjectWithDelivery(msg string, delivery InputDelivery) bool {
	if strings.TrimSpace(msg) == "" {
		return false
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if !s.runLive {
		return false
	}
	tracked := delivery == InputHuman || delivery == InputAccepted
	message := openai.ChatCompletionMessage{Role: "user", Content: msg}
	if tracked {
		// Cogito copies only Role and Content into the model fragment at each
		// injection receive site. Name carries a private delivery identity, as
		// it already does for agent-completion wakeups, without changing the
		// model-visible message. Channel value copies preserve it even when a
		// consumer removes an identical payload before this send returns.
		s.injectionID++
		message.Name = fmt.Sprintf("nib_human_injection_%d", s.injectionID)
	}
	select {
	case s.inject <- message:
		if tracked {
			if s.userInjected == nil {
				s.userInjected = make(map[string]struct{})
			}
			s.userInjected[message.Name] = struct{}{}
		}
		if delivery == InputHuman {
			// Already holding runMu: this is AcceptHumanMessage's reset,
			// committed with delivery so a concurrent stop gate cannot lose it.
			s.goalReprompts.timestamps = nil
		}
		return true
	default:
		return false
	}
}

// RunLive reports whether a run is currently in flight (between SendMessage
// start and return), including while it is parked. The TUI uses this as the
// authoritative signal for whether a typed message should be queued into the
// live run or start a new turn, rather than its own loading/parked UI flags
// which can briefly desync across park/resume events.
func (s *Session) RunLive() bool {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	return s.runLive
}

// jobTail returns the trailing portion of a job's output for an injection
// notice, trimmed and capped.
func jobTail(s string) string {
	const limit = 600
	s = strings.TrimSpace(s)
	if len(s) > limit {
		s = "…" + s[len(s)-limit:]
	}
	return s
}

// agentToolNames are Cogito's built-in agent tools, selected and counted by name.
var agentToolNames = [...]string{"spawn_agent", "check_agent", "get_agent_result", "send_agent_message"}

// toolEnabled reports whether a built-in tool is exposed to the model. With an
// empty BuiltinTools allowlist (the default) every tool is exposed; otherwise only the
// named ones. Approval gating is separate (see allowedTools).
func (s *Session) toolEnabled(name string) bool {
	if s.hostNames[name] {
		return false // the host serves a tool of this name: it replaces the built-in
	}
	return len(s.toolAllow) == 0 || s.toolAllow[name]
}

// mcpToolFilter returns the filter cogito uses to gate MCP-sourced tool calls.
// Tools from a user-configured MCP server (s.cfgClients) always pass — the
// allowlist restricts nib's own built-in and self-config tools, never a
// server the user explicitly added. Everything else falls back to toolEnabled.
//
// This MUST be rebuilt fresh on every call (it already is — called once per
// SendMessage). Never cache/memoize the returned closure or the cfgSessions map
// across turns: ReconcileMCPServers Close()s and replaces session pointers on
// reconnect/reconfigure, so a cached map would hold stale pointers, fail the
// identity check for the new sessions, and silently fall back to toolEnabled —
// reintroducing exactly the bug this method fixes.
func (s *Session) mcpToolFilter() func(*mcp.ClientSession, string) bool {
	cfgSessions := make(map[*mcp.ClientSession]bool, len(s.cfgClients))
	for _, sess := range s.cfgClients {
		cfgSessions[sess] = true
	}
	return func(sess *mcp.ClientSession, name string) bool {
		if s.artifactClient != nil && sess == s.artifactClient {
			return true // it lists only what this session offers
		}
		s.noteArtifactToolOwner(sess, name)
		if s.hostClients[sess] {
			return true
		}
		if cfgSessions[sess] {
			s.provenanceMu.Lock()
			if s.externalToolNames == nil {
				s.externalToolNames = make(map[string]bool)
			}
			s.externalToolNames[name] = true
			s.provenanceMu.Unlock()
			return true
		}
		// search_artifacts is only useful when the artifact store has content.
		if name == "search_artifacts" {
			return s.toolEnabled(name) && s.artifacts != nil && s.artifacts.Count() > 0
		}
		return s.toolEnabled(name)
	}
}

// fragmentTokens is the byte/4 estimate of the conversation, read under the
// history lock.
func (s *Session) fragmentTokens() int {
	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	return estimateTokens(s.fragment.Messages)
}

// schemaFloorBlocks reports whether the fixed prompt overhead (tool schemas
// and system prompt, see SchemaBudget) leaves no room for the smallest request
// that could succeed: room tokens on top of the floor within limit. When it
// does not, compacting the conversation cannot help, and destroys history
// that was never the problem.
//
// A measured floor is trusted as is. An estimate (no request sent yet) may
// undercount, so it blocks only when it alone is over limit. An unknown limit
// never blocks.
func (s *Session) schemaFloorBlocks(limit, room int) (SchemaBudget, bool) {
	sb := s.SchemaBudget()
	if limit <= 0 {
		return sb, false
	}
	if !sb.Measured {
		return sb, sb.Floor > limit
	}
	return sb, sb.Floor+room > limit
}

// autoCompactBlocked reports whether auto-compaction (end of turn or mid-turn)
// must be skipped because the floor plus lastUser tokens is over the context
// budget: the request would stay over the trigger whatever is summarized.
func (s *Session) autoCompactBlocked(lastUser int) bool {
	budget := ContextBudget(s.compactionConfig(), s.contextWindow())
	sb, blocked := s.schemaFloorBlocks(budget, lastUser)
	if blocked {
		xlog.Warn("auto-compaction skipped: the tool schemas and system prompt alone exceed the context budget",
			"schema_tokens", sb.Floor, "budget", budget)
	}
	return blocked
}

// lastUserTokens is the byte/4 size of the last user message in msgs.
func lastUserTokens(msgs []openai.ChatCompletionMessage) int {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return estimateTokens(msgs[i : i+1])
		}
	}
	return 0
}

// noticesText is the message pendingNoticesMessage made for notices, or ""
// when there were none.
func noticesText(notices []string) string {
	if len(notices) == 0 {
		return ""
	}
	return pendingNoticesMessage(notices)
}

// dropFailedTurn removes a failed turn's own messages from msgs, a history
// that overflow recovery compacted during the turn, and keeps the compaction.
//
// The turn's messages start at its user message (and the notices message
// just before it, which the caller hands back to the pending list). When the
// user message is still in msgs, everything from it on goes. When it is not,
// the compaction's summary covers it, and every message after the summary
// (the first non-system message) is the turn's own: the kept tail is a suffix
// of the history, and the user message came before all of it. System messages
// are kept wherever they are, since ensureSystemPrompt may have appended the
// prompt after the tail.
//
// It reports false when the result would break the tool pairing; the caller
// then falls back to the pre-turn history.
func dropFailedTurn(msgs []openai.ChatCompletionMessage, user openai.ChatCompletionMessage, notices string) ([]openai.ChatCompletionMessage, bool) {
	cut := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Role == user.Role && m.Content == user.Content && len(m.MultiContent) == len(user.MultiContent) {
			cut = i
			break
		}
	}
	if cut >= 0 {
		if notices != "" && cut > 0 && msgs[cut-1].Role == "user" && msgs[cut-1].Content == notices {
			cut--
		}
	} else {
		cut = len(msgs)
		for i, m := range msgs {
			if m.Role != "system" {
				cut = i + 1
				break
			}
		}
	}
	kept := append([]openai.ChatCompletionMessage(nil), msgs[:cut]...)
	for _, m := range msgs[cut:] {
		if m.Role == "system" {
			kept = append(kept, m)
		}
	}
	if len(kept) == 0 || validateToolPairing(kept) != nil {
		return nil, false
	}
	return kept, true
}

// dropFailedDisplay removes a failed turn's user message, and anything after
// it, from the display copy, as the pre-turn rollback does.
func dropFailedDisplay(msgs []openai.ChatCompletionMessage, text string) []openai.ChatCompletionMessage {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" && msgs[i].Content == text {
			return msgs[:i]
		}
	}
	return msgs
}

const (
	// windowExhaustedShare: a truncated tool call whose prompt plus completion
	// reached this share of the window stopped at the window, not the cap
	// (llama.cpp and LocalAI stop at n_ctx with finish_reason=length).
	windowExhaustedShare = 0.95
	// compactableShare: a prompt at least this share of the window is large
	// enough that compaction can make room for the call.
	compactableShare = 0.25
)

// truncationCause decides what a tool call cut by finish_reason=length means.
// The window was exhausted when prompt + completion reached
// windowExhaustedShare of it, or when clampOutputTokens lowered the request's
// max_tokens below the cap (clamped). Otherwise the cap was reached with room
// left: truncCap, which no retry fixes. When exhausted, the cause is the
// reasoning if it took most of the reply, else the call; compact reports
// whether the prompt is large enough for compaction to make room.
func (s *Session) truncationCause(te *cogito.ToolArgumentsTruncatedError, clamped bool) (cause truncationCause, compact bool) {
	window := s.contextWindow()
	used := te.PromptTokens + te.CompletionTokens
	exhausted := clamped || (window > 0 && used > 0 && float64(used) >= windowExhaustedShare*float64(window))
	if !exhausted {
		return truncCap, false
	}
	cause = truncToolCall
	if te.ReasoningBytes > 2*te.ArgumentsBytes {
		cause = truncReasoning
	}
	prompt := te.PromptTokens
	if prompt <= 0 {
		prompt = s.fragmentTokens()
	}
	return cause, window > 0 && float64(prompt) >= compactableShare*float64(window)
}

// reasoningEffortSetter is a client whose reasoning effort can be changed.
type reasoningEffortSetter interface {
	SetReasoningEffort(effort string)
}

// minUnknownEffort is the lowest effort lowerEffort picks when the catalog
// does not list the efforts a model accepts: most reasoning models accept
// "low", fewer accept "minimal" or "none".
const minUnknownEffort = "low"

// lowerEffort returns the effort one level below effort that the model
// accepts (supported, from the catalog; empty when unknown), or "" when there
// is none.
func lowerEffort(effort string, supported []string) string {
	idx := slices.Index(types.EffortOrder, strings.ToLower(effort))
	if idx <= 0 {
		return ""
	}
	if len(supported) == 0 {
		floor := slices.Index(types.EffortOrder, minUnknownEffort)
		if idx-1 < floor {
			return ""
		}
		return types.EffortOrder[idx-1]
	}
	for i := idx - 1; i >= 0; i-- {
		if slices.ContainsFunc(supported, func(s string) bool { return strings.EqualFold(strings.TrimSpace(s), types.EffortOrder[i]) }) {
			return types.EffortOrder[i]
		}
	}
	return ""
}

// lowerReasoningForTurn lowers llm's reasoning effort by one level the model
// accepts and returns the func that restores it. It does nothing (and returns
// a no-op) when the session sets no effort or the client cannot change it.
func (s *Session) lowerReasoningForTurn(llm cogito.LLM) (restore func()) {
	noop := func() {}
	setter, ok := llm.(reasoningEffortSetter)
	if !ok {
		return noop
	}
	provider := s.resolvedSessionProvider()
	effort := provider.ReasoningEffort
	if effort == "" {
		return noop
	}
	var supported []string
	if m, ok := catalog.Lookup(provider.Provider, provider.Model, provider.BaseURL); ok {
		supported = m.Compat.SupportedReasoningEfforts
	}
	lower := lowerEffort(effort, supported)
	if lower == "" {
		return noop
	}
	xlog.Warn("reasoning filled the context window; lowering the reasoning effort for this turn", "from", effort, "to", lower)
	setter.SetReasoningEffort(lower)
	return func() { setter.SetReasoningEffort(effort) }
}

// overflowTrim is the first step of overflow recovery. It is a variable so a
// test can make it fail and reach the basicCompact fallback.
var overflowTrim = func(s *Session, ctx context.Context) error { return s.iterativeTrim(ctx) }

// buildUserFragment appends the user turn to the fragment, attaching multimodal
// parts. cogito's AddMessage routes image parts into image_url MultiContent and
// audio/video into the fragment's transient PendingNativeParts (send-once).
func buildUserFragment(f cogito.Fragment, text string, parts []ContentPart) cogito.Fragment {
	if len(parts) == 0 {
		return f.AddMessage("user", text)
	}
	mm := make([]cogito.Multimedia, 0, len(parts))
	for _, p := range parts {
		mm = append(mm, p) // ContentPart implements cogito.TypedMultimedia
	}
	return f.AddMessage("user", text, mm...)
}

// toolOptions returns the cogito options that shape the tool schemas a run
// advertises: the MCP sessions and their filter, the built-in tools (each gated
// by the BuiltinTools allowlist via toolEnabled), the media tools, the goal
// tool, the self-config tools, agent spawning, and the sink-state setting
// (cogito appends its own "reply" tool unless it is disabled).
//
// SendMessage and Warm both call this so a priming request advertises exactly
// the tools a real turn advertises. The tool schemas are serialized into the
// prompt by the server's chat template, so any difference here changes the
// cached prefix and silently wastes the prime.
//
// goal is passed in rather than read via s.Goal(): Goal() takes runMu, and Warm
// reads the goal under runMu before releasing it to make the long-running
// Prefill call. Reading it here instead would either re-take a held lock or
// force Warm to hold runMu across the network call, blocking Interrupt.
//
// mainModel is passed in for the same reason plus one of its own: the caller
// snapshots it alongside the LLM client it will run with (see currentLLM), so
// the sub-agents a turn spawns resolve against the same model the turn itself
// is using, even if SetModel lands halfway through.
func (s *Session) toolOptions(turnCtx context.Context, goal, mainModel string) []cogito.Option {
	s.resetSchemaTools()
	opts := []cogito.Option{
		cogito.WithMCPs(s.allClients()...),
		// Disable cogito's sink-state "reply" tool so ExecuteTools is the whole
		// turn: when the LLM stops calling tools it records its text reply as the
		// final answer (read via LastMessage below). This matches cogito's own
		// examples (examples/chat, examples/sub-agents) and avoids a redundant
		// follow-up Ask that returns empty on many models. This also removes a
		// tool from the advertised set, so it belongs here and not with the
		// run-behavior options.
		cogito.DisableSinkState,
		cogito.WithAgentDefinitions(s.agentDefs...),
		cogito.WithAgentLLMFactory(func(model string, temperature float32, metadata map[string]string) cogito.LLM {
			return s.newAgentLLM(mainModel, model, temperature, metadata)
		}),
	}

	// Resolve each Cogito agent tool independently through BuiltinTools. Always
	// pass a non-nil selection: nil means Cogito's legacy unrestricted bundle,
	// whereas an allowlist containing no agent names must expose none. The
	// same selection gates execution, inherited tools, and Warm's schemas.
	agentTools := make([]string, 0, len(agentToolNames))
	for _, name := range agentToolNames {
		if s.toolEnabled(name) {
			agentTools = append(agentTools, name)
		}
	}
	opts = append(opts, cogito.EnableAgentSpawning, cogito.WithAgentTools(agentTools))
	s.modelMu.RLock()
	strict := s.mainProvider.StrictToolsEnabled()
	s.modelMu.RUnlock()
	if strict {
		opts = append(opts, cogito.EnableStrictToolSchemas)
	}
	if s.toolEnabled("ask_user") && !s.AutoApprove() {
		opts = append(opts, s.withTool(askUserToolDefinition(func(req AskRequest) string {
			if s.callbacks.OnAskUser != nil {
				return s.callbacks.OnAskUser(req)
			}
			return ""
		})))
	}
	if s.toolEnabled("agent_logs") {
		opts = append(opts, s.withTool(agentLogsToolDefinition(s.AgentLog)))
	}
	if s.toolEnabled("schedule_wakeup") {
		opts = append(opts, s.withTool(scheduleWakeupToolDefinition(func(req WakeupRequest) string {
			if s.callbacks.OnScheduleWakeup != nil {
				s.noteWakeup(req.DelaySeconds)
				return s.callbacks.OnScheduleWakeup(req)
			}
			return "Scheduling is not available in this session."
		}, func() bool {
			return s.agentManager.HasRunning() || (s.shellJobs != nil && s.shellJobs.HasRunning())
		})))
	}
	if s.toolEnabled("cron") {
		opts = append(opts, s.withTool(cronToolDefinition(func(req CronRequest) string {
			if s.callbacks.OnCronCreate != nil {
				return s.callbacks.OnCronCreate(req)
			}
			return "Scheduling is not available in this session."
		})))
	}
	if s.toolEnabled("cron_list") {
		opts = append(opts, s.withTool(cronListToolDefinition(func() string {
			if s.callbacks.OnCronList != nil {
				return s.callbacks.OnCronList()
			}
			return "No scheduler available."
		})))
	}
	if s.toolEnabled("cron_delete") {
		opts = append(opts, s.withTool(cronDeleteToolDefinition(func(id string) string {
			if s.callbacks.OnCronDelete != nil {
				return s.callbacks.OnCronDelete(id)
			}
			return "No scheduler available."
		})))
	}
	if s.toolEnabled("cron_pause") {
		opts = append(opts, s.withTool(cronPauseToolDefinition(func(id string) string {
			if s.callbacks.OnCronPause != nil {
				return s.callbacks.OnCronPause(id)
			}
			return "No scheduler available."
		})))
	}
	if s.toolEnabled("cron_resume") {
		opts = append(opts, s.withTool(cronResumeToolDefinition(func(id string) string {
			if s.callbacks.OnCronResume != nil {
				return s.callbacks.OnCronResume(id)
			}
			return "No scheduler available."
		})))
	}
	if s.toolEnabled("cron_trigger") {
		opts = append(opts, s.withTool(cronTriggerToolDefinition(func(id string) string {
			if s.callbacks.OnCronTrigger != nil {
				return s.callbacks.OnCronTrigger(id)
			}
			return "No scheduler available."
		})))
	}
	if s.toolEnabled("wait_for") {
		arm := func(req WaitRequest) string {
			if s.callbacks.OnWaitFor != nil {
				return s.callbacks.OnWaitFor(req)
			}
			return "Waiting is not available in this session."
		}
		if s.callbacks.HostWaits && s.callbacks.OnWaitFor != nil {
			opts = append(opts, s.withTool(hostWaitForToolDefinition(arm, s.callbacks.HostWaitScripts, s.callbacks.HostWaitJobs, s.callbacks.HostWaitAll)))
		} else {
			opts = append(opts, s.withTool(waitForToolDefinition(arm)))
		}
	}
	if s.toolEnabled("wait_agents") {
		if s.callbacks.OnWaitAgents != nil {
			opts = append(opts, s.withTool(hostWaitAgentsToolDefinition(turnCtx, s.callbacks.OnWaitAgents)))
		} else {
			opts = append(opts, s.withTool(waitAgentsToolDefinition(turnCtx, s.agentManager)))
		}
	}

	// Media understanding tools, gated by the allowlist. Each delegates to a
	// specialist client with the tool's dedicated model and scopes the path to
	// the session working dir, mirroring how host file tools resolve paths.
	if s.toolEnabled("read_image") {
		opts = append(opts, s.withTool(readImageToolDefinition(
			func(path, question string) (string, error) {
				return specialist.New(s.baseURL, s.apiKey).Describe(
					turnCtx, resolveWorkspacePath(s.workingDir, path), s.visionModel, question)
			})))
	}
	if s.toolEnabled("transcribe_audio") {
		opts = append(opts, s.withTool(transcribeAudioToolDefinition(
			func(path string) (string, error) {
				return specialist.New(s.baseURL, s.apiKey).Transcribe(
					turnCtx, resolveWorkspacePath(s.workingDir, path), s.transcribeModel)
			})))
	}
	if s.toolEnabled("read_video") {
		opts = append(opts, s.withTool(readVideoToolDefinition(
			func(path, question string) (string, error) {
				return specialist.New(s.baseURL, s.apiKey).DescribeVideo(
					turnCtx, resolveWorkspacePath(s.workingDir, path), s.videoModel, question)
			})))
	}

	// Register the goal_done tool only while a goal is active, so it never
	// appears as a no-op tool in ordinary turns. The callback records
	// completion: it sets the per-run flag (read by the stop-gate) and clears
	// the goal so it does not re-arm on the next message. The callback body takes
	// runMu, which is correct: it fires during a run, not during option assembly.
	if goal != "" {
		opts = append(opts, s.withTool(goalDoneToolDefinition(func(justification string) string {
			s.runMu.Lock()
			s.goalDone = true
			s.goal = ""
			s.goalPaused = false
			s.goalReprompts.timestamps = nil
			if s.goalSupervisor != nil {
				s.goalSupervisor.goalDone()
			}
			s.runMu.Unlock()
			return "Goal marked complete: " + justification
		})))
	}

	// Wire the persistent memory tool so the assistant can save and retrieve
	// notes that survive compaction and model restarts.
	if s.toolEnabled("memory") {
		opts = append(opts, s.withTool(memoryToolDefinition(s.memoryStore)))
	}

	// Wire the ephemeral todo list so the assistant can plan and track
	// multi-step work within the current session (replace-all semantics,
	// like maki).
	if s.toolEnabled("todo_write") {
		opts = append(opts, s.withTool(todoWriteToolDefinition(s.todoList)))
	}

	if s.toolEnabled("spill_read") {
		opts = append(opts, s.withTool(spillReadToolDefinition(s.artifacts)))
	}

	// Wire the tree-sitter index tool so the assistant can skeletonize source
	// files — a compact structural overview before deciding what to read.
	if s.toolEnabled("index") {
		opts = append(opts, s.withTool(indexToolDefinition(s,
			func(p string) string { return resolveWorkspacePath(s.workingDir, p) })))
	}

	// Wire the repo_map tool so the assistant can get a bird's-eye overview of
	// the whole codebase in one token-budgeted call.
	if s.toolEnabled("repo_map") {
		opts = append(opts, s.withTool(repoMapToolDefinition(s,
			s.workingDir,
			func(p string) string { return resolveWorkspacePath(s.workingDir, p) },
		)))
	}

	// Wire the LSP tool so the assistant can do symbol-aware navigation
	// (definition, references, symbols) when a language server is configured.
	if s.lspManager != nil && s.toolEnabled("lsp") {
		opts = append(opts, s.withTool(lspToolDefinition(
			s.lspManager,
			func(p string) string { return resolveWorkspacePath(s.workingDir, p) },
		)))
	}

	// Wire the native self-configuration tools so the assistant can manage its
	// own plugins, skills, and MCP servers. requestReload re-wires the live
	// session on the next turn after any mutating op.
	for _, d := range selfConfigToolDefs(s.configurator, s.requestReload) {
		if s.toolEnabled(d.name) {
			opts = append(opts, s.withTool(d.def))
		}
	}

	if s.runCode && s.toolEnabled("run_code") {
		opts = append(opts, s.withTool(s.runCodeDefinition(turnCtx, s.currentApprovalTurn())))
	}

	// Restrict built-in host tools (read/write/edit/bash/glob/grep/web_*) to the
	// allowlist too, but never MCP servers the user explicitly configured. The
	// filter is also the point where configured MCP tool names are registered as
	// external provenance sources, so install it even when the allowlist is empty.
	filter := s.mcpToolFilter()
	opts = append(opts, cogito.WithMCPToolFilter(func(sess *mcp.ClientSession, name string) bool {
		if sess == s.artifactClient {
			s.artifactToolsListed.Store(true)
		}
		return filter(sess, name)
	}))

	return opts
}

// SendMessage accepts fresh human conversation text. For automatic prompts or
// retries of previously accepted input, use SendMessageWithDelivery.
func (s *Session) SendMessage(text string, parts ...ContentPart) (string, error) {
	return s.SendMessageWithDelivery(text, InputHuman, parts...)
}

// SendMessageWithDelivery accepts human text before turn setup, once per call,
// not per provider attempt. Hosts must serialize sends as for SendMessage;
// concurrent acceptance/injection is synchronized with the stop gate by runMu.
func (s *Session) SendMessageWithDelivery(text string, delivery InputDelivery, parts ...ContentPart) (string, error) {
	if s.background != nil {
		s.background.setRoot(true, true, false)
	}
	if delivery == InputHuman {
		s.AcceptHumanMessage(text)
	}
	toolCallbacks := s.callbacks
	if toolCallbacks.AgentCallbacks != nil {
		toolCallbacks.OnAgentEvent = toolCallbacks.AgentCallbacks()
	}
	var observe func(Observation)
	if s.callbacks.ObservationCallbacks != nil {
		observe = s.callbacks.ObservationCallbacks()
	}
	observations := newObservationEmitter(observe, time.Now)
	if toolCallbacks.QueuedToolCallback != nil {
		toolCallbacks.OnToolQueued = toolCallbacks.QueuedToolCallback()
	}
	if toolCallbacks.ToolCallbacks != nil {
		toolCallbacks.OnToolStart, toolCallbacks.OnToolResult = toolCallbacks.ToolCallbacks()
	}
	var promptContext []string
	if s.hooks != nil {
		ds := s.hooks.Fire(s.ctx, hooks.EventUserPromptSubmit, "", map[string]any{"event": "UserPromptSubmit", "prompt": text})
		for _, d := range ds {
			// Only a Claude-format hook may block a prompt; a nib hook's
			// non-zero exit never did.
			if d.Block && d.Claude {
				return "", fmt.Errorf("prompt blocked by a hook: %s", d.Reason)
			}
		}
		promptContext = hooks.Contexts(ds)
	}
	turnCtx := s.beginTurn()
	if s.background != nil {
		s.background.setRoot(true, true, false)
	}
	// Report stalled sub-agents while this turn runs; notices can only reach
	// a live run. See stale.go.
	staleCtx, stopStale := context.WithCancel(turnCtx)
	defer stopStale()
	go s.watchStaleAgents(staleCtx)
	s.applyPendingReload()
	// The endpoint is asked for this model's context window and output cap
	// here, on the first turn that uses it, rather than while the session or
	// the client was being built.
	s.ensureModelLimits(turnCtx)
	// Capture this identity in the execution callback. Cogito propagates that
	// callback to detached descendants, which can outlive the foreground turn.
	approvalTurn := s.newApprovalTurn()
	// The overflow retry is capped per TURN, not per session: a later turn that
	// overflows deserves its own recovery attempt.
	s.overflowMu.Lock()
	s.overflowRetried = 0
	s.overflowMu.Unlock()
	// A budget overflow lowers the output reservation for one turn only.
	s.setTurnOutputCap(0)
	defer s.setTurnOutputCap(0)
	s.turnRetryMu.Lock()
	s.turnRetryTotal = 0
	s.turnRetryMu.Unlock()
	// Failed attempts in a row that made no progress; see turnRetryBudget.
	stalled := 0
	// Output-cap and budget overflows are retried at most once per turn each;
	// neither compacts, so neither counts as an overflow recovery.
	capRetried, budgetRetried := false, false
	// Turn retries in a row per error class with its own budget (see
	// classRetryBudget), and the bounded recovery state for a truncated tool
	// call: one split-note retry, then at most one useful compaction retry.
	classRetries := map[backendErrorClass]int{}
	truncSplitRetried, truncCompacted := false, false
	// Restores a reasoning effort lowered for this turn.
	restoreEffort := func() {}
	defer func() { restoreEffort() }()
	defer s.endTurn()
	// Report this turn's own size while it runs; hand authority back to
	// s.fragment (which compaction may since have shrunk) once it ends.
	s.live.begin()
	defer s.live.end()

	// Mark the run live so Inject can target it; clear on return. Drain the
	// injection channel so stale entries can't leak into the next run — but
	// user-typed follow-ups (InjectUser) still sitting there were never seen
	// by the model: hand those back via TakeUndelivered instead of silently
	// discarding them with the system notices.
	s.runMu.Lock()
	s.runLive = true
	s.runMu.Unlock()
	defer func() {
		s.runMu.Lock()
		s.runLive = false
		pendingUser := s.userInjected
		s.userInjected = nil
		s.runMu.Unlock()
		var undelivered []string
		for {
			select {
			case msg := <-s.inject:
				// Cogito's legacy completion message is wake-only. The durable
				// ledger owns its content and delivery, so never put it on the
				// capped pending-notice path or hand it back as user input.
				if msg.Name == agentCompletionMessageName {
					continue
				}
				if _, ok := pendingUser[msg.Name]; ok {
					delete(pendingUser, msg.Name)
					undelivered = append(undelivered, msg.Content)
				}
			default:
				s.runMu.Lock()
				s.undelivered = append(s.undelivered, undelivered...)
				s.runMu.Unlock()
				return
			}
		}
	}()
	s.ensureSystemPrompt()

	s.historyMu.Lock()
	// Snapshot the history before committing the user message, so a failed or
	// interrupted turn can be rolled back to the pre-turn state. Without this,
	// the user's message is orphaned (committed with no assistant reply) and a
	// retry double-adds it.
	preTurnFragment := s.fragment
	preTurnMessages := s.messages
	// Notices kept from while no run was live go first, so the model reads
	// them before the message that may ask about them. They are not added to
	// s.messages: the user never typed them.
	notices := s.takePendingNotices()
	if len(notices) > 0 {
		s.fragment = s.fragment.AddMessage("user", pendingNoticesMessage(notices))
	}
	// Context from UserPromptSubmit hooks goes before the message, like the
	// notices, and is not added to s.messages.
	if len(promptContext) > 0 {
		s.fragment = s.fragment.AddMessage("user", hookContextMessage(promptContext))
	}
	s.fragment = buildUserFragment(s.fragment, text, parts)
	// The turn's own message, so a failed turn can be cut out of a history
	// that overflow recovery has since compacted (see dropFailedTurn).
	turnUser := s.fragment.Messages[len(s.fragment.Messages)-1]
	s.messages = append(s.messages, openai.ChatCompletionMessage{
		Role:    "user",
		Content: text,
	})
	s.historyMu.Unlock()

	// Post-compaction context-file nudge: when end-of-turn compaction
	// succeeded on the previous turn, contextNudgePending is set. Inject a
	// one-time user-role reminder to re-read detected project instruction
	// files (AGENTS.md, CLAUDE.md, etc.) before the model starts tool-calling.
	// The tool call proceeds regardless — this is a soft nudge, not a gate.
	// If the model already re-read the file in the previous turn, the flag
	// was cleared by the read-tracking in the tool-call callback, and no
	// nudge fires.
	s.maybeInjectContextNudge()

	// Snapshot the client and its model once for the whole turn: SetModel can
	// swap them from another goroutine at any point in here (turnMu does not
	// hold a turn), and a turn that changed model halfway would send its
	// remaining requests to a different model than the one it started on.
	llm, mainModel, modelGeneration := s.currentLLMGeneration()
	// Every request this turn makes reports its prompt size through the
	// wrapper, which is the only race-free place to observe it: cogito writes
	// LastUsage onto a Status the UI goroutine must not read (see liveUsage).
	// Sub-agent and reviewer clients are deliberately left unwrapped — their
	// spend is not this conversation's context size. Sub-agents get their own
	// retrying client instead (WithAgentLLM below; see agentretry.go):
	// without it cogito would hand them this tracked one.
	agentLLM := guideChildLLM(retryForAgent(llm, &s.agentBackoff))
	baseLLM := llm
	llm = trackUsage(llm, &s.live, s.requestLimits)
	// Durable completions are attached at the actual root request handoff, not
	// once per SendMessage: Cogito may issue several requests in a tool turn.
	llm = withNoticeDelivery(llm, s.background)
	llm = withInputSource(llm, s.inputSource, s.keepInput)

	// Build cogito options from config
	var supervisorPass uint64
	cogitoOpts := []cogito.Option{
		cogito.WithAgentLLM(agentLLM),
		cogito.WithContext(turnCtx),
		cogito.WithIterations(s.cogitoOptions.Iterations),
		cogito.WithMaxAttempts(s.cogitoOptions.MaxAttempts),
		cogito.WithMaxRetries(s.cogitoOptions.MaxRetries),
		cogito.WithStatusCallback(func(status string) {
			observations.record("", false, "status received", "", false)
			if s.callbacks.OnStatus != nil {
				s.callbacks.OnStatus(status)
			}
		}),
		cogito.WithReasoningCallback(func(reasoning string) {
			observations.record("", false, "reasoning received", "", reasoning != "")
			if s.callbacks.OnReasoning != nil {
				s.callbacks.OnReasoning(reasoning)
			}
		}),
		// Feed tool-returned images (e.g. computer_use screenshots) back to the
		// model only when desktop control is armed for this session.
		cogito.WithToolImageForwarding(s.computerEnabled),
		cogito.WithToolCallBack(func(tool *cogito.ToolChoice, state *cogito.SessionState) cogito.ToolCallDecision {
			observations.record(state.AgentID, true, "tool requested", tool.ID, false)
			// Capture sub-agent activity so the agent_logs tool can surface what
			// a backgrounded sub-agent is doing.
			if state.AgentID != "" {
				s.agentLogs.recordCall(state.AgentID, tool)
				// The SDK belongs to the main session. A child can have
				// narrower tool access and a distinct approval identity.
				if s.runCode && s.toolEnabled("run_code") && tool.Name == "run_code" {
					return cogito.ToolCallDecision{Adjustment: "run_code requires the main session"}
				}
			}
			args, err := json.Marshal(tool.Arguments)
			if err != nil {
				return cogito.ToolCallDecision{Approved: false}
			}
			// Track reads of project instruction files (AGENTS.md, etc.).
			// Once the model has re-read any detected context file after
			// compaction, the post-compaction nudge is no longer needed.
			s.trackContextFileRead(tool.Name, string(args))
			change := PreviewFileChange(s.workingDir, tool.Name, string(args))
			decision := s.decideToolCallForTurn(ToolCallRequest{
				Name:      tool.Name,
				Arguments: string(args),
				Reasoning: tool.Reasoning,
				AgentID:   state.AgentID,
				Change:    change,
			}, approvalTurn)
			if decision.Approved && state.AgentID == "" && toolCallbacks.OnToolResult != nil {
				s.changes.put(changeKey(tool.ID, tool.Name, string(args)), change)
			}
			return decision
		}),
		cogito.WithToolLifecycleCallback(func(event cogito.ToolLifecycleEvent) {
			args, _ := json.Marshal(event.ToolChoice.Arguments)
			switch event.Phase {
			case cogito.ToolLifecycleQueued:
				if event.AgentID == "" && toolCallbacks.OnToolQueued != nil {
					toolCallbacks.OnToolQueued(ToolStart{ID: event.CallID, Name: event.ToolChoice.Name, Arguments: string(args)})
				}
				return
			case cogito.ToolLifecycleRunning:
				observations.record(event.AgentID, true, "tool started", event.CallID, false)
				toolCallbacks.emitSubAgentToolLine(true, event.AgentID, event.ToolChoice.Name, string(args))
				toolCallbacks.emitToolStart(true, event.AgentID, event.ToolChoice.Name, string(args), event.CallID)
				return
			}
			status := event.Status

			s.agentLogs.recordResult(status) // no-op for root-agent tool calls
			// An absent log mapping cannot prove root ownership for a result.
			owner := event.AgentID
			observations.record(owner, true, "tool completed", status.ToolArguments.ID, false)
			s.recordExternalResult(status.Name, status.Result)
			if status.Executed && s.hooks != nil {
				s.hooks.Fire(s.ctx, hooks.EventPostToolUse, status.Name, map[string]any{
					"event":     "PostToolUse",
					"tool":      status.Name,
					"arguments": status.ToolArguments.Arguments,
					"result":    status.Result,
				})
			}
			if toolCallbacks.OnToolResult != nil {
				argsJSON := ""
				if b, err := json.Marshal(status.ToolArguments.Arguments); err == nil {
					argsJSON = string(b)
				}
				change := s.changes.take(changeKey(status.ToolArguments.ID, status.Name, argsJSON))
				if change != nil {
					if failed, _ := ToolOutcome(status.Result); failed || event.Outcome != cogito.ToolOutcomeCompleted {
						change = nil
					} else {
						change.settle(s.workingDir)
					}
				}
				toolCallbacks.OnToolResult(ToolResult{
					ID:        status.ToolArguments.ID,
					Name:      status.Name,
					Result:    status.Result,
					Arguments: argsJSON,
					AgentID:   event.AgentID,
					Outcome:   string(event.Outcome),
					Change:    change,
					Images:    extractToolImages(status.ResultData),
				})
			}
		}),
		// Park/inject/resume: keep the run alive (parked on the injection channel)
		// whenever a sub-agent or a backgrounded shell job is still running, and
		// let the user inject mid-run follow-ups. cogito auto-injects sub-agent
		// completion results; shell-job completions and wake-ups inject via s.inject.
		cogito.WithMessageInjectionChan(s.inject),
		cogito.WithPendingWork(func() bool {
			return s.background.hasPendingWork()
		}),
		cogito.WithOnPark(func(reply string) {
			if s.background != nil {
				s.background.setRoot(true, false, true)
			}
			if s.goalSupervisor != nil {
				s.goalSupervisor.parked()
			}
			observations.record("", true, "parked", "", false)
			// cogito hands us the no-tool reply text recorded in the fragment
			// right before the loop blocked — the parked reply the UI surfaces.
			if s.callbacks.OnParked != nil {
				s.callbacks.OnParked(reply)
			}
		}),
		cogito.WithOnResume(func() {
			if s.background != nil {
				s.background.setRoot(true, true, false)
			}
			observations.record("", true, "resumed", "", false)
			if s.callbacks.OnResumed != nil {
				s.callbacks.OnResumed()
			}
		}),
	}

	// Step-boundary commentary: the assistant text that accompanied a tool
	// selection ("I'll search for X now…"), delivered before the tools run so
	// a UI can commit it in chronological order relative to OnToolResult.
	if s.callbacks.OnStepContent != nil {
		cogitoOpts = append(cogitoOpts, cogito.WithStepContentCallback(func(content string) {
			s.callbacks.OnStepContent(content)
		}))
	}

	// Live token streaming: opt into cogito's streaming decision/answer path only
	// when a consumer wants per-token deltas. Left unset (e.g. the CLI), the path
	// is identical to before. The step-boundary callbacks still fire either way.
	if s.callbacks.OnStream != nil {
		cogitoOpts = append(cogitoOpts, cogito.WithStreamCallback(func(ev cogito.StreamEvent) {
			if supervisorPass != 0 {
				return
			}
			evUI := StreamEvent{
				Kind:     string(ev.Type),
				Content:  ev.Content,
				ToolName: ev.ToolName,
				ToolArgs: ev.ToolArgs,
				AgentID:  ev.AgentID,
			}
			observations.stream(evUI)
			s.callbacks.OnStream(evUI)
		}))
	}

	// Compacts between tool steps when the turn outgrows the trigger; see
	// turnCompactor. Its summary reaches s.fragment only through commitRun.
	midTurn := s.newTurnCompactor(turnCtx)

	cogitoOpts = append(cogitoOpts,
		// Rewrites what goes on the wire, never s.fragment. Legacy Cogito
		// agent-completion injections are wake-only; durable completion text
		// is appended later by the root LLM wrapper.
		cogito.WithMessagesManipulator(func(messages []openai.ChatCompletionMessage) []openai.ChatCompletionMessage {
			return midTurn.manipulate(filterLegacyAgentCompletions(messages))
		}),
		cogito.WithAgentManager(s.agentManager),
		cogito.WithAgentResumeCallback(func(event cogito.AgentResumeEvent) {
			s.background.childActivity(event.ID, true, event.Background)
			if event.Background && s.background.reopenBackground(backgroundAgent, event.ID) && s.goalSupervisor != nil {
				s.goalSupervisor.backgroundEvent()
			}
		}),
		cogito.WithAgentSpawnCallback(func(a *cogito.AgentState) {
			if a.Background {
				if s.background.startBackground(backgroundAgent, a.ID) && s.goalSupervisor != nil {
					s.goalSupervisor.backgroundEvent()
				}
			}
			s.emitAgentEventTo(a, toolCallbacks.OnAgentEvent)
		}),
		cogito.WithAgentCompletionCallback(func(a *cogito.AgentState) {
			if s.background.runningBackground(backgroundAgent, a.ID) {
				publisher := "agent:" + a.ID
				if s.background.beginPublisher(publisher) {
					content := fmt.Sprintf("Agent %s completed", a.ID)
					if result := strings.TrimSpace(a.Result); result != "" {
						content += ":\n" + result
					}
					s.background.completeBackground(backgroundAgent, a.ID, content, a.Error == nil)
					if s.goalSupervisor != nil {
						s.goalSupervisor.backgroundEvent()
					}
					s.background.endPublisher(publisher)
				}
			}
			s.emitAgentEventTo(a, toolCallbacks.OnAgentEvent)
		}),
	)

	// Tool schemas — shared with Warm so a priming request advertises exactly
	// the tools this turn advertises. See toolOptions.
	cogitoOpts = append(cogitoOpts, s.toolOptions(turnCtx, s.activeGoal(), mainModel)...)

	// Add ForceReasoning only if enabled in config
	if s.cogitoOptions.ForceReasoning {
		cogitoOpts = append(cogitoOpts, cogito.WithForceReasoning())
	}

	// Run the agent loop. With sink-state disabled, ExecuteTools runs the whole
	// turn and leaves the final natural-language answer as the last message.
	//
	// Stop-gate (/goal): while a goal is active, re-run after each stop until
	// the model calls goal_done (which clears the goal and sets goalDone) or the
	// turn is interrupted. The user can chat/steer mid-pursuit via the existing
	// inject path; Ctrl+C cancels turnCtx and pauses the goal.
	var err error
	var response string
	var barrierContinuation *cogito.Fragment
	// Promise guard state: it speaks once per SendMessage, and never on the
	// run that follows a goal reminder. See promise_guard.go.
	promiseRetried, afterGoalReminder := false, false
	for {
		s.runMu.Lock()
		s.goalDone = false
		s.runMu.Unlock()

		// ExecuteTools takes the fragment by value, so it operates on a copy
		// of the Messages slice — but Fragment.Status is a *Status pointer,
		// which is shared, not copied. Without the deep copy below, a failed
		// or interrupted turn would leave s.fragment.Status polluted with
		// PastActions, ToolsCalled, Iterations etc. from the failed run,
		// causing false loop detection and incorrect ErrNoToolSelected
		// behaviour on the next turn.
		//
		// Only the reassignment of the result needs the lock (below), not the
		// whole call — holding it across the call would block ExportHistory for
		// the entire turn.
		runFragment := s.fragment
		if barrierContinuation != nil {
			runFragment = *barrierContinuation
			barrierContinuation = nil
		}
		if runFragment.Status != nil {
			statusCopy := *runFragment.Status
			runFragment.Status = &statusCopy
		}
		var newFragment cogito.Fragment
		midTurn.reset()
		newFragment, err = cogito.ExecuteTools(llm, runFragment, cogitoOpts...)
		// The run's requests measured the tool-schema floor; tell the user
		// once when it takes a large share of the window.
		s.notifySchemaBudget()
		if err != nil && !errors.Is(err, cogito.ErrNoToolSelected) {
			// Interrupt (turnCtx cancelled) surfaces here as a context error;
			// pause the goal so the user's stop sticks and it doesn't re-arm,
			// while keeping its text for /goal resume. Other (transient) errors
			// leave the goal active intentionally.
			if turnCtx.Err() != nil {
				s.PauseGoal()
			}
			// The tokens this run already burned are real and already billed,
			// so record them before bailing. cogito stamps CumulativeUsage in a
			// defer onto the fragment it returns, including on its error paths,
			// so an interrupt that lands after several tool-loop calls arrives
			// here with the whole spend in hand. Dropping it would let a user
			// erase thousands of paid-for tokens by pressing Ctrl+C — in a
			// counter that exists to account for spend, and in the usage.json a
			// benchmark harness reads.
			//
			// The turn deliberately is NOT counted here: the user never got the
			// exchange they asked for. Tokens and turns diverge on this path,
			// which is the point of keeping them separate counters.
			if newFragment.Status != nil {
				s.addUsage(newFragment.Status.CumulativeUsage)
			}

			// Context-overflow recovery. The backend has just told us the
			// model's real window — the one moment it does so reliably — so
			// keep it, then compact and try the turn again.
			//
			// Exactly once. If the overflow comes from the system prompt plus
			// tool schemas alone, or from a tail splitForCompaction must keep
			// intact, the second attempt fails identically and a loop would
			// re-summarise into the same wall, burning tokens every pass.
			//
			// Never after an interrupt: a cancelled turnCtx means the user
			// pressed Ctrl+C, and re-sending is the opposite of what they asked
			// for. See canRecoverFromOverflow.
			//
			// The turn's own classification, not the free isContextOverflow:
			// only the session knows how large the failed request was, which
			// decides whether a 413 with no token wording is an overflow.
			turnOverflow := s.classifyTurnOverflow(err)
			logUnclassifiedRejection(err, turnOverflow)
			announce := func(status string) {
				if s.callbacks.OnStatus != nil {
					s.callbacks.OnStatus(status)
				}
			}
			if turnCtx.Err() == nil {
				switch turnOverflow.Kind {
				case KindOutputCap:
					// The requested output alone is above the model's
					// maximum. Compaction cannot fix that; a lower cap can.
					// Once per turn, and only when the cap really drops, so
					// the retry is not the same request again.
					if !capRetried && s.lowerOutputCap(turnOverflow.Window, mainModel) {
						capRetried = true
						xlog.Warn("output cap above the model's maximum; lowered it and retrying", "cap", turnOverflow.Window)
						announce("Output limit too large — lowering it and retrying…")
						announce(retryResumeStatus)
						continue
					}
				case KindBudget:
					// The prompt fits, but prompt + reserved output does not.
					// Never compact for this: lower the reservation for the
					// rest of the turn, from the backend's exact figures.
					if w, ok := learnedWindowFrom(err); ok {
						s.rememberWindow(w, mainModel, modelGeneration)
					}
					if out, ok := budgetRetryOutput(turnOverflow); ok && !budgetRetried {
						budgetRetried = true
						s.setTurnOutputCap(out)
						xlog.Warn("prompt plus output reservation above the window; retrying with a smaller reservation", "max_tokens", out)
						announce("Context window nearly full — reserving less output and retrying…")
						announce(retryResumeStatus)
						continue
					}
					// The prompt leaves less than minOutputTokens of room, or
					// a smaller reservation did not fit either. Only a
					// smaller prompt helps now, so this is a context
					// overflow.
					turnOverflow.Kind = KindContext
				}
			}
			// A tool call cut by finish_reason=length. Every cause gets one
			// transient split-call retry first. If an output-cap truncation then
			// repeats, compaction is useful only when the request reservation was
			// context-clamped and the prompt is large enough. Context-window and
			// reasoning recovery otherwise retain their existing behavior.
			var trunc *cogito.ToolArgumentsTruncatedError
			truncNote := ""
			var truncErr error
			if turnCtx.Err() == nil && turnOverflow.Kind == KindNone && errors.As(err, &trunc) {
				clamped := s.live.lastClamped()
				cause, compact := s.truncationCause(trunc, clamped)
				friendly := &FriendlyError{err: err, msg: toolArgsTruncatedMessage(trunc, cause)}
				if !truncSplitRetried {
					truncSplitRetried = true
					if cause == truncReasoning {
						restoreEffort()
						restoreEffort = s.lowerReasoningForTurn(baseLLM)
					}
					xlog.Warn("tool call reached the output limit; retrying with a split-call note", "tool", trunc.ToolName, "prompt_tokens", trunc.PromptTokens, "completion_tokens", trunc.CompletionTokens)
					s.live.setNote(truncationNote(trunc, cause))
					announce("Tool call reached the output limit — retrying in smaller steps…")
					announce(retryResumeStatus)
					resume, _ := resumableFragment(runFragment, newFragment)
					s.commitRun(midTurn, resume)
					continue
				}
				switch {
				case cause == truncCap:
					err = &FriendlyError{err: err, msg: toolArgsSplitRetryMessage(trunc)}
				case clamped && compact && !truncCompacted:
					truncCompacted = true
					turnOverflow.Kind = KindContext
					truncNote = truncationNote(trunc, cause)
					truncErr = &FriendlyError{err: err, msg: toolArgsSplitRetryMessage(trunc)}
					resume, _ := resumableFragment(runFragment, newFragment)
					s.commitRun(midTurn, resume)
					runFragment = resume
					newFragment = resume
					xlog.Warn("split retry was truncated with a context-clamped reservation; compacting and retrying", "tool", trunc.ToolName, "prompt_tokens", trunc.PromptTokens)
				default:
					if cause == truncReasoning {
						err = friendly
					} else {
						err = &FriendlyError{err: err, msg: toolArgsSplitRetryMessage(trunc)}
					}
				}
			}
			if turnCtx.Err() == nil && turnOverflow.Kind == KindContext {
				if w, ok := learnedWindowFrom(err); ok {
					s.rememberWindow(w, mainModel, modelGeneration)
				}
				s.overflowMu.Lock()
				first := s.overflowRetried == 0
				s.overflowMu.Unlock()

				// When the tool schemas and system prompt alone leave no
				// room for even the user's message and a minimal answer, no
				// compaction can make the request fit. Do not compact away
				// the conversation: keep it as it was before the turn, with
				// the user's message still on screen, and say what takes
				// the room.
				if first {
					window := s.contextWindow()
					if sb, blocked := s.schemaFloorBlocks(window, estimateTokens([]openai.ChatCompletionMessage{turnUser})+minOutputTokens); blocked {
						xlog.Warn("overflow recovery skipped: the tool schemas and system prompt alone fill the context window",
							"schema_tokens", sb.Floor, "window", window)
						err = &FriendlyError{err: fmt.Errorf("%w: %w", errSchemaFloor, err), msg: schemaFloorMessage(sb, window)}
						if s.callbacks.OnError != nil {
							s.callbacks.OnError(err)
						}
						s.historyMu.Lock()
						s.fragment = preTurnFragment
						s.messages = append(slices.Clone(preTurnMessages), openai.ChatCompletionMessage{Role: "user", Content: text})
						s.historyMu.Unlock()
						s.restorePendingNotices(notices)
						return "", err
					}
				}

				if first {
					// The escalation chain: iterativeTrim (LLM compaction,
					// then a smaller tail, a forced prune and a hard
					// truncation), then basicCompact when none of that
					// fits. The whole chain is ONE recovery attempt.
					cb := s.fragmentTokens()
					beforeTrim := s.fragmentSnapshot()
					status := ""
					if terr := overflowTrim(s, turnCtx); terr == nil {
						status = "Context window exceeded — compacting and retrying…"
					} else if turnCtx.Err() == nil {
						// Report the ORIGINAL overflow, not the trim's
						// failure: the first is the one the user can act on.
						xlog.Warn("overflow recovery: trimming failed, trying basic compaction", "error", terr)
						if berr := s.basicCompact(turnCtx); berr == nil {
							status = "Context window exceeded — using basic fallback compaction and retrying…"
						} else {
							xlog.Warn("overflow recovery: basic compaction failed", "error", berr)
						}
					}
					if status != "" && !retryDiffers(beforeTrim.frag, s.fragmentSnapshot().frag, runFragment, newFragment) {
						// The chain "succeeded" only by dropping the system
						// prompt, which the retry adds straight back, and the
						// run added nothing to the request: a retry would send
						// the request that just overflowed. Put the history
						// back and report the overflow instead.
						xlog.Warn("overflow recovery skipped: trimming saved nothing the retry would not send again")
						s.historyMu.Lock()
						s.fragment = beforeTrim.frag
						s.messages = beforeTrim.messages
						s.historyMu.Unlock()
						status = ""
					}
					if status != "" {
						ca := s.fragmentTokens()
						s.overflowMu.Lock()
						s.overflowRetried++
						s.overflowMu.Unlock()
						// Compaction rebuilt the fragment as [summary] + tail,
						// and renderMessages skips system content, so the
						// system prompt may have been dropped without even
						// being represented in the summary. SendMessage's own
						// guard sits ABOVE this loop, so the `continue` below
						// would re-send the turn with no identity, no working
						// directory, no skills index and none of the tool
						// guidance. Re-apply the same guard here: it is a
						// no-op whenever the prompt survived in the kept tail.
						s.ensureSystemPrompt()
						// Announced here, AFTER the chain, and only on the
						// branch that reaches the `continue` below. The status
						// promises a retry; a chain that changed nothing makes
						// none, and the user would be told nib was retrying
						// and then handed the bare overflow error.
						announce(status)
						if s.callbacks.OnCompactDone != nil {
							s.callbacks.OnCompactDone(cb, ca)
						}
						// The compaction notice now records what happened. Put
						// the status back, or a retry that streams a plain
						// answer leaves "compacting and retrying" on screen
						// for the rest of the turn (see retryResumeStatus).
						announce(retryResumeStatus)
						s.live.setNote(truncNote)
						continue
					}
				}
			}
			// The recovery a truncated call asked for did not retry.
			if truncErr != nil {
				err = truncErr
			}

			// Backend failure recovery: a rate limit or a transient error
			// (5xx, dropped connection, timeout) must not end a turn that may
			// have run for many minutes. Wait, then continue from the
			// fragment cogito returned, so the tool calls this attempt
			// finished are kept rather than run again. See retry.go.
			//
			// Bounded by turnRetryBudget attempts in a row without progress,
			// and never after an interrupt: Ctrl+C cancels turnCtx, which
			// also ends the wait.
			if canRetryTurn(turnCtx, err) {
				class := classifyBackendError(err)
				resume, progressed := resumableFragment(runFragment, newFragment)
				// cogito appends its argument-correction batch to every failed
				// attempt, so that batch looks like progress. Counting it would
				// reset toolArgsBudget on each try and loop forever.
				if progressed && class != errToolArgs {
					stalled = 0
					clear(classRetries)
				}
				if stalled < turnRetryBudget && classRetries[class] < classRetryBudget(class) {
					classRetries[class]++
					wait := turnWait(err, stalled)
					announce := func(status string) {
						if s.callbacks.OnStatus != nil {
							s.callbacks.OnStatus(status)
						}
					}
					retry := stalled
					stalled++
					xlog.Warn("backend error, retrying turn", "error", err, "wait", wait, "attempt", stalled)
					if waitTurnRetry(turnCtx, err, wait, retry, announce) == nil {
						s.turnRetryMu.Lock()
						s.turnRetryTotal++
						s.turnRetryMu.Unlock()
						s.commitRun(midTurn, resume)
						continue
					}
				}
			}

			// cogito's sentinels get a message that names the cause, not the
			// raw chain. The stream count is only known here.
			if turnCtx.Err() == nil {
				switch classifyBackendError(err) {
				case errStreamInterrupted:
					err = &FriendlyError{err: err, msg: streamInterruptedMessage(classRetries[errStreamInterrupted] + 1)}
				case errToolArgs:
					err = &FriendlyError{err: err, msg: toolArgsInvalidMessage}
				}
			}

			// Reached only when no retry is happening: either this turn never
			// qualified for one, or it already spent its single recovery and
			// overflowed again. In that second case the message must not advise
			// clearing the conversation, because compaction just did the
			// equivalent and the retry has already been made — see
			// contextOverflowRetriedMessage.
			overflow := turnOverflow.Kind == KindContext
			err = humanizeTurnError(err, s.overflowRetries() > 0)
			if s.callbacks.OnError != nil {
				s.callbacks.OnError(err)
			}
			// An overflow that survived recovery rolls the turn back: the
			// message may be what does not fit, and keeping it would make
			// every later turn overflow too. Token usage is kept — the
			// backend billed those tokens regardless.
			if overflow {
				recovered := s.overflowRetries() > 0
				s.historyMu.Lock()
				// When recovery compacted, rolling back to preTurnFragment
				// would undo that compaction: the next turn would start from
				// the same history that overflowed, and overflow again. Keep
				// the compaction and cut out only this turn's own messages.
				kept, ok := []openai.ChatCompletionMessage(nil), false
				if recovered {
					kept, ok = dropFailedTurn(s.fragment.Messages, turnUser, noticesText(notices))
				}
				if ok {
					s.fragment = replaceMessages(s.fragment, kept)
					s.messages = dropFailedDisplay(s.messages, text)
				} else {
					s.fragment = preTurnFragment
					s.messages = preTurnMessages
				}
				s.historyMu.Unlock()
				// The rollback dropped the notices too; keep them for the next turn.
				s.restorePendingNotices(notices)
				if supervisorPass != 0 && s.goalSupervisor != nil {
					s.goalSupervisor.reviewAborted(supervisorPass)
					supervisorPass = 0
				}
				return "", err
			}
			// An interrupt or any other error keeps the turn. The transcript
			// still shows the user's message and nothing re-sends it, so a
			// rollback left the model answering "go" or "try again" with no
			// idea what it referred to. Keep what the model already has and
			// tell it the turn did not finish.
			note := interruptedTurnNote
			if turnCtx.Err() == nil {
				note = failedTurnNote(err)
			}
			s.commitRun(midTurn, keepFailedTurn(s.fragment, newFragment, note))
			if supervisorPass != 0 && s.goalSupervisor != nil {
				s.goalSupervisor.reviewAborted(supervisorPass)
				supervisorPass = 0
			}
			return "", err
		}

		// ExecuteTools returned an answer, so a request completed against the
		// model and the server has prefilled this session's prompt prefix. This
		// is the true boundary: everything above can bail without a request
		// (hooks, reload, fragment assembly, option building), and the paths in
		// SendWithAttachments that return before SendMessage never get here.
		//
		// An interrupted turn deliberately does NOT count. Cancellation after the
		// request reached the server may or may not have populated the cache, and
		// the two mistakes are not symmetric: staying cold costs at worst one
		// extra "preparing the model" label, while claiming warm too early costs
		// the user a silent minute with no explanation.
		if turnCtx.Err() == nil {
			s.prefixWarm.Store(true)
		}

		response = newFragment.LastMessage().Content
		if supervisorPass != 0 {
			if s.goalSupervisor == nil || !s.goalSupervisor.reviewCurrent(supervisorPass) {
				supervisorPass = 0
				continue
			}
			response = normalizeGoalCheckIn(response)
			if s.callbacks.OnStepContent != nil {
				s.callbacks.OnStepContent(response)
			}
		}

		// Each ExecuteTools run reports its own cumulative usage, so the whole
		// tool loop is counted rather than just the final call. The goal
		// stop-gate can run this loop more than once per SendMessage, which is
		// why the turn is counted after the loop and the tokens here.
		//
		// Status is a pointer and a fragment that never reached a backend leaves
		// it nil, so this guards rather than assuming a run always populated it.
		if newFragment.Status != nil {
			s.addUsage(newFragment.Status.CumulativeUsage)
		}

		s.commitRun(midTurn, newFragment, openai.ChatCompletionMessage{
			Role:    "assistant",
			Content: response,
		})

		reviewTurn := supervisorPass != 0
		s.runMu.Lock()
		done := s.goalDone
		goal := s.activeGoalLocked()
		s.runMu.Unlock()

		if supervisorPass != 0 && s.goalSupervisor != nil {
			s.goalSupervisor.reviewFinishedAndParked()
			supervisorPass = 0
		}

		if s.background != nil {
			snapshot := s.background.terminalSnapshot()
			if s.goalSupervisor != nil {
				if review, ok := s.goalSupervisor.takeReview(); ok {
					supervisorPass = review.goalIdentity
					continuation := newFragment.AddMessage("user", review.prompt)
					barrierContinuation = &continuation
					continue
				}
			}
			if snapshot.interrupted {
				s.PauseGoal()
				return "", errSessionInterrupted
			}
			if snapshot.closed {
				return "", errSessionClosed
			}
			if snapshot.internalError != nil {
				return "", snapshot.internalError
			}
			if !snapshot.eligible {
				continuation := newFragment.AddMessage("user", "Background work changed while you were replying. Review every delivered completion notice and current background status, then provide an updated response. Do not finish until all background work and notices are accounted for.")
				barrierContinuation = &continuation
				continue
			}
		}

		// The answer promises a later check and nothing is armed to keep the
		// promise: tell the model once. Goal reminder and review runs are left
		// alone; the goal loop has its own guard.
		if !promiseRetried && !afterGoalReminder && !reviewTurn && turnCtx.Err() == nil && s.promiseUnkept(response) {
			promiseRetried = true
			if s.callbacks.OnStepContent != nil {
				s.callbacks.OnStepContent(response)
			}
			continuation := newFragment.AddMessage("user", promiseGuardMessage)
			barrierContinuation = &continuation
			continue
		}
		afterGoalReminder = false

		// Stop when there is no goal, the model declared it done, or the turn
		// was interrupted. Interrupt also pauses the goal (user stopped it).
		if goal == "" || done {
			break
		}
		if turnCtx.Err() != nil {
			s.PauseGoal()
			break
		}

		// Goal still active and unconfirmed: re-feed it and run again.
		if !s.appendGoalReminder(time.Now()) {
			break
		}
		afterGoalReminder = true
		if s.callbacks.OnStatus != nil {
			s.callbacks.OnStatus("Goal not yet met — continuing…")
		}
	}

	if s.callbacks.OnResponse != nil {
		s.callbacks.OnResponse(response)
	}

	if s.hooks != nil {
		s.hooks.Fire(s.ctx, hooks.EventStop, "", map[string]any{"event": "Stop"})
	}

	// Auto-compaction: if the last request crossed the configured fraction of
	// the context window, summarize older turns. Never fail the user's turn.
	promptTokens := 0
	if s.fragment.Status != nil {
		promptTokens = s.fragment.Status.LastUsage.PromptTokens
	}
	// Not when the tool schemas alone are over the budget: the next request
	// would cross the trigger again whatever the summary kept.
	if s.shouldCompactNow(promptTokens) && !s.autoCompactBlocked(estimateTokens([]openai.ChatCompletionMessage{turnUser})) {
		if s.callbacks.OnStatus != nil {
			s.callbacks.OnStatus("Compacting conversation…")
		}
		cb, ca, cerr := s.compactHistory(turnCtx)
		if cerr != nil {
			xlog.Warn("auto-compaction failed", "error", cerr)
			s.compactFailed(cerr)
		} else if cb == ca {
			s.compactFailed(errNothingToCompact)
		} else {
			// Compaction dropped the head of the conversation, which
			// may have included the model's read of AGENTS.md and other
			// project instruction files. The system prompt still
			// mentions them, but the model may start tool-calling
			// without re-reading. Flag for a one-time soft nudge at
			// the start of the next turn.
			s.historyMu.Lock()
			s.contextNudgePending = true
			s.historyMu.Unlock()
			if s.callbacks.OnCompactDone != nil {
				s.callbacks.OnCompactDone(cb, ca)
			}
		}
	}

	// One turn per completed SendMessage, counted after the goal loop rather
	// than inside it: a goal that took five ExecuteTools runs is still one
	// exchange the user asked for.
	//
	// Tokens are counted on every run — including the interrupted and failed
	// ones, which return above and add their spend there — while Turns counts
	// only exchanges that completed. So an interrupted session can hold tokens
	// with a lower turn count, and that asymmetry is deliberate: the backend
	// was paid either way, but the user only got the answers it finished.
	s.countTurn()

	return response, nil
}

// Warm issues the same request the next SendMessage would build — same system
// prompt, same tool schemas, same model — capped at one output token, so the
// server prefills and caches the prompt prefix.
//
// It does not touch s.fragment or s.messages and fires no callbacks: nothing
// enters the transcript and the UI never sees it. It honors ctx, so a user who
// sends a message mid-prime cancels it rather than queueing behind it.
//
// The prefix must match the real request to hit the cache, which is why this
// builds through toolOptions rather than assembling its own list. Note that a
// nil error only means the request was accepted — the server may or may not
// have retained the prefix.
func (s *Session) Warm(ctx context.Context) error {
	// Take runMu only to read the goal, and release it before the network call.
	// Holding it across a prime would block Interrupt and the injection path for
	// the whole prefill. Do not "fix" a prime/turn race by widening this without
	// measuring what it blocks.
	goal := s.activeGoal()

	s.historyMu.Lock()
	sys := s.systemPrompt
	s.historyMu.Unlock()

	f := cogito.NewEmptyFragment()
	if sys != "" {
		f = f.AddMessage("system", sys)
	}
	// A minimal user turn: the prime and the real first message diverge only at
	// this content, so the server reuses the whole system-plus-tools prefix.
	f = f.AddMessage("user", "hi")

	// One snapshot for the prime, for the same reason SendMessage takes one:
	// the prefix is only worth caching for the model that will actually be
	// asked for it.
	llm, mainModel := s.currentLLM()

	opts := append([]cogito.Option{cogito.WithContext(ctx)}, s.toolOptions(ctx, goal, mainModel)...)
	// cogito.Prefill rejects force reasoning outright: with it on, the real
	// turn's first request is a reasoning call this prime does not reproduce.
	// Pass the flag through so that refusal surfaces here rather than letting
	// Warm cache a prefix nothing will ask for and report success.
	if s.cogitoOptions.ForceReasoning {
		opts = append(opts, cogito.WithForceReasoning())
	}

	if err := cogito.Prefill(ctx, llm, f, opts...); err != nil {
		return err
	}
	// Priming the prefix is Warm's entire purpose, so a successful prime is by
	// definition the prefix having been sent to the model. A failed or cancelled
	// prime leaves the session cold, as it should.
	s.prefixWarm.Store(true)
	return nil
}

// GetMessages returns all messages in the conversation
func (s *Session) GetMessages() []Message {
	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	messages := []Message{}
	for _, msg := range s.messages {
		messages = append(messages, Message{
			Role:    msg.Role,
			Content: msg.Content,
		})
	}
	return messages
}

// allClients returns every connected MCP client (built-ins + skills + config
// servers). Called from the turn goroutine. Reload mutates these only at turn
// start (and is deferred while background sub-agents run, see
// applyPendingReload), so it does not race with detached agents and no lock is
// needed.
//
// The order here is load-bearing, not cosmetic: it decides the order of the
// tool definitions in the request, which the chat template renders into the
// prompt ahead of the user's turn. Ranging cfgClients (a map) directly made
// that order random per turn, so roughly every other request moved the token
// prefix and lost the server's KV cache for the whole system+tools block — a
// full reprocess, seconds of it on CPU. Config servers are therefore emitted
// by sorted name, which is stable across turns *and* across restarts.
func (s *Session) allClients() []*mcp.ClientSession {
	out := append([]*mcp.ClientSession{}, s.clients...)
	if s.skillsClient != nil {
		out = append(out, s.skillsClient)
	}
	for _, name := range slices.Sorted(maps.Keys(s.cfgClients)) {
		out = append(out, s.cfgClients[name])
	}
	if s.artifactClient != nil {
		out = append(out, s.artifactClient)
	}
	return out
}

// ReconcileMCPServers connects newly-desired config MCP servers and closes ones
// no longer desired (or whose command/args changed). Connect failures are
// logged and skipped so one bad server never breaks the session. Called from
// Reload at turn start (deferred while background sub-agents run), so closing a
// client session here cannot race with a detached agent still using it.
func (s *Session) ReconcileMCPServers(desired map[string]types.MCPServer) error {
	for name, sess := range s.cfgClients {
		if d, ok := desired[name]; !ok || !reflect.DeepEqual(d, s.cfgServers[name]) {
			_ = sess.Close()
			delete(s.cfgClients, name)
			delete(s.cfgServers, name)
			s.invalidateSchemaCosts()
			// The closed server may be the one that replaced an artifact
			// tool. The next tool listing records the ones that still do.
			s.provenanceMu.Lock()
			s.replacedTools = nil
			s.provenanceMu.Unlock()
		}
	}
	for name, srv := range desired {
		if _, ok := s.cfgClients[name]; ok {
			continue
		}
		s.invalidateSchemaCosts()
		transport := wizmcp.TransportForServer(srv)
		// Deliberately pass s.ctx (the session's long-lived context) directly,
		// with no per-connect timeout. The go-sdk's mcp.Client.Connect stores the
		// context it is given for the connection's ENTIRE lifetime (not just the
		// initial handshake): it derives a cancellable context from it and uses
		// that to drive the background "hanging GET" SSE listener and reconnect
		// machinery. A timeout- (or otherwise short-lived) context here would tear
		// down that background listener shortly after connecting, so a later tool
		// call that needs to re-establish its SSE stream fails with the real,
		// user-reported error chain: `hanging GET: failed to reconnect ...
		// context canceled` on a server that is otherwise connected and healthy.
		// This mirrors the built-in host-tool connect path in NewSession, which
		// also hands Connect the raw session context.
		sess, err := s.mcpClient.Connect(s.ctx, transport, nil)
		if err != nil {
			xlog.Warn("self-config: MCP server failed to connect", "name", name, "error", err)
			continue
		}
		s.cfgClients[name] = sess
		s.cfgServers[name] = srv
	}
	return nil
}

// SetSkills rebuilds the in-memory skills MCP server so load_skill advertises
// the given skills, swapping its client. An empty list tears the server down.
// Called from Reload at turn start (deferred while background sub-agents run),
// so closing the old skills client cannot race with a detached agent.
func (s *Session) SetSkills(skills []types.Skill) error {
	s.invalidateSchemaCosts()
	if s.skillsClient != nil {
		_ = s.skillsClient.Close()
		s.skillsClient = nil
	}
	s.skills = skills
	if len(skills) == 0 {
		return nil
	}
	serverT, clientT := mcp.NewInMemoryTransports()
	go func() {
		if err := wizmcp.StartSkillsMCPServer(s.ctx, serverT, skills); err != nil {
			xlog.Warn("self-config: skills MCP server error", "error", err)
		}
	}()
	sess, err := s.mcpClient.Connect(s.ctx, clientT, nil)
	if err != nil {
		return err
	}
	s.skillsClient = sess
	return nil
}

// Reload re-wires every reloadable part of the session from cfg. It closes MCP
// client sessions and mutates session state read by the turn goroutine and by
// detached sub-agents, so it must run at turn start in the turn goroutine and is
// deferred while background sub-agents run (see applyPendingReload). It must not
// run concurrently with a running turn or a live detached agent.
func (s *Session) Reload(cfg types.Config) error {
	_ = s.ReconcileMCPServers(cfg.MCPServers)
	_ = s.SetSkills(cfg.Skills)
	s.agentDefs = toCogitoDefinitions(cfg.Agents)
	s.agentModels = agentModelSet(s.agentDefs)
	s.hooks = hooks.New(cfg.Hooks)
	{
		// Empty prompts historically omit legacy tool and identity suffixes.
		// Add the applicable delegation contract without enabling those too.
		prompt := s.agentDelegationGuidance()
		model := s.Model()
		if cfg.Prompt != "" {
			prompt = cfg.GetPrompt() + s.loadedSkills + s.hookContext + s.agentModelGuidance() + prompt
			prompt += s.harnessIdentity(cfg)
			prompt += modelIdentity(model)
		}
		// Guarded: applyProvider restamps the prompt from the UI goroutine.
		s.historyMu.Lock()
		s.systemPrompt = prompt
		s.stampedModel = model
		s.historyMu.Unlock()
	}
	// Guarded because SetModel writes s.compaction.MaxContextTokens under the
	// same lock when it re-detects the window for a new model. Reload runs at
	// turn start on the turn goroutine, but SetModel runs on whichever
	// goroutine drives the UI, so the two can overlap.
	s.modelMu.Lock()
	s.compaction = cfg.Compaction
	s.modelMu.Unlock()
	// Guarded, unlike its neighbours: the manipulator reads the policy from
	// inside cogito's loop, so a reload that lands while any part of a turn is
	// still winding down would otherwise be a data race.
	s.prunedMu.Lock()
	s.pruning = cfg.ToolOutputPruning
	s.prunedMu.Unlock()
	// Tool-output limits: same reasoning as pruning — the MCP tool handlers
	// read this from inside cogito's loop, so a reload that lands while a
	// turn is winding down would otherwise be a data race.
	s.outputLimitsMu.Lock()
	s.outputLimits = cfg.ToolOutputLimits
	s.outputLimitsMu.Unlock()
	return nil
}

// requestReload marks the session dirty; the next SendMessage applies it.
func (s *Session) requestReload() {
	s.reloadMu.Lock()
	s.pendingReload = true
	s.reloadMu.Unlock()
}

// applyPendingReload, if a reload was requested, recomputes the effective config
// and re-wires the session. Runs at the start of a turn, in the turn goroutine.
// It DEFERS the reload while background sub-agents are still running: Reload
// closes MCP client sessions and mutates session state (s.hooks, s.skillsClient,
// s.cfgClients, s.agentDefs) that detached agents — which outlive their spawning
// turn — continue to read, so reconfiguring under them would race or use a closed
// session. The dirty flag stays set, so the reload is retried on a later turn
// once no background agents are live. The flag is cleared only after a
// SUCCESSFUL reload, so a failed reload is retried on the next turn.
func (s *Session) applyPendingReload() {
	s.reloadMu.Lock()
	pending := s.pendingReload
	s.reloadMu.Unlock()
	if !pending || s.configurator == nil {
		return
	}
	if s.agentManager != nil && s.agentManager.HasRunning() {
		return // defer; pendingReload stays set, retried next turn
	}
	eff, err := s.configurator.EffectiveConfig()
	if err != nil {
		xlog.Warn("self-config: effective config", "error", err)
		return // leave flag set, retried next turn
	}
	if err := s.Reload(eff); err != nil {
		xlog.Warn("self-config: reload", "error", err)
		return // leave flag set, retried next turn
	}
	s.reloadMu.Lock()
	s.pendingReload = false
	s.reloadMu.Unlock()
}

// Close closes the session and cleans up resources
func (s *Session) Close() error {
	if s.ownsArtifacts {
		defer s.artifacts.Close()
	}
	if s.background != nil {
		s.background.close()
	}
	if s.goalSupervisor != nil {
		s.goalSupervisor.close()
	}
	s.turnMu.Lock()
	if s.turnCancel != nil {
		s.turnCancel()
	}
	s.turnMu.Unlock()
	select {
	case s.inject <- openai.ChatCompletionMessage{Role: openai.ChatMessageRoleSystem, Content: "session closed"}:
	default:
	}
	s.shellEventsMu.Lock()
	s.shellEventsDone = true
	if s.stopShellEvents != nil {
		s.stopShellEvents()
		s.stopShellEvents = nil
	}
	s.shellEventsMu.Unlock()
	var firstErr error
	for _, client := range s.clients {
		if err := client.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if s.skillsClient != nil {
		_ = s.skillsClient.Close()
	}
	if s.artifactClient != nil {
		_ = s.artifactClient.Close()
	}
	for _, c := range s.cfgClients {
		_ = c.Close()
	}
	if s.lspManager != nil {
		_ = s.lspManager.Close()
	}
	// The durable half of the exit summary. In tmux-widget mode the pane
	// vanishes before anyone can read the printed line, and a benchmark harness
	// wants to parse this rather than scrape a terminal.
	//
	// A warning, not a returned error, and deliberately unlike the hard failure
	// in NewSession: the session is already over, so there is nothing left to
	// refuse — failing here would only turn a lost report into a lost shutdown.
	//
	// Usage() snapshots under its own lock, so the numbers are always
	// self-consistent, but a Close that races a still-running turn (a second
	// Ctrl+C in the TUI goes straight here) will miss whatever that turn folds
	// in afterwards: the file is a floor on the spend and never an
	// overstatement, matching SessionUsage's documented contract.
	if s.traceDir != "" {
		if err := trace.WriteUsage(s.traceDir, s.Usage()); err != nil {
			xlog.Warn("trace: failed to write usage.json", "dir", s.traceDir, "error", err)
		}
	}
	// s.tracer is nil when tracing is disabled; Close is nil-safe.
	if err := s.tracer.Close(); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

// ensureSystemPrompt adds the system prompt to the persistent fragment only if
// it is not already there. s.fragment persists across turns, so re-adding it
// every turn would accumulate N identical system messages; cogito merges those
// into a position-0 block that grows each turn and defeats the server's
// prompt-prefix KV cache (full re-prefill every message). Add it once.
//
// It is a method rather than four inline lines because there are now TWO places
// that must hold this invariant, and only one of them is obvious. SendMessage
// calls it once per turn, above the goal loop. compactHistory REPLACES the
// fragment with [summary] + tail — and renderMessages skips system content, so
// the prompt is neither kept nor summarised — which means the overflow
// recovery's `continue` re-enters the loop with the identity, working
// directory, skills index and tool guidance all gone, silently, on the one path
// whose whole purpose is to complete the turn. Any future caller that rebuilds
// the fragment mid-turn has the same duty; giving the rule a name is what makes
// it possible to discharge.
//
// Appending is enough even though the prompt belongs at position 0: cogito's
// normalizeSystemMessages hoists every system message into a single deduped
// block at the front before the request goes out.
//
// When the prompt changed since it was last added (a /model or /endpoint
// switch restamps the model it names, a /skill load, a reload), the old copy
// is replaced in place rather than left next to the new one, so the context
// never carries two system prompts that disagree.
func (s *Session) ensureSystemPrompt() {
	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	prompt := s.systemPrompt
	if prompt == "" {
		return
	}
	if fragmentHasSystemContent(s.fragment, prompt) {
		s.sentSystemPrompt = prompt
		return
	}
	if s.sentSystemPrompt != "" {
		for i, m := range s.fragment.Messages {
			if m.Role == "system" && m.Content == s.sentSystemPrompt {
				msgs := append([]openai.ChatCompletionMessage(nil), s.fragment.Messages...)
				msgs[i].Content = prompt
				s.fragment = replaceMessages(s.fragment, msgs)
				s.sentSystemPrompt = prompt
				return
			}
		}
	}
	s.fragment = s.fragment.AddMessage("system", prompt)
	s.sentSystemPrompt = prompt
}

// maybeInjectContextNudge injects a one-time user-role nudge to re-read
// project instruction files (AGENTS.md, CLAUDE.md, etc.) when the
// conversation was compacted at the end of the previous turn and the model
// has not yet re-read any of those files in the current turn. The nudge is
// soft: it adds a user-role message to the fragment but does not block or
// redirect the tool call that triggered it. If no context files are detected
// in the working directory, the nudge is skipped.
func (s *Session) maybeInjectContextNudge() {
	s.historyMu.Lock()
	pending := s.contextNudgePending
	s.historyMu.Unlock()
	if !pending {
		return
	}
	files := types.DetectContextFiles(s.workingDir)
	if len(files) == 0 {
		s.historyMu.Lock()
		s.contextNudgePending = false
		s.historyMu.Unlock()
		return
	}
	s.historyMu.Lock()
	s.contextNudgePending = false
	s.historyMu.Unlock()
	listed := strings.Join(files, ", ")
	s.fragment = s.fragment.AddMessage("user",
		"Reminder: the conversation was just compacted. "+
			"You may have lost track of project instructions. "+
			"Re-read "+listed+" before continuing with tool calls, "+
			"then proceed.")
}

// trackContextFileRead clears the post-compaction nudge flag when the model
// calls the read tool on a path whose base name matches a detected project
// instruction file (AGENTS.md, CLAUDE.md, NIB.md, GEMINI.md). This means:
// if the model re-reads the context file on its own, no nudge fires.
func (s *Session) trackContextFileRead(toolName, argsJSON string) {
	if toolName != "read" {
		return
	}
	s.historyMu.Lock()
	pending := s.contextNudgePending
	s.historyMu.Unlock()
	if !pending {
		return
	}
	var args struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil || args.Path == "" {
		return
	}
	base := filepath.Base(args.Path)
	for _, name := range types.ContextFileNames() {
		if base == name {
			s.historyMu.Lock()
			s.contextNudgePending = false
			s.historyMu.Unlock()
			return
		}
	}
}

// fragmentHasSystemContent reports whether the fragment already carries a system
// message with exactly this content, so SendMessage can add the system prompt
// once instead of duplicating it every turn (which would defeat the model
// server's prompt-prefix cache).
func fragmentHasSystemContent(f cogito.Fragment, content string) bool {
	for _, m := range f.Messages {
		if m.Role == "system" && m.Content == content {
			return true
		}
	}
	return false
}

// Model returns the model the session is currently using. Safe to call from
// another goroutine while a turn is running.
func (s *Session) Model() string {
	s.modelMu.RLock()
	defer s.modelMu.RUnlock()
	return s.llmModel
}

// ToolCount returns a best-effort count of registered tools: built-in tools
// (gated by the BuiltinTools allowlist) plus MCP-sourced tools discovered so
// far. MCP tools are discovered lazily during the first turn, so the count
// starts at the built-in baseline and grows once tools are enumerated.
func (s *Session) ToolCount() int {
	n := 0
	for _, name := range agentToolNames {
		if s.toolEnabled(name) {
			n++
		}
	}
	if s.runCode && s.toolEnabled("run_code") {
		n++
	}
	// Built-in tools the Session registers directly.
	builtins := []string{
		"ask_user", "agent_logs",
		"schedule_wakeup",
		"cron", "cron_list", "cron_delete", "cron_pause", "cron_resume", "cron_trigger",
		"wait_for", "wait_agents",
		"read_image", "transcribe_audio", "read_video",
		"memory", "spill_read", "index", "repo_map", "tree", "lsp", "todo_write",
	}
	for _, name := range builtins {
		if s.toolEnabled(name) && !(name == "ask_user" && s.AutoApprove()) {
			n++
		}
	}
	// Self-config tools (list_plugins, install_plugin, etc.).
	for _, d := range selfConfigToolDefs(s.configurator, s.requestReload) {
		if s.toolEnabled(d.name) {
			n++
		}
	}
	// MCP-sourced tools discovered so far (populated lazily during turns).
	s.provenanceMu.Lock()
	n += len(s.externalToolNames)
	s.provenanceMu.Unlock()
	return n
}

// currentLLM returns the client and the model name it was built for as one
// snapshot, so a caller can never pair a client with the wrong model name.
// Callers that need both for a whole turn must take the snapshot once, up
// front: SetModel can land at any point inside a turn.
func (s *Session) currentLLM() (cogito.LLM, string) {
	llm, model, _ := s.currentLLMGeneration()
	return llm, model
}

// currentLLMGeneration also captures the provider generation under the same
// lock. Turn results must carry this identity when learning backend limits:
// different endpoints can serve the same model name with different limits.
func (s *Session) currentLLMGeneration() (cogito.LLM, string, uint64) {
	s.modelMu.RLock()
	defer s.modelMu.RUnlock()
	return s.llm, s.llmModel, s.modelGeneration
}

// SetModel switches the session to a different model, rebuilding the LLM client
// the same way NewSession does: same endpoint and credentials, same
// per-request metadata and reasoning effort, same trace wrapper when tracing is
// on. Relabelling the existing client would not switch anything, and rebuilding
// without re-applying that configuration would silently drop it.
//
// Conversation history is kept: nib is built around persistent context, and
// /compact exists when history needs trimming. Sub-agents follow automatically,
// because newAgentLLM resolves against the session model. The prefix-warm flag
// does not: the new model has never seen this session's prefix.
//
// A turn already in flight finishes on the client it started with (see
// currentLLM); the switch applies from the next turn. Safe to call from another
// goroutine while a turn is running.
//
// The pick applies to this session only and is not written to provider.json.
// Every nib process reads that file at startup, so a pick saved there would
// switch every session started afterwards, including ones running in other
// terminals. An endpoint pick (SwitchProvider) is still saved.
func (s *Session) SetModel(name string) error {
	provider := s.resolvedSessionProvider()
	provider.Model = name
	if err := s.applyProvider(provider, ""); err != nil {
		xlog.Error("could not switch model", "model", name, "error", err)
		return err
	}
	return nil
}

// ResetModel puts the session back on the model the current endpoint itself
// names, and reports that model. It also drops a model saved for the
// endpoint in provider.json (an endpoint pick made with a model, or a /model
// pick saved by an older nib), so the next session starts on the endpoint's
// own model too: nib never edits config.yaml, so the yaml's own model is
// restored by forgetting the pick rather than by rewriting config.yaml.
func (s *Session) ResetModel() (string, error) {
	id := s.EndpointID()
	p, err := s.endpoints.Config(id)
	if err != nil {
		return "", err
	}
	if p.Model == "" {
		return "", fmt.Errorf("%s names no model of its own: pick one with /model", id)
	}
	if err := s.applyProvider(p, id); err != nil {
		return "", err
	}
	if err := s.writeSaved(id, ""); err != nil {
		xlog.Warn("could not clear the saved model", "endpoint", id, "error", err)
	}
	return p.Model, nil
}

// applyProvider rebuilds the session LLM for provider (see SetModel). A
// non-empty id also records which picker entry is now current.
func (s *Session) applyProvider(provider types.ModelProviderConfig, id string) error {
	// Built outside the lock: every input is construction-time state, so
	// nothing here needs to be ordered against a reader.
	name := provider.Model
	llm, err := llmprovider.NewWithStore(provider, s.credStore)
	if err != nil {
		return err
	}
	// Read capabilities before tracing wraps the client and hides them.
	outCap := factoryOutputCap(llm, provider, s.credStore)
	limitsProvider, _ := llm.(llmprovider.ModelLimitsProvider)
	if s.tracer != nil {
		llm = trace.NewRecordingLLM(llm, s.tracer, name, "")
	}

	s.modelMu.Lock()
	s.llm = llm
	s.modelLimitsProvider = limitsProvider
	s.modelGeneration++
	s.learnedWindow, s.learnedWindowModel = 0, ""
	s.llmModel = name
	s.mainProvider = provider
	// The new model's context window and output cap are asked for at the start
	// of the next turn (ensureModelLimits), not here: switching model must not
	// block on the network, and a switch made offline still has to work. Clear
	// limitsFor so ensureModelLimits re-runs for this selection. Reset an
	// auto-detected window to the safe fallback so the gauge cannot keep showing
	// the previous model's value while discovery is pending.
	s.limitsFor = ""
	if s.compactionAutoDetected {
		s.compaction.MaxContextTokens = fallbackContextSize(s.mainProvider)
	}

	s.outputCap = outCap
	if id != "" {
		s.endpointID = id
	}
	s.modelMu.Unlock()

	// Restamp the model the system prompt names. The next turn's
	// ensureSystemPrompt puts the new prompt in place of the old one.
	s.historyMu.Lock()
	if s.stampedModel != "" && s.stampedModel != name {
		s.systemPrompt = strings.Replace(s.systemPrompt, modelIdentity(s.stampedModel), modelIdentity(name), 1)
		s.stampedModel = name
	}
	s.historyMu.Unlock()

	// The new model has never been asked for this session's prefix, so it is
	// genuinely cold. Unlike a server restart or a KV eviction, which the
	// session cannot see, a switch is something we know about, and PrefixWarm
	// prefers a redundant "preparing" label over a silent minute.
	s.prefixWarm.Store(false)

	return nil
}

// ListModels returns the model IDs the configured endpoint advertises, so a UI
// can offer them for /model. A failing endpoint surfaces as an error rather
// than an empty list.
func (s *Session) ListModels(ctx context.Context) ([]string, error) {
	return s.listModels(ctx, s.resolvedSessionProvider())
}

func (s *Session) listModels(ctx context.Context, provider types.ModelProviderConfig) ([]string, error) {
	ids, _, err := s.modelChoices(ctx, provider)
	return ids, err
}

// modelChoices lists provider's models and whether the list is partial (a
// suggestion that other names may be valid beside; see
// llmprovider.ListModelChoices).
func (s *Session) modelChoices(ctx context.Context, provider types.ModelProviderConfig) ([]string, bool, error) {
	return llmprovider.ListModelChoices(ctx, provider, s.credStore)
}

// fetchEndpointModels populates s.endpointModels with the model IDs the
// endpoint advertises. Called lazily by allowedAgentModels on the first
// spawn_agent (not during NewSession, so session init makes no HTTP call).
// Best-effort: on failure (endpoint unreachable, Codex without a configured
// model, timeout) endpointModels stays nil and sub-agent model resolution
// falls back to config-configured models only.
func (s *Session) fetchEndpointModels(ctx context.Context) {
	listCtx, cancel := context.WithTimeout(ctx, ModelListTimeout)
	defer cancel()
	models, err := s.ListModels(listCtx)
	if err != nil {
		return
	}
	s.endpointModels = models
}

// agentModelGuidance returns a system-prompt suffix that advertises the
// endpoint-served models available for the spawn_agent `model` argument, so the
// LLM picks real names instead of inventing ones. Returns "" when there is
// nothing to say: spawn_agent disabled, no endpoint models, or the only model
// served is the main model (nothing to choose from).
//
// The listing is capped so an endpoint that serves hundreds of models (e.g.
// OpenRouter) does not bloat the system prompt. A user who needs a model beyond
// the cap can configure it as an agent type.
func (s *Session) agentModelGuidance() string {
	if !s.toolEnabled("spawn_agent") || len(s.endpointModels) == 0 {
		return ""
	}
	main := s.Model()
	var others []string
	for _, m := range s.endpointModels {
		if m != main {
			others = append(others, m)
		}
	}
	if len(others) == 0 {
		return ""
	}
	const cap = 30
	shown := others
	truncated := false
	if len(shown) > cap {
		shown = shown[:cap]
		truncated = true
	}
	b := "\n\nModels available for the spawn_agent `model` argument (omit it to use the current model " + main + "): " + strings.Join(shown, ", ")
	if truncated {
		b += fmt.Sprintf(", and %d more (use /models to see the full list)", len(others)-cap)
	}
	b += "."
	return b
}

// harnessIdentity returns the version/harness identity string appended to the
// system prompt. It tells the model exactly what version of nib it is running
// as, so it can report this when asked and avoid fabricating version numbers.
// The version and commit are injected at build time via ldflags (see
// .goreleaser.yaml); a locally-built binary reports "dev (local build)".
func (s *Session) harnessIdentity(cfg types.Config) string {
	prog := types.ProgramNameOr(cfg.ProgramName)
	v := internal.PrintableVersion()
	v = strings.TrimSpace(v)
	if v == "()" || v == "" {
		v = "dev (local build)"
	}
	return fmt.Sprintf("\n\nYou are running as %s %s. When the user asks about your version, report this exactly. Do not fabricate version numbers.", prog, v)
}

// modelIdentity returns the system-prompt line that names the model the
// session runs on, so the model can say which model it is without guessing.
// applyProvider finds it by its exact text to restamp it on a switch.
func modelIdentity(model string) string {
	if model == "" {
		return ""
	}
	return fmt.Sprintf("\n\nYou are running on the model %s. When the user asks which model you are, report this exactly.", model)
}

// ModelListTimeout bounds the endpoint lookup behind /model and /models. Both
// front ends run that lookup on the goroutine that draws the prompt, so an
// endpoint that accepts the connection and then never answers would otherwise
// freeze the UI with no way out.
//
// It is deliberately short. In the TUI this is the only synchronous network
// call on the Update goroutine, so the whole interface, Ctrl+C included, stops
// responding for as long as it runs: the bound is a responsiveness budget, not
// a patience budget. A listing that a local endpoint cannot produce in three
// seconds is a listing the user is better off not waiting for, and the
// degraded outcome is mild (a switch that goes through unverified, never a
// refusal).
const ModelListTimeout = 3 * time.Second

// FormatModelList renders a model listing, marking the current model. Order is
// the endpoint's own; the caller decides whether to sort.
func FormatModelList(models []string, current string) string {
	if len(models) == 0 {
		return "no models available\n"
	}
	var b strings.Builder
	for _, m := range models {
		if m == current {
			b.WriteString("* ")
		} else {
			b.WriteString("  ")
		}
		b.WriteString(m)
		b.WriteByte('\n')
	}
	return b.String()
}

// FormatProviderModelList is FormatModelList headed by the provider that
// serves the list ("Regolo models:"). /models lists the current provider's
// models only; naming it keeps a /login selection and config.yaml's endpoint
// from being mistaken for one another, and hints that another provider's
// models are one /login away.
func FormatProviderModelList(providerName string, models []string, current string) string {
	return providerName + " models:\n" + FormatModelList(models, current)
}

// UnservedModelError is what SwitchModel returns when the endpoint's listing
// does not contain the requested name.
//
// It keeps the headline and the listing separate instead of pre-joining them
// into one message, because the two halves want different rendering: the TUI
// word-wraps error text, which strips the listing's indent column and
// truncates long model IDs, while a fenced block survives verbatim. A front
// end with no such distinction can just use Error().
type UnservedModelError struct {
	Name    string   // the name the user asked for
	Models  []string // what the endpoint does serve
	Current string   // the session's model, marked in the listing
}

// Headline is the one-line explanation, safe to wrap.
func (e *UnservedModelError) Headline() string {
	return fmt.Sprintf("model %q is not served by this endpoint. Available:", e.Name)
}

// Listing is the column-aligned model list, which must NOT be re-wrapped.
func (e *UnservedModelError) Listing() string {
	return FormatModelList(e.Models, e.Current)
}

func (e *UnservedModelError) Error() string {
	return e.Headline() + "\n" + strings.TrimRight(e.Listing(), "\n")
}

// SwitchModel is the checked entry point behind /model <name>: it validates the
// name against what the endpoint advertises and only then calls SetModel. It
// returns the notice to show the user, or an error to show instead. Both front
// ends go through it, so the policy and its wording cannot drift between them.
//
// SetModel's own error only covers rebuilding the LLM client (a bad
// provider config), not an unserved model name — without validating here, a
// typo would switch happily and surface a turn later as a 404 from the
// backend, with nothing pointing at the cause. Validating here turns that
// into an immediate message that names the models the endpoint does serve.
//
// A lookup that fails does NOT veto the switch. The list is a convenience, and
// a user asking for a different model may well be asking precisely because
// something is wrong with the endpoint right now; refusing would leave them
// stuck. The same goes for an endpoint that answers with an empty list. Both
// cases switch (unless SetModel itself errors) and say the name went
// unverified.
func (s *Session) SwitchModel(ctx context.Context, name string) (string, error) {
	return s.switchModel(ctx, name, false)
}

// SwitchUnlistedModel explicitly bypasses advertised-list membership for this
// switch only. It does not probe the model, alter listings or grant child access.
func (s *Session) SwitchUnlistedModel(ctx context.Context, name string) (string, error) {
	return s.switchModel(ctx, name, true)
}

func (s *Session) switchModel(ctx context.Context, name string, unlisted bool) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("usage: /model <name>")
	}

	if err := ctx.Err(); err != nil {
		return "", err
	}
	if unlisted {
		if len(strings.Fields(name)) != 1 || strings.HasPrefix(name, "-") {
			return "", errors.New("usage: /model --unlisted <exact-id>")
		}
		if err := s.SetModel(name); err != nil {
			return "", err
		}
		return "model: " + name + " (unverified: the provider decides)", nil
	}
	lookupCtx, cancel := context.WithTimeout(ctx, ModelListTimeout)
	models, partial, err := s.modelChoices(lookupCtx, s.resolvedSessionProvider())
	cancel()

	if err := ctx.Err(); err != nil {
		return "", err
	}
	switch {
	case partial && !slices.Contains(models, name):
		if serr := s.SetModel(name); serr != nil {
			return "", serr
		}
		return "model: " + name + " (not in the suggested list; the provider decides)", nil
	case err != nil:
		if serr := s.SetModel(name); serr != nil {
			return "", serr
		}
		return "model: " + name + " (unverified: " + err.Error() + ")", nil
	case len(models) == 0:
		if serr := s.SetModel(name); serr != nil {
			return "", serr
		}
		return "model: " + name + " (unverified: the endpoint advertises no models)", nil
	case !slices.Contains(models, name):
		return "", &UnservedModelError{Name: name, Models: models, Current: s.Model()}
	}

	if serr := s.SetModel(name); serr != nil {
		return "", serr
	}
	return "model: " + name, nil
}

// LoginList returns a human-readable list of loginable providers and whether
// each is currently logged in. Used by the /login slash command (no args) in
// both the CLI REPL and TUI.
func (s *Session) LoginList() string {
	defs := provider.Loginable()
	creds, err := s.credStore.All()
	if err != nil {
		return "error reading credentials: " + err.Error()
	}
	credMap := make(map[string]auth.Credential, len(creds))
	for _, c := range creds {
		credMap[c.ProviderID] = c
	}
	var b strings.Builder
	b.WriteString("Providers with login:\n")
	for _, d := range defs {
		status := "not logged in"
		if c, ok := credMap[d.ID]; ok {
			status = "logged in: " + c.DisplayLabel()
		}
		fmt.Fprintf(&b, "  %-12s  %s  (%s)  [%s]\n", d.ID, d.Name, d.LoginKind, status)
	}
	b.WriteString("\nRun: /login <provider>")
	return b.String()
}

// Logout deletes the stored credential for the given provider and returns a
// status message. Used by the /logout <provider> slash command.
func (s *Session) Logout(providerID string) (string, error) {
	def, ok := provider.Get(providerID)
	if !ok {
		return "", fmt.Errorf("unknown provider %q", providerID)
	}
	_, exists, err := s.credStore.Get(def.ID)
	if err != nil {
		return "", err
	}
	if !exists {
		return "", fmt.Errorf("not logged in to %s", def.ID)
	}
	if err := s.credStore.Delete(def.ID); err != nil {
		return "", err
	}
	notice := fmt.Sprintf("Logged out of %s (%s)", def.Name, def.ID)
	if s.EndpointID() != def.ID {
		return notice, nil
	}
	// The session was talking to this provider: leaving it selected would
	// keep a credential-less endpoint as the startup default, and the next
	// session would silently change model instead.
	if err := s.SwitchProvider(endpoint.DefaultID, ""); err != nil {
		// The return switch itself failed (e.g. config.yaml names no model),
		// so the session is stranded ON def with its credential just deleted.
		// Say so rather than the plain success notice: swallowing this left
		// the user believing they were safely back on config.yaml while
		// /login pointed at a command (/login) that no longer switches
		// endpoints at all.
		return notice + fmt.Sprintf(" · still on %s with no login now (%v) · pick another with /endpoint", def.Name, err), nil
	}
	return notice + " · back on " + endpoint.DefaultName + " · model: " + s.Model(), nil
}

// StartLogin begins a login flow for the given provider. For OAuth-code and
// device-code providers, it returns a LoginFlow whose Complete method must be
// called asynchronously to finish the flow. For Copilot, it imports the token
// synchronously and returns a completed flow. For API-key providers, it
// returns an error directing the user to the CLI.
func (s *Session) StartLogin(ctx context.Context, providerID string) (*auth.LoginFlow, error) {
	def, ok := provider.Get(providerID)
	if !ok {
		return nil, fmt.Errorf("unknown provider %q", providerID)
	}
	switch def.LoginKind {
	case provider.LoginOAuthCode, provider.LoginDeviceCode:
		return auth.StartLogin(ctx, s.credStore, def)

	case provider.LoginCopilot:
		token, err := copilot.ResolveToken()
		if err != nil {
			return nil, fmt.Errorf("import copilot token: %w\nInstall gh CLI and run 'gh auth login', or set %s", err, def.EnvVar)
		}
		cred, err := auth.LoginAPIKey(s.credStore, def, token)
		if err != nil {
			return nil, err
		}
		return auth.NewLoginFlow(
			def.ID,
			"Imported Copilot token for "+def.Name,
			"",
			func(context.Context) (auth.Credential, error) { return cred, nil },
		), nil

	case provider.LoginAPIKey:
		return nil, fmt.Errorf("%s logs in with an API key: use SaveAPIKey", def.ID)

	default:
		return nil, fmt.Errorf("provider %s has no login flow", def.ID)
	}
}
