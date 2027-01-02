package daemon

import (
	"time"

	"github.com/reliant-labs/reliant/internal/commandusage"
	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/secretexec"
)

// ---------------------------------------------------------------------------
// FileSystem types
// ---------------------------------------------------------------------------

// ReadFileOpts controls partial file reads.
type ReadFileOpts struct {
	// Offset is the starting line (0-based). Lines before this are skipped.
	Offset int `json:"offset,omitempty"`
	// Limit is the maximum number of lines to return. 0 means no limit.
	Limit int `json:"limit,omitempty"`
}

// FileContent is the result of reading a file.
type FileContent struct {
	// Content is the file text (or the requested slice of it).
	Content string `json:"content"`
	// TotalLines is the total number of lines in the file.
	TotalLines int `json:"total_lines"`
	// Truncated is true if the output was limited by Offset/Limit.
	Truncated bool `json:"truncated"`
	// Size is the file size in bytes.
	Size int64 `json:"size"`
}

// WriteResult is the result of writing a file.
type WriteResult struct {
	// OldContent is the previous file content, for diff generation.
	// Empty if the file was newly created.
	OldContent string `json:"old_content,omitempty"`
	// Created is true if the file did not exist before this write.
	Created bool `json:"created"`
	// ModTime is the new modification time after the write.
	ModTime time.Time `json:"mod_time"`
	// BytesWritten is the number of bytes written.
	BytesWritten int `json:"bytes_written"`
}

// PatchEdit describes a single find-and-replace edit within a file.
type PatchEdit struct {
	// OldString is the text to find. Must match exactly (including whitespace).
	OldString string `json:"old_string"`
	// NewString is the replacement text.
	NewString string `json:"new_string"`
	// ReplaceAll replaces all occurrences if true; otherwise only the first match.
	ReplaceAll bool `json:"replace_all,omitempty"`
}

// PatchResult is the result of applying edits to a file.
type PatchResult struct {
	// NewContent is the full file content after all successful edits.
	NewContent string `json:"new_content"`
	// Applied lists the edits that were successfully applied.
	Applied []PatchApplied `json:"applied"`
	// Failed lists the edits that could not be applied.
	Failed []PatchFailed `json:"failed,omitempty"`
}

// PatchApplied describes a successfully applied edit.
type PatchApplied struct {
	// Index is the 0-based index of the edit in the original edits slice.
	Index int `json:"index"`
	// Replaced is the number of replacements made (>1 when ReplaceAll is true).
	Replaced int `json:"replaced"`
}

// PatchFailed describes an edit that could not be applied.
type PatchFailed struct {
	// Index is the 0-based index of the edit in the original edits slice.
	Index int `json:"index"`
	// Reason describes why the edit failed (e.g., "old_string not found").
	Reason string `json:"reason"`
}

// FileStat holds metadata about a file or directory.
type FileStat struct {
	// Exists is false if the path does not exist.
	Exists bool `json:"exists"`
	// Size is the file size in bytes (0 for directories).
	Size int64 `json:"size"`
	// ModTime is the last modification time.
	ModTime time.Time `json:"mod_time"`
	// IsDir is true if the path is a directory.
	IsDir bool `json:"is_dir"`
	// Mode is the file permission string (e.g., "-rw-r--r--").
	Mode string `json:"mode"`
}

// DirEntry represents a single entry in a directory listing.
type DirEntry struct {
	// Name is the entry name (not the full path).
	Name string `json:"name"`
	// IsDir is true if the entry is a directory.
	IsDir bool `json:"is_dir"`
	// Size is the file size in bytes.
	Size int64 `json:"size"`
}

// GlobOpts controls glob file search behavior.
type GlobOpts struct {
	// BaseDir restricts the search to a subtree.
	BaseDir string `json:"base_dir,omitempty"`
	// IncludeIgnored includes commonly ignored directories (node_modules, .git, etc.).
	IncludeIgnored bool `json:"include_ignored,omitempty"`
	// MaxResults limits the number of returned paths. 0 means no limit.
	MaxResults int `json:"max_results,omitempty"`
}

// GlobResult is the result of a glob file search.
type GlobResult struct {
	// Files is the list of matching file paths.
	Files []string `json:"files"`
	// Truncated is true if MaxResults was hit.
	Truncated bool `json:"truncated"`
}

// SearchOpts controls file content search behavior.
type SearchOpts struct {
	// BaseDir restricts the search to a subtree.
	BaseDir string `json:"base_dir,omitempty"`
	// FileGlob filters which files to search (e.g., "*.go").
	FileGlob string `json:"file_glob,omitempty"`
	// FileType filters by file type (e.g., "go", "ts"). Maps to ripgrep --type.
	FileType string `json:"file_type,omitempty"`
	// ContextBefore includes N lines before each match.
	ContextBefore int `json:"context_before,omitempty"`
	// ContextAfter includes N lines after each match.
	ContextAfter int `json:"context_after,omitempty"`
	// CaseInsensitive enables case-insensitive matching.
	CaseInsensitive bool `json:"case_insensitive,omitempty"`
	// FixedStrings treats the pattern as a literal string, not a regex.
	FixedStrings bool `json:"fixed_strings,omitempty"`
	// WordBoundary matches whole words only.
	WordBoundary bool `json:"word_boundary,omitempty"`
	// Multiline enables multiline mode where . matches newlines.
	Multiline bool `json:"multiline,omitempty"`
	// IncludeIgnored includes commonly ignored directories (node_modules, .git, etc.).
	IncludeIgnored bool `json:"include_ignored,omitempty"`
	// MaxResults limits the number of returned matches. 0 means no limit.
	MaxResults int `json:"max_results,omitempty"`
	// OutputMode controls what is returned: "content", "files_with_matches", or "count".
	OutputMode string `json:"output_mode,omitempty"`
}

// SearchResult is the result of a file content search.
type SearchResult struct {
	// Matches contains the search hits.
	Matches []SearchMatch `json:"matches"`
	// Truncated is true if MaxResults was hit.
	Truncated bool `json:"truncated"`
}

// SearchMatch is a single search hit.
type SearchMatch struct {
	// File is the path to the matching file.
	File string `json:"file"`
	// Line is the 1-based line number of the match (0 in files_with_matches mode).
	Line int `json:"line,omitempty"`
	// Content is the matching line text (empty in files_with_matches mode).
	Content string `json:"content,omitempty"`
	// MatchCount is the number of matches in this file (used in count mode).
	MatchCount int `json:"match_count,omitempty"`
}

// FindReplaceOpts controls find-and-replace behavior.
type FindReplaceOpts struct {
	// BaseDir restricts the operation to a subtree.
	BaseDir string `json:"base_dir,omitempty"`
	// FileGlob filters which files to operate on (e.g., "**/*.go").
	FileGlob string `json:"file_glob,omitempty"`
	// UseRegex treats the find pattern as a regex with capture group support.
	UseRegex bool `json:"use_regex,omitempty"`
	// IgnoreCase enables case-insensitive matching.
	IgnoreCase bool `json:"ignore_case,omitempty"`
	// Preview returns diffs without modifying any files.
	Preview bool `json:"preview,omitempty"`
}

// FindReplaceResult is the result of a find-and-replace operation.
type FindReplaceResult struct {
	// FilesChanged is the number of files that were modified (or would be in preview).
	FilesChanged int `json:"files_changed"`
	// Changes lists per-file details.
	Changes []FindReplaceChange `json:"changes"`
}

// FindReplaceChange describes the replacements made in a single file.
type FindReplaceChange struct {
	// File is the path to the changed file.
	File string `json:"file"`
	// Replacements is the number of replacements made in this file.
	Replacements int `json:"replacements"`
	// Diff is a unified diff preview (populated only in preview mode).
	Diff string `json:"diff,omitempty"`
}

// ---------------------------------------------------------------------------
// Executor types
// ---------------------------------------------------------------------------

// WritableScopeBoundShell is RunCommandRequest.WritableCheckoutsScope for
// writable checkouts a workflow bound on an agent's shell tool.
const WritableScopeBoundShell = "bound_shell"

// RunCommandRequest describes a command to execute.
type RunCommandRequest struct {
	// Command is the shell command to run (passed to bash -c).
	Command string `json:"command"`
	// Argv, when non-empty, runs the command directly with NO shell:
	// Argv[0] is the binary and the rest are its arguments, passed as
	// separate exec arguments rather than parsed from a string.
	//
	// This exists so a confined caller's command allowlist can be a real
	// boundary. With `bash -c`, the allowlist can only inspect a string the
	// shell will then reinterpret — quoting, expansion, and inherited
	// environment all reopen what the check tried to close. With argv there is
	// no interpreter between the check and execve, so the binary that runs is
	// the binary that was approved.
	//
	// Command is ignored when Argv is set.
	Argv []string `json:"argv,omitempty"`
	// WorkingDir is the working directory for the command. Defaults to daemon cwd.
	WorkingDir string `json:"working_dir,omitempty"`
	// Env is additional environment variables to set for the command.
	Env map[string]string `json:"env,omitempty"`
	// TimeoutMs is the maximum execution time in milliseconds. 0 means default timeout.
	TimeoutMs int `json:"timeout_ms,omitempty"`
	// Credentials is "none" to run the command with no GitHub, git, ssh or
	// cloud credentials (daemonpolicy.CredentialsNone), or "" for the daemon's
	// own environment. It is a seatbelt for what Reliant hands out, not a
	// sandbox: the daemon user's files stay readable.
	Credentials string `json:"credentials,omitempty"`
	// NoNetwork runs a credentials-none command with no network but its own
	// loopback (daemonpolicy.NetworkNone). Only an in-process client can: the
	// daemon wire does not carry it, and RemoteClient refuses it.
	NoNetwork bool `json:"-"`
	// OwnFiles runs a credentials-none command that sees only its own files
	// (daemonpolicy.FilesOwn), nil for one that sees the user's. Only an
	// in-process client can, as with NoNetwork.
	OwnFiles *credsandbox.OwnFiles `json:"-"`
	// WritableCheckouts are the shared project checkouts, or directories
	// inside one, that a credentials-none command may write, and the
	// hand-off directories inside the user's cache directory it writes for
	// real. Such a command otherwise sees every project checkout but its own
	// read-only, and writes the cache directories privately
	// (internal/credsandbox). Relative paths are relative to WorkingDir. A
	// daemon older than the field ignores it, and leaves every checkout
	// writable as it always did.
	WritableCheckouts []string `json:"writable_checkouts,omitempty"`
	// WritableCheckoutsScope says who declared WritableCheckouts: "" a
	// workflow run node, WritableScopeBoundShell a workflow binding of an
	// agent's shell (whose commands a model writes), which may name only
	// hand-off directories in the cache directory. A daemon older than the
	// field ignores it with WritableCheckouts.
	WritableCheckoutsScope string `json:"writable_checkouts_scope,omitempty"`
	// Heavy declares the command heavy — a whole-module build, a test suite,
	// codegen — whatever its words are, so it queues for one of the machine's
	// heavy slots like the commands the daemon recognizes by itself (see
	// internal/heavyjob). There is no way to declare a command light.
	Heavy bool `json:"heavy,omitempty"`
	// WorktreeID tags a background process with the workspace it was started
	// for (a package command from the Commands panel), so exec.bg_list can
	// report it and the workspace's process list can find it. Empty for an
	// agent's own background commands.
	WorktreeID string `json:"worktree_id,omitempty"`
	// PackageCommand marks a process the Commands panel starts, so exec.bg_list
	// reports it as a package command whether or not it names a workspace
	// (a path-only RunCommand has none). An agent's commands never set it.
	PackageCommand bool `json:"package_command,omitempty"`
	// ChatID is the agent (chat or sub-agent thread) whose tool call runs the
	// command. The daemon attributes the command's processes to it, so a
	// machine near its process limit can say whose they are
	// (internal/procguard). Informational only: it grants nothing.
	ChatID string `json:"chat_id,omitempty"`
	// ThreadID is the thread of ChatID whose tool call runs the command,
	// recorded on a background process so a reap can name it.
	ThreadID string `json:"thread_id,omitempty"`
	// KeepAlive exempts a background process from the idle reaper, which
	// otherwise stops it once it has been idle for the reaper's window and
	// its chat has no run in progress (shell.ReaperConfig). For an
	// intentional long-lived server.
	KeepAlive bool `json:"keep_alive,omitempty"`
	// CPUWeight is the cpu.weight of the cgroup the daemon starts the command
	// in: the one the run it belongs to declared (its root workflow's
	// placement.cpu_weight). Built by the server from the run, never from
	// tool input. 0 keeps the kernel's 100; a daemon older than the field
	// ignores it, and an older server never sends it.
	CPUWeight int `json:"cpu_weight,omitempty"`
	// CPUTier is the CPU tier of the run the command belongs to
	// (internal/cputier): on a machine with tiers (daemon setting
	// cpu_tiers) its cgroup goes under the tier's, or under "default" when
	// the machine does not configure the tier. Built by the server from
	// the run, never from tool input. "" is "default"; a daemon older than
	// the field ignores it, and an older server never sends it.
	CPUTier string `json:"cpu_tier,omitempty"`
	// SecretEnv are stored secrets for this one approved command, each value
	// sealed to the ephemeral key the daemon made for it (exec.prepare). The
	// daemon refuses it unless Argv is set, never runs it in the background,
	// and appends the opened values to the environment after credentials are
	// stripped, masking them in the output. A daemon older than the field
	// would ignore it and run the command without its secrets, so the server
	// sends it only to a daemon advertising secretexec.Capability.
	SecretEnv *secretexec.SealedSecretEnv `json:"secret_env,omitempty"`
}

// CommandResult is the result of a synchronous command execution.
type CommandResult struct {
	// ExitCode is the process exit code.
	ExitCode int `json:"exit_code"`
	// Stdout is the standard output.
	Stdout string `json:"stdout"`
	// Stderr is the standard error output.
	Stderr string `json:"stderr"`
	// Combined is the interleaved stdout+stderr in chronological order.
	Combined string `json:"combined"`
	// DurationMs is the wall-clock execution time in milliseconds.
	DurationMs int64 `json:"duration_ms"`
	// TimedOut is true if the command exceeded TimeoutMs.
	TimedOut bool `json:"timed_out"`
	// OOMKilled is true when the command's death was attributed to the kernel
	// OOM killer (SIGKILL-shaped exit plus an oom_kill recorded in the
	// workspace cgroup during the command's lifetime). The actionable
	// explanation is appended to Stderr/Combined so all consumers surface it.
	OOMKilled bool `json:"oom_killed,omitempty"`
	// OutputIncomplete is true when the command finished but a process it
	// spawned outlived it holding the output pipe open, so collection stopped
	// at ExecWaitDelay instead of at EOF. Stdout/Stderr are complete up to that
	// point and ExitCode is the command's own. The explanation is appended to
	// Stderr/Combined so all consumers surface it.
	OutputIncomplete bool `json:"output_incomplete,omitempty"`
	// Backgrounded is true when the user detached this command mid-run into a
	// background process. ExitCode is 0 and Stdout describes the handoff — the
	// command is still running and its real output is read via shell_output.
	Backgrounded bool `json:"backgrounded,omitempty"`
	// ProcessID identifies the background process a detached command became,
	// for shell_output / shell_kill and for the durable tool_calls row.
	ProcessID string `json:"process_id,omitempty"`
	// Usage is the CPU time, memory and disk writes of a finished command;
	// nil when it did not run or was backgrounded, and from an older daemon.
	Usage *commandusage.Usage `json:"usage,omitempty"`
	// PRURLs are the pull requests the command opened with `gh pr create`,
	// as the machine's gh shim reports them (internal/ghshim): a claim, not
	// proof. Absent from an older daemon; a backgrounded command's come with
	// its end (ProcessStatusInfo.PRURLs).
	PRURLs []string `json:"pr_urls,omitempty"`
}

// OutputOpts controls how background process output is retrieved.
// Tail mode and regex mode are mutually exclusive.
type OutputOpts struct {
	// Offset is the byte offset to start reading from.
	Offset int `json:"offset,omitempty"`
	// Limit is the maximum number of bytes to return.
	Limit int `json:"limit,omitempty"`
	// TailLines returns only the last N lines. Cannot be combined with Regex.
	TailLines int `json:"tail_lines,omitempty"`
	// Regex filters output to lines matching this pattern. Cannot be combined with TailLines.
	Regex string `json:"regex,omitempty"`
	// Lines asks for the whole output as ProcessOutput.Lines, each line with
	// the stream it came from, instead of Output. Offset, Limit, TailLines and
	// Regex do not apply. The Commands panel colours stderr.
	Lines bool `json:"lines,omitempty"`
}

// ProcessOutputLine is one line of a background process's output.
type ProcessOutputLine struct {
	// Stream is "stdout" or "stderr".
	Stream string `json:"stream"`
	Text   string `json:"text"`
}

// ProcessOutput is a slice of output from a background process.
type ProcessOutput struct {
	// Output is the requested output text.
	Output string `json:"output"`
	// HasMore is true if more output is available beyond this slice.
	HasMore bool `json:"has_more"`
	// NextOffset is the byte offset to use for the next read.
	NextOffset int `json:"next_offset"`
	// TotalBytes is the total output size available.
	TotalBytes int `json:"total_bytes"`
	// Lines is the whole output, line by line, when OutputOpts.Lines asked
	// for it.
	Lines []ProcessOutputLine `json:"lines,omitempty"`
}

// PortInfo describes a network port a background process is listening on.
// Address is the bind address (e.g. "0.0.0.0", "127.0.0.1", "::") and is
// load-bearing for preview: only publicly-bound ports (0.0.0.0/::) are
// reachable through the workspace proxy, so a 127.0.0.1-only dev server is not
// previewable and callers surface nothing for it.
type PortInfo struct {
	// Port is the TCP/UDP port number.
	Port int `json:"port"`
	// Protocol is "tcp" or "udp".
	Protocol string `json:"protocol"`
	// State is the socket state (e.g. "LISTEN").
	State string `json:"state"`
	// Address is the bind address (e.g. "0.0.0.0", "127.0.0.1", "::").
	Address string `json:"address"`
}

// ProcessInfo describes a background process.
type ProcessInfo struct {
	// ID is the unique process identifier.
	ID string `json:"id"`
	// Command is the command that was executed.
	Command string `json:"command"`
	// Status is the process state: "running", "completed", "failed",
	// "killed", "killed_externally", or "stale" (a record restored after a
	// daemon restart that lost the process).
	Status string `json:"status"`
	// ExitCode is the process exit code (nil if still running).
	ExitCode *int `json:"exit_code,omitempty"`
	// StartTime is when the process was started.
	StartTime time.Time `json:"start_time"`
	// EndTime is when the process exited (nil if still running).
	EndTime *time.Time `json:"end_time,omitempty"`
	// Ports are the network ports the process is currently listening on
	// (running processes only). Used to surface a proxied preview URL to the
	// agent for dev servers.
	Ports []PortInfo `json:"ports,omitempty"`
	// DaemonID is the control-plane identity of the daemon this process runs on,
	// stamped by the remote daemon runtime so the orchestrator can build the
	// env-aware proxied preview URL (empty for a fully-local/in-process daemon,
	// whose loopback is already reachable by the user).
	DaemonID string `json:"daemon_id,omitempty"`
	// WorkingDir is the directory the process runs in.
	WorkingDir string `json:"working_dir,omitempty"`
	// WorktreeID is the workspace the process was started for
	// (RunCommandRequest.WorktreeID); empty for an agent's own commands.
	WorktreeID string `json:"worktree_id,omitempty"`
	// PackageCommand is RunCommandRequest.PackageCommand: a Commands-panel
	// process, listed by the panel even with no workspace.
	PackageCommand bool `json:"package_command,omitempty"`
	// ChatID and ThreadID name the agent whose tool call started it; empty
	// for a Commands-panel process.
	ChatID   string `json:"chat_id,omitempty"`
	ThreadID string `json:"thread_id,omitempty"`
	// Credentials is the mode it was started with: "none", or "" for the
	// daemon's own and from an older daemon.
	Credentials string `json:"credentials,omitempty"`
	// KeepAlive is RunCommandRequest.KeepAlive.
	KeepAlive bool `json:"keep_alive,omitempty"`
	// LastActive is when it last wrote output or an agent touched it (read
	// its output, waited on, listed or killed it). Zero from an older daemon.
	LastActive time.Time `json:"last_active,omitzero"`
	// StopsAfter is the earliest the daemon's idle reaper stops a running
	// process if nothing touches it: LastActive plus the idle window, and
	// only once its chat has no run in progress. Nil when the reaper never
	// will; StopExempt then says why ("keep_alive", "not started by a chat",
	// "idle reaping is off").
	StopsAfter *time.Time `json:"stops_after,omitempty"`
	StopExempt string     `json:"stop_exempt,omitempty"`
	// ChatRunning is the server's latest word on whether its chat has a run
	// in progress; nil when the daemon has none recent.
	ChatRunning *bool `json:"chat_running,omitempty"`
}

// ProcessChatState is the server's word on the chat that started one
// background process, carried on exec.bg_status (ProcessStatusRequest.Chats).
// The daemon's idle reaper acts only on a recent one.
type ProcessChatState struct {
	ProcessID string `json:"process_id"`
	// Running: the chat has a run in progress (pending or active).
	Running bool `json:"running,omitempty"`
	// WorkspaceArchived: the chat's (or its thread's) workspace is archived
	// or deleted; the daemon stops the process at once.
	WorkspaceArchived bool `json:"workspace_archived,omitempty"`
}

// TouchProcessesRequest is the payload of exec.bg_touch.
type TouchProcessesRequest struct {
	ProcessIDs []string `json:"process_ids"`

	Scope *daemonpolicy.ProcessScope `json:"process_scope,omitempty"`
}

// ListProcessesRequest is the payload of exec.bg_list.
type ListProcessesRequest struct {
	Scope *daemonpolicy.ProcessScope `json:"process_scope,omitempty"`
}

// ProcessStatusRequest is the payload of exec.bg_status: which background
// processes the caller wants the outcome of.
type ProcessStatusRequest struct {
	ProcessIDs []string `json:"process_ids"`
	// Chats is the server's word on the chat behind each of ProcessIDs: the
	// daemon's idle reaper stops a process only while the server keeps
	// saying its chat has no run in progress. Absent from a caller that
	// does not know; a connector's (grant-scoped) is ignored.
	Chats []ProcessChatState `json:"chats,omitempty"`
}

// ProcessStatusResponse answers exec.bg_status.
//
// It is deliberately NOT exec.bg_list. bg_list scans the OS for every running
// process's listening ports — the reason it once took 15.7s — and a caller
// that only needs "has this process ended?" for a handful of ids must not pay
// that on every reconciliation pass.
type ProcessStatusResponse struct {
	// Processes holds one entry per requested id the daemon is tracking.
	Processes []ProcessStatusInfo `json:"processes"`
	// Unknown lists requested ids the daemon has no record of. A daemon
	// restores the records its predecessor journaled (a process lost in the
	// restart comes back "stale"), but an older daemon, or one whose journal
	// was pruned or unwritable, has forgotten them — and the restart killed
	// them (KillAllRunning on shutdown), so an unknown id is a process that
	// has ended.
	Unknown []string `json:"unknown,omitempty"`
}

// ProcessStatusInfo is one tracked process's lifecycle state.
type ProcessStatusInfo struct {
	ID string `json:"id"`
	// Status is "running", "completed", "failed", "killed",
	// "killed_externally" or "stale" (restored after a restart that lost it).
	Status   string     `json:"status"`
	ExitCode *int       `json:"exit_code,omitempty"`
	EndTime  *time.Time `json:"end_time,omitempty"`
	// Usage is what an ended process used; nil when that is not known, and
	// from an older daemon.
	Usage *commandusage.Usage `json:"usage,omitempty"`
	// PRURLs is CommandResult.PRURLs of an ended process.
	PRURLs []string `json:"pr_urls,omitempty"`
}
