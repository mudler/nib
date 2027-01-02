<h1 align="center">
  <br>
  <img width="460" alt="nib" src="docs/images/logo.png" />
  <br>
</h1>

<p align="center">
  <b>A tiny, zero-dependency LLM agent harness that lives in your terminal.</b><br>
  One static binary. No runtime, no daemon, no cloud. Local-LLM friendly. Summon it anywhere with <code>Ctrl+Space</code>.
</p>

<p align="center">
  <img alt="License" src="https://img.shields.io/github/license/mudler/nib">
  <img alt="Go" src="https://img.shields.io/github/go-mod/go-version/mudler/nib">
  <img alt="Release" src="https://img.shields.io/github/v/release/mudler/nib?sort=semver">
  <img alt="CI" src="https://github.com/mudler/nib/actions/workflows/test.yml/badge.svg">
</p>

<p align="center">
  <a href="#why-nib">Why nib</a> •
  <a href="#quickstart">Quickstart</a> •
  <a href="#usage">Usage</a> •
  <a href="#plugins">Plugins</a> •
  <a href="#skills">Skills</a> •
  <a href="#configuration">Configuration</a> •
  <a href="#tool-approval">Tool Approval</a>
</p>

<p align="center">
  <img alt="nib in the terminal: ask a question, approve a command, get an answer" src="docs/images/demo-tui.gif" width="800">
</p>

---

## Why nib

Most LLM coding agents are big: a Node/Python runtime, a pile of dependencies, a login, a
background service. **nib is the opposite.** It's a single ~20 MB Go binary you drop on any
machine — laptop, server, container, a box you SSH'd into — and it just runs. Point it at
any OpenAI-compatible endpoint (including a local model) and press `Ctrl+Space`.

Small doesn't mean toy. nib is a real agent harness:

- **Tool use with approval** — it runs shell commands, but every call passes an approval gate you control.
- **Sub-agents** — delegate self-contained subtasks (`explore`, `plan`, …) that run in the foreground or background.
- **MCP** — connect any [Model Context Protocol](https://modelcontextprotocol.io/) server for extra tools, local or remote, with one command (`nib mcp add`).
- **Plugins** — installable packages that add MCP servers, sub-agents, prompt fragments, skills, slash commands, and lifecycle hooks. **Claude Code plugins work too.**
- **Skills** — install skill packs (e.g. [`obra/superpowers`](https://github.com/obra/superpowers)) and let the agent load them on demand.

Think of it as the **`fzf` for LLMs**: portable, keyboard-driven, composable, and out of your way.

| | nib | typical agent CLIs |
|---|---|---|
| Install | one static binary | runtime + package tree |
| Dependencies | **zero** | many |
| Local LLMs | first-class | varies |
| Summon | `Ctrl+Space`, anywhere | launch a session |
| Extend | plugins · skills · MCP | varies |
| Footprint | ~20 MB | hundreds of MB |

## Features

- **`Ctrl+Space` anywhere** — summon nib straight from your shell prompt; inline like `fzf`, or a tmux split when you're in tmux.
- **Two modes** — a polished TUI, or a plain `--cli` mode for pipes and scripts.
- **Step commentary** — the TUI shows assistant commentary once per step, whether it arrives as streamed chunks or a complete message.
- **Tool execution with approval** — the AI proposes commands; you approve, deny, edit, or trust for the session.
- **Classifier approval & reply suggestions** — a small local classifier (e.g. GLiNER on LocalAI) can approve safe calls for you, and suggests your next reply as grey text that `Tab` accepts.
- **Sub-agents & background jobs** — delegate to typed sub-agents; background them (`Ctrl+B`) and follow each one from the footer's activity strip (`Ctrl+G`).
- **Plugins** — `nib plugin install <git-url|local-path|zip|catalog-name>`; six contribution types; Claude-Code-plugin compatible.
- **Skills** — `nib skill install <git-url|local-path|zip|url|catalog-name>`; progressive-disclosure skill packs loaded on demand.
- **Catalog** — `nib skill browse` / `nib plugin browse` discover extensions from agentskills.io-compatible index sources; a starter catalog ships built in.
- **MCP protocol** — bring any external tool server.
- **tmux-native** — seamless splits and popups.
- **Multi-shell** — zsh, bash, and fish.
- **Zero dependencies** — one portable binary, trivial to install and upgrade.

## Quickstart

**1. Install**

```bash
curl -fsSL https://raw.githubusercontent.com/mudler/nib/master/install.sh | bash
```

<details>
<summary>Other ways to install</summary>

```bash
# zsh users
curl -fsSL https://raw.githubusercontent.com/mudler/nib/master/install.sh | zsh

# from source
git clone https://github.com/mudler/nib && cd nib && go build -o nib . && sudo mv nib /usr/local/bin/

# go install
go install github.com/mudler/nib@latest
```
</details>

**2. Configure** a model — `~/.config/nib/config.yaml`:

```yaml
model: gpt-4o-mini
api_key: your-api-key
base_url: https://api.openai.com/v1   # or your local endpoint, e.g. http://localhost:8080/v1
```

**3. Press `Ctrl+Space`** in your terminal (or just run `nib`). That's it.

### Logging in to providers (`nib login`)

`nib login <provider>` starts OAuth or requests an API key, depending on the provider.
nib saves each credential next to `config.yaml`. `nib login --list` shows what's
available and its status.

In the TUI, `/login` starts authentication for the selected provider, even if
a saved credential exists. Use `/endpoint` to reuse an existing login.

```bash
nib login anthropic          # Claude (OAuth)
nib login openai-codex       # ChatGPT Plus/Pro (OAuth)
nib login google-gemini-cli  # Google AI Studio (OAuth)
nib login xai-oauth          # xAI (device flow)
```

### Anthropic API keys and Claude subscriptions

The two Anthropic providers have separate identities:

| Provider ID | Login | Display name |
|---|---|---|
| `anthropic` | Claude Pro/Max OAuth | Claude (OAuth) |
| `anthropic-api-key` | Anthropic API key | Anthropic (API key) |

Credentials and endpoint selections stay separate. Logging in, switching, or
logging out of one identity does not replace or delete the other credential.
An existing OAuth selection stays unchanged until you select another endpoint.

To save an API key without opening a browser, run:

```bash
nib login anthropic-api-key
```

In the TUI, run `/login`, select **Anthropic (API key)**, and enter your key.
The form masks the key. Select a model after login to switch endpoints.
Use `/endpoint` to reuse saved credentials instead of logging in again.

To add a named endpoint, open `/endpoint` and select **+ add new**.
Choose **Anthropic (API key)** in **Add Endpoint**. Enter the name, model, and key, then submit the form.
The template uses `https://api.anthropic.com` and saves `provider: anthropic-api-key`.
The setup wizard offers two separate Anthropic choices:

- **Anthropic (Claude Pro/Max)** saves `provider: anthropic`. The API key is optional when you use saved OAuth credentials.
- **Anthropic (API key)** saves `provider: anthropic-api-key` and shows an API-key-required hint.

For Claude Pro/Max, run `nib login anthropic` first to save your OAuth credentials.
The wizard reuses that login; it does not start OAuth or open a browser.
Both choices check the connection through native `/v1/models` discovery, without running inference.
Switching presets resets the provider and API key fields, so the two choices do not carry over stale keys.

Alternatively, configure the default endpoint in `config.yaml`:

```yaml
provider: anthropic-api-key
model: claude-sonnet-4-5
api_key: your-api-key
```

`your-api-key` is a placeholder. The model ID is illustrative, not an entitlement guarantee.
Discovery and catalog metadata do not guarantee access to a model for your account.

At the official endpoint, nib resolves the API key in this order:

1. The saved `anthropic-api-key` API key.
2. The explicit `api_key` in the endpoint configuration.
3. The `ANTHROPIC_API_KEY` environment variable.

The `anthropic` OAuth credential never supplies or refreshes this identity's key.
If no key resolves, nib reports the login command and environment variable to use.
For API-key-only providers, nib skips an incompatible saved credential without refreshing or changing it.
Resolution continues with the explicit configuration key, then the environment variable.
Run `nib login anthropic-api-key` to replace it with an API key.
Provider authentication failures remain errors; nib does not fall back to OAuth.

For a custom `base_url`, set an explicit `api_key` for that endpoint.
Custom endpoints never inherit saved provider credentials or `ANTHROPIC_API_KEY`.
Without an explicit key, nib rejects the custom endpoint before sending a request.

The native Anthropic adapter currently uses nonstreaming `/v1/messages` requests,
including tool calls and tool results. The host uses its nonstreaming fallback
when the TUI requests streamed output; this adapter does not deliver token-by-token output.

**Over SSH**, the OAuth callback (a localhost HTTP server) can't receive
the browser redirect — the browser is on your laptop, the server is on the
remote machine. nib detects this and prints the exact `ssh -L` port-forward
command to run from your local machine.

**Paste fallback.** If the browser cannot reach nib after you log in (over
SSH without port forwarding, a browser on another machine, a firewall),
the browser shows a connection error. Copy the full URL from its address
bar and paste it into nib. `nib login` reads it from the terminal. In the
TUI, `/login` shows a "redirect URL" field in its waiting dialog: paste the
URL there and press Enter. This works for every OAuth provider that uses a
browser redirect.

For providers that support RFC 8628 device flow (Google, xAI, Kimi, Meta,
and others), `--device` skips the localhost callback entirely — no port
forwarding needed:

```bash
nib login google-gemini-cli --device
```

OpenAI's device-code flow uses non-standard endpoints and is not
compatible with `--device` at this time. Over SSH, openai-codex uses the
port-forward hint and paste fallback instead.

Anthropic does not support device flow; for it, use port forwarding or the
paste fallback.

## Usage

Run `nib` to open the TUI, or press `Ctrl+Space` from your shell. In the TUI, `/help` lists
every key and command.

A message you send while a turn runs waits in a queue and goes to the agent after
the turn. A command that only shows or changes a setting (`/help`, `/about`, `/yolo`,
`/approve`, `/settings`, `/models`, `/attach`, `/goal`, `/goal clear`, `/loop list`,
`/loop stop`) runs at once. A command that starts a turn or changes the model,
endpoint or session (`/compact`, `/goal <text>`, `/loop`, `/model`, `/endpoint`,
`/resume`, `/skill`) waits in the queue.

Use `--cli` for a plain, pipe-friendly mode:

```bash
echo "how do I list every open port?" | nib --cli
```

Running out of input ends the session, so a piped question is answered and nib exits `0`.
`Ctrl+D` does the same thing interactively. `Ctrl+C` still exits non-zero, so a script can
tell an interrupted run from a finished one.

Use `--json` (implies `--cli`) when a script needs to parse the run. Each stdin line is one
message, and stdout carries only JSON Lines events, in the order the agent produced them:

```bash
echo "what is 17*23?" | nib --json --yolo | jq -c 'select(.type != "reasoning_delta")'
```

| `type` | Meaning |
| --- | --- |
| `reasoning_delta`, `content_delta` | Live streamed text (`text`; `agent` for a sub-agent) |
| `reasoning` | A step's complete reasoning, at the step boundary |
| `step_content` | Commentary that came with a tool selection |
| `tool_call` | A call that needs approval; `approved` is `false` since nothing can answer (use `--yolo`) |
| `tool_start`, `tool_result` | A call running, and its output |
| `agent` | Sub-agent lifecycle change |
| `goal_paused` | Goal reminder guard pause (`kind`, `max_reprompts`, duration string `window`, and `paused`); the normal response still follows |
| `response` | The turn's final reply |
| `error` | A failure (`message`) |
| `usage` | Token totals, once, when the session ends |

Logs stay on stderr. The exit codes match `--cli`.

For sessions with an active goal, CLI prints a persistent guard-pause notice;
JSON emits `goal_paused`, and MCP sends a logging notification with
`kind: "goal_paused"` and the same threshold, window, and paused fields. MCP
clients must subscribe to info-level logging to receive it. These notices do
not replace the final reply. CLI, JSON, and MCP have no goal-resume command:
the goal stays paused until explicit resume or replacement through a supported
host. Embedders can handle `OnGoalPaused` and use `ResumeGoal` or `SetGoal`.

#### What a piped run may and may not do

A piped run still uses tools, but only the ones that cannot change anything. In the default
approval mode nib auto-approves **read-only** tools without asking, so a piped question can
read your files and inspect your repo to answer you:

- read-only tools: `read`, `grep`, `glob`, `tree`, `index`, `repo_map`, `lsp`, `read_image`, `read_video`, `transcribe_audio`,
  `bash_jobs`, `bash_job_output`, `agent_logs`, `check_agent`, `get_agent_result`,
  `wait_agents`, `cron_list`, and `wait_for` when it checks a URL or a read-only shell command
- read-only shell commands, run through `bash` or `bash_background`: `ls`, `cat`, `head`, `tail`, `grep`, `rg`,
  `wc`, `pwd`, `stat`, `file`, `du`, `df`, `basename`, `dirname`, `echo`, `printf`,
  `whoami`, `uname`, `which`, `type`, `cut`, `column`, `nl`, `less`, `more`, plus specific
  subcommands of mixed tools: `git status|log|diff|show|blame|describe|rev-parse|ls-files`,
  `go list|version|doc|vet`, `docker ps|images|inspect|logs|version|info`,
  `kubectl get|describe|logs|version`, `npm ls|list|view|outdated`, `cargo tree|metadata`.
  Extend the list with `read_only_commands` in `config.yaml`

Everything else needs approval, and a piped run has nobody at the keyboard to give it, so
those calls are **denied** and the session ends. A closed stdin is not consent. That
includes every write, every other shell command, and every MCP or plugin tool.

The exit code says which happened:

| code | meaning |
|---|---|
| `0` | answered, and the input ran out (also `exit` and `Ctrl+D`) |
| `1` | a failure, including `Ctrl+C` and a broken stdin |
| `2` | an unparseable flag |
| `3` | a tool call needed approval and stdin was closed, so nib refused to act |

`3` exists so a script that discards stdout can still tell "here is your answer" from "I
refused to act". To let a piped run act, say so explicitly with `--yolo` (`NIB_YOLO=1`),
which auto-approves every tool call, or allowlist the tools you trust in `config.yaml`.

### Summon nib from your shell (`Ctrl+Space`)

The `install.sh` script wires this up for you. Inside tmux, nib opens in a split pane so it
never disturbs what you're doing:

<p align="center">
  <img alt="press Ctrl+Space to summon nib in a tmux split and ask for a command" src="docs/images/demo-tmux.gif" width="800">
</p>

To wire it up manually, add the line for your shell:

```bash
eval "$(nib --init zsh)"      # ~/.zshrc
eval "$(nib --init bash)"     # ~/.bashrc
nib --init fish | source      # ~/.config/fish/config.fish
```

### Sub-agents & background jobs

Ask nib to delegate, and it spawns a typed sub-agent (`explore`, `plan`, or any you
configure). The root agent keeps the overall plan, integration, acceptance checks,
and final answer. It delegates bounded, self-contained work rather than orchestration.
Small or tightly coupled tasks stay at the root. When a workflow needs implementation
and independent review, the root dispatches those agents after collecting planning results.

A child does not inherit the root conversation. Its brief needs the objective,
relevant context, repository and working-directory or worktree paths, scope,
constraints, acceptance checks, and expected report. Concurrent tasks need explicit
file or worktree ownership: spawning does not create isolation. Parallel work should
use independent tasks, not conflicting edits.

The harness gives children task guidance, including children with custom personas.
Children must stay within their assigned scope and report blockers or missing context.
The guidance tells them not to spawn or manage agents, including through nested agent
CLIs or other workarounds. Normal native child tools do not provide orchestration.
Persona labels and the `tools` argument are not a sandbox or guaranteed read-only mode.
These instructions do not establish behavioral or security guarantees.

The root chooses how to wait for a sub-agent:

- `spawn_agent` with `background=false` waits for the result. Use it when that
  result is the next dependency.
- `spawn_agent` with `background=true` returns an ID immediately. Use it when
  useful independent work can continue. Keep the ID; a started job is not completed work.
- `send_agent_message` uses the existing ID for clarification, correction, or
  related follow-up. It injects messages into running work and resumes finished
  work from stored context. A new spawn is for a separate task or an explicitly
  justified restart, not a delayed reply.
- `check_agent` reports lifecycle status. When available, `agent_logs` shows recent
  activity. `get_agent_result` retrieves the final result and supports `wait=true`.
  Logs and status do not replace the result. Avoid tight polling; continue
  independent work or wait for the needed result.
- `wait_agents` waits for several sub-agents at once. Pass `ids` (empty means every
  running agent) and a `mode`: `all` (the default) returns when every agent is done;
  `any_failed_or_all` also returns as soon as one fails. It blocks for at most
  `timeout_seconds` (default 30, minimum 10, maximum 600). On timeout it returns the
  current statuses, not an error, so the model can call it again. It reports statuses
  only; read a result with `get_agent_result`.

A sub-agent with no activity for 5 minutes, and a background shell job with no output
and no exit for 10 minutes, each raise one notice to the model. New output re-arms the
notice. A quiet build is normal, so the shell limit is longer.

Children should return relevant paths or artifacts, checks actually run and their
results, uncertainty, blockers, and suggested follow-ups. The root reviews that
evidence against acceptance criteria before integration. Its report distinguishes
child-reported checks from checks it independently verifies. A successful spawn or
completed status does not prove correctness. Missing context and tool failures need
explicit reports, not assumptions of delivery or success.

Background a running job with `Ctrl+B`. Each running sub-agent has its own chip
in the footer's activity strip (see [The footer](#the-footer)):

<p align="center">
  <img alt="nib delegating to the explore sub-agent, with the jobs footer" src="docs/images/demo-agents.gif" width="800">
</p>

To talk to a running sub-agent, open its log: `Ctrl+G`, select its chip, and
press `Enter` (or pick it in the `Ctrl+O` log list). Type under the log and
press `Enter` to send. The agent reads your message at its next step, the
message shows in its log and in the transcript, and `Esc` clears what you
typed. A finished agent's log takes no input: ask nib to follow up with it.

While the model works, the working indicator shows its generation speed and the
tokens generated this turn, e.g. `42 tok/s ▃▅▆▇ · 1.2k tokens`. When a
sub-agent finishes, its line reports the same: `sub-agent explore finished · 3 tools ·
12.4k tokens (812 out) · 38 tok/s · 1m 03s`. The total comes from the backend's
usage report. When the backend reports no usage, nib counts the streamed output
and marks it with `~`.

Tool calls appear as queued while they await approval or dispatch, without an
elapsed timer. The timer starts when execution starts. Each result appears as
soon as its tool finishes, even while sibling tools continue running. Failed,
denied, skipped, and cancelled calls show their terminal outcome instead of a
success marker. Completed calls whose output reports failure also show an error
marker and retain their error text. The model waits for the full batch before
its next request.

### Execution status

The top-left status stays visible in the conversation and all panels, in both
full-screen and inline modes:

```text
Working · 2 agents · 1 shell
Ready for input · next run in 2m · 0 agents · 0 shells
```

- **Working:** The root is generating, executing a tool, or processing the turn, including resumed review.
- **Waiting for jobs:** The root is parked while child agents or background shells run.
- **Reviewing results:** Execution has stopped, but result notices, root observation, or supervisor review remain pending.
- **Ready for input:** Authoritative state confirms that execution, running work, and required completion processing have ended.

Readiness means availability, not task success. Failed and canceled outcomes
remain in their existing result and error displays. Unknown or inconsistent
state shows `Working · status updating`; unknown counts do not appear as zeros.
Approval prompts, questions, and interrupt controls retain priority.

Counts include all running foreground and background child agents once, but
exclude the root. Shell counts include only running background shell processes.
A foreground root tool affects the phase, not the shell count. Finished jobs
leave running counts even when their results still need review.

The schedule field shows the earliest known due time across armed wakeups and
active cron schedules. Paused, deleted, canceled, expired, and unknown-time
entries do not contribute. A future schedule does not make the session busy.
The estimate describes scheduled eligibility, not guaranteed execution.
Durations round up to minutes; shorter waits show `less than 1m`, and due
schedules show `due now`.

At narrow widths, count labels become `ag` and `sh`. Then the schedule disappears,
followed by whole count fields. Zero and nonzero counts receive the same treatment.
Phase and control words stay whole when they fit. A word wider than the terminal
wraps onto explicit continuation lines without losing characters; the layout
reserves those emitted rows. Grapheme clusters (such as a letter with combining
marks) stay together. A single grapheme wider than the entire terminal cannot
be displayed intact: it appears as `?` instead. For example, a two-cell CJK
character uses this fallback at width 1. Semantic count fields never split.

### The footer

The footer repeats the same phase and fitting counts, with activity chips above
it when present. Optional duration measures time in the current phase, not progress.
Unknown start times omit that duration. The full phase takes priority over markers
and telemetry.

- **Activity strip.** Live chips show the todo list, background shell jobs,
  each running sub-agent, loops, and the goal. A sub-agent chip includes its
  type, task title, current action, and output size. `History N` combines
  terminal sub-agent jobs with retained background shell jobs. It includes
  completed and failed jobs, but excludes foreground shell work and root
  transcript tool calls. Running jobs stay in their live chips. A red `×N`
  on History counts failures you have not opened. Technical timing, job status,
  and logs remain available in activity details.
- **Front telemetry** is right-aligned beside the lifecycle summary: the
  context gauge (the tick marks the compaction point), the generation speed,
  the clock, CPU and memory. `ui.footer_front` chooses these items.
  On narrow terminals, the full lifecycle phase takes priority. Telemetry uses
  complete fitting forms or disappears; numeric values are never cut short.
- **Contextual shortcuts** appear on a separate row immediately above status
  while a panel, picker, approval, or other actionable context is active. They
  disappear when that context ends, without leaving a blank row. The ordinary
  shortcut legend is no longer pinned; use `/help` for the full key reference.
  Key bindings are unchanged. Long contextual hints wrap without truncating
  key names or actions.

Press `Ctrl+G` to move the keyboard to the activity strip. An unseen History
failure gets focus first. The key also shows a second telemetry line above the
strip (`ui.footer_expanded`: session tokens and session age by default).

| Key | Action |
|---|---|
| `←` `→`, `Tab` | Select the previous or next chip |
| `Enter` | Open the selected chip. History opens the combined job list. Live job chips open their logs, and a running sub-agent's log accepts a message. Other chips open their matching panel. |
| `Esc`, `Ctrl+G` | Go back to the composer |

Any other key goes back to the composer and is typed there.

The telemetry items are `context`, `speed`, `usage`, `age`, `clock`, `cpu` and
`mem`. Set either line to a comma-separated list, in priority order: when the
terminal is narrow, the items at the end are left out first. Set it to `none`
to show no items:

```yaml
ui:
  footer_front: context,speed,usage   # default: context,speed,clock,cpu,mem
  footer_expanded: age,clock,cpu,mem  # default: usage,age
  hide_hud: false                     # true hides clock, cpu and mem everywhere
```

Both apply live with `/settings`, for example
`/settings ui.footer_front context,usage`.

### Pasting into the composer

Small pastes stay inline. nib folds a paste into a compact block at six or
more logical lines, or more than 1,000 Unicode code points. Logical lines count
LF characters plus one, including a trailing empty line; screen wrapping does
not count. Each block shows its ID, line count, and UTF-8 byte count.

Bracketed paste inserts newlines without submitting the message. `Ctrl+V` reads
the raw clipboard text, including tabs and CRLF line endings. Press `Enter`
outside the paste panel to send, or to queue the message during a running turn.

| Key | Action |
|-----|--------|
| `Alt+P` | Preview the block under the cursor, or the first block if none is under it |
| `e` in preview | Edit the block inside nib |
| `d` in preview | Remove the block |
| Left/Right in the panel | Move one code point |
| Up/Down or Page Up/Page Down in the panel | Move 400 code points |
| Home/End in the panel | Move to the start/end of the block |
| `Ctrl+S` while editing | Save the block without sending |
| `Esc` in the panel | Close the preview or cancel unsaved edits |

The panel shows a bounded portion of the block around its cursor. You cannot
type inside a compact label; use the panel to edit its payload. Deleting part
of a label removes the whole block. Typing label-like text does not create a
reference to another paste.

The draft accepts at most 1 MiB (1,048,576 bytes) of valid UTF-8 across all its
text and blocks. nib rejects oversized additions or edits with an explicit
error and retains the previous draft. This limit is not a model context limit.

Compact blocks preserve the full payload, ordering, and whitespace through
submission, queue editing, and input history recall. Compact transcript labels
are display-only: folding does not reduce the message's token usage. Model
context limits still apply. Slash commands and attachment references retain
their existing interpretation when you submit.

The composer displays inline tabs and other control characters as visible
control pictures or replacement symbols. It retains their original bytes in
the draft. nib rejects ambiguous transformations across projected controls or
paste labels instead of replacing the payload with display text. An aggregate
guard folds inline runs when the display reaches 9,000 logical lines, before
the textarea can clip them.

### Watching tool calls

A tool call shows in the TUI as soon as it starts. Its line has a pulsing `●`,
the call, and the time it has run. A shell command also shows the last lines of
its output as it prints them, and the hint `ctrl+b background`:

```
● $ go test ./...  12s · ctrl+b background
  … 38 more lines · ctrl+r expand
  ok   github.com/mudler/nib/chat   3.1s
  ok   github.com/mudler/nib/mcp    1.4s
```

When the call finishes, its block shows the first 12 lines of the output.
Completed calls no longer appear as running, including fast calls and concurrent
calls to the same tool. Late events from a previous turn do not restart them.
Interrupting a turn also releases tool-start callbacks waiting for the thinking
display to catch up.
Press `Ctrl+R` to expand or fold all tool output and model thinking together.
In full-screen mode, click a block to expand or fold only that block.

Live model thinking uses the same reveal timing, cursor, and arrival fade as
assistant replies, while keeping its plain-text layout. Folding or interrupting
thinking preserves all received text, including text not yet revealed by the
animation.

The ChatGPT/Codex HTTP provider (`openai-codex`) streams public reasoning summaries
as the server sends them, before the final answer completes. If the server sends
summaries only at completion, nib shows them then. These are public summaries,
not raw or encrypted reasoning. nib requests summaries by default for this
provider unless `reasoning_effort` is `none`.

The shared Responses adapter preserves the request's reasoning effort unless its
configuration overrides it. It requests public summaries by default for supported
reasoning models, even without an explicit effort. It sends explicit `none`
without requesting summaries. Copilot passes explicit summary support from its
model discovery to the shared adapter; explicit false disables summaries. Without
that metadata, only exact model entries for known official Responses routes can
supply catalog summary support. Custom endpoints do not inherit vendor summary
capabilities from model names. Unknown models remain conservative; no GPT-6 name
heuristic enables summaries. The legacy shared translator (including Azure
deployment aliases) retains its explicit-effort fallback. Reasoning effort values
are sent unchanged; summary support does not add transport support for new effort
values. Routing is unchanged.

### `/loop` — recurring & self-paced tasks

- `/loop 5m /foo` — run `/foo` (a slash command or prompt) every 5 minutes.
- `/loop /foo` — self-paced: the model runs `/foo`, then decides when to repeat
  by scheduling its own wake-ups; it stops when the task is done.
- `/loop list` — show active loops.
- `/loop stop [id]` — stop one loop, or all loops if no id is given.

Loops are session-only by default. The model can also schedule jobs directly
with the `cron`, `cron_list`, and `cron_delete` tools; `cron(durable: true)`
persists across restarts to `.nib/loops.json`.

**Monitor mode.** `cron` takes `monitor_script` (a shell command) or `monitor_url`
(a page to fetch). Each tick nib runs the source in the background, hashes the output,
and wakes the model only when the hash changed. The prompt then carries a unified diff
of the change, cut to 4000 characters. Rules:

- The first successful check stores the baseline and does not wake the model. Set
  `monitor_notify_first: true` to wake it on that check too.
- A failed check (non-zero exit, timeout, HTTP error) is an error, never a change. It
  leaves the stored hash alone, shows once in the chat (and again every 10th failure
  in a row), and appears in `/loop list`.
- The new hash is stored, and saved to disk for a durable job, before the model is
  woken. A run that fails does not repeat the same alert.
- A slow source skips ticks instead of piling up checks.
- A one-shot monitor (`recurring: false`) stays armed until the first change.

**`wait_for`.** The model arms a wait on a command or a URL and ends its turn. nib
checks the source on a timer, off the turn, and wakes the model when the wait ends.
`until` is `change` (the output differs from the first check; the default), `match`
(the output matches `pattern`, a regular expression) or `exit_zero` (a script exits
with status 0). `then` is carried into the wake-up as the next step. Other arguments:
`timeout_seconds` (default 600, minimum 10, maximum 43200), `interval_seconds` (default
15, minimum 5, maximum 3600) and `max_errors` (default 3).

A wait never ends in silence. The model is woken when the condition is met, when the
source fails `max_errors` checks in a row, and when the timeout passes. A wake-up
names the reason, and a failure or a timeout says that the condition was not met.
An armed wait shows in `/loop list`, `cron_list` and the footer's loops count, and
`cron_delete` cancels it. It is not saved across restarts. Approval: a URL check and a
read-only shell command run without a prompt; any other script is approved like `bash`.
Monitor and wait logic is in the `watch` Go package, which other programs can import.

An embedding host can run `wait_for` itself (`Callbacks.HostWaits` with `OnWaitFor`).
The source is then a host `tool`, a `url` or, when the host sets
`Callbacks.HostWaitScripts`, a `script`: exactly one of the three. The request
reaches `OnWaitFor` as a `chat.WaitRequest`, with `Script` and `Until` set; `until`
can also be `json_equals`, and `exit_zero` (script only) when scripts are on. Without
`HostWaitScripts` a script is refused. The host runs the command with its own
executor. In the `watch` package, `Runner.Exec` takes that executor (an
`ExecFunc` returning the output, the exit status and an error) and
`ResultFromExec` builds a `Result` from the three values. A non-zero exit status is
part of the observation, not a failed check: it feeds `change`, `match`,
`json_equals` and `exit_zero`. Only a command that cannot start or does not finish
in time is an error.

A host that runs background jobs sets `Callbacks.HostWaitJobs` (with `HostWaits`).
`wait_for` then takes a `job`, the id of a job the host started earlier, as the
fourth source, and two more `until` values: `exit` (the job has exited; the wake-up
carries the exit code and the output tail) and `stall` (the job is still running but
wrote no output for `idle` seconds; 60 to 3600, default 600). `match` runs over the
output the job wrote since the last check. `WaitRequest` carries `Job` and `Idle`.
The host observes the job itself. In the `watch` package it feeds each observation as
a `Result` with `Exited`, `ExitCode` and `Idle`, with `Source{Job: id}`, and a `Waiter`
judges `UntilExit` and `UntilStall`. A job that has exited never stalls: the wait ends
as `exited`. Without `HostWaitJobs` the schema and the refusals are unchanged.

A host that sets `Callbacks.HostWaitAll` (with `HostWaits`) also offers `until=all`,
for several downloads or jobs that one tool lists: every selected item of the list at
`items` has `field` equal to one of `equals`. `where` selects the items and `wake_on`
names values that end the wait at once. `WaitRequest` carries `Items`, `Where`,
`Field`, `Equals` and `WakeOn`, and the host evaluates them. A `change` wait fires on
any difference, including progress counters, speeds and timestamps, so it is wrong
for watching progress.

### `/goal` — keep going until a goal is met

- `/goal <text>` — set a goal. nib keeps working until the model calls
  `goal_done`, you stop it, or the reminder guard pauses it.
- `/goal` — show the current goal.
- `/goal resume` — resume a goal paused by `Ctrl+C` or the reminder guard.
- `/goal clear` — clear it.

When a goal is parked on background agents or shell jobs, nib supervises the
same turn. Job starts, completions, and failures trigger a visible
`Goal check-in:` review. Idle reviews use adaptive delays:

```yaml
goal:
  check_in_delays: [2m, 5m, 10m]
```

The final delay repeats. `/settings goal.check_in_delays 1m,3m,10m` changes
the schedule live. `Ctrl+C` pauses the goal rather than clearing it. There is
no forced timeout.

Successful CLI, JSON, MCP, and embedded Session calls wait until background
work stops, completion notices reach the root model, and the root replies
after observing them. Cancellation or shutdown can return an interrupted
error before that normal terminal state.

### Promise guard

A model sometimes ends a turn with "I'll check on it shortly" or "I'll wait and
move it when it finishes" while nothing is armed, so nothing ever runs. At the
end of a turn, if the final answer makes such a promise and nothing will run
later (no cron job, monitor or `wait_for`, no pending `schedule_wakeup`, no
running sub-agent or background shell job, no queued input), nib sends the model
one short host notice. It asks the model to arm the check with `cron`,
`wait_for`, `schedule_wakeup`, `bash_background` or `spawn_agent` with
`background=true`, or to tell the person plainly that it cannot watch it.

The notice is sent once per message and never twice in a row. It is not shown as
a message from the person. The guard is off in piped, JSON and MCP runs, where
nothing can be armed and the run ends with the turn. It does not run on goal
reminder or goal review turns. A sub-agent's final report goes to its parent and
is not checked.

The matcher is the standard-library package `github.com/mudler/nib/promise`
(`Promises(text) bool`, `Find(text) (Match, bool)`). It reads English, Italian,
Spanish, French and German. It looks for a first-person future or progressive
statement about checking, waiting, monitoring or retrying, and ignores
questions, offers, a negated promise verb, waiting for the user, an action that
starts when the person tells or sends something, quoted text, code and past
tense. It reads only the last four sentences.

### Goal reminder guard

The guard permits ten automatic stop-gate reminders within a rolling two-minute
window. It refuses reminder eleven when all ten timestamps remain inside that
window. An age exactly equal to the window still counts. Only appended goal
reminders count, not model requests, tool iterations, retries, or kickoff messages.

A trip pauses the goal without clearing its text, conversation, or final response.
The host delivers a persistent pause notice. Explicit resume or goal replacement
starts a fresh budget. Elapsed time never resumes a paused goal; there is no
cooldown restart. Ordinary human conversation does not unpause it.

Accepted nonempty human conversation text resets counting immediately, including
text accepted into a queue. Draining that queue or retrying delivery does not
reset it again. Setting, replacing, clearing, completing, or explicitly resuming
a goal also resets counting. These actions do not reset it:

- Empty or whitespace-only input, attachment-only input, and generated attachment descriptions.
- Informational commands, approval responses, and `ask_user` answers.
- Cron prompts, wakeups, shell notices, agent notices, and other automatic input.

Human conversation with attachments resets counting using the original text.
Supervision check-ins and terminal-barrier continuations neither count nor reset
the budget. Pausing disarms goal supervision without canceling independent background work.

TUI autosave preserves the goal and its paused state through the existing session
storage. Restoring a paused goal keeps it paused, even with unlimited configuration.
Rolling timestamps are session-only; restoring an active goal starts an empty budget.
This guard adds no disk persistence to CLI, JSON, MCP, or embedded sessions.
CLI, JSON, and MCP have no goal-resume command. A supported host must explicitly
resume or replace the goal; embedders can use `ResumeGoal` or `SetGoal`.

### `todo_write` — ephemeral task tracking

The `todo_write` tool lets the model plan and track multi-step work within the
current session. The model sends the **complete** todo list on every call
(replace-all semantics — there is no add/update/delete, just the full list each
time). Each item has a status: `pending`, `in_progress`, `completed`, or
`cancelled`.

The footer's todo chip shows the counts and the item in progress, e.g.
`◐ todo 2/5 writing tests`. The list is ephemeral — it lives for the session
and is not persisted to disk.

Press `Ctrl+T` to toggle a full-panel view of the todo list with all items,
their statuses, and a completion count.

This is inspired by [maki](https://github.com/tontinton/maki)'s todo system.

### `/model` and `/models`: switch model mid-session

- `/models` lists the models the configured endpoint serves, marking the
  current one with `*`. In the TUI, bare `/model` opens a searchable model
  picker; in the CLI, bare `/model` prints the same listing as `/models`.
- `/model <name>` switches the session to that model.
- `/model --unlisted <exact-id>` explicitly selects an unlisted model in the
  TUI or CLI. The notice says **unverified: the provider decides**. This only
  bypasses list membership for this switch: it does not probe inference, add
  the ID to the advertised list, grant access, or relax child-model allowlists.
  Use the exact, case-sensitive ID as one argument.
- `/model default [name]` saves a model as the default for new sessions on
  the current endpoint. With a name, it switches to that model first; without
  one, it saves the model in use. In the TUI picker, `ctrl+s` does the same for
  the selected model.

A model switch applies to **this session only**. Other nib sessions, including
ones already running in other terminals and ones you start later, keep the
endpoint's model until you save a default. Resuming a session (`--resume` or
`/resume`) puts it back on the endpoint and model it was using, again for that
session only. If that endpoint is gone or no longer logged in, the session
stays on the startup endpoint and nib shows why.

The switch **keeps the conversation**: history carries over to the new model.
It applies from the next turn (a turn already in flight finishes on the model
it started with), and the sub-agents those turns spawn follow along. Use
`/compact` first when the history needs trimming, for instance before moving to
a model with a smaller context window.

Without `--unlisted`, a name absent from a complete, nonempty endpoint list
is refused, and the refusal lists what it does serve. Partial lists remain
suggestions: other typed IDs are accepted with a provider-decides notice.
If the lookup fails or the endpoint advertises nothing (it is
bounded at 3 seconds, since it runs on the goroutine that draws the prompt),
the switch still goes through and is marked unverified: a broken endpoint may
be the very reason you are switching. Both the TUI and `--cli` support this.

Copilot checks `/models` lazily before completion, even if you have not opened
the model picker. Advertised `supported_endpoints` take precedence over model
names: chat-only models use Chat Completions, and future model IDs can select
Responses or Messages. If no advertised endpoint is implemented, nib reports
an error without sending an inference request. Missing or unavailable metadata
keeps the existing name-based routing; inference failures do not trigger a
retry on another protocol.

Copilot caches capabilities separately on each adapter, by endpoint, account,
and exact model ID. Successful discovery expires after five minutes; failed
discovery is cached for 30 seconds. Completion discovery has a five-second
timeout and limits responses to 4 MiB and 512 chat models. Construction makes
no network requests. Capability metadata does not establish model access.

Model discovery follows pagination for native Anthropic, Google, Vertex, and
Bedrock listings. If a later page or Bedrock discovery source fails, the
discovery result retains collected IDs with a partial-list diagnostic. A
partial list does not rule out other model names; the provider decides whether
a selected model is available.

Codex app-server discovery uses `model/list` without starting a conversation
or inference turn. Both Codex transports retain exact visible model IDs,
including IDs newer than nib's catalog, and omit hidden entries. Discovery
still requires a working configured transport and credentials.
The native HTTP Codex adapter advertises compatibility version `0.166.0` on
both inference and model discovery requests. This meets the GPT-6.2 minimum
client version; it does not establish account access.

The ChatGPT subscription picker adds conservative suggestions from the bundled
catalog when the live list omits them: `gpt-6-astra`, `gpt-6.1-sol`,
`gpt-6-luna`, `gpt-6.2-sol`, and `gpt-6.2-astra`. These are distinct model IDs.
These suggestions apply only to the official ChatGPT route. A model explicitly
hidden by the backend stays hidden. The picker and `/models` label the combined
list as unverified suggestions. You can also type an exact ID outside this list;
the provider decides whether your account can use it. Discovery errors still
surface and do not establish access to a suggested model. If ChatGPT rejects a
model or denies access, the turn stops with the provider error. Temporary
backend failures and rate limits still retry.

Native Anthropic, Google, and Vertex adapters use stored logins and provider
environment keys only at the registered provider endpoint (including registered
compatible providers). A custom base URL requires an explicit API key for that
endpoint; it never inherits the provider login or ambient vendor key.

Gemini CLI and API-key Vertex at its official endpoint use a conservative subset of chat models from
the pinned catalog as partial suggestions, without a listing request. These
hints are not an account-access check. Custom API-key Vertex endpoints return
an unsupported-listing diagnostic instead of vendor suggestions. Catalog metadata and discovery
visibility do not guarantee that a model can run for your account.

### Recovering capped tool output

When nib shortens a tool result, it includes an `artifact://N` reference.
Use `spill_read` with that URI to inspect the full result without rerunning
the command. For example, `{"uri":"artifact://1","pattern":"error","limit":1024}`
returns up to 1024 bytes starting at the first case-insensitive regular
expression match. Pass the returned `offset` in bytes to continue. Pages
default to 16 KiB, also the maximum.

This covers foreground shell output, file reads, grep matches beyond the
first 50, source indexes and repository maps. The map contains only files
within the scan limits. Background jobs still use a rolling buffer.
Hosts with a built-in tool allowlist can enable `spill_read` to cap and
recover plain text from host tools. A host must pass nib the complete text
for nib to save it.

Spill files are private to the session and removed when its store closes.
Recorded sessions include the full results, so treat them as sensitive.
Set `tool_output_limits.artifact_spill_threshold` to a positive minimum
size in bytes or `-1` to turn off spills. The default saves any capped result.

### Sessions: `/resume` and `nib cleanup`

nib records each conversation in `~/.config/nib/sessions/` at the end of every
turn and when you quit. To continue one, use `/resume` in the TUI or start nib
with `nib --resume` (the newest session in this directory; add `--all` for any
directory, or give a session id).

A recorded session keeps four things:

- the full transcript you saw, with a `Compacted N earlier messages` line where
  each compaction ran. Compaction never removes messages from the transcript.
- the model's context: after a compaction, the summary and the recent messages,
  with every tool call and result.
- the `artifact://` store: large tool output and the full text of each part
  that compaction summarized, so the references in the context still work.
- which old tool results nib had replaced with a short stub or shortened, so
  the first request after a resume sends them the same way as before.

A resumed session shows the full transcript and gives the model the same
context it had before you quit. Sessions recorded by older versions of nib have
only the transcript, so on resume the model gets that transcript as its context.

nib keeps the 200 most recently updated sessions and deletes older ones. To
change the limit, set `session_retention` in the config. To delete sessions
yourself, use `nib cleanup`:

```bash
nib cleanup                          # show how many sessions there are; delete nothing
nib cleanup --older-than 30d         # delete sessions not updated for 30 days (also 2w, 12h)
nib cleanup --keep 20                # keep only the 20 most recently updated sessions
nib cleanup --all --here             # delete every session recorded in this directory
nib cleanup --older-than 2w --dry-run  # show what would be deleted
```

A session is deleted when any of `--all`, `--older-than` or `--keep` selects it.
`nib cleanup` also removes temporary files that an interrupted save left behind.

### Reply suggestions

When a [classifier](#classifier-approval-classify-mode) is configured, the TUI
suggests your next reply. A turn ends, you wait half a second without typing,
and the most likely reply shows as grey text in the composer:

```
› run the tests
```

Press `Tab` to put it in the composer as if you had typed it. Nothing is sent
until you press Enter, so you can edit it first. While you type, the grey text
follows the best suggestion that starts with your text; `Tab` completes it.

The candidates are the stock `suggestions.replies`, your own recent short
messages in the session, and the options the assistant asked you to choose
between ("Postgres or SQLite?"). The classifier ranks them against the
assistant's last message. Set `suggestions.disabled: true` to turn them off.

## Plugins

A **plugin** is a single installable unit — a git repo (or local dir) with a
`nib-plugin.yaml` manifest — that can contribute any combination of:

| Contribution | What it adds |
|---|---|
| `mcp_servers` | external MCP tool servers |
| `agents` | typed sub-agents the agent can spawn |
| `prompt_fragments` | extra system-prompt text (inline or from a file) |
| `skills` | skills indexed in the prompt, loaded on demand |
| `commands` | slash commands, optionally routed through a sub-agent |
| `hooks` | shell commands bound to lifecycle events (e.g. `SessionStart`, `PreToolUse`) |

```bash
nib plugin install <git-url|local-path|zip|name@marketplace|catalog-name>   # [--ref <tag|branch|sha>] [--yes]
nib plugin browse                          # discover installable plugins (catalog and marketplaces)
nib plugin search <query>
nib plugin source <list|add URL|enable|disable|remove LABEL>
nib plugin marketplace <add SOURCE|list|update [NAME]|remove NAME>
nib plugin list
nib plugin enable|disable <name>
nib plugin update|remove <name>
```

The source can be a git URL, a local directory, a **`.zip` archive** (extracted with
zip-slip protection), or a **catalog name** (`nib plugin browse` to discover them). Install
prints a summary of what the plugin contributes and asks for confirmation (`--yes` to skip).
Plugins install **disabled** by default; a disabled plugin contributes nothing, and every
tool call still passes the approval gate at runtime. See **[Catalog](#catalog)** below for
where `browse`/`search` pull from.

A minimal `nib-plugin.yaml`:

```yaml
name: my-plugin
version: 1.0.0
description: adds a sub-agent and a slash command

agents:
  - name: researcher
    description: investigates a self-contained subtask
    system_prompt: You are a focused research sub-agent.
    tools: [bash]

commands:
  - name: review
    description: review the given input
    prompt: "Review the following: {{.Args}}"
    agent: researcher
```

**Compatible with the Claude Code plugin format.** `nib plugin install` also installs an
unmodified plugin in that format (`.claude-plugin/` layout), and plugins from its
marketplaces (`.claude-plugin/marketplace.json`):

```bash
nib plugin marketplace add owner/repo      # or a git URL, a local dir, or a marketplace.json URL
nib plugin browse                          # lists the marketplace plugins as name@marketplace
nib plugin install formatter@owner-market  # --ref <full commit SHA> pins the install
nib plugin update formatter                # fetches the marketplace again, reinstalls at its new commit
```

Installing a marketplace repo or directory directly registers it and lists its plugins.
Marketplace sources of type relative path, `github`, `url` and `git-subdir` are supported;
`npm`, `archive` and `command` sources are listed as unsupported. Every install records the
commit SHA it came from.

What is mapped:

- `plugin.json` with custom component paths, inline hooks and MCP servers, and `userConfig`
  (option defaults, overridden by `CLAUDE_PLUGIN_OPTION_<KEY>` environment variables). Paths
  must start with `./` and stay inside the plugin. A plugin without `plugin.json` uses its
  marketplace entry as its manifest.
- Skills, found recursively under `skills/` (and a root `SKILL.md`), commands and agents
  (also recursive) are namespaced `plugin:name`. A command, `/skill` and `load_skill` also
  accept the bare name when only one plugin uses it. Skills keep their directory, so bundled
  scripts work, and `${CLAUDE_PLUGIN_ROOT}`, `${CLAUDE_PLUGIN_DATA}`, `${CLAUDE_SKILL_DIR}`,
  `${CLAUDE_PROJECT_DIR}` and `${user_config.KEY}` are substituted. A skill with
  `disable-model-invocation` becomes a command.
- Commands substitute `$ARGUMENTS`, `$0`, `$1`… and named `$arguments`, and are not Go
  templates, so `{{` stays literal. `` !`cmd` `` and `@file` references are passed as text.
- Agent tools are mapped to nib's tools; a `model:` tier uses the session model.
- MCP servers over stdio, `http` and `sse` (with url, headers and `${VAR:-default}`).
- Hooks for `SessionStart`, `UserPromptSubmit`, `PreToolUse`, `PostToolUse` and `Stop`
  follow the format's contract: stdin with `tool_name`/`tool_input`, matchers such as `Bash`
  or `Edit|Write` matched to nib's tools, exit status 2 blocks, `hookSpecificOutput`
  decisions, and SessionStart/UserPromptSubmit output added to the context. A PreToolUse
  `ask` always asks the user, whatever the approval mode; an `allow` with `updatedInput` also
  asks, since nib does not rewrite tool input yet. A UserPromptSubmit hook can block the
  prompt. PostToolUse and Stop hooks run, but their output is not fed back. Hooks run in the
  project directory with `CLAUDE_PLUGIN_ROOT`, `CLAUDE_PLUGIN_DATA` and the options in their
  environment; the data dir is `plugin-data/<id>` next to `plugins/`.

The install summary says whether the plugin runs code and lists what nib did not load
(other hook events and handler types, LSP servers, `bin/`, output styles, monitors…). The
parser is the importable package `plugin/claudeplugin`, which returns every part as data
for other hosts.

See **[`examples/nib-plugin-demo`](examples/nib-plugin-demo)** for a reference plugin that
exercises all six contribution types.

## Skills

A **skill pack** is a git repo (or local dir) containing a `skills/<name>/SKILL.md`
collection — for example [`obra/superpowers`](https://github.com/obra/superpowers). nib
harvests every skill, indexes it (name + description) in the system prompt, and the agent
pulls in a skill's full instructions on demand via the `load_skill` tool — or you inject one
eagerly for the session with `/skill <name>`. A single `SKILL.md` at the pack root is treated
as a one-skill pack (the [agentskills.io](https://agentskills.io) single-file form).

```bash
nib skill install <git-url|local-path|zip|url|catalog-name>  # [--ref REF] [--yes] [--link]
nib skill browse                          # discover installable skills from the catalog
nib skill search <query>
nib skill source <list|add URL|enable|disable|remove LABEL>
nib skill list
nib skill enable|disable <name>
nib skill update|remove <name>
```

The source can be a git URL, a local directory, a **`.zip` archive** (extracted with
zip-slip protection), a **URL to a bare `SKILL.md`** (the agentskills.io well-known form,
e.g. `https://host/.well-known/skills/<name>/SKILL.md`), or a **catalog name**
(`nib skill browse` to discover them). Like plugins, skill packs install **disabled**; enable
the ones you want with `nib skill enable <name>`. Skill packs carry their bundled files, so a
skill can `Read` or run scripts from its own directory at runtime.

## Catalog

`nib skill browse` / `nib plugin browse` discover installable extensions from a set of
**catalog sources** — each an [agentskills.io](https://agentskills.io)-compatible
`index.json` (a direct URL, a bare host probed at `/.well-known/skills/index.json`, or a
GitHub repo resolved index-first with a tree-crawl fallback). A small starter catalog ships
built into the binary, so `browse` works offline. Manage sources with `nib skill source`
(shared with `nib plugin source` — one source list feeds both):

```bash
nib skill source list
nib skill source add github.com/openclaw/agent-skills
nib skill source disable <label>          # built-in sources can be disabled, not removed
nib skill source remove <label>
```

Sources are resolved at runtime (nothing is crawled at build time), results are merged and
deduped across sources, and a source that fails to fetch is skipped without failing the rest.
Installing from the catalog lands the extension **disabled**, same as every other install.

## Agent over MCP (`nib mcp`)

nib can expose its agent as an **MCP server** so an external program can drive it
headless — a voice client (owning the mic/speaker and speech-to-text/text-to-speech),
a chat frontend, an IDE extension, an automation script, anything that speaks MCP.
nib stays a pure-Go static binary; the consumer lives entirely outside it.

```bash
nib mcp                       # serve over stdio (default; the client launches nib)
nib mcp --http --addr :8090   # serve over streamable HTTP instead
```

The server exposes two tools and one notification:

- `converse(utterance)` — send a message to the agent; returns the **first** reply
  immediately (even while background work continues, `pending: true`), so turns stay
  responsive instead of blocking until a multi-step task finishes.
- `interrupt()` — cancel the current turn.
- `notifications/message` (logger `nib`, payload `kind: "reply" | "error"`) — replies
  produced *after* the synchronous `converse` (finished sub-agents / shell jobs,
  resumes) arrive here, carrying the same `turn` id.

After connecting, the client **must** call MCP `logging/setLevel` with level
`info` (or lower), or it will receive no `nib/reply` / `nib/error` notifications:
the server emits them at info/error level, and the SDK gates logging
notifications behind the level the client has set.

In this mode tool calls are auto-approved (there is no terminal to prompt at);
set `approval_mode: allowlist` + `allowed_tools` in your config to restrict it.

The server adds **no prompt of its own** — the agent uses your configured
`system_prompt` as usual. To tune behavior for a particular consumer (e.g. a voice
client that wants short, spoken replies and long work pushed to the background),
set that in your `system_prompt` (or ship it as a plugin `prompt_fragment`); the
server stays consumer-agnostic.

## Configuration

### Goal reminder settings

```yaml
goal:
  max_reprompts: 10
  reprompt_window: 2m
  check_in_delays: [2m, 5m, 10m]
```

- `goal.max_reprompts`: a positive integer sets the reminder threshold. Omitted or
  `0` selects `10`; `-1` disables the guard without accumulating timestamps.
- `goal.reprompt_window`: a positive Go duration sets the inclusive rolling window,
  such as `500ms`, `30s`, or `2m`. Omitted, `0`, or `0s` selects `2m`.

Thresholds below `-1`, fractional thresholds, and overflowing thresholds are invalid.
Negative, malformed, overflowing, or nonzero unitless durations are invalid.
The window must be valid even with `max_reprompts: -1`.
These defaults also apply to direct `chat.NewSession` construction.
Unlimited mode does not resume an already paused goal.

Both guard settings are startup-only. For example, `/settings goal.max_reprompts 5`
saves a threshold for the next start. It does not alter the running budget,
clear timestamps, or resume the goal. In contrast, `goal.check_in_delays` continues
to update supervision live. These settings add no flags or environment variables.

### Configuration files

nib looks for config (in order) in `./.nib.yaml`, `$XDG_CONFIG_HOME/nib/config.yaml`,
`~/.config/nib/config.yaml`, `~/.nib.yaml`, then `/etc/nib/config.yaml`.

```yaml
# Main LLM. provider defaults to "openai", accepting any local or remote
# OpenAI-compatible endpoint. Set it to "codex" to use `codex app-server
# --stdio` and an existing Codex/ChatGPT login instead.
# provider: openai
model: gpt-4o-mini
api_key: your-api-key
base_url: https://api.openai.com/v1

# Optional: name more model endpoints besides the block above, which is the
# default. An entry needs base_url or provider; model alone is rejected,
# since addressing never inherits from the default block above. model
# itself is optional: leave it out to pick one per session, as "scratch"
# does below.
endpoints:
  home-localai:
    base_url: http://nas:8080/v1
    model: qwen3-coder-30b
  work-vllm:
    base_url: https://vllm.corp/v1
    api_key_env: VLLM_KEY      # the key lives in the environment
    model: llama-3.3-70b
  scratch:
    base_url: http://gpu-box:8080/v1   # no model: pick one per session

# Optional and disabled by default: enable provenance tracking, LLM span
# classification/redaction, and stricter approval checks for external data.
prompt_injection_protection:
  enabled: true
  # Optional independent classifier. If omitted, it inherits all top-level
  # model settings. Individual omitted fields below also inherit from the main
  # model, while provider/model/endpoint may all be overridden.
  classifier:
    provider: openai
    model: qwen3-4b
    api_key: local
    base_url: http://localhost:8080/v1

# Optional: a small classification model, reached through the SystemOne API
# (LocalAI with a GLiNER model, vllm.cpp, or kev). approval_mode: classify and
# the TUI's reply suggestions use it. Unrelated to the LLM classifier above.
classifier:
  endpoint: home-localai   # a name under endpoints:; omit for the top-level base_url
  model: gliner2.5         # optional
  timeout: 2s              # per request (default 2s)

# Optional: what approval_mode: classify may approve without asking.
# Categories: inspect, build_test, local_edit, destructive, network, system.
auto_approve:
  allow: [inspect, build_test]   # default
  threshold: 0.85                # min classifier confidence (default)

# Optional: TUI reply suggestions (on when a classifier is configured).
suggestions:
  disabled: false
  threshold: 0.5           # min confidence to show a suggestion (default)
  delay: 500ms             # idle time after a turn before asking (default)
  replies:                 # stock candidates (default below)
    - continue
    - yes, go ahead
    - run the tests
    - fix it
    - commit it

# For either role, provider: codex defaults to `codex app-server --stdio`.
# Codex retains the ChatGPT OAuth credentials; nib communicates over stdio and
# never reads the token. On Nix, make Codex available on PATH with
# `nix shell github:numtide/nix-ai-tools#codex` (or add it to the project flake).

# Optional: custom system prompt
prompt: |
  You are a calm, helpful terminal assistant...

# Optional: per-request metadata sent verbatim on every LLM request (the OpenAI
# "metadata" object). Backends such as LocalAI use it for per-request flags —
# e.g. disable a reasoning model's thinking:
metadata:
  enable_thinking: "false"

# Optional: OpenAI-standard reasoning effort, sent on every request as
# "reasoning_effort" ("none"/"low"/"medium"/"high"). Unlike metadata.enable_thinking,
# this works even when the model's chat template has no enable_thinking toggle
# (e.g. LFM2.5) — so it's the reliable way to turn a reasoning model's thinking off:
reasoning_effort: "none"

# Optional: send tools in strict mode ("strict": true, with each schema adjusted
# to strict mode's rules). A backend that supports it then constrains the model's
# tool arguments while it writes them, so a call with an unknown or misspelled
# argument cannot happen. LocalAI turns on its tool grammar for such a request;
# OpenAI enforces the schema. Off by default: some OpenAI-compatible servers
# reject the field, and on LocalAI a model that uses the backend's chat template
# can conflict with LocalAI's grammar. Try it on one endpoint first.
strict_tools: false

# Optional: agent behavior
agent_options:
  iterations: 10
  max_attempts: 3
  max_retries: 3
  force_reasoning: false
  # nib asks the model for a short title (at most six words) for each
  # sub-agent, shown on its footer chip. It is one small request per
  # sub-agent, counted in the session's usage. Until it arrives, or when it
  # fails, the chip shows the task's first sentence. Set to true to not ask,
  # for example on a backend that serves one request at a time.
  no_titles: false

# Optional: tool-approval policy (default: prompt)
#   prompt    — ask before each tool call, but auto-approve read-only calls
#               (read, grep, glob, and safe read-only shell commands like
#               `ls`, `cat`, `git status`, `go list`). Mutating calls prompt.
#   strict    — ask before EVERY tool call, including read-only ones
#   allowlist — auto-approve the tools in allowed_tools, prompt for the rest
#   classify  — like prompt, but the classifier (classifier:) may approve a
#               call first; see auto_approve and Tool Approval below
#   auto      — approve every tool call without prompting
approval_mode: prompt
allowed_tools:
  - bash

# Optional: extend the read-only bash command set (auto-approved in prompt
# mode). An entry with a space is a command+subcommand pair; otherwise it
# matches the command at any arguments. Read-only classification is
# conservative — anything compound or unrecognized still prompts.
read_only_commands:
  - terraform plan
  - kubectl get

# Optional: extra sub-agent types (general, explore, plan are built in)
agents:
  - name: researcher
    description: investigates a self-contained subtask
    system_prompt: You are a focused research sub-agent.
    tools: [bash]
    # Per-agent metadata overlays the global metadata above (per key):
    metadata:
      enable_thinking: "true"

# Optional: log verbosity (debug, info, warn, error; default error). The TUI
# writes logs to nib.log in the nib config dir (~/.config/nib/nib.log) so they
# do not draw over the screen; --cli and nib mcp write them to stderr.
# LOG_FORMAT=json switches to JSON lines.
log_level: error

# With no explicit context limit, nib starts with exact embedded metadata
# for the selected official OpenAI, HTTP Codex, Anthropic or Google route.
# Provider-reported context takes precedence when the first turn discovers it;
# a reported current context is not enlarged to a catalog maximum. Older
# vendor prefixes are a fallback only on their own official service. Unknown
# models use 128000 tokens. Custom endpoints and Azure deployment aliases use
# their own reported limits or that default, never vendor-name guesses.
# Switching models or endpoints clears learned limits. Catalog metadata is
# a budgeting hint, not proof of model access or availability.
#
# Optional: conversation compaction. When the context fills up, nib
# summarizes the older turns and keeps the recent ones verbatim.
# summary_max_tokens caps the output the summary request reserves (default
# 16384; the model's own output cap wins when it is smaller). The summary
# prompt is fitted into the window minus that reservation. If the backend
# still rejects it as too large, nib summarizes fewer of the older turns and
# keeps the rest verbatim, instead of cutting the text it summarizes.
# When the turns stream (the TUI), the summary request streams too, so a
# proxy with a first-byte timeout (Cloudflare's 524) does not cut it off, and
# the status line shows the summary's progress. A compaction that fails or
# finds nothing to summarize says so in the transcript, and the turn continues
# with the full conversation.
#
# nib reads a backend's "request too large" error to decide what to do:
# compact when the prompt itself does not fit (kind "context"), lower the
# requested output when only prompt + output does not fit ("budget"), or
# lower the output cap when the output alone is above the model's maximum
# ("output_cap"), and then retry the turn once. When the summary alone does
# not make the history fit, nib stubs old tool outputs, then drops older turns
# (saved as an artifact:// the model can read), and as a last resort compacts
# without the model. If the retry still does not fit, the turn fails, but the
# compaction is kept, so the next turn does not overflow again. nib also
# treats a request as an overflow before sending it when, counted the way the
# backend counts (the estimate times the tokenizer ratio learned from its usage
# reports), the prompt would leave the reply less than 1024 tokens of the
# window: some backends accept such a prompt and cut the reply off
# mid-tool-call. When the tool schemas and system prompt alone fill the
# window, compaction cannot help:
# nib keeps the conversation as it was, does not compact (neither on
# overflow nor automatically), and names the MCP servers that take the most
# room, so you can disable them or filter their tools. When a tool call reaches
# its output limit (for example a whole file in one write), nib retries once
# with a note that asks the model to split the call. If the retry also reaches
# the limit, nib compacts and retries once more only when the context window
# reduced the output reservation and the prompt is large enough. It does not
# compact when the model's output cap is the limit, because compaction cannot
# increase that cap. When reasoning filled the window, the first retry also
# uses one lower reasoning effort. nib never lowers the output cap for this. A
# stream that ends before the reply is finished is retried at most 3 times, and
# with invalid JSON arguments once. It knows the
# wording of llama.cpp/LocalAI, vLLM, OpenAI,
# Anthropic and Gemini. overflow_patterns teaches it another backend without a
# rebuild: the rows are tried before the built-in ones, first match wins. A
# regex states its figures with the named groups window, total, input and
# output. A row with an invalid regex or kind is logged and skipped. A
# backend-specific wording (built-in or from this list) counts at any HTTP
# status, because LocalAI reports an overflow as HTTP 500; a generic phrase
# such as "context window" counts only with status 400, 413 or none. An error
# with HTTP status 400 or 413 that no pattern recognises is logged at debug
# level, so you can copy its text from the log.
compaction:
  summary_max_tokens: 16384
  overflow_patterns:
    - name: my-backend
      kind: context
      regex: 'prompt has (?P<input>\d+) tokens, limit is (?P<window>\d+)'

# Optional: external MCP servers
mcp_servers:
  filesystem:
    command: npx
    args: ["-y", "@anthropic/mcp-filesystem", "/home/user"]
    env:
      FOO: bar

# Optional: language servers for the lsp tool. When configured, the
# assistant gets symbol-aware navigation (definition, references,
# symbols) that is more accurate than grep for finding callsites.
lsp:
  go:
    command: gopls
    args: ["serve"]
  # typescript:
  #   command: typescript-language-server
  #   args: ["--stdio"]
  # python:
  #   command: pyright-langserver
  #   args: ["--stdio"]
```

You can also configure the essentials via environment variables:

```bash
export MODEL=gpt-4o-mini
export API_KEY=your-api-key
export BASE_URL=https://api.openai.com/v1
```

### Named endpoints

The top-level `model`, `base_url` and `api_key` keys describe the default
endpoint. `endpoints:` names more of them:

```yaml
model: qwen3-coder
base_url: http://localhost:8080/v1   # the default

endpoints:
  home-localai:
    base_url: http://nas:8080/v1
    model: qwen3-coder-30b
  work-vllm:
    base_url: https://vllm.corp/v1
    api_key_env: VLLM_KEY      # the key lives in the environment
    model: llama-3.3-70b
  scratch:
    base_url: http://gpu-box:8080/v1   # no model: pick one per session
```

`model` is optional on a named endpoint: leave it out, as `scratch` does
above, to pick one per session instead. `base_url` or `provider` is not
optional: an entry that names only a `model` is rejected, since addressing
never inherits and a bare model name is not an address. A rejected entry is
dropped and named in the startup log; the rest of the file still loads.
Endpoint names cannot contain whitespace or `@`, and must be unique.

Switch with `/endpoint`, which opens a picker listing the default, every
named endpoint, then the provider registry (the same list `/login`
authenticates against). `/endpoint <name>` switches directly; a named
endpoint's ID carries its `@`, so this is `/endpoint @work-vllm`.
`/endpoint config` returns to the top-level default. `/endpoint add` opens
a template-driven form (OpenAI, OpenAI Responses, OpenRouter, TrustedRouter,
LocalAI, Ollama, or Custom) that writes a new named endpoint to `config.yaml` and
makes it appear in the picker immediately — no restart needed. The
picker's "+ add new endpoint" row does the same. `/models <name>` (for
example `/models @work-vllm`) lists another endpoint's models without
switching to it; bare `/models` still lists the current endpoint.

Addressing never inherits from the default block: `provider`, `base_url`,
`api_key`/`api_key_env` and `model` come from the entry alone, so a named
endpoint can never point somewhere the default block did not say.
`metadata`, `reasoning_effort` and `strict_tools` do inherit from the default
block when an entry leaves them unset. Set `strict_tools: false` on an entry to
turn it off for that endpoint only.

Your last endpoint pick sticks. nib records the active endpoint (and the
model picked with it) in `provider.json`, next to `credentials.json`, and
starts there next session. A plain `/model` change does not touch this
file: only `/model default` (or `ctrl+s` in the `/model` picker) saves a
model for later sessions. `/model reset` puts the session back on the
endpoint's own `model:` (or the default's) and drops the saved model for
it; on an endpoint with no `model:` of its own, `/model reset` refuses and
tells you to pick one with `/model` instead. While a saved pick, a session
model or a named endpoint is active, `/settings model` (and
`provider`/`base_url`) reports the value it would write as not in use, and
names the command that undoes it.

The last change wins. Every saved pick records a fingerprint of the config
at that moment: the default block's `provider`, `base_url`, `model` and
`api_key_env` (the variable's name, never a key), plus the same fields of
the named endpoint you picked (its `model` counts only if you saved a model
with the pick). If you edit any of these in `config.yaml` after the pick,
the next session starts on `config.yaml` instead, drops the saved pick, and
says so once in the boot log, for example `config.yaml changed since your
last endpoint pick (regolo · glm5.2); starting on config.yaml`. Edits to
other named endpoints keep the pick. A `provider.json` written by an older
nib has no fingerprint: the pick sticks, and nib adds the fingerprint so
later edits are detected.

To ignore the saved pick completely, set `ignore_saved_endpoint: true` in
`config.yaml`, pass `--no-saved-endpoint`, or set `NIB_NO_SAVED_ENDPOINT=1`.
nib then starts on the configured endpoint and does not change
`provider.json`. Use this for scripts, tests and embedders that pass their
own endpoint; in Go, set `types.Config.IgnoreSavedEndpoint`.

To skip every approval prompt for a run ("yolo" mode), pass `--yolo` or set
`NIB_YOLO=1` — both force `approval_mode: auto` regardless of what the config
file says:

```bash
nib --yolo          # or: NIB_YOLO=1 nib
```

While it's active, nib shows it on screen: a `yolo` badge in the TUI header and
a one-line notice in the CLI banner. Yolo mode also skips the fresh-approval
boundary for external content when opt-in prompt-injection protection is active.
Pre-tool hooks still run and can enforce configured policies.

## Bash sandbox

On Linux, install the distribution's bubblewrap package and start nib in the
project directory with `nib --sandbox read-only` or
`nib --sandbox workspace-write`. Use `/sandbox` in the CLI or TUI to check the
current mode. A change such as `/sandbox workspace-write` applies to new
`bash` and `bash_background` jobs for this session. Running jobs keep their
original mode, including jobs detached with Ctrl+B.

| Mode | Host filesystem access |
|---|---|
| `read-only` | Read the workspace and system programs, libraries and configuration. No persistent writes. |
| `workspace-write` | Same reads, plus writes inside the workspace. |
| `full` (default) | Run directly with the user's permissions and network access. |

Restricted modes require `/usr/bin/bwrap` and permission to create Linux
namespaces. Each job gets a private network namespace, process list, devices
and temporary directory. Put builds and tools in the project or system
directories. Shells installed elsewhere can be inaccessible. Choose a project
directory below the filesystem root and outside device or kernel filesystems.
Writable workspaces with nested mounts are rejected. If setup fails, the
command fails without an unrestricted retry.

The sandbox covers the two built-in Bash tools and their descendants.
Approvals and classification still run independently, and `--yolo` keeps the
selected sandbox mode. Other tools and hooks run under their own permissions.
Commands inherit the process environment and can access sockets and hard links
inside the workspace. Keep sensitive data and privileged sockets out of it.

Bash results include `sandbox.mode` and `sandbox.enforcement`. A successful
restricted job reports `full`. A pending or failed job reports `partial`
because the wrapper cannot confirm successful setup from a nonzero exit.
Check `bash_job_wait` or `bash_job_output` for the final report and stderr.
Unrestricted jobs report `none`.

Go callers can set `types.Config.Sandbox` at startup and update a shared
`mcp.ShellJobs` with `SetSandbox`. To wrap a separate command, import
`github.com/mudler/nib/sandbox` and check both preparation and execution.

```go
policy := sandbox.Policy{Mode: sandbox.ReadOnly, Dir: workspace}
cmd, err := policy.CommandContext(ctx, "git", "status", "--short")
if err != nil {
    return err
}
return cmd.Run()
```

## Tool Approval

By default nib auto-approves read-only tool calls (reads, searches, and safe
read-only shell commands) and only prompts for calls that can change state; use
`approval_mode: strict` to be prompted for everything.

When nib wants to run a mutating command, you decide:

```
▏ bash wants to run
▏ $ df -h
▏
▏ [1] run it once
▏ [2] always allow `df …`  (this session)
▏ [3] yes to everything this turn
▏ [n] no · [e] edit
```

In the **TUI**, approval is a single keypress (no Enter):

- `1` — run this call once
- `2` — always allow, scoped: for a simple shell command this grants just that
  command prefix (`df …`); for anything compound — or any other tool — it grants
  the whole tool. Session-only; sub-agents share the allow list. A command that
  chains (`&&`, `;`, `|`, `$( )`, …) never rides a prefix grant. A prefix grant
  trusts everything that command can do with its arguments — grant prefixes
  you'd trust with any flags.
- `3` — allow **all** tool calls for the rest of this turn (handy after delegating
  a multi-step task). Sub-agents, including detached helpers, keep their spawning
  turn’s grant scope; they never inherit a later turn’s grant. Session-wide
  tool and command-prefix grants remain shared across turns and sub-agents.
- `n` / `Esc` — deny
- `e` — edit the call, then submit

(`y`/`a`/`A` still work as aliases for `1`/`2`/`3`.)

In the **CLI** (`--cli`) the prompt is line-based: type `y`, `a`, `all`, `n`, or a free-form
change, then Enter. Read-only calls (reads, searches, safe read-only shell) already skip the
prompt by default; set `approval_mode: strict` to be prompted for those too. To skip prompting
entirely, set `approval_mode: auto` in your config, or run with `--yolo`
(env: `NIB_YOLO=1`) to auto-approve every tool call. The `allowed_tools` setting
only skips prompts for the named tools. When
`prompt_injection_protection.enabled: true`, web, browser, attachment, and configured MCP
results are tracked as untrusted external data. A separate, tool-free LLM pass
identifies exact prompt-injection spans for redaction before they reach the main
agent; classification failures withhold the external text. Subsequent
consequential calls require fresh approval under turn-wide and narrower grants.
Session-wide auto-approval skips that prompt, but pre-tool hooks still run.

### Classifier approval (`classify` mode)

With `approval_mode: classify`, a small classifier looks at each call that
would prompt you. It puts the call in one category: `inspect`, `build_test`,
`local_edit`, `destructive`, `network` or `system`. When the category is in
`auto_approve.allow` (default `inspect` and `build_test`) and its confidence
is at least `auto_approve.threshold` (default 0.85), the call runs without a
prompt, and the transcript shows a line such as
`auto-approved · build_test 0.93 · $ go test ./...`.

Anything else prompts as usual, and the prompt shows the verdict
(`classifier: destructive (0.82)`). Two kinds of call never go to the
classifier and always prompt, because it could not judge all of the call: a
bash script that is not one simple command (`&&`, `;`, `|`, `$( )`, …) and a
call longer than 2 KiB. The classifier never denies a call. It
runs only where a prompt would have: hooks, grants, read-only calls and the
external-data boundary of `prompt_injection_protection` all come first. That
boundary exists only with `prompt_injection_protection.enabled: true`. If
the classifier is slow or unreachable, you get the prompt
(`classifier: unavailable`).

The classifier is any server that speaks the SystemOne API
(`POST {base_url}/systemone`), for example LocalAI with a GLiNER model on the
vllm-cpp backend. Configure it with the `classifier` block (see
[Configuration](#configuration)), or at runtime with `/classifier`.

### Switching modes

- `Shift+Tab` in the TUI cycles your configured mode → `classify` → `auto`
  and back. Without a classifier it skips `classify`.
- `/approve prompt|strict|allowlist|classify|auto` sets a mode for this
  session, in the TUI and the CLI. Bare `/approve` shows the current one.
- The header shows the mode as a badge when it is not `prompt` (`yolo` in `auto`).

These changes last for the session. `/settings approval_mode …` also writes
the mode to the config file.

### Changing the classifier at runtime

- `/classifier` opens a picker: pick one of your endpoints (config.yaml's own,
  or a named one), then one of the models it lists. In the CLI, bare
  `/classifier` shows the one in use.
- `/classifier <endpoint> [model]` sets it directly, for example
  `/classifier home-localai gliner2.5`. Use `config` for config.yaml's own
  endpoint.
- `/classifier off` removes it. In `classify` mode, nib falls back to
  `prompt`.

Like `/approve`, these last for the session. `/settings` changes to
`classifier.*`, `auto_approve.*` and `suggestions.*` also apply at once, and
are saved to the config file.

## MCP Servers

nib speaks the [Model Context Protocol](https://modelcontextprotocol.io/). A set of
tools is built in — `bash`, the filesystem tools (`read`, `write`, `edit`, `glob`,
`grep`, `tree`), the code tools (`index`, `repo_map`, `ast_grep`, `lsp`), and the web tools (`web_fetch`, `web_search`); add any external server with
the `nib mcp` CLI or directly in your config.

`web_fetch` extracts page content with the session's current provider, model, and
authentication, including selections made after login. An extraction already in
progress keeps the selection it started with.

### Bounded repository maps

`repo_map` accepts an optional `path` (workspace by default) and `budget`
(default 3000, maximum 8000 approximate tokens, at four bytes per token).
The entire response, including the first file and partial-result notice, fits
that output budget. Definitions are ranked by count, then source size, then
path. Small complete maps retain the usual file/definition/line format.

Each map has fixed safety limits, not model-overridable arguments: **10 seconds**
including discovery and worker startup, **1 second per parse/extraction**,
**1000 source files attempted**, **512 KiB per file**, **16 MiB actually read**
(including fallback ignore files), and **20,000 discovery entries**. Git entries
are emitted path records; fallback entries are directory entries examined.
Fallback directory depth is capped at 128; retained definition data has an
8 MiB accounting cap. One disposable parser subprocess is reused per map and
killed/reaped on cancellation or failure; a failed worker is not restarted.

In Git repositories, streamed `git ls-files --cached --others --exclude-standard`
honors nested `.gitignore`, repository excludes and global Git ignores, while
tracked ignored files remain eligible. Discovery is scoped to the requested
subtree. Nested repositories, worktrees and submodules are not descended into
unless explicitly targeted. With Git unavailable or outside a repository, a
bounded directory walk uses go-git's maintained ignore matcher for `.gitignore`
files below the requested root; global Git configuration, ancestor rules and
tracked-file exceptions are unavailable in this fallback. It also skips common
dependency/build directories (including `node_modules`, `vendor`, `dist`,
`build`, and `target`). Neither mode follows symlinks or reads FIFOs/devices.
Safe descriptor-relative opening currently requires Unix; other platforms fail
closed rather than weaken this protection.

Limits, unreadable/oversized files and parser failures produce a useful partial
map with scanned/attempted/read/skipped counts, a reason and advice to narrow
`path` or use `index`. Skipped counts represent encountered files or whole
pruned trees, not all descendants; Git-ignored paths are not emitted or counted.
Very small output budgets shorten the notice. Explicit caller cancellation is
labelled **user cancelled**, separately from the overall deadline. Regular-file
filesystem syscalls are checked between operations; a stalled kernel/network
filesystem can delay cancellation (unlike the killable parser subprocess).

### `nib mcp` CLI

The quickest way to register a server — local (stdio) or remote (HTTP/SSE):

```bash
# Local stdio server: everything after `--` is the command and its args.
nib mcp add filesystem --env API_KEY=secret -- npx -y @anthropic/mcp-filesystem /home/user

# Remote server over streamable HTTP (default) or SSE.
nib mcp add docs --url https://example.com/mcp
nib mcp add docs --url https://example.com/mcp --transport sse

nib mcp list             # show configured servers
nib mcp test docs        # connect, list the server's tools, exit nonzero on failure
nib mcp remove docs      # delete a server
```

`nib mcp add` writes to your user config; servers become available on the next nib
session. (The agent itself can also register servers mid-session via its
`add_mcp_server` tool.) Note `nib mcp` with no subcommand serves nib's *own* agent
over MCP — see [Agent over MCP](#agent-over-mcp-nib-mcp) above.

### Config

The CLI just edits the `mcp_servers` map; you can also write it by hand:

```yaml
mcp_servers:
  my_server:                  # local (stdio) server
    command: /path/to/mcp-server
    args: ["--some-flag"]
    env:
      API_KEY: secret
  remote_docs:                # remote server
    url: https://example.com/mcp
    transport: sse            # "http" (default) or "sse"
```

## tmux

Inside tmux, nib automatically uses a split pane for the TUI. Pass `--no-tmux` to disable.

## Embedding nib

nib's entrypoint is importable, so another Go binary can ship it as a subcommand:

```go
import (
	"context"

	"github.com/mudler/nib/app"
	"github.com/mudler/nib/types"
)

func runAgent(ctx context.Context, args []string, modelFlag string) error {
	return app.Run(ctx, app.Options{
		Args:        args,           // the arguments after your subcommand
		ProgramName: "myprog agent", // see below for where it reaches
		BaseDir:     "/path/to/state",
		Defaults: types.Config{ // seeds fields the config file leaves empty
			BaseURL: "http://127.0.0.1:8080/v1",
		},
		Overrides: types.Config{ // beats the config file: for your own flags
			Model: modelFlag,
		},
		SkipSetup:   true, // you resolve the model yourself
		SkipBareEnv: true, // ignore bare MODEL / API_KEY / BASE_URL
	})
}
```

Every option's zero value reproduces standalone nib, so an embedder opts in to
each difference. `BaseDir` is the root for `config.yaml`, `plugins/` and
`skills/`, keeping embedded state out of a separately installed nib's.

### Defaults and Overrides

There are two config channels, and which one a value belongs in comes down to a
single question: should the user's config file be able to change it?

Precedence, lowest to highest:

| rung | who sets it |
|------|-------------|
| nib's built-in defaults | nib |
| `Options.Defaults` | the embedder, as a starting point |
| `config.yaml` | the user |
| `MODEL` / `API_KEY` / `BASE_URL` | the user's shell, unless `SkipBareEnv` |
| `Options.Overrides` | the embedder, as the last word |

`Defaults` is for values the user is meant to be able to change: a sensible
endpoint for a first run, a house prompt, a set of sub-agents. It fills what the
file left empty and loses to anything the user writes.

`Overrides` is for values the embedder resolved on the user's behalf and that
the file must not silently undo. **Your own CLI flags belong here.** Routed
through `Defaults`, an `--endpoint` or `--model` flag is accepted and then
ignored the moment the file carries a `base_url` or a `model`, which is the
normal state rather than an edge case: anything that writes the file once makes
the flag dead from the next run on.

Both channels merge every field of `types.Config`, not a hand-picked subset, and
both share the same single carve-out: `BaseDir` is ignored in each, because
`Options.BaseDir` is the only knob for the root. Nested structs merge per leaf
field, maps merge per key, and slices are all or nothing.

Neither merge can tell "set to the zero value" from "not set", so each is
one-way. A seeded `true` beats a `false:` in the file, and an overridden `false`
**cannot** beat a `true:` in the file. An override only ever raises a field: it
cannot blank a model, zero an iteration count, or switch
`browser.allow_private_urls` back off. To force one of those, own the config
file under a `BaseDir` you control rather than reaching over it.

Two fields still sit above `Overrides`, by design rather than by omission. nib's
own `--trace-dir` and `--yolo`, and their `NIB_TRACE_DIR` and `NIB_YOLO` twins,
are resolved after the config load and keep winning for `TraceDir` and
`ApprovalMode`. Both are deliberate instructions to nib rather than ambient
environment, which is what separates them from the bare `MODEL` / `API_KEY` /
`BASE_URL` that `SkipBareEnv` exists to suppress.

> **`NIB_YOLO=1` escalates past a stricter override.** If you set
> `Overrides.ApprovalMode` to `strict`, `allowlist` or `prompt`, that variable
> silently downgrades it to `auto`, which approves every tool call without
> prompting. Filtering `Args` does not help, because this one arrives through
> the environment: to prevent it, control the child process environment and do
> not pass `NIB_YOLO` through. `NIB_TRACE_DIR` escalates nothing — the config
> file cannot set `TraceDir` at all — but it is not inert either. A trace is an
> explicit request, so `app.Run` checks the directory before starting anything
> and returns `ExitError{1}` when it cannot be written, rather than running on
> and quietly producing no transcript. An inherited `NIB_TRACE_DIR` pointing
> somewhere unwritable therefore fails the whole run, not just the tracing, and
> `--trace-dir` behaves the same way.

`app.Run` never calls `os.Exit`, and it takes cancellation from the context you
pass rather than installing its own signal handling. Cancelling that context
unwinds whichever mode is running, the TUI included, and comes back as
`ExitError{1}` with the context's error on `Stderr`. Nothing below `app.Run`
listens for a signal, so an embedded nib is stopped by your handler cancelling
your context, which is also what restores the terminal. Every failure comes back
as a bare `app.ExitError` carrying nothing but an exit code, the cause having
been printed to `Stderr` instead: an unparseable flag, an unknown `--init`
shell, an MCP transport failure, the setup abort, the stream refusal described
below, a management subcommand's non-zero code and a TUI error are all
indistinguishable to the caller. The code is `1` for every one of those except
two: an unparseable flag is `2`, and a CLI session that refused a tool call
because stdin could not approve it is `app.ExitCodeApprovalNoInput` (`3`), which
is separable precisely so a caller can act on it. `app.Main(os.Args) int` is the same
entrypoint shaped for a `main` function: it installs nib's SIGINT/SIGTERM
handling and takes no options, which is all nib's own `main.go` needs. That
handling covers the modes that take a context; the management subcommands below
run under the process default disposition, so `Ctrl+C` kills them outright,
exactly as it does for standalone nib.

**`ProgramName` renames what `app` itself prints, and the `--init` scripts.**
The printed messages are the `--version` line, the flag package's usage and
parse errors, the setup gate's two aborts, and the injected-stream refusal
described below.

The `--init` snippets are more than a cosmetic rename: the `Ctrl+Space` widget
they define invokes this name, so `myprog agent --init zsh` emits a widget that
runs `myprog agent`, not a `nib` your users never installed. A name of several
words stays several words where a command belongs, and the widget's function
name is derived from it by reducing it to an identifier, so `local-ai chat`
defines `__local_ai_chat_widget`. An empty `ProgramName` still emits standalone
nib's script byte for byte.

The rule for the rest is one line: **if a string names a command that someone is
expected to run, `ProgramName` renames it; if it merely names the tool, it does
not.**

Renamed:

- **The tmux split.** Inside tmux, `Ctrl+Space` lands in a split pane, and that
  pane has to re-enter *this* program. That means the host binary **plus its
  subcommand**, not the executable path alone, so without this an embedded nib
  spawns your default command instead of the agent.
- **The management subcommands' instructions**: the `usage: ...` lines of
  `plugin`, `skill` and `mcp`, and the hints that follow an install, such as
  `Enable later: local-ai chat plugin enable foo` and `verify now with:
  local-ai chat mcp test bar`. A non-interactive `plugin install` without
  `--yes` reaches that enable hint every time.
- **The skill installer's suggestions**, which surface through those same
  subcommands: "use `local-ai chat skill update x`" on a duplicate pack, and
  "did you mean `local-ai chat plugin install`?" on a source with no
  `SKILL.md`. The catalog install path included.
- **The system prompt.** nib tells the model how a user can register MCP servers
  from the command line, and the model relays that as advice in its own words.
  Named wrong, your assistant confidently tells your users to run a binary they
  do not have, and unlike a usage line there is no cue anywhere that the tool
  goes by another name here.

Not renamed, deliberately, so these still say `nib`:

- The CLI and TUI branding, and the setup wizard's header. They name the tool;
  they are not commands.
- Prose in terminal output that names the tool rather than instructing:
  specifically the "available on the next nib session" clause of the `mcp add`
  confirmation, whose `verify now with:` half **is** renamed. The surrounding
  output makes the referent obvious. The equivalent sentence in the system
  prompt, which has no such context, *is* renamed.
- The `nib: ...` diagnostics that config loading and plugin/skill discovery
  write straight to `os.Stderr` on every run.
- Internal identifiers that are never shown and never typed: the MCP server's
  implementation name and its `nib/reply` notification method, the
  `nib-plugin.yaml` manifest filename, the `~/.config/nib` state root, and the
  tmux temp-file prefix and wait-for channel.

**The management subcommands do not honor injected streams.** Every `plugin`
and `skill` subcommand, and every `nib mcp` subcommand that manages configured
servers rather than serving the agent, reads `os.Stdin` and writes `os.Stdout`
and `os.Stderr` directly. So an embedded `nib plugin install` with no terminal
behind stdin hits EOF on the "Enable this plugin?" prompt, reads that as "no",
and exits **0** with the plugin installed but left **disabled**, having said so
on a stream the embedder never set. Pass `--yes` to install and enable in one
step.

### Injecting streams

`Options.Stdin`, `Stdout` and `Stderr` default to the process streams when nil,
but only CLI mode honors them fully. The TUI, which is the **default** mode,
renders on `/dev/tty` deliberately: stdout is often a pipe while the terminal is
still there, and serving that case is the whole reason it opens `/dev/tty` (it
is what makes the `Ctrl+Space` shell widget work). Only the shell-capture line
the TUI prints on exit goes to `Stdout`.

So, for an embedder:

- Injecting a `Stdin` or a `Stdout` that is **not** a terminal (a buffer, a
  pipe, a file) requires `--cli`. Without it the run is refused, with an error
  naming `--cli` and the offending stream, rather than rendering into a writer
  the TUI cannot drive and leaving it empty. Only those two are gated: a
  non-terminal `Stderr` is always accepted. What it receives is the errors
  `app.Run` itself prints, which is not all of nib's error output: whatever the
  TUI reports from inside a running session goes to `/dev/tty` along with the
  rest of the interface.
- Injecting real terminals, including the process streams while attached to
  one, leaves every mode working.
- To keep nib's shell-capture idiom, where a user runs `out=$(myprog agent)`
  and the TUI prints the selected command for the shell to pick up, leave
  `Stdout` **nil**, not `os.Stdout`. Nil means "not injected": nib falls back
  to the process stream and the capture line lands on stdout as it should.
  Setting `os.Stdout` explicitly injects whatever stdout happens to be, and
  under `$(...)` that is a pipe, so the TUI refuses a stream it would have used
  anyway.

### Experimental JavaScript tool

Set `run_code: true` in your YAML config and start a new session to let the
main assistant process intermediate results in JavaScript. The default is off.
If you use `builtin_tools`, include `run_code` and the filesystem tools you
want to expose. For example, `builtin_tools: [run_code, glob, read, grep]`
enables all three SDK methods. Each method takes the ordinary tool's arguments
as one object and returns its structured result.

A `run_code` call takes a `code` string containing a synchronous function body.
For example, the assistant can count matches without adding the matching lines
to the conversation.

```js
const result = sdk.grep({pat: "TODO"});
return result.success ? result.count : result.error;
```

Each call starts a fresh Goja VM. Every nested operation goes through the
session's approval checks. Approving the script grants no additional tool
access. The VM has a one-second interrupt and a budget of 32 SDK calls.
Each SDK result and the final JSON value must fit in 64 KiB.

**Use only with trusted code and data in an isolated environment.** JavaScript
runs inside nib. Memory use is unbounded, and native operations or approval
prompts can outlast the interrupt. The filesystem tools retain their usual
access to files.

### Selecting agent tools

`types.Config.BuiltinTools` (`builtin_tools` in YAML) controls tool availability,
separately from approval settings. An empty list keeps the unrestricted default,
including all four agent tools. A nonempty list selects each name independently:

- `spawn_agent` creates sub-agents.
- `check_agent` checks their status.
- `get_agent_result` retrieves their results.
- `send_agent_message` sends a message to a running agent or resumes a completed one.

`wait_agents` is a separate built-in tool, selected by its own name in `builtin_tools`.

For example, `builtin_tools: [check_agent, get_agent_result]` permits inspection
without exposing spawn or send. Include any other built-in tools you need in the
same list. A nonempty list with no agent-tool names exposes none of the four;
allowing `spawn_agent` no longer implicitly enables the other three. Excluded
agent tools cannot execute or return through inherited tool definitions. `Warm`
advertises the same selection as a real turn. This does not enable nested
spawning or change the default child-tool inheritance rules.

Embedders can use `chat.Callbacks.AgentCallbacks` to capture an event sink once
per `SendMessage`. Detached children's completion events retain the sink of the
turn that spawned them, even after a later turn captures a new sink. Existing
`OnAgentEvent` callbacks remain the fallback when no factory is supplied.

### Reading what a compaction saved

A compaction saves the full text it summarized as `artifact://N`, and the
summary tells the model how to read it. nib's own `read` tool opens that path.
A program that calls `chat.NewSession` with only its own tool servers has no
such `read`, so the session serves two tools itself:

- `read_artifact` returns an artifact in numbered lines, one page at a time.
  `offset`, `limit` and `column` select the page. Its size is the tool output
  budget (`tool_output_limits.budget`), at most an eighth of the context window.
- `search_artifacts` searches every artifact with a regular expression.

The model gets them once the session has an artifact: after the first
compaction, or from the start when `InitialArtifacts` restores some. Until
then, requests are the same as without them. A model with a context window
below 8192 tokens does not get them. If you set `BuiltinTools`, name
both tools in it. The summary names only tools that the model has, and leaves
the path out when none of them can read it. A tool of the same name from your
own or a configured MCP server replaces nib's.

### Mandatory embedder tool policy

`chat.Callbacks.ToolPolicy` is an optional denial-only gate, separate from the
`OnToolCall` approval prompt. It runs before PreToolUse hooks, auto approval,
turn/tool/bash-prefix grants, read-only detection, classifier approvals, and
ordinary prompts. A nil policy preserves existing behavior. Returning nil
continues normal approval; it does not grant permission. Any non-nil error
fails closed and prevents execution, including when a hook would approve.

```go
callbacks := chat.Callbacks{
    ToolPolicy: func(call chat.ToolCallRequest) error {
        if call.Name == "delegate_background" && call.AgentID != "" {
            return errors.New("helper delegation is unsupported")
        }
        return nil
    },
    // Keep your existing OnToolCall approval callback here.
}
```

The callback receives the actual request with Cogito's execution-stamped
`AgentID`: empty for root calls, nonempty for spawned or resumed helpers.
Do not infer identity from tool arguments; an MCP handler does not receive
this execution identity. Direct calls to `Session.ToolCallDenied` use the
request supplied by the caller and cannot authenticate its identity.

A policy is session-scoped and retained by detached helpers. Capture immutable
policy configuration when creating the session; synchronize any mutable state.
Callbacks may run concurrently. No approval-state lock is held across the
policy, so approval queries can reenter it (avoid unbounded recursion). This
is not permission to reenter `SendMessage` or other whole-session operations.
There is no per-run policy factory or automatic grant. The policy only gates
calls executed through this session, not direct calls to an MCP server.

Nib does not log or expose policy error contents, which may contain sensitive
arguments. Denials use the fixed message `tool call denied by embedder policy`.
Return an error for both policy rejection and evaluation failure; do not
return nil on evaluation failure. Panics are programming errors, not a policy
result, and are not recovered by this API. Ordinary tool tracing is unchanged.

## License

MIT


## Model catalog maintenance

The embedded model metadata in `llmprovider/catalog/catalog.json.zst` comes from
[oh-my-pi's models.json](https://github.com/can1357/oh-my-pi/blob/9319b0b3074e2198f5f20db153643109fd01cc29/packages/catalog/src/models.json).
This is separate from the skill/plugin catalog. `llmprovider/catalog/provenance.json`
records the immutable source revision, path, raw SHA-256 and validation version.
The artifact retains the full upstream JSON, including records that are not chat
models. A catalog entry is metadata, not proof of account entitlement, discovery
availability or working inference. Provider-specific limits can differ for the
same model ID; a refresh does not add provider adapters or change defaults.

The generator and runtime share a decoder for legacy provider/model maps and
upstream compact schema version 1. Compact references, provider constants,
boolean masks and compatibility deltas are expanded without inferring metadata.
Unknown schema versions and malformed references are rejected. Source data is
limited to 32 MiB, node nesting to 64 levels, and expansion work/output to
128 MiB. Upstream extension fields such as `providerHashes` are not consumed;
provenance verifies the SHA-256 of the complete original source instead.
The compressed artifact retains those original bytes, not normalized JSON.

Reproduce the checked-in artifact with the pinned Go toolchain and dependencies:

```sh
go generate ./llmprovider/catalog/...
```

Ordinary generation fetches only the pinned revision, verifies its digest and
produces deterministic compressed bytes and provenance, without timestamps.
To deliberately refresh, resolve upstream main once or supply a reviewed commit:

```sh
cd llmprovider/catalog
go run gen_catalog.go -refresh
# Alternative: go run gen_catalog.go -revision <full-40-character-commit-sha>
```

The generator validates the consumed schema, bounds HTTP time and response size,
and prints sorted provider/model additions, removals and consumed-field changes.
Review that output and commit **both** the artifact and provenance; do not edit
individual upstream records. Invalid input leaves both existing files untouched.
Writes are staged in the same directory, and a failed second replacement rolls
back the artifact. The two file replacements are not a crash-atomic transaction:
a process interruption may require rerunning pinned generation to restore the
pair. If rollback itself fails, the error names the retained recovery backup.

The weekly workflow refreshes on master and updates a single PR on the reserved
`automation/oh-my-pi-catalog` branch. Do not use that branch for human work; the
updater may replace or delete it. Unchanged output produces no new commit or PR.
Repository settings must allow GitHub Actions to create pull requests.

Maintenance checks:

```sh
go test ./llmprovider/catalog/... -count=1
python3 .github/tests/test_catalog_workflow.py
make sync-readme
cmp README.md selfdoc/README.md
```
