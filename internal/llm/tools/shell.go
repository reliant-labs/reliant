// Copyright (c) 2025 Reliant Labs
package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/invopop/jsonschema"
	"github.com/reliant-labs/reliant/internal/commandusage"
	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// ShellParams defines the parameters for the unified shell tool.
// This tool executes commands using the platform's native shell:
// - Unix/macOS/Linux: bash -c
// - Windows: powershell.exe -NoProfile -Command
type ShellParams struct {
	Command string `json:"command" jsonschema:"required,description=The command to execute"`
	// Description is model-authored prose describing what Command does. It is
	// never executed, never inspected, and never affects dispatch — it exists so
	// a reader (UI, transcript, audit) can see the intent of a command without
	// parsing shell. Optional: an older transcript or a model that omits it
	// still runs, so nothing may depend on it being present.
	//
	// Its schema description is attached in JSONSchemaExtend, not in a struct
	// tag: the tag parser treats the value as a literal, so a `\n` written there
	// reaches the model as a backslash-n rather than a line break, which would
	// run the multi-line examples together into one unreadable paragraph.
	Description     string            `json:"description,omitempty"`
	Timeout         int               `json:"timeout,omitempty" jsonschema:"description=Optional timeout in milliseconds (max 600000)"`
	RunInBackground bool              `json:"run_in_background,omitempty" jsonschema:"description=Run the command in the background and return immediately"`
	Env             map[string]string `json:"env,omitempty" jsonschema:"description=Environment variables to set for this command execution"`
	MaxOutput       int               `json:"max_output,omitempty" jsonschema:"description=Maximum bytes of output to collect (default: 16000)"`
	TailLines       int               `json:"tail_lines,omitempty" jsonschema:"description=Only return last N lines of output"`
	// Credentials is "none" to run the command with no GitHub, git, ssh or
	// cloud credentials. A workflow sets it with tools_config.tools.shell
	// (bound, so the model is never shown it); "" is the daemon's own
	// environment.
	Credentials string `json:"credentials,omitempty" jsonschema:"enum=none,enum=inherit"`
	// Network is "none" to run a credentials-none command with no network. A
	// workflow sets it with tools_config.tools.shell. A daemon older than the
	// field refuses the call: it takes no parameter it does not know.
	Network string `json:"network,omitempty" jsonschema:"enum=none,enum=inherit"`
	// Files is "own" to run a credentials-none command that sees only its own
	// files (credsandbox.OwnFiles). Set and refused as Network is.
	Files string `json:"files,omitempty" jsonschema:"enum=own,enum=inherit"`
	// Readable are the paths such a command reads besides its own. Only a
	// workflow's value is used, as with WritableCheckouts.
	Readable []string `json:"readable,omitempty"`
	// WritableCheckouts are the shared project checkouts a credentials-none
	// command may write (daemon.RunCommandRequest.WritableCheckouts). Only a
	// run node's value is used: Run ignores it in a model's call.
	WritableCheckouts []string `json:"writable_checkouts,omitempty"`
	Repo              string   `json:"repo,omitempty" jsonschema:"description=Multi-repo only. Which repo to run the command in: 'root' for the project root\\, or a repo name (e.g. 'api'\\, 'web'). Omit in single-repo projects. The system prompt lists available repos when this matters."`
	// Heavy declares the command heavy so it queues for one of the machine's
	// heavy slots (see daemon.RunCommandRequest.Heavy). Its schema
	// description is attached in JSONSchemaExtend.
	Heavy bool `json:"heavy,omitempty"`
	// KeepAlive exempts a background command from the daemon's idle reaper
	// (daemon.RunCommandRequest.KeepAlive). Its schema description is
	// attached in JSONSchemaExtend.
	KeepAlive bool `json:"keep_alive,omitempty"`
}

// shellDescriptionParamDoc is the schema description for ShellParams.Description.
// It lives here as a Go string rather than in a struct tag because it needs real
// line breaks: the jsonschema tag parser copies the tag verbatim, so a `\n`
// written in a tag arrives at the model as the two characters backslash-n and
// collapses these examples into one run-on paragraph.
const shellDescriptionParamDoc = `What this command does, in active voice; never words like "complex" or "risk".
5-10 words for a simple command: git status → "Show working tree status".
More for one hard to parse (pipes, obscure flags): git reset --hard origin/main → "Discard all local changes and match remote main".`

// shellCredentialsParamDoc is the schema description for ShellParams.Credentials.
// It is prose with commas and apostrophes, which a struct tag would have to escape.
//
//nolint:gosec // G101: a parameter description that names credentials, not a credential.
const shellCredentialsParamDoc = "'none': run with no GitHub, git, ssh or cloud credentials (on Linux, sandboxed without the daemon's credential files or the container socket, so git push, gh and kubectl fail to authenticate). The network and working directory stay usable."

const shellNetworkParamDoc = "'none', with credentials 'none': no network except the command's own loopback (Linux; refused elsewhere)."

const shellFilesParamDoc = "'own', with credentials 'none': the command sees only its own checkout, its own scratch directory and what its workflow declared readable, not the user's other files (Linux; refused elsewhere)."

const shellReadableParamDoc = "Set only by a workflow, with files 'own': the other paths the command may read; a value in any other call is ignored."

// JSONSchemaExtend attaches the multi-line description doc after the reflector
// has built the schema from the struct tags. invopop/jsonschema calls this for
// any type implementing the hook, which is what lets the prose above keep its
// line breaks.
func (ShellParams) JSONSchemaExtend(s *jsonschema.Schema) {
	if s.Properties == nil {
		return
	}
	if prop, ok := s.Properties.Get("description"); ok {
		prop.Description = shellDescriptionParamDoc
	}
	if prop, ok := s.Properties.Get("credentials"); ok {
		prop.Description = shellCredentialsParamDoc
	}
	if prop, ok := s.Properties.Get("network"); ok {
		prop.Description = shellNetworkParamDoc
	}
	if prop, ok := s.Properties.Get("files"); ok {
		prop.Description = shellFilesParamDoc
	}
	if prop, ok := s.Properties.Get("readable"); ok {
		prop.Description = shellReadableParamDoc
	}
	if prop, ok := s.Properties.Get("heavy"); ok {
		prop.Description = shellHeavyParamDoc
	}
	if prop, ok := s.Properties.Get("keep_alive"); ok {
		prop.Description = shellKeepAliveParamDoc
	}
	if prop, ok := s.Properties.Get("writable_checkouts"); ok {
		prop.Description = shellWritableCheckoutsParamDoc
	}
}

// shellWritableCheckoutsParamDoc is the schema description for
// ShellParams.WritableCheckouts. Only a workflow's value is used
// (workflowWritableCheckouts), so a model naming checkouts unfreezes nothing.
const shellWritableCheckoutsParamDoc = "Set only by a workflow: a run node's writable_checkouts, or a binding of this parameter in tool_params; a value in any other call is ignored."

// workflowWritableCheckouts is the one place a shell call's writable
// checkouts come from, and only ever from the workflow, never from the model:
//
//   - a run node's command (rctx.RunStep, set by the server): the node's
//     writable_checkouts, shared checkouts and cache hand-offs alike;
//   - an agent's call where the workflow bound the parameter
//     (rctx.IsBound, from the server's capability set; tools.ApplyBindings
//     put the bound value in the input and refused a call that set another):
//     hand-off directories only (daemon.WritableScopeBoundShell), since the
//     commands are the model's.
//
// Anything else, a model's own value included, is dropped. The daemon decides
// what each entry may name (credsandbox.Writable, writableFor), for both alike.
func workflowWritableCheckouts(tc *rctx.ToolContext, params ShellParams) ([]string, string) {
	switch {
	case len(params.WritableCheckouts) == 0:
		return nil, ""
	case tc.RunStep:
		return params.WritableCheckouts, ""
	case tc.IsBound("writable_checkouts"):
		return params.WritableCheckouts, daemon.WritableScopeBoundShell
	}
	return nil, ""
}

// ownFiles is what a call with `files: own` sees, the paths declared readable
// from the workflow alone, as in workflowWritableCheckouts. A run node's
// command is no agent's, so it has no scratch directory.
func ownFiles(tc *rctx.ToolContext, params ShellParams) *credsandbox.OwnFiles {
	if tc.RunStep {
		return &credsandbox.OwnFiles{Readable: params.Readable}
	}
	own := &credsandbox.OwnFiles{Scratch: credsandbox.AgentScratch(tc.ChatID, tc.Thread)}
	if tc.IsBound("readable") {
		own.Readable = params.Readable
	}
	return own
}

// shellKeepAliveParamDoc is the schema description for ShellParams.KeepAlive.
const shellKeepAliveParamDoc = "With run_in_background: keep the process running after this chat finishes. Otherwise it is stopped once idle for 4 hours (no output, and no agent used it through shell_output, shell_wait, shell_list or shell_kill) while its chat has no run in progress. Only for a long-lived server the user will keep using."

// shellHeavyParamDoc is the schema description for ShellParams.Heavy.
const shellHeavyParamDoc = "True for a command that saturates CPU or memory for a while (a build, test suite, codegen) that the daemon would not recognize (a project script, a Makefile target); go build/test/vet, vitest, npm test/build, forge generate/lint, make test* and task test* are recognized without it. Heavy commands queue for one of the machine's heavy slots, shared by every agent; a foreground one scoped to named packages or files (go test -short ./internal/foo/) takes a faster express lane, while whole-module work (./..., npm ci) and every run_in_background command wait in the bulk lane. The timeout includes the wait, so run long ones with run_in_background."

// ShellPermissionsParams is used for permission checking
type ShellPermissionsParams struct {
	Command         string            `json:"command"`
	Timeout         int               `json:"timeout"`
	RunInBackground bool              `json:"run_in_background"`
	Env             map[string]string `json:"env,omitempty"`
}

// ShellResponseMetadata contains metadata about the shell execution
type ShellResponseMetadata struct {
	StartTime int64  `json:"start_time"`
	EndTime   int64  `json:"end_time"`
	ProcessID string `json:"process_id,omitempty"` // For background processes
	// CommandDurationMs is how long the command itself ran, as measured on the
	// machine that ran it. StartTime/EndTime bracket the whole tool call, so
	// the pair answers "was the command slow, or was getting to it slow?" —
	// unconditionally and for every call, because metadata is persisted but
	// never sent to a model, so recording it costs nothing that matters.
	CommandDurationMs int64 `json:"command_duration_ms,omitempty"`
	OutputSize        int   `json:"output_size,omitempty"`
	Truncated         bool  `json:"truncated,omitempty"`
	OriginalSize      int   `json:"original_size,omitempty"` // Size before truncation
	// Usage is what the command used of its machine, recorded with the step
	// that ran it.
	Usage *commandusage.Usage `json:"usage,omitempty"`
	// PRURLs are the pull requests the command reported opening
	// (daemon.CommandResult.PRURLs); the worker links them to the chat.
	PRURLs []string `json:"pr_urls,omitempty"`
}

// Thresholds for reporting a transport/command clock disagreement to the model.
// Both must be met: the absolute floor keeps sub-second scheduling jitter
// silent, and the relative floor keeps ordinary overhead silent on a long
// command, where the same absolute gap means nothing.
const (
	transportGapFloorMs  = 1000
	transportGapMinShare = 10 // gap must be at least 1/10th of the whole call
)

// shellTransportTiming returns a timing block when the wall-clock cost of the
// tool call materially exceeds the command's own runtime, and nil when the two
// clocks agree.
//
// The policy is "report the disagreement, not the number". A duration attached
// to every shell result is charged to the model's context on every call and
// re-sent on every subsequent turn, and it carries no decision for the
// overwhelming majority of calls where nothing is wrong — it is exactly the
// kind of always-present field a reader learns to skip, which is how it fails
// to be noticed on the one call that mattered. A field that appears only when
// two independently measured clocks contradict each other is self-selecting
// evidence: its presence is the finding.
func shellTransportTiming(wallMs, commandMs int64) *BashTiming {
	if commandMs <= 0 {
		// Nothing to compare against: an executor that does not measure the
		// command cannot support a claim about where the time went.
		return nil
	}
	gap := wallMs - commandMs
	if gap < transportGapFloorMs || gap*transportGapMinShare < wallMs {
		return nil
	}
	return &BashTiming{
		WallMs:    wallMs,
		CommandMs: commandMs,
		Note: "wall_ms is what this tool call cost end to end; command_ms is how long the " +
			"command itself ran. The difference is transport and queueing, not the command.",
	}
}

// shellTool is the unified shell tool. It carries the platform of the machine
// that will RUN the command so its description can be written for that shell;
// the name is the same everywhere (see ShellToolName).
type shellTool struct {
	platform ShellPlatform
	// now reads the clock that brackets a call for its metadata and for
	// shellTransportTiming. Nil (always, in production) means time.Now; a
	// test sets it so the wall clock it compares against the daemon's is one
	// it controls, not the machine's scheduler.
	now func() time.Time
}

func (s *shellTool) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

const (
	DefaultShellTimeout = 1 * time.Minute
	// MaxShellTimeout caps a MODEL's foreground shell call. Longer work goes
	// to run_in_background, where the agent can watch it.
	MaxShellTimeout = 10 * time.Minute
	// MaxRunStepTimeout caps a workflow `run` node's command
	// (rctx.ToolContext.RunStep), which is bounded by the node's declared
	// timeout instead of MaxShellTimeout. Workflow validation refuses a
	// literal timeout: above it at load, so the two must be one value.
	MaxRunStepTimeout    = model.MaxRunStepTimeout
	MaxShellOutputLength = 16000
	// MaxRunStepOutputLength caps stdout of a workflow `run` node's command
	// (stderr gets half), in place of MaxShellOutputLength. A run node's
	// stdout is workflow data, not model context: workflows json.decode it,
	// and the model's 16 KB cut a 19.8 KB JSON verdict into text that no
	// longer decoded (control-plane pr-review, 2026-10-31). The bound is what
	// a Temporal activity result carries comfortably: the run step returns
	// stdout, stderr and their concatenation, well under the 512 KiB blob
	// warning. A cut sets ShellResponseMetadata.Truncated, which the run node
	// reports as `truncated`.
	MaxRunStepOutputLength = 128 << 10
	// MaxRunStepOutputSize is a run step's encoded-result budget, in place of
	// MaxOutputSize (fitShellOutputToBudget, and the ToolWrapper's ceiling).
	MaxRunStepOutputSize = 2*MaxRunStepOutputLength + MaxRunStepOutputLength/2
)

// ShellTimeoutUnit is the duration one unit of a shell call's `timeout`
// stands for: a millisecond, as the JSON schema says. Every cap above is
// compared in those units, so scaling this one value scales the whole
// decision at once.
//
// A var only so a test can shrink the clock — a "30-minute" run step against
// the "10-minute" model cap, in about a second. Production never reassigns it.
var ShellTimeoutUnit = time.Millisecond

// shellTimeoutMs is the foreground timeout one shell call runs under, in the
// units of ShellParams.Timeout (milliseconds), and whether the call asked for
// more than its cap allowed.
//
// A model's call is capped at MaxShellTimeout. A workflow run step (runStep,
// which only the server sets — see rctx.ToolContext.RunStep) runs for the
// timeout its node declared, up to MaxRunStepTimeout. A non-positive request
// gets DefaultShellTimeout.
func shellTimeoutMs(requested int, runStep bool) (timeoutMs int, capped bool) {
	if requested <= 0 {
		return int(DefaultShellTimeout.Milliseconds()), false
	}
	limit := int(MaxShellTimeout.Milliseconds())
	if runStep {
		limit = int(MaxRunStepTimeout.Milliseconds())
	}
	if requested > limit {
		return limit, true
	}
	return requested, false
}

// shellTimeoutPhrase renders a timeout in milliseconds as people say it in a
// sentence: "30-minute", "12-hour", "1m30s".
func shellTimeoutPhrase(timeoutMs int) string {
	d := time.Duration(timeoutMs) * time.Millisecond
	switch {
	case d >= time.Hour && d%time.Hour == 0:
		return fmt.Sprintf("%d-hour", d/time.Hour)
	case d >= time.Minute && d%time.Minute == 0:
		return fmt.Sprintf("%d-minute", d/time.Minute)
	case d%time.Second == 0:
		return fmt.Sprintf("%d-second", d/time.Second)
	default:
		return d.String()
	}
}

// shellTimeoutMessage explains a foreground command its timeout stopped,
// naming the timeout that applied and, when the call asked for more, the cap
// that cut it — so a stopped command never reads as anything else (a machine
// sleep, a crash).
func shellTimeoutMessage(runStep bool, timeoutMs, requestedMs int, capped bool) string {
	if runStep {
		msg := fmt.Sprintf("step exceeded its %s timeout and was stopped", shellTimeoutPhrase(timeoutMs))
		if capped {
			msg += fmt.Sprintf(" (its node declared a %s timeout, above the %s cap on a run step)",
				shellTimeoutPhrase(requestedMs), shellTimeoutPhrase(int(MaxRunStepTimeout.Milliseconds())))
		}
		return msg
	}
	msg := "Command was aborted before completion"
	if capped {
		msg += fmt.Sprintf(": it reached the %s foreground limit, shorter than the %s timeout it asked for. Run longer commands with run_in_background",
			shellTimeoutPhrase(timeoutMs), shellTimeoutPhrase(requestedMs))
	}
	return msg
}

// bannedShellCommands are commands that are not allowed to be executed
var bannedShellCommands = []string{
	"alias", "axel", "aria2c",
	"w3m", "links", "xh",
}

// safeReadOnlyShellCommands are commands that don't require permission
var safeReadOnlyShellCommands = []string{
	// Common Unix commands
	"ls", "echo", "pwd", "date", "cal", "uptime", "whoami", "id", "groups", "env", "printenv", "set", "unset", "which", "type", "whereis",
	"whatis", "uname", "hostname", "df", "du", "free", "top", "ps", "kill", "killall", "nice", "nohup", "time", "timeout",
	// Git commands
	"git status", "git log", "git diff", "git show", "git branch", "git tag", "git remote", "git ls-files", "git ls-remote",
	"git rev-parse", "git config --get", "git config --list", "git describe", "git blame", "git grep", "git shortlog",
	// Go commands
	"go version", "go help", "go list", "go env", "go doc", "go vet", "go fmt", "go mod", "go test", "go build", "go run", "go install", "go clean",
	// PowerShell read-only commands (for Windows compatibility)
	"Get-ChildItem", "Get-Content", "Get-Location", "Get-Date", "Get-Host", "Get-Command", "Get-Help",
	"Get-Process", "Get-Service", "Test-Path", "Select-String", "Where-Object", "Select-Object",
}

// shellDescription and the platform preambles live in shell_platform.go —
// selected at request time from the daemon's reported OS.

func shellDescriptionCommon() string {
	return `
# ❌ WHEN NOT TO USE THIS TOOL
Editing, writing or reading files: use edit/write/view, never the shell.

# 🔎 SEARCHING
- Go/TypeScript callers, callees, implementations or definitions: the code_context TOOL, not rg or a hand-run gopls/tsserver (grep cannot resolve a call's receiver type). Other languages: rg, with shallow, verified caller walks ('code-search' skill).
- rg (else grep -r / find) from a RELATIVE path ('rg pattern internal/'), never an absolute root; exclude vendored trees (--glob '!vendor'). Bound results ('rg -l', 'rg -m 20', '| head').
- ⚠️ 'rg -r' IS NOT RECURSIVE: it is --replace, and its rewritten lines look like real matches. rg recurses by default; -t/-T are file TYPES, -f a pattern file.

# 🚫 NEVER SCAN THE FILESYSTEM
'find /', 'find ~' or 'grep -r ... /usr' are REFUSED: they starve every agent on this disk. Find a dependency through its package manager ('go list -m -f "{{.Dir}}" <module>', 'go env GOMODCACHE', 'npm root') or name a specific directory.

# ⛓️ CHAIN PROBES
A turn costs a full generation, one probe or nine. Chain with ';', label each with an echo; a later probe can use an earlier one's output (parallel calls cannot):
    ls internal/; echo "=== proto ==="; f=$(rg -l 'ListWidgetsRequest' proto/); grep -n 'ListWidgets' -A 12 "$f"
Also make every call you have already decided in the SAME turn.

# Usage
- Each call is a fresh, stateless shell in the current worktree: cd and exports do not persist (use env, or cd within one command). Separate commands with ';' or '&&', not newlines.
- Output caps at 16000 bytes (max_output, tail_lines); timeout 60s, max 600000ms.
- Longer work: run_in_background: true, then shell_wait (blocks until exit); also shell_output, shell_list, shell_kill. Never detach (nohup, &, setsid, disown). Idle background processes are stopped after 4 hours (see keep_alive); stop your own with shell_kill.
- Never update git config.`
}

// NewShellTool builds the shell tool described for the platform that will
// execute its commands. Pass ShellPlatformUnknown when the executing machine's
// OS is genuinely unknown; the description then tells the model to probe rather
// than assume a dialect.
func NewShellTool(platform ShellPlatform) Tool {
	tool := &shellTool{platform: platform}
	return NewToolWrapper(tool)
}

func (s *shellTool) Name() string {
	return ShellToolName
}

func (s *shellTool) Description() string {
	return shellDescription(s.platform)
}

func (s *shellTool) RequiresPermission(params ShellParams) (bool, error) {
	if params.Command == "" {
		return false, fmt.Errorf("missing command")
	}

	// Check if command is banned
	baseCmd := strings.Fields(params.Command)[0]
	for _, banned := range bannedShellCommands {
		if strings.EqualFold(baseCmd, banned) {
			return false, fmt.Errorf("command '%s' is not allowed", baseCmd)
		}
	}

	// Check if command is safe read-only - if so, no permission needed
	isSafeReadOnly := false
	cmdLower := strings.ToLower(params.Command)

	for _, safe := range safeReadOnlyShellCommands {
		if strings.HasPrefix(cmdLower, strings.ToLower(safe)) {
			if len(cmdLower) == len(safe) || cmdLower[len(safe)] == ' ' || cmdLower[len(safe)] == '-' {
				isSafeReadOnly = true
				break
			}
		}
	}

	if isSafeReadOnly {
		return false, nil // No permission needed for safe read-only commands
	}

	return true, nil // Permission needed for potentially dangerous commands
}

// Execute runs one shell call and records it in the machine's shell audit log
// (internal/shellaudit): what was asked, by which chat, where, and how it ended.
func (s *shellTool) Execute(rctx *rctx.ToolContext, params ShellParams) (ToolResponse, error) {
	start := daemon.CallStarted(rctx.Context, s.clock())
	var outcome shellOutcome
	resp, err := s.execute(rctx, params, &outcome)
	if errors.Is(err, hotswap.ErrFrozen) {
		return resp, err // it runs on in the updated daemon, which records it
	}
	outcome.record(rctx, params, start, s.clock(), err)
	return resp, err
}

// shellRefusal is why the command must not start, and the name of the guard
// that says so; "" when it may.
func shellRefusal(params ShellParams) (refusal, guard string) {
	// Refuse deleting the machine's shared caches and pruning its container
	// engine before anything else: that state belongs to every agent on the
	// machine. See shell_shared_state_guard.go.
	if refusal := sharedStateRefusal(params.Command, params.Env); refusal != "" {
		return refusal, sharedStateGuardName
	}

	// Refuse filesystem-wide scans before dispatch rather than letting them run
	// to the timeout. See shell_search_guard.go.
	if refusal := unscopedSearchRefusal(params.Command); refusal != "" {
		return refusal, "filesystem_scan"
	}

	// Refuse `rg -r`, which is --replace and silently corrupts the output it
	// prints. See shell_search_guard.go.
	if refusal := ripgrepReplaceRefusal(params.Command); refusal != "" {
		return refusal, "rg_replace"
	}

	// Refuse a recursive delete aimed at /, a system directory or a home
	// directory. Workflow `run` steps reach the daemon through this tool too.
	// See shell_destructive_guard.go.
	if refusal := destructiveRootRefusal(params.Command); refusal != "" {
		return refusal, "destructive_root"
	}

	return "", ""
}

func (s *shellTool) execute(rctx *rctx.ToolContext, params ShellParams, outcome *shellOutcome) (ToolResponse, error) {
	if rctx.Daemon == nil {
		return NewTextErrorResponse("command execution requires a connected daemon"), nil
	}

	// A command the daemon was already running when it updated itself passed
	// these when it started.
	if !daemon.ResumesCommand(rctx.Context) {
		if refusal, guard := shellRefusal(params); refusal != "" {
			outcome.refused(guard)
			return NewTextErrorResponse(refusal), nil
		}
	}

	// params.Timeout is in milliseconds per the JSON schema. Whether the
	// model's cap applies is the server's call (rctx.RunStep), never the
	// input's.
	requestedTimeout := params.Timeout
	var timeoutCapped bool
	params.Timeout, timeoutCapped = shellTimeoutMs(params.Timeout, rctx.RunStep)

	chatID := rctx.ChatID
	if chatID == "" {
		return ToolResponse{}, fmt.Errorf("chat ID is required")
	}

	workingDir, err := ResolveRepoPath(rctx, params.Repo)
	if err != nil {
		return NewTextErrorResponse(err.Error()), nil
	}
	// A workflow run node starts in its work_dir (rctx.RunWorkDir, which only
	// the server sets, and only for a run step).
	if rctx.RunStep && rctx.RunWorkDir != "" && strings.TrimSpace(params.Repo) == "" {
		workingDir = rctx.RunWorkDir
	}
	if workingDir == "" {
		return NewTextErrorResponse("No project working directory available - ensure you're working within a project"), nil
	}
	// A project rooted at "/" is a broken context, not a project: every
	// relative path in the command would then mean the whole machine.
	if path.Clean(workingDir) == "/" {
		return NewTextErrorResponse("refused: the project working directory resolved to /, which is not a project. " +
			"This is a misconfigured project or worktree path; no command was run."), nil
	}
	startTime := daemon.CallStarted(rctx.Context, s.clock())

	// Best-effort detection: if command ends with & (not in quotes), treat as background
	if !params.RunInBackground && shouldRunInBackground(params.Command) {
		params.RunInBackground = true
		params.Command = strings.TrimSuffix(strings.TrimSpace(params.Command), "&")
		params.Command = strings.TrimSpace(params.Command)
		logging.Debug("[Shell] Detected trailing &, converting to background execution")
	}

	// Build the daemon request
	credentials, err := daemonpolicy.ParseCredentials(params.Credentials)
	if err != nil {
		return NewTextErrorResponse(err.Error()), nil
	}
	network, err := daemonpolicy.ParseNetwork(params.Network)
	if err != nil {
		return NewTextErrorResponse(err.Error()), nil
	}
	if network == daemonpolicy.NetworkNone && credentials != daemonpolicy.CredentialsNone {
		return NewTextErrorResponse("network: none needs credentials: none; nothing ran"), nil
	}
	files, err := daemonpolicy.ParseFiles(params.Files)
	if err != nil {
		return NewTextErrorResponse(err.Error()), nil
	}
	if files == daemonpolicy.FilesOwn && credentials != daemonpolicy.CredentialsNone {
		return NewTextErrorResponse("files: own needs credentials: none; nothing ran"), nil
	}
	req := &daemon.RunCommandRequest{
		NoNetwork:   network == daemonpolicy.NetworkNone,
		Command:     params.Command,
		WorkingDir:  workingDir,
		Env:         withChatEnv(params.Env, rctx.ChatID, chatProjectID(rctx), rctx.Thread),
		TimeoutMs:   int(time.Duration(params.Timeout) * ShellTimeoutUnit / time.Millisecond),
		Credentials: credentials,
		Heavy:       params.Heavy,
		ChatID:      chatID,
		ThreadID:    rctx.Thread,
		KeepAlive:   params.KeepAlive,
		// The cpu.weight its run declared (placement.cpu_weight), for the
		// command's cgroup. Server-built.
		CPUWeight: rctx.CPUWeight,
		CPUTier:   rctx.CPUTier,
	}
	req.WritableCheckouts, req.WritableCheckoutsScope = workflowWritableCheckouts(rctx, params)
	if files == daemonpolicy.FilesOwn {
		req.OwnFiles = ownFiles(rctx, params)
	}
	if credentials == daemonpolicy.CredentialsNone {
		// A daemon older than the credentials field ignores it but applies env,
		// so the neutral assignments keep it from failing open. A caller's own
		// env cannot restore a credential: the daemon strips them again.
		req.Env = neutralCredentialEnv(req.Env)
	}

	// Handle background execution
	if params.RunInBackground {
		processID, err := rctx.Daemon.StartBackground(rctx.Context, req)
		if err != nil {
			return ToolResponse{}, fmt.Errorf("failed to start background process: %w", err)
		}
		outcome.backgrounded(processID)

		metadata := ShellResponseMetadata{
			StartTime: startTime.UnixMilli(),
			EndTime:   s.clock().UnixMilli(),
			ProcessID: processID,
		}

		bgOutput := BashBackgroundOutput{
			ProcessID:    processID,
			Command:      params.Command,
			Backgrounded: true,
		}
		bgJSON, _ := json.Marshal(bgOutput)
		response := WithResponseMetadata(NewTextResponse(string(bgJSON)), metadata)
		response.Backgrounded = true
		return response, nil
	}

	// Foreground execution via daemon
	result, err := rctx.Daemon.RunCommand(rctx.Context, req)
	if err != nil {
		return ToolResponse{}, fmt.Errorf("command execution failed: %w", err)
	}

	// The user pushed this command to the background while it was running, so
	// it did not complete — it was handed to the background manager and is
	// still going. Report it the same shape as a command started in the
	// background, or the workflow records a completion that never happened and
	// the tool_calls row keeps a NULL background_process_id.
	if result.Backgrounded {
		outcome.backgrounded(result.ProcessID)
		metadata := ShellResponseMetadata{
			StartTime: startTime.UnixMilli(),
			EndTime:   s.clock().UnixMilli(),
			ProcessID: result.ProcessID,
		}
		bgOutput := BashBackgroundOutput{
			ProcessID:    result.ProcessID,
			Command:      params.Command,
			Backgrounded: true,
		}
		bgJSON, _ := json.Marshal(bgOutput)
		response := WithResponseMetadata(NewTextResponse(string(bgJSON)), metadata)
		response.Backgrounded = true
		return response, nil
	}

	stdout := result.Stdout
	stderr := result.Stderr
	exitCode := result.ExitCode
	interrupted := result.TimedOut
	outcome.completed(exitCode, result.DurationMs, interrupted)

	// Apply custom output limits if specified. A run step's output is
	// workflow data and gets the run step's larger caps; a model may not ask
	// for them (max_output still applies to its own call).
	maxOutput, outputBudget := MaxShellOutputLength, MaxOutputSize
	if rctx.RunStep {
		maxOutput, outputBudget = MaxRunStepOutputLength, MaxRunStepOutputSize
	}
	if params.MaxOutput > 0 {
		maxOutput = params.MaxOutput
	}

	originalStdoutSize := len(stdout)
	originalStderrSize := len(stderr)

	// Per-stream caps: stdout gets maxOutput, stderr half of it. tail_lines
	// replaces them — it already chose what to keep, so only the budget below
	// may still shorten it.
	stdoutCap, stderrCap := maxOutput, maxOutput/2
	if params.TailLines > 0 {
		stdout = getTailLines(stdout, params.TailLines)
		stderr = getTailLines(stderr, params.TailLines)
		stdoutCap, stderrCap = len(stdout), len(stderr)
	}

	if interrupted {
		if stderr != "" {
			stderr += "\n"
		}
		// At the END of stderr, which head+tail truncation always keeps.
		stderr += shellTimeoutMessage(rctx.RunStep, params.Timeout, requestedTimeout, timeoutCapped)
	}

	// Apply the caps AND fit the JSON-encoded result into the global output
	// budget, in ONE truncation of each stream. Otherwise the generic
	// tool_wrapper truncation head+tail-cuts the JSON *string*, corrupting the
	// envelope (and appending a misleading "use offset parameter" hint the
	// foreground shell tool doesn't support).
	stdout, stderr = fitShellOutputToBudget(stdout, stderr, stdoutCap, stderrCap, exitCode, outputBudget)

	wasTruncated := len(stdout) < originalStdoutSize || len(stderr) < originalStderrSize

	endTime := s.clock()
	metadata := ShellResponseMetadata{
		StartTime:         startTime.UnixMilli(),
		EndTime:           endTime.UnixMilli(),
		CommandDurationMs: result.DurationMs,
		OutputSize:        len(stdout) + len(stderr),
		Truncated:         wasTruncated,
		OriginalSize:      originalStdoutSize + originalStderrSize,
		Usage:             result.Usage,
		PRURLs:            result.PRURLs,
	}

	output := ShellOutput{
		Stdout:   stdout,
		Stderr:   stderr,
		ExitCode: exitCode,
		Timing:   shellTransportTiming(endTime.Sub(startTime).Milliseconds(), result.DurationMs),
	}
	outputJSON, _ := json.Marshal(output)

	return WithResponseMetadata(NewTextResponse(string(outputJSON)), metadata), nil
}

// countShellLines counts the number of lines in a string
func countShellLines(s string) int {
	if s == "" {
		return 0
	}
	return len(strings.Split(s, "\n"))
}

// truncateOutputWithLimit truncates output, showing head and tail with a summary in between
func truncateOutputWithLimit(content string, limit int) string {
	if len(content) <= limit {
		return content
	}

	halfLength := limit / 2
	start := headBytes(content, halfLength)
	end := tailBytes(content, halfLength)

	truncatedLinesCount := countShellLines(content[len(start) : len(content)-len(end)])
	return fmt.Sprintf("%s\n\n... [%d lines truncated] ...\n\n%s", start, truncatedLinesCount, end)
}

// fitShellOutputToBudget head+tail-truncates the command's stdout and stderr to
// at most stdoutCap and stderrCap bytes, then shrinks them further until the
// JSON-encoded ShellOutput fits within budget bytes.
//
// stdout and stderr must be the command's OUTPUT, not an already-truncated
// copy of it: every truncation here cuts from these strings, so each stream
// carries exactly one marker, and the marker's "[N lines truncated]" counts
// lines of the real output. Truncating twice — capping first, then fitting
// the capped text — left a single marker whose count described only the
// second cut, so a run step's stored output could claim 17 lines were missing
// when thousands were.
//
// The per-stream caps bound stdout and stderr individually, but their sum
// plus the JSON envelope and escaping can still exceed MaxOutputSize — at
// which point tool_wrapper's generic truncation cuts through the JSON string
// and corrupts the envelope. Keeping the encoded result under budget means
// the wrapper leaves it untouched and the model always receives valid JSON.
//
// Encoded length grows monotonically with content length, so scaling content
// down by the overflow ratio converges in a few iterations; the bounded loop
// and 1-byte floor guarantee termination.
func fitShellOutputToBudget(stdout, stderr string, stdoutCap, stderrCap, exitCode, budget int) (string, string) {
	encodedLen := func(o, e string) int {
		b, _ := json.Marshal(ShellOutput{Stdout: o, Stderr: e, ExitCode: exitCode})
		return len(b)
	}
	o := truncateOutputWithLimit(stdout, stdoutCap)
	e := truncateOutputWithLimit(stderr, stderrCap)
	if encodedLen(o, e) <= budget {
		return o, e
	}

	for i := 0; i < 12; i++ {
		enc := encodedLen(o, e)
		if enc <= budget {
			break
		}
		scale := float64(budget) / float64(enc) * 0.9
		newO := max(int(float64(len(o))*scale), 1)
		newE := max(int(float64(len(e))*scale), 1)
		o = truncateOutputWithLimit(stdout, newO)
		e = truncateOutputWithLimit(stderr, newE)
	}
	return o, e
}

// getTailLines returns the last n lines of content
func getTailLines(content string, n int) string {
	if content == "" {
		return content
	}

	// Handle trailing newline properly
	endsWithNewline := strings.HasSuffix(content, "\n")
	lines := strings.Split(content, "\n")

	// If content ends with newline, the split creates an empty string at the end
	if endsWithNewline && len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	if len(lines) <= n {
		return content
	}

	result := strings.Join(lines[len(lines)-n:], "\n")
	if endsWithNewline {
		result += "\n"
	}
	return result
}

// shouldRunInBackground detects if a command should run in the background.
// This is a best-effort heuristic that checks for trailing & not inside quotes.
// Complex shell constructs may not be detected correctly.
func shouldRunInBackground(command string) bool {
	cmd := strings.TrimSpace(command)
	if !strings.HasSuffix(cmd, "&") {
		return false
	}

	// Check if the & is escaped or inside quotes
	// Simple heuristic: count unescaped quotes to see if we're inside a string
	inSingleQuote := false
	inDoubleQuote := false
	escaped := false

	for i := 0; i < len(cmd)-1; i++ { // -1 to exclude the trailing &
		c := cmd[i]

		if escaped {
			escaped = false
			continue
		}

		if c == '\\' {
			escaped = true
			continue
		}

		if c == '\'' && !inDoubleQuote {
			inSingleQuote = !inSingleQuote
		} else if c == '"' && !inSingleQuote {
			inDoubleQuote = !inDoubleQuote
		}
	}

	// If we're inside quotes at the end, the & is part of a string argument
	if inSingleQuote || inDoubleQuote {
		return false
	}

	// Check if the & is escaped (preceded by \)
	if len(cmd) >= 2 && cmd[len(cmd)-2] == '\\' {
		return false
	}

	return true
}

// ChatIDEnv names the chat a shell command runs for. Every command a chat runs
// carries it, so what the command makes can say whose it is: a pull request
// opened from the shell with `gh pr create` gets
// `<!-- reliant-chat: $RELIANT_CHAT_ID -->` in its body from the daemon's gh
// shim (internal/ghshim; github__pr_create adds the marker itself), and
// automations that react to the pull request later (control-plane's pr-fix)
// hand their news to that chat before starting anyone else.
const ChatIDEnv = "RELIANT_CHAT_ID"

// ProjectIDEnv names the Reliant project a chat's shell command runs in: the
// chat's project id, beside RELIANT_FORGE_ORG, the org forge acts in. forge
// records it as the source of a release cut, deploy attempt or release record
// made from the chat, so the app links back to the code it came from
// (control-plane docs/design/unified-shell-and-projects.md §8.1). Nothing
// requires it: a command run anywhere else has none.
const ProjectIDEnv = "RELIANT_PROJECT_ID"

// ThreadIDEnv names the thread a shell command runs for: the chat's own
// thread, or the sub-agent's when a spawned agent runs it. Every sub-agent
// shares its chat's ChatIDEnv, so this is what tells them apart: control-plane's
// scripts/pr-open.sh counts its open-PR cap per thread with it, instead of
// charging every sub-agent of a chat against one shared cap. Nothing requires
// it: a command run anywhere else has none.
const ThreadIDEnv = "RELIANT_THREAD_ID"

// chatProjectID is the id of the project tc's chat runs in, or "".
func chatProjectID(tc *rctx.ToolContext) string {
	if tc == nil || tc.Project == nil {
		return ""
	}
	return tc.Project.ID
}

// withChatEnv is the request env with ChatIDEnv set to chatID,
// ProjectIDEnv to projectID and ThreadIDEnv to threadID, each unless empty or
// set by the caller. own is never modified.
func withChatEnv(own map[string]string, chatID, projectID, threadID string) map[string]string {
	add := map[string]string{}
	if _, set := own[ChatIDEnv]; chatID != "" && !set {
		add[ChatIDEnv] = chatID
	}
	if _, set := own[ProjectIDEnv]; projectID != "" && !set {
		add[ProjectIDEnv] = projectID
	}
	if _, set := own[ThreadIDEnv]; threadID != "" && !set {
		add[ThreadIDEnv] = threadID
	}
	if len(add) == 0 {
		return own
	}
	env := make(map[string]string, len(own)+len(add))
	for k, v := range own {
		env[k] = v
	}
	for k, v := range add {
		env[k] = v
	}
	return env
}

// neutralCredentialEnv is a request env for a credentials-none command: the
// caller's own variables, minus any that would carry a credential, then the
// neutral assignments.
func neutralCredentialEnv(own map[string]string) map[string]string {
	return daemonpolicy.NeutralizeEnv(own)
}
