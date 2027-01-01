// Copyright (c) 2025 Reliant Labs
//
// Leaf utility package: the exported surface is concrete helpers over the
// stdlib or the OS, with no collaborator to fake and no second implementation.
// An interface here would have exactly one implementor and one caller shape,
// which is indirection without a seam.
//
//forge:exclude-contract: background process manager for the shell tool; OS process lifecycle owned by the daemon
package shell

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/reliant/internal/cgroupmem"
	"github.com/reliant-labs/reliant/internal/commandusage"
	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/diskwatch"
	"github.com/reliant-labs/reliant/internal/ghshim"
	"github.com/reliant-labs/reliant/internal/heavyjob"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/osutil"
	"github.com/reliant-labs/reliant/internal/proctree"
)

// ErrPersistenceSkipped is returned by OnCreate when the process was intentionally
// not persisted (e.g., no chat or worktree association). This is not a real error;
// it signals that output flushing should be skipped.
var ErrPersistenceSkipped = errors.New("persistence skipped")

// bgMemReader reads the workspace cgroup's memory accounting for OOM-kill
// attribution. Inert (all checks answer false) on hosts without cgroup v2
// memory files — macOS and uncontained local daemons.
var bgMemReader = cgroupmem.NewReader(cgroupmem.DefaultRoot)

// BackgroundWaitDelay bounds how long a background process's output keeps
// draining AFTER the process itself has exited — the cmd.WaitDelay the
// background path shares with exec.run (daemon.ExecWaitDelay, whose comment
// has the full reasoning).
//
// Normally the drain ends at once: the last writer of the output pipe is the
// process, and its exit is EOF. A command that leaves a child running with the
// inherited stdout (`server & exit 0`) holds the pipe open past its own exit;
// without a bound the process would read as running for the child's whole
// lifetime. A variable so tests can shrink it.
var BackgroundWaitDelay = 10 * time.Second

// maxOutputLineBytes caps one line of captured output. A longer run without a
// newline is split into lines of this size rather than buffered without limit.
const maxOutputLineBytes = 64 << 10

// OutputLine represents a single line of output with its source
type OutputLine struct {
	Type string `json:"type"` // "stdout" or "stderr"
	Text string `json:"text"`
}

// OutputLineWithSeq extends OutputLine with a sequence number for streaming
type OutputLineWithSeq struct {
	Type     string `json:"type"`     // "stdout" or "stderr"
	Text     string `json:"text"`     // The line content
	Sequence int64  `json:"sequence"` // Monotonically increasing sequence number
}

// OutputSubscription represents a subscription to process output
type OutputSubscription struct {
	ProcessID    string
	SubscriberID string
	Ch           chan OutputLineWithSeq
	Done         chan struct{} // Closed when process completes
}

// BackgroundProcess represents a background process
type BackgroundProcess struct {
	ID         string     `json:"id"`
	Command    string     `json:"command"`
	Status     string     `json:"status"` // running, completed, failed, killed, killed_externally, stale
	StartTime  time.Time  `json:"start_time"`
	EndTime    *time.Time `json:"end_time,omitempty"`
	ExitCode   *int       `json:"exit_code,omitempty"`
	WorkingDir string     `json:"working_dir"`
	WorktreeID string     `json:"worktree_id,omitempty"` // Worktree this process belongs to
	// PackageCommand marks a process the Commands panel started (a package
	// command), as opposed to an agent's own background command, whether or
	// not it was started for a workspace.
	PackageCommand bool   `json:"package_command,omitempty"`
	SessionID      string `json:"session_id"`
	ChatID         string `json:"chat_id,omitempty"`
	// ThreadID is the agent thread of ChatID whose tool call started it.
	ThreadID string `json:"thread_id,omitempty"`
	// Credentials is the mode it was started with: daemonpolicy.CredentialsNone,
	// or "" for the daemon's own.
	Credentials string `json:"credentials,omitempty"`
	// KeepAlive exempts the process from the idle reaper: an intentional
	// long-lived server (background_reaper.go).
	KeepAlive bool `json:"keep_alive,omitempty"`
	// GrantID records the connector grant that started this process, empty for
	// first-party ones. The registry is process-global and keyed by id alone,
	// so without this a connector holding a guessed id could read the output
	// of — or kill — the user's own build, test run, or dev server.
	GrantID string     `json:"grant_id,omitempty"`
	Ports   []PortInfo `json:"ports,omitempty"` // Currently used ports

	// Internal fields
	cmd            *exec.Cmd
	stdout         *bytes.Buffer
	stderr         *bytes.Buffer
	combinedOutput []OutputLineWithSeq // Interleaved output with sequence numbers
	outputSeq      int64               // Current sequence number for output lines
	outputMu       sync.RWMutex
	cancelFunc     context.CancelFunc
	// survivors are the live members of the command's process group when its
	// leader was reaped: what it left running. Recorded so a later kill can
	// prove the group id is still the command's before signalling it
	// (osutil.GroupMember). Guarded by outputMu.
	survivors []osutil.GroupMember
	// done closes once the process has ended and its journal is complete:
	// all its output, then its status.
	done chan struct{}
	// recording is held while a start still journals the process: its end
	// waits for that, since the journal keeps no output without a record.
	recording sync.WaitGroup
	// oomSnap captures the workspace cgroup's oom_kill counter at spawn so a
	// SIGKILLed process can be attributed to the kernel OOM killer on exit.
	oomSnap cgroupmem.OOMSnapshot
	// tree bounds the command's processes and reaches all of them on a kill
	// (internal/proctree). Nil for a process recovered from the database.
	tree *proctree.Tree
	// usage is what the command used, nil until it ended and for one this
	// image did not wait for. Guarded by outputMu.
	usage *commandusage.Usage
	// prReceipt is where the command reports the pull requests it opens
	// (ghshim.Shim.Command), "" for nowhere; prURLs is what it reported, read
	// when it ended. prURLs is guarded by outputMu.
	prReceipt string
	prURLs    []string
	// stopping is set once this daemon begins stopping the command
	// (KillProcess), before any signal is sent, so its completion knows a
	// signal that ends it was ours and is not to be explained as a stranger's
	// (signalExitNote).
	stopping atomic.Bool
	// survivedKill is set once a stop gave up on the command: it was sent
	// SIGKILL and has not ended.
	survivedKill atomic.Bool
	// stopNote is why this daemon is stopping the command, written into its
	// output when it ends (StopProcess); "" says nothing. Set before
	// stopping, guarded by outputMu.
	stopNote string
	// tooLate is set, before the process is registered, when a handoff has
	// stopped waiting for its start: it is stopped, never handed over
	// (startGate). stopLate is that stop.
	tooLate  atomic.Bool
	stopLate sync.Once

	// activity is when the process last wrote output or an agent touched
	// it. Nil for a process recovered from the database, which the reaper
	// never stops. chat is the server's latest word on the chat that started
	// it, heard at chatAt, guarded by outputMu. See background_reaper.go.
	// chatDeleted is the server's word that the chat was deleted for good. It
	// has no age: a deleted chat does not come back.
	activity    *OutputActivity
	chat        ChatVerdict
	chatAt      time.Time
	chatDeleted bool

	// Output subscribers (for real-time streaming)
	subscribers   map[string]chan OutputLineWithSeq // subscriber ID -> channel
	subscribersMu sync.RWMutex

	// child is a process that can be handed to the next daemon image, with
	// the writers its output goes to; nil when it cannot. identity is its
	// leader's at start, journaled to prove the pid later
	// (background_survive.go).
	child    *hotswap.Child
	crosses  bool // child is set and can be handed over; fixed at start, where child is replaced by a failed exec
	outputs  [2]*outputLineWriter
	identity osutil.ProcessIdentity
	// fileOut and handoff are the output and ownership of a process an older
	// daemon image started, nil and unused for any other
	// (background_legacy.go).
	fileOut *fileOutput
	handoff handoffState
	// flushMu serializes journaling the output; flushedSeq is the last line
	// journaled.
	flushMu    sync.Mutex
	flushedSeq atomic.Int64
}

// GetPID returns the process ID (PID) of the running command, or 0 if not available
func (p *BackgroundProcess) GetPID() int {
	if p.cmd != nil && p.cmd.Process != nil {
		return p.cmd.Process.Pid
	}
	return 0
}

// ProcessEvent represents a background process event
type ProcessEvent struct {
	Type       string     `json:"type"` // "started", "completed", "failed", "killed", "port_changed"
	ProcessID  string     `json:"process_id"`
	ChatID     string     `json:"chat_id,omitempty"`
	SessionID  string     `json:"session_id"`
	WorktreeID string     `json:"worktree_id,omitempty"`
	Command    string     `json:"command"`
	WorkingDir string     `json:"working_dir"`
	Status     string     `json:"status"`
	ExitCode   *int       `json:"exit_code,omitempty"`
	StartTime  time.Time  `json:"start_time"`
	EndTime    *time.Time `json:"end_time,omitempty"`
	Ports      []PortInfo `json:"ports,omitempty"` // Currently listening ports
}

// ProcessEventCallback is a callback function for process events
type ProcessEventCallback func(event ProcessEvent)

// PersistenceCallback is a callback for persisting process state to the database
type PersistenceCallback struct {
	// OnCreate is called when a new process is started
	OnCreate func(process *BackgroundProcess) error
	// OnStatusChange is called when a process status changes (completed, failed, killed)
	OnStatusChange func(processID string, status string, exitCode *int, endTime *time.Time) error
	// OnOutput is called periodically to persist batches of output lines
	OnOutput func(processID string, lines []OutputLineWithSeq) error
	// OnHandOff records a running file-backed process handed to the next
	// daemon image, read on from offsets (stdout, stderr); see
	// background_legacy.go. Nil: no such process is handed off.
	OnHandOff func(processID string, offsets [2]int64) error
}

// BackgroundManager manages background processes
type BackgroundManager struct {
	processes           map[string]*BackgroundProcess
	mu                  sync.RWMutex
	eventCallback       ProcessEventCallback
	callbackMu          sync.RWMutex
	persistenceCallback *PersistenceCallback
	persistenceMu       sync.RWMutex

	// Optional repo for DB-backed operations (e.g., killing recovered processes by PID)
	repo ProcessStore

	// clock is the time a process's activity is stamped with and the idle
	// reaper judges by; nil is time.Now. A field so a test can move it.
	clock func() time.Time
	// idleReap is the idle window the reaper runs with (0: off), read by
	// listings to say when a process would be stopped (background_reaper.go).
	idleReap atomic.Int64
	// reapKick wakes the reaper early: a workspace archived needs no wait.
	reapKick chan struct{}

	// portScan serializes the OS port scans of the listing getters
	// (refreshPortsGated).
	portScan portScanGate

	// handsOver makes the processes started from now on ones a self-update
	// can hand over; adopted are processes taken over from the previous
	// image, not yet resumed. Both guarded by mu (background_survive.go).
	handsOver bool
	adopted   []*BackgroundProcess

	// starts gates new processes while the daemon hands its processes to
	// the next image (startGate, background_survive.go); beforeRegister is
	// a test's hook between a process's spawn and its registration.
	starts         startGate
	beforeRegister func(*BackgroundProcess)

	// killAllMu is held by the KillAllRunning in progress; ending is how many
	// processes it is still stopping.
	killAllMu sync.Mutex
	ending    atomic.Int32
}

// portScanGate is the state of refreshPortsGated: mu is held while a scan
// runs, and lastAll is when the last scan of EVERY process finished (touched
// only with mu held). scan is the OS scan it runs, refreshPortsBatch when nil;
// a per-manager field so a test can count scans without a package global.
type portScanGate struct {
	mu      sync.Mutex
	lastAll time.Time
	scan    func([]*BackgroundProcess)
}

// portScanFreshness is how long a scan of every process answers for the next
// listing. The process monitor scans every 2s, and every exec.bg_list (the
// web's process list, polled) scanned again on top of it, so a busy machine
// ran several `ps -A` + `lsof` pairs at once: on 2026-11-05 a machine at load
// 100 answered exec.bg_list in 2.9s p50 and timed out (5s) 240 times in a day.
// A port list a second old is as good as a new one for showing a dev server.
const portScanFreshness = time.Second

var (
	bgManager     *BackgroundManager
	bgManagerOnce sync.Once
)

// GetBackgroundManager returns the singleton background manager instance
func GetBackgroundManager() *BackgroundManager {
	bgManagerOnce.Do(func() {
		bgManager = &BackgroundManager{
			processes: make(map[string]*BackgroundProcess),
			reapKick:  make(chan struct{}, 1),
		}
		// Note: Process monitor is initialized separately to avoid circular dependencies
	})
	return bgManager
}

// SetEventCallback sets the callback function for process events
// This should be called during app initialization to wire up event publishing
func (m *BackgroundManager) SetEventCallback(callback ProcessEventCallback) {
	m.callbackMu.Lock()
	defer m.callbackMu.Unlock()
	m.eventCallback = callback
}

// SetPersistenceCallback sets the callback for persisting process state
// This should be called during app initialization to wire up database persistence
func (m *BackgroundManager) SetPersistenceCallback(callback *PersistenceCallback) {
	m.persistenceMu.Lock()
	defer m.persistenceMu.Unlock()
	m.persistenceCallback = callback
}

// SetRepository sets the DB repository for operations that need database access.
// This is optional; when unset, DB-backed operations will not be available.
func (m *BackgroundManager) SetRepository(repo ProcessStore) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.repo = repo
}

// persistCreate calls the persistence callback to save a new process.
// Returns true if the row was actually created in the database.
func (m *BackgroundManager) persistCreate(process *BackgroundProcess) bool {
	m.persistenceMu.RLock()
	callback := m.persistenceCallback
	m.persistenceMu.RUnlock()

	if callback != nil && callback.OnCreate != nil {
		if err := callback.OnCreate(process); err != nil {
			if errors.Is(err, ErrPersistenceSkipped) {
				logging.Debug("Process persistence skipped",
					"id", process.ID)
			} else {
				logging.Error("Failed to persist process creation",
					"id", process.ID,
					"error", err)
			}
			return false
		}
		return true
	}
	return false
}

// persistStatusChange calls the persistence callback to update process status
func (m *BackgroundManager) persistStatusChange(processID string, status string, exitCode *int, endTime *time.Time) {
	m.persistenceMu.RLock()
	callback := m.persistenceCallback
	m.persistenceMu.RUnlock()

	if callback != nil && callback.OnStatusChange != nil {
		if err := callback.OnStatusChange(processID, status, exitCode, endTime); err != nil {
			logging.Error("Failed to persist process status change",
				"id", processID,
				"status", status,
				"error", err)
		}
	}
}

// flushOutput periodically persists new output lines while the process runs.
// What is left when it ends, handleProcessCompletion persists.
func (m *BackgroundManager) flushOutput(process *BackgroundProcess) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			m.flushProcessOutput(process)
		case <-process.done:
			return
		}
	}
}

// flushNewOutputLines persists any output lines with sequence > lastFlushedSeq.
// Returns the new lastFlushedSeq value.
func (m *BackgroundManager) flushNewOutputLines(process *BackgroundProcess, lastFlushedSeq int64) int64 {
	m.persistenceMu.RLock()
	callback := m.persistenceCallback
	m.persistenceMu.RUnlock()

	if callback == nil || callback.OnOutput == nil {
		return lastFlushedSeq
	}

	process.outputMu.RLock()
	var newLines []OutputLineWithSeq
	for _, line := range process.combinedOutput {
		if line.Sequence > lastFlushedSeq {
			newLines = append(newLines, line)
		}
	}
	currentSeq := process.outputSeq
	process.outputMu.RUnlock()

	if len(newLines) > 0 {
		if err := callback.OnOutput(process.ID, newLines); err != nil {
			logging.Warn("[BackgroundManager] Failed to persist output", "processID", process.ID, "error", err)
			return lastFlushedSeq // Don't advance on error — retry next tick
		}
		return currentSeq
	}
	return lastFlushedSeq
}

// emitEvent sends a process event to the registered callback
func (m *BackgroundManager) emitEvent(event ProcessEvent) {
	m.callbackMu.RLock()
	callback := m.eventCallback
	m.callbackMu.RUnlock()

	if callback != nil {
		// Run callback in goroutine to avoid blocking
		go callback(event)
	}
}

// StartProcessOptions contains options for starting a background process
type StartProcessOptions struct {
	Command    string
	WorkingDir string
	WorktreeID string
	SessionID  string
	ChatID     string
	// AgentID is the agent whose tool call started the command, for
	// attributing its processes only (internal/procguard). Unlike ChatID it
	// scopes nothing.
	AgentID string
	// GrantID scopes the process to a connector grant. Empty for first-party
	// callers; see BackgroundProcess.GrantID.
	GrantID string
	Env     map[string]string
	// Credentials is daemonpolicy.CredentialsNone to start the process with no
	// GitHub, git, ssh or cloud credentials.
	Credentials string
	// NoNetwork gives a credentials-none process no network but its own
	// loopback (daemonpolicy.NetworkNone).
	NoNetwork bool
	// Writable is what a credentials-none process declared it writes
	// (daemon.RunCommandRequest.SandboxWritable).
	Writable credsandbox.Writable
	// Argv, when set, runs the command with no shell (see
	// daemon.RunCommandRequest.Argv). Command is used for display only.
	Argv []string
	// HeavyGate queues a heavy command behind the machine's heavy slots:
	// the process starts at once, prints that it is waiting, and runs its
	// command when a slot frees. On a nearly full disk it refuses the
	// command instead, and StartProcess returns the reason. Nil does neither.
	HeavyGate *heavyjob.Gate
	// Heavy declares the command heavy whatever its words are (see
	// daemon.RunCommandRequest.Heavy).
	Heavy bool
	// PackageCommand marks a Commands-panel process (see
	// BackgroundProcess.PackageCommand).
	PackageCommand bool
	// ThreadID and KeepAlive: see BackgroundProcess.
	ThreadID  string
	KeepAlive bool
	// CPUWeight is the cpu.weight of the process's cgroup: its run's
	// (daemon.RunCommandRequest.CPUWeight); 0 keeps the default.
	CPUWeight int
	// CPUTier is the CPU tier its cgroup goes under: its run's
	// (daemon.RunCommandRequest.CPUTier); "" is the machine's default.
	CPUTier string
}

// StartProcess starts a new background process with the given options
func (m *BackgroundManager) StartProcess(ctx context.Context, opts StartProcessOptions) (*BackgroundProcess, error) {
	// Name a bad working directory before spawning. Go does the chdir in the
	// forked child, so the kernel's ENOENT comes back as
	// "fork/exec /bin/bash: no such file or directory" — blaming the shell for
	// a directory that is gone.
	if err := osutil.ValidateWorkingDir(opts.WorkingDir); err != nil {
		return nil, err
	}
	// Refused while the daemon hands its processes to its next image, and
	// counted until registered, so a handoff never misses one.
	if !m.starts.admit() {
		return nil, ErrRestartingForUpdate
	}
	defer m.starts.done()

	processID := uuid.New().String()

	// Create command with context for cancellation
	cmdCtx, cancel := context.WithCancel(context.Background())
	// Argv runs the program directly with no shell, so a caller confined to an
	// allowlist gets the same guarantee here as for a synchronous command.
	// Without it, use the platform shell (bash on Unix, PowerShell on Windows).
	var cmd *exec.Cmd
	if len(opts.Argv) > 0 {
		cmd = exec.CommandContext(cmdCtx, opts.Argv[0], opts.Argv[1:]...)
	} else {
		cmd = createShellCommand(cmdCtx, opts.Command)
	}
	cmd.Dir = opts.WorkingDir

	// Set up environment variables.
	// RELIANT_SPAWNED=1 allows scripts to detect they're running from Reliant.
	//
	// ChildEnv returns the daemon's full environment for a first-party caller
	// and an allowlisted subset for a confined one, so a connector's
	// background job cannot read the user's git token out of its own
	// environment. See internal/daemonpolicy/env.go.
	env := map[string]string{
		"GIT_EDITOR":      "true",
		"RELIANT_SPAWNED": "1",
	}
	for key, value := range opts.Env {
		env[key] = value
	}
	cmd.Env = daemonpolicy.ChildEnv(ctx, env, opts.Credentials)
	// A chat's command finds the gh shim first on PATH, and reports the pull
	// requests it opens with it (internal/ghshim).
	var prReceipt string
	cmd.Env, prReceipt = ghshim.Default().Command(cmd.Env)
	job := heavyjob.Job{Command: opts.Command, Argv: opts.Argv, Declared: opts.Heavy, Background: true}
	var laneNote string
	cmd.Env, laneNote = opts.HeavyGate.HoldLane(cmd.Env, job)
	if _, err := opts.HeavyGate.Prepare(cmd, job); err != nil {
		// Refused (a nearly full disk): it never starts, and says why.
		cancel()
		return nil, err
	}
	// credentials: none runs where the daemon's credential files are absent; see
	// credsandbox. Outside the heavy-slot rewrite above, so the slot wrapper
	// runs inside it.
	wrap := credsandbox.Wrap
	if opts.NoNetwork {
		wrap = credsandbox.WrapNoNetwork
	}
	if refusal := wrap(cmd, opts.Credentials, opts.Writable); refusal != "" {
		cancel()
		return nil, errors.New(refusal)
	}
	// A return before Start must not keep the sandbox's descriptors open.
	defer credsandbox.Release(cmd)

	// Create buffers for output
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}

	process := &BackgroundProcess{
		ID:             processID,
		Command:        opts.Command,
		Status:         "running",
		StartTime:      time.Now(),
		WorkingDir:     opts.WorkingDir,
		WorktreeID:     opts.WorktreeID,
		PackageCommand: opts.PackageCommand,
		SessionID:      opts.SessionID,
		ChatID:         opts.ChatID,
		ThreadID:       opts.ThreadID,
		Credentials:    opts.Credentials,
		KeepAlive:      opts.KeepAlive,
		GrantID:        opts.GrantID,
		prReceipt:      prReceipt,
		activity:       NewOutputActivity(m.now),
		cmd:            cmd,
		stdout:         stdout,
		stderr:         stderr,
		combinedOutput: make([]OutputLineWithSeq, 0),
		outputSeq:      0,
		cancelFunc:     cancel,
		done:           make(chan struct{}),
		subscribers:    make(map[string]chan OutputLineWithSeq),
	}

	process.oomSnap = bgMemReader.SnapshotOOMKills()

	// Output is captured by writers that os/exec feeds from its own copying
	// goroutines, NOT by reading cmd.StdoutPipe(). Wait closes a StdoutPipe as
	// soon as the process exits, so a reader still behind lost the rest of the
	// output — all of it, for a command as quick as `env`. With writers, Wait
	// itself returns only once the output has drained (to EOF, or for
	// BackgroundWaitDelay after the exit), so completion is never reported
	// ahead of the output it completes. Or, where the process is to survive
	// a self-update, pipes hotswap.Child reads (background_survive.go).
	pipes := m.attachOutput(process, cmd)
	if laneNote != "" {
		_, _ = process.outputs[1].Write([]byte(laneNote))
	}

	// Its own process group, so a kill reaches every child (e.g. npm run dev),
	// and — where the machine allows — its own cgroup with a process limit,
	// so a runaway command fails alone (internal/proctree). Last before
	// Start: everything above may still rewrite what cmd execs.
	process.tree = proctree.Default().Prepare(cmd, proctree.Owner{
		ChatID: cmp.Or(opts.AgentID, opts.ChatID), Command: opts.Command,
		CPUWeight: opts.CPUWeight,
		CPUTier:   opts.CPUTier,
	})

	// Start the command. The child holds its own copies of the sandbox's
	// descriptors once Start returns.
	err := process.tree.Start(cmdCtx, cmd)
	credsandbox.Release(cmd)
	if err != nil {
		if pipes != nil {
			pipes.Close()
		}
		cancel()
		return nil, fmt.Errorf("failed to start command: %w", err)
	}
	process.recording.Add(1)
	defer process.recording.Done()
	// Journaled with the pid, so a later daemon can tell this process from a
	// later holder of its pid (background_survive.go).
	process.identity, _ = osutil.IdentifyProcess(cmd.Process.Pid)
	if m.starts.started(process); process.tooLate.Load() {
		_ = process.stopTooLate() // said below
	}

	// Steer the kernel OOM killer toward the workload (and its descendants,
	// which inherit the score) rather than the daemon. No-op outside Linux;
	// best-effort everywhere.
	if cmd.Process != nil {
		if err := osutil.AdjustChildOOMScore(cmd.Process.Pid); err != nil {
			logging.DebugContext(ctx, "Failed to adjust background process oom_score_adj", "pid", cmd.Process.Pid, "error", err)
		}
		// Yield to the daemon, the UI and Docker when the machine is saturated.
		if err := osutil.LowerChildPriority(cmd.Process.Pid); err != nil {
			logging.DebugContext(ctx, "Failed to lower background process priority", "pid", cmd.Process.Pid, "error", err)
		}
		if err := osutil.LowerChildIOPriority(cmd.Process.Pid); err != nil {
			logging.DebugContext(ctx, "Failed to lower background process I/O priority", "pid", cmd.Process.Pid, "error", err)
		}
	}

	// Start goroutine to wait for process completion
	if pipes != nil {
		process.crosses, process.child = hotswap.CanHandOver(cmd.Process.Pid), pipes.Watch(cmd, process.outputs[0], process.outputs[1], BackgroundWaitDelay)
		go m.waitForProcess(process, process.child.Wait)
	} else {
		go m.waitForProcess(process, cmd.Wait)
	}

	if m.beforeRegister != nil {
		m.beforeRegister(process)
	}
	// Store process in map
	m.mu.Lock()
	m.processes[processID] = process
	m.mu.Unlock()
	m.starts.registered(process)

	logging.DebugContext(ctx, "Started background process",
		"id", processID,
		"workingDir", opts.WorkingDir,
		"worktreeID", opts.WorktreeID,
		"sessionID", opts.SessionID)

	// Persist to database — only flush output if the row was actually created,
	// otherwise the FK constraint on background_process_output will fail.
	persisted := m.persistCreate(process)
	if persisted {
		m.persistenceMu.RLock()
		hasOutputCallback := m.persistenceCallback != nil && m.persistenceCallback.OnOutput != nil
		m.persistenceMu.RUnlock()
		if hasOutputCallback {
			go m.flushOutput(process)
		}
	}

	// Emit process started event
	// Note: Ports may not be available immediately after process start
	m.emitEvent(ProcessEvent{
		Type:       "started",
		ProcessID:  processID,
		ChatID:     opts.ChatID,
		SessionID:  opts.SessionID,
		WorktreeID: opts.WorktreeID,
		Command:    opts.Command,
		WorkingDir: opts.WorkingDir,
		Status:     "running",
		StartTime:  process.StartTime,
		Ports:      process.Ports,
	})

	// The caller must not take it for a command that runs.
	if process.tooLate.Load() {
		if err := process.stopTooLate(); err != nil {
			return nil, err
		}
	}
	return process, nil
}

// outputLineWriter splits one output stream of a background process into
// lines, appending each to the process's buffer and combined output and
// broadcasting it to subscribers. os/exec calls Write from a single copying
// goroutine per stream, so partial needs no lock of its own.
type outputLineWriter struct {
	process    *BackgroundProcess
	buffer     *bytes.Buffer
	outputType string
	partial    []byte // the current line, not yet terminated by a newline
}

func (w *outputLineWriter) Write(p []byte) (int, error) {
	written := len(p)
	// Output is activity, whole line or not: a process printing progress
	// dots without a newline is as alive as one printing log lines.
	if written > 0 {
		w.process.activity.Touch()
	}
	for len(p) > 0 {
		newline := bytes.IndexByte(p, '\n')
		if newline < 0 {
			w.partial = append(w.partial, p...)
			for len(w.partial) >= maxOutputLineBytes {
				w.emit(w.partial[:maxOutputLineBytes])
				w.partial = append(w.partial[:0], w.partial[maxOutputLineBytes:]...)
			}
			break
		}
		w.partial = append(w.partial, p[:newline]...)
		w.emit(w.partial)
		w.partial = w.partial[:0]
		p = p[newline+1:]
	}
	return written, nil
}

// flush emits a final line the stream did not terminate with a newline. Call
// it only once os/exec has stopped writing, i.e. after cmd.Wait returns.
func (w *outputLineWriter) flush() {
	if len(w.partial) > 0 {
		w.emit(w.partial)
		w.partial = w.partial[:0]
	}
}

func (w *outputLineWriter) emit(raw []byte) {
	// Same line shape bufio.ScanLines produced: no trailing carriage return.
	line := string(bytes.TrimSuffix(raw, []byte{'\r'}))
	process := w.process

	process.outputMu.Lock()
	w.buffer.WriteString(line)
	w.buffer.WriteByte('\n')
	process.outputSeq++
	outputLine := OutputLineWithSeq{
		Type:     w.outputType,
		Text:     line,
		Sequence: process.outputSeq,
	}
	process.combinedOutput = append(process.combinedOutput, outputLine)
	process.outputMu.Unlock()

	// Broadcast to subscribers (non-blocking)
	process.subscribersMu.RLock()
	for _, ch := range process.subscribers {
		select {
		case ch <- outputLine:
			// Sent successfully
		default:
			// Channel full, subscriber too slow - skip this line for them
			// They can still see it via GetCombinedOutput
		}
	}
	process.subscribersMu.RUnlock()
}

// waitForProcess waits for a process to complete and updates its status.
// wait (cmd.Wait, or its hotswap.Child's) returns only after the output
// writers have stopped being written, so flushing them first puts every line
// in place before the status changes. A process handed to the next daemon
// image has not completed: that image waits for it.
func (m *BackgroundManager) waitForProcess(process *BackgroundProcess, wait func() error) {
	err := wait()
	if errors.Is(err, hotswap.ErrFrozen) {
		return
	}
	process.recordSurvivors()
	process.tree.Release()
	process.recordUsage()
	for _, output := range process.outputs {
		output.flush()
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		// The process exited 0 but something it left running still held its
		// output open when BackgroundWaitDelay ran out. Collection stopped
		// there; the command itself succeeded and is reported as it exited.
		logging.Debug("Background process output drain cut off by a lingering child", "id", process.ID)
		err = nil
	}
	if process.stopping.Load() && errors.Is(err, context.Canceled) {
		// This daemon stopped it: the SIGTERM ended it (a trap that exits 0)
		// and the cancel that follows reached Wait before the reap, which
		// then answers the cancel instead of the exit. Its stop note says
		// what happened; "context canceled" in its output says nothing.
		err = nil
	}
	m.handleProcessCompletion(process, err)
}

// waitForProcessWithChannel waits for process completion via an external channel.
// Used by AdoptRunningProcess to avoid calling cmd.Wait() twice.
func (m *BackgroundManager) waitForProcessWithChannel(process *BackgroundProcess, waitErrCh <-chan error) {
	err := <-waitErrCh
	process.recordSurvivors()
	process.tree.Release()
	process.recordUsage()
	m.handleProcessCompletion(process, err)
}

// recordUsage keeps what the command used, once it was waited for and its tree
// released.
func (p *BackgroundProcess) recordUsage() {
	var state *os.ProcessState
	switch {
	case p.child != nil:
		state = p.child.State()
	case p.cmd != nil:
		state = p.cmd.ProcessState
	}
	usage := p.tree.Usage(state)
	p.outputMu.Lock()
	p.usage = usage
	p.outputMu.Unlock()
}

// handleProcessCompletion updates process status and emits completion event.
// Shared by waitForProcess and waitForProcessWithChannel.
func (m *BackgroundManager) handleProcessCompletion(process *BackgroundProcess, err error) {
	defer func() {
		if r := recover(); r != nil {
			logging.Warn("Recovered from panic in handleProcessCompletion", "id", process.ID, "panic", r)
		}
	}()
	process.recording.Wait()

	// Before the lock, which a handoff needs: it looks at the disk, and a disk
	// can hang.
	noSpace := ""
	if _, ok := err.(*exec.ExitError); ok {
		process.outputMu.RLock()
		tail := bufferTail(process.stderr) + "\n" + bufferTail(process.stdout)
		process.outputMu.RUnlock()
		noSpace = diskwatch.Default().ExplainNoSpace(tail)
	}
	// Left in place: a restarted daemon reads it again (restoredProcess).
	prURLs := ghshim.ReadReceipt(process.prReceipt)

	process.outputMu.Lock()
	process.prURLs = prURLs

	endTime := time.Now()
	process.EndTime = &endTime

	var eventType string
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode := exitErr.ExitCode()
			process.ExitCode = &exitCode
			process.Status = "failed"
			// Attribute SIGKILL-shaped deaths to the kernel OOM killer when
			// the workspace cgroup recorded one during the process lifetime.
			// The message is appended as a synthetic stderr line so anyone
			// polling the process output (LLM via bg_output, user via RPC)
			// sees an actionable explanation instead of a silent kill.
			if oom, msg := bgMemReader.CheckOOMKill(exitCode, process.oomSnap); oom {
				process.outputSeq++
				process.combinedOutput = append(process.combinedOutput, OutputLineWithSeq{
					Type:     "stderr",
					Text:     msg,
					Sequence: process.outputSeq,
				})
				process.stderr.WriteString(msg + "\n")
				logging.Warn("Background process OOM-killed", "id", process.ID, "exit_code", exitCode)
			} else if note := signalExitNote(exitErr, process.stopping.Load() || process.tree.Stopped()); note != "" {
				// A signal this daemon did not send ended it: say so, or the
				// agent sees "failed, exit code -1" and output that stops
				// mid-run, with nothing to tell it the command was killed
				// and needs a rerun (reliant#2751).
				process.outputSeq++
				process.combinedOutput = append(process.combinedOutput, OutputLineWithSeq{
					Type:     "stderr",
					Text:     note,
					Sequence: process.outputSeq,
				})
				process.stderr.WriteString(note + "\n")
				logging.Warn("Background process ended by a signal the daemon did not send",
					"id", process.ID, "exit_code", exitCode, "command", process.Command)
			}
			// A process that failed for want of disk says which volume is full
			// and what is using it, the same way exec.run results do.
			if noSpace != "" {
				process.outputSeq++
				process.combinedOutput = append(process.combinedOutput, OutputLineWithSeq{
					Type:     "stderr",
					Text:     noSpace,
					Sequence: process.outputSeq,
				})
				process.stderr.WriteString(noSpace + "\n")
			}
		} else {
			// No exit status means the process never ran to completion, so
			// nothing was ever written to its stderr pipe. Anyone polling the
			// output (LLM via bg_output, user via RPC) would see a process that
			// is "failed" with no exit code and no output at all — the daemon
			// log is not a channel they can read. Append the reason as a
			// synthetic stderr line, the same way an OOM kill is reported above.
			process.Status = "failed"
			process.outputSeq++
			process.combinedOutput = append(process.combinedOutput, OutputLineWithSeq{
				Type:     "stderr",
				Text:     err.Error(),
				Sequence: process.outputSeq,
			})
			process.stderr.WriteString(err.Error() + "\n")
		}
		// A non-zero exit is the command's own verdict (a failing test run),
		// not a daemon fault; only a process that never ran is worth a WARN.
		if exitErr, ok := err.(*exec.ExitError); ok {
			logging.Debug("Background process exited non-zero", "id", process.ID, "exit_code", exitErr.ExitCode())
		} else {
			logging.Warn("Background process failed", "id", process.ID, "error", err)
		}
		eventType = "failed"
	} else {
		exitCode := 0
		process.ExitCode = &exitCode
		process.Status = "completed"
		logging.Debug("Background process completed", "id", process.ID)
		eventType = "completed"
	}
	if process.stopping.Load() {
		// This daemon is stopping it (StopProcess): it was killed, whatever
		// its exit says. Recorded here, as the leader ends, not once the
		// whole group is gone: until then anyone polling it read "failed,
		// exit code -1" with nothing to say why (reliant#2751).
		process.Status = "killed"
		eventType = "killed"
		if note := process.stopNote; note != "" {
			process.outputSeq++
			process.combinedOutput = append(process.combinedOutput, OutputLineWithSeq{
				Type:     "stderr",
				Text:     note,
				Sequence: process.outputSeq,
			})
			process.stderr.WriteString(note + "\n")
		}
	}
	// Threads the kernel refused the command at a thread limit
	// (internal/proctree), whatever its exit status: the note names the
	// limit behind a child's "Resource temporarily unavailable".
	if note := process.tree.LimitNote(); note != "" {
		process.outputSeq++
		process.combinedOutput = append(process.combinedOutput, OutputLineWithSeq{
			Type:     "stderr",
			Text:     note,
			Sequence: process.outputSeq,
		})
		process.stderr.WriteString(note + "\n")
	}

	// Capture values before unlocking
	event := ProcessEvent{
		Type:       eventType,
		ProcessID:  process.ID,
		ChatID:     process.ChatID,
		SessionID:  process.SessionID,
		WorktreeID: process.WorktreeID,
		Command:    process.Command,
		WorkingDir: process.WorkingDir,
		Status:     process.Status,
		ExitCode:   process.ExitCode,
		StartTime:  process.StartTime,
		EndTime:    process.EndTime,
		Ports:      process.Ports,
	}

	process.outputMu.Unlock()

	// The output before the status, and both before done: whoever sees the end
	// (a handoff, a restarted daemon) finds the output whole.
	m.flushProcessOutput(process)

	// Persist from the event captured above, not by re-reading the process.
	// Re-reading after the unlock races a concurrent kill, and would persist a
	// status that disagrees with the event emitted a line later.
	m.persistStatusChange(event.ProcessID, event.Status, event.ExitCode, event.EndTime)

	// Emit event after unlocking
	m.emitEvent(event)

	close(process.done)
}

// errProcessNotFound answers for a process that does not exist and for one the
// caller may not reach alike, so that no caller can probe for the second.
func errProcessNotFound(processID string) error {
	return fmt.Errorf("process %s not found", processID)
}

// GetProcessFor returns a process only if grantID matches the one that
// started it and it is in the calling agent's scope.
//
// The registry is process-global and keyed by id alone, so ownership has to be
// checked on every read: a connector holding a guessed or enumerated id would
// otherwise reach the output of the user's own build or test run, which
// routinely contains secrets.
//
// An empty grantID is a first-party caller, and a nil scope one that is not an
// agent's tool call (daemonpolicy.ProcessScope): with both, every process.
func (m *BackgroundManager) GetProcessFor(processID, grantID string, scope *daemonpolicy.ProcessScope) (*BackgroundProcess, error) {
	m.mu.RLock()
	process, ok := m.processes[processID]
	m.mu.RUnlock()
	if !ok || !process.reachable(grantID, scope) {
		return nil, errProcessNotFound(processID)
	}
	process.refreshPorts()
	return process, nil
}

// reachable reports whether a caller with grantID and scope may use p. What it
// reads is set before p is registered and never changes.
func (p *BackgroundProcess) reachable(grantID string, scope *daemonpolicy.ProcessScope) bool {
	return (grantID == "" || p.GrantID == grantID) && scope.Allows(p.Owner())
}

// Owner is what an agent's scope judges p by.
func (p *BackgroundProcess) Owner() daemonpolicy.ProcessOwner {
	return daemonpolicy.ProcessOwner{ChatID: p.ChatID, ThreadID: p.ThreadID, Credentials: p.Credentials, Dir: p.WorkingDir}
}

// StatusSafe returns the process status under the lock that guards it.
//
// Status is written by the completion, kill and external-death paths while
// other goroutines are reading it, so a bare `process.Status` outside outputMu
// is a data race even though a string read looks harmless.
func (p *BackgroundProcess) StatusSafe() string {
	p.outputMu.RLock()
	defer p.outputMu.RUnlock()
	return p.Status
}

// LiveState is a consistent copy of a process's mutable fields (Status,
// ExitCode, EndTime and Ports), read under the lock that guards them.
type LiveState struct {
	Status   string
	ExitCode *int
	EndTime  *time.Time
	Ports    []PortInfo
}

// Live returns the process's mutable fields under outputMu. A lister that
// read p.Status or p.Ports bare raced refreshPorts' write of Ports (a
// shell_wait polling ListProcesses while a kill refreshed the same process).
func (p *BackgroundProcess) Live() LiveState {
	p.outputMu.RLock()
	defer p.outputMu.RUnlock()
	return LiveState{Status: p.Status, ExitCode: p.ExitCode, EndTime: p.EndTime, Ports: append([]PortInfo(nil), p.Ports...)}
}

// refreshPorts re-reads the OS port list for a running process.
//
// Status, Ports and cmd are guarded by the process's own outputMu — NOT by the
// manager's map lock. m.mu protects the SHAPE of the map (which ids exist), and
// says nothing about the fields of a process already in it. Reading Status
// under m.mu.RLock alone therefore raced with handleProcessCompletion writing
// it under outputMu, and assigning Ports there was a write performed under a
// READ lock, which is unsynchronized against every other reader.
//
// getProcessPorts shells out to the OS, so it runs between the two critical
// sections rather than inside either. Holding a lock across it would serialize
// every caller of every getter behind a syscall per process.
func (p *BackgroundProcess) refreshPorts() {
	p.outputMu.RLock()
	pid := 0
	if p.Status == "running" && p.cmd != nil && p.cmd.Process != nil {
		pid = p.cmd.Process.Pid
	}
	p.outputMu.RUnlock()

	if pid == 0 {
		return
	}

	ports, err := getProcessPorts(pid)
	if err != nil {
		return
	}

	p.outputMu.Lock()
	p.Ports = ports
	p.outputMu.Unlock()
}

// refreshPortsGated is refreshPortsBatch for the listing getters, so they
// never run two OS scans at once and never repeat a fresh one:
//
//   - a scan already running answers for this caller too: it returns at once
//     and the caller reads the ports the processes already hold (at most one
//     scan old). A list never queues behind someone else's scan;
//   - a scan of every process (all) that finished within portScanFreshness
//     answers for the next listing of every process, and only for it: a
//     subset listing (by session, chat or worktree) may hold processes the
//     earlier listing never saw, so it always scans its own processes;
//   - otherwise it scans. A subset's scan says nothing about the rest, so it
//     never counts as fresh for a listing of every process.
func (m *BackgroundManager) refreshPortsGated(processes []*BackgroundProcess, all bool) {
	g := &m.portScan
	if !g.mu.TryLock() {
		return
	}
	defer g.mu.Unlock()
	if all && !g.lastAll.IsZero() && m.now().Sub(g.lastAll) < portScanFreshness {
		return
	}
	scan := g.scan
	if scan == nil {
		scan = refreshPortsBatch
	}
	scan(processes)
	if all {
		g.lastAll = m.now()
	}
}

// refreshPortsBatch refreshes the port list of many processes using a fixed
// number of subprocesses, rather than one OS scan per process.
//
// Locking follows refreshPorts exactly: each process's pid is read under its own
// outputMu, the OS work happens holding no lock at all, and each result is
// written back under that process's write lock.
func refreshPortsBatch(processes []*BackgroundProcess) {
	byPid := make(map[int][]*BackgroundProcess, len(processes))
	roots := make([]int, 0, len(processes))
	for _, p := range processes {
		p.outputMu.RLock()
		pid := 0
		if p.Status == "running" && p.cmd != nil && p.cmd.Process != nil {
			pid = p.cmd.Process.Pid
		}
		p.outputMu.RUnlock()

		if pid == 0 {
			continue
		}
		if _, seen := byPid[pid]; !seen {
			roots = append(roots, pid)
		}
		byPid[pid] = append(byPid[pid], p)
	}

	if len(roots) == 0 {
		return
	}

	portsByRoot, err := getProcessPortsForRoots(roots)
	if err != nil {
		return
	}

	for pid, procs := range byPid {
		ports, ok := portsByRoot[pid]
		if !ok {
			continue
		}
		for _, p := range procs {
			p.outputMu.Lock()
			p.Ports = ports
			p.outputMu.Unlock()
		}
	}
}

// GetProcess retrieves a process by ID, whoever started it.
func (m *BackgroundManager) GetProcess(processID string) (*BackgroundProcess, error) {
	return m.GetProcessFor(processID, "", nil)
}

// GetProcessesBySession retrieves all processes for a session
func (m *BackgroundManager) GetProcessesBySession(sessionID string) []*BackgroundProcess {
	m.mu.RLock()
	var processes []*BackgroundProcess
	for _, process := range m.processes {
		if process.SessionID == sessionID {
			processes = append(processes, process)
		}
	}
	m.mu.RUnlock()

	// Update port information for running processes. Done outside the map
	// lock: refreshPortsBatch takes each process's own outputMu, which is what
	// actually guards Status/Ports/cmd. Batched because the OS scan is the
	// expensive part and it does not need to be repeated per process; gated
	// (refreshPortsGated) so callers never run two scans at once.
	m.refreshPortsGated(processes, false)

	return processes
}

// GetProcessesByChat retrieves all processes for a chat
func (m *BackgroundManager) GetProcessesByChat(chatID string) []*BackgroundProcess {
	m.mu.RLock()
	var processes []*BackgroundProcess
	for _, process := range m.processes {
		if process.ChatID == chatID {
			processes = append(processes, process)
		}
	}
	m.mu.RUnlock()

	// Update port information for running processes. Done outside the map
	// lock: refreshPortsBatch takes each process's own outputMu, which is what
	// actually guards Status/Ports/cmd. Batched because the OS scan is the
	// expensive part and it does not need to be repeated per process; gated
	// (refreshPortsGated) so callers never run two scans at once.
	m.refreshPortsGated(processes, false)

	return processes
}

// GetProcessesByWorktree retrieves all processes for a worktree
func (m *BackgroundManager) GetProcessesByWorktree(worktreeID string) []*BackgroundProcess {
	m.mu.RLock()
	var processes []*BackgroundProcess
	for _, process := range m.processes {
		if process.WorktreeID == worktreeID {
			processes = append(processes, process)
		}
	}
	m.mu.RUnlock()

	// Update port information for running processes. Done outside the map
	// lock: refreshPortsBatch takes each process's own outputMu, which is what
	// actually guards Status/Ports/cmd. Batched because the OS scan is the
	// expensive part and it does not need to be repeated per process; gated
	// (refreshPortsGated) so callers never run two scans at once.
	m.refreshPortsGated(processes, false)

	return processes
}

// GetAllProcesses retrieves all processes
func (m *BackgroundManager) GetAllProcesses() []*BackgroundProcess {
	m.mu.RLock()
	var processes []*BackgroundProcess
	for _, process := range m.processes {
		processes = append(processes, process)
	}
	m.mu.RUnlock()

	// Update port information for running processes. Done outside the map
	// lock: refreshPortsBatch takes each process's own outputMu, which is what
	// actually guards Status/Ports/cmd. Batched because the OS scan is the
	// expensive part and it does not need to be repeated per process; gated
	// (refreshPortsGated) so callers never run two scans at once.
	m.refreshPortsGated(processes, true)

	return processes
}

// GetOutput retrieves the current output of a process (separate stdout/stderr)
func (m *BackgroundManager) GetOutput(processID string) (string, string, error) {
	process, err := m.GetProcess(processID)
	if err != nil {
		return "", "", err
	}

	process.outputMu.RLock()
	defer process.outputMu.RUnlock()

	return process.stdout.String(), process.stderr.String(), nil
}

// GetCombinedOutput retrieves the interleaved output of a process (without sequence numbers)
func (m *BackgroundManager) GetCombinedOutput(processID string) ([]OutputLine, error) {
	process, err := m.GetProcess(processID)
	if err != nil {
		return nil, err
	}

	process.outputMu.RLock()
	defer process.outputMu.RUnlock()

	// Convert OutputLineWithSeq to OutputLine
	result := make([]OutputLine, len(process.combinedOutput))
	for i, line := range process.combinedOutput {
		result[i] = OutputLine{
			Type: line.Type,
			Text: line.Text,
		}
	}
	return result, nil
}

// GetCombinedOutputWithSeq retrieves the interleaved output with sequence numbers
// If afterSeq > 0, only returns lines with sequence > afterSeq
func (m *BackgroundManager) GetCombinedOutputWithSeq(processID string, afterSeq int64) ([]OutputLineWithSeq, int64, error) {
	process, err := m.GetProcess(processID)
	if err != nil {
		return nil, 0, err
	}

	process.outputMu.RLock()
	defer process.outputMu.RUnlock()

	latestSeq := process.outputSeq

	if afterSeq <= 0 {
		// Return all output
		result := make([]OutputLineWithSeq, len(process.combinedOutput))
		copy(result, process.combinedOutput)
		return result, latestSeq, nil
	}

	// Find lines after the given sequence
	var result []OutputLineWithSeq
	for _, line := range process.combinedOutput {
		if line.Sequence > afterSeq {
			result = append(result, line)
		}
	}
	return result, latestSeq, nil
}

// KillGraceTimeout is how long a kill waits for a process group to go down on
// SIGTERM before escalating to SIGKILL. A var only so tests can shorten it.
var KillGraceTimeout = 3 * time.Second

// killSettleTimeout is how long a SIGKILLed group gets to disappear: the
// kernel delivers SIGKILL at once, but each member must still be scheduled to
// exit and be reaped. A var only so tests can shorten it.
var killSettleTimeout = 2 * time.Second

// ErrSurvivedKill is a kill's answer when part of the command outlived SIGKILL,
// as a process stuck in the kernel does.
var ErrSurvivedKill = errors.New("it did not end, not even on SIGKILL, and may still be running")

// forceKill and killLeader send SIGKILL; the tests replace them to play a
// process that it does not end.
var (
	forceKill  = forceKillProcessGroup
	killLeader = (*os.Process).Kill
)

// groupPollInterval is how often a kill looks whether the group is empty.
const groupPollInterval = 100 * time.Millisecond

// stopProcessGroup stops a command's whole process group: SIGTERM to every
// member, then onTerm (the context cancel, when there is one), then — if any
// member is still alive after KillGraceTimeout — SIGKILL to the group. It
// returns whether the group is gone. leaderDone closes once the leader has
// been reaped (until then it is a zombie member of its own group).
func stopProcessGroup(w *groupWatch, leaderDone <-chan struct{}, onTerm func()) bool {
	pgid := w.pgid
	if err := terminateProcessGroup(pgid); err != nil {
		logging.Warn("Failed to terminate process group gracefully", "pgid", pgid, "error", err)
	}
	if onTerm != nil {
		onTerm()
	}
	if waitProcessGroupGone(w, leaderDone, KillGraceTimeout) {
		logging.Debug("Process group terminated gracefully", "pgid", pgid)
		return true
	}
	// alive() just proved the id is still the command's.
	logging.Warn("Process group did not terminate gracefully, force killing", "pgid", pgid)
	if err := forceKill(pgid); err != nil {
		logging.Error("Failed to force kill process group", "pgid", pgid, "error", err)
	}
	return waitProcessGroupGone(w, leaderDone, killSettleTimeout)
}

// groupWatch follows a command's process group while it is being stopped.
//
// Liveness is the group's live members — zombies excluded, since a zombie
// runs nothing and one whose reaper never comes would otherwise read as a
// survivor of SIGKILL forever — and only members that are provably the
// command's: some member recorded while the id was known to be the command's
// must still be in the group (osutil.GroupOwned), and then everyone now in it
// is recorded in turn, so ownership carries forward as members come and go.
// Where the process table cannot be read it falls back to "does the
// group id answer a signal".
type groupWatch struct {
	pgid     int
	members  []osutil.GroupMember
	listable bool
}

// watchGroup records the group's members now. Call it only while the group
// id is known to be the command's: its leader not yet reaped.
func watchGroup(pgid int) *groupWatch {
	members, ok := osutil.GroupMembers(pgid)
	return &groupWatch{pgid: pgid, members: members, listable: ok}
}

// alive reports whether the group still has live members that are the
// command's.
func (w *groupWatch) alive() bool {
	if !w.listable {
		return processGroupAlive(w.pgid)
	}
	if !osutil.GroupOwned(w.pgid, w.members) {
		w.members = nil
		return false
	}
	w.members, _ = osutil.GroupMembers(w.pgid)
	return len(w.members) > 0
}

// recordSurvivors records what the command left running in its group, right
// after its leader was reaped.
func (p *BackgroundProcess) recordSurvivors() {
	if p.cmd == nil || p.cmd.Process == nil {
		return
	}
	members, _ := osutil.GroupMembers(p.cmd.Process.Pid)
	p.outputMu.Lock()
	p.survivors = members
	p.outputMu.Unlock()
}

// stopTree is stopProcessGroup, then — when the command has a cgroup of its
// own — a cgroup.kill for anything left in it: a member that left the process
// group with setsid is out of the group's reach but not the cgroup's.
func stopTree(w *groupWatch, tree *proctree.Tree, leaderDone <-chan struct{}, onTerm func()) bool {
	// The group is signalled only while it is provably the command's (a
	// running command's leader, or a member it left); an exited command whose
	// group is gone but whose cgroup is not is reached through the cgroup
	// alone.
	gone := true
	if onTerm != nil || w.alive() {
		gone = stopProcessGroup(w, leaderDone, onTerm)
	}
	if tree.Populated() && tree.Kill() {
		deadline := time.Now().Add(killSettleTimeout)
		for tree.Populated() && time.Now().Before(deadline) {
			time.Sleep(groupPollInterval)
		}
		return gone && !tree.Populated()
	}
	return gone
}

// waitProcessGroupGone waits up to d for the leader to be reaped and every
// other member of the group to exit.
func waitProcessGroupGone(w *groupWatch, leaderDone <-chan struct{}, d time.Duration) bool {
	deadline := time.NewTimer(d)
	defer deadline.Stop()
	if leaderDone != nil {
		select {
		case <-leaderDone:
		case <-deadline.C:
			return false
		}
	}
	tick := time.NewTicker(groupPollInterval)
	defer tick.Stop()
	for w.alive() {
		select {
		case <-tick.C:
		case <-deadline.C:
			return !w.alive()
		}
	}
	return true
}

// KillProcess terminates a background process and all its child processes
func (m *BackgroundManager) KillProcess(processID string) error {
	return m.StopProcess(processID, "")
}

// StopProcess is KillProcess with a note: why this daemon stopped the
// command, written into its output as it ends and journaled before this
// returns, so shell_wait, shell_output and the record a restarted daemon
// restores all say it was stopped and why. "" writes none (a kill an agent
// asked for explains itself). An error that is ErrSurvivedKill means that it
// was sent SIGKILL and has not ended.
func (m *BackgroundManager) StopProcess(processID, note string) error {
	process, err := m.GetProcess(processID)
	if err != nil {
		return err
	}

	// The leader's pid is the process group's id (proctree.Prepare).
	var pid int
	if process.cmd != nil && process.cmd.Process != nil {
		pid = process.cmd.Process.Pid
	}

	if status := process.StatusSafe(); status != "running" {
		// The command's shell exited, but what it started may not have: a
		// `task ci &`, a `nohup server &`, a child that trapped SIGTERM when
		// the shell was killed. They are still in its process group, still
		// this command's, and a kill reaches them — otherwise they run on,
		// orphaned, where nothing can see or stop them.
		// Only while a process it left is provably still in the group: once
		// they have all exited the group id may belong to someone else.
		process.outputMu.RLock()
		w := &groupWatch{pgid: pid, members: process.survivors, listable: true}
		process.outputMu.RUnlock()
		// Its own cgroup is unambiguous (named per daemon and command, never
		// reused), so what is still in it is the command's.
		if process.cmd != nil && (w.alive() || process.tree.Populated()) {
			process.stopping.Store(true)
			logging.Info("Killing what an exited background command left running in its process group",
				"id", processID, "pgid", pid, "status", status)
			if !stopTree(w, process.tree, process.done, nil) {
				return fmt.Errorf("process %s (%s) left something running: %w (process group %d)", processID, status, ErrSurvivedKill, pid)
			}
			return nil
		}
		return fmt.Errorf("process %s is not running (status: %s)", processID, status)
	}

	// If this is a recovered/ghost process (no exec.Cmd / cancelFunc), fall back to
	// DB+PID based killing. This allows stopping long-running servers (e.g., npm dev)
	// after Reliant restarts.
	if process.cmd == nil || process.cancelFunc == nil {
		return m.killRecoveredProcessByPID(processID)
	}
	if note != "" {
		process.outputMu.Lock()
		process.stopNote = note
		process.outputMu.Unlock()
	}
	process.stopping.Store(true)

	logging.Info("Killing background process and process group",
		"id", processID,
		"pid", pid)

	// SIGTERM to the whole group, cancel the context (CommandContext's own
	// kill of the leader), then wait until the GROUP is empty — not just the
	// leader. A leader that dies at once used to end the wait while children
	// that trapped or ignored SIGTERM ran on with nothing left to kill them.
	var survived error
	if pid > 0 {
		// Recorded now, while the leader is unreaped and the group id is
		// therefore certainly this command's.
		w := watchGroup(pid)
		// Not gone can also mean that only the output is still being read: a
		// child that left the group holds it open. Then nothing survived.
		if !stopTree(w, process.tree, process.done, process.cancelFunc) && (w.alive() || process.tree.Populated()) {
			logging.Error("Process group survived SIGKILL", "id", processID, "pgid", pid)
			survived = fmt.Errorf("process %s: %w (process group %d)", processID, ErrSurvivedKill, pid)
		}
	} else {
		process.cancelFunc()
		select {
		case <-process.done:
		case <-time.After(KillGraceTimeout):
		}
	}
	select {
	case <-process.done:
	default:
		// The leader itself, if the group could not be signalled at all.
		if process.cmd.Process != nil {
			_ = killLeader(process.cmd.Process)
		}
		if survived != nil {
			// Still running, and listed as such, so that it can be seen and
			// killed again. handleProcessCompletion records the kill once
			// the command has ended.
			process.survivedKill.Store(true)
			return survived
		}
	}

	// Capture the event under the lock that guards these fields, the same way
	// handleProcessCompletion and handleExternalKill do. Building it afterwards
	// read Status, ExitCode, EndTime and Ports unsynchronized.
	process.outputMu.Lock()
	process.Status = "killed"
	endTime := time.Now()
	process.EndTime = &endTime
	event := ProcessEvent{
		Type:       "killed",
		ProcessID:  process.ID,
		ChatID:     process.ChatID,
		SessionID:  process.SessionID,
		WorktreeID: process.WorktreeID,
		Command:    process.Command,
		WorkingDir: process.WorkingDir,
		Status:     process.Status,
		ExitCode:   process.ExitCode,
		StartTime:  process.StartTime,
		EndTime:    process.EndTime,
		Ports:      process.Ports,
	}
	process.outputMu.Unlock()

	logging.Info("Killed background process", "id", processID, "pid", pid)

	// Journal the note now, not on the flusher's next tick: a daemon that is
	// shutting down exits as soon as this returns (KillAllRunning), and the
	// record it restores after the restart must still say why it ended.
	if note != "" {
		select {
		case <-process.done:
			m.flushProcessOutput(process)
		default:
		}
	}

	// Persist status change to database
	m.persistStatusChange(event.ProcessID, event.Status, event.ExitCode, event.EndTime)

	// Emit killed event
	m.emitEvent(event)

	return survived
}

func (m *BackgroundManager) killRecoveredProcessByPID(processID string) error {
	m.mu.RLock()
	repo := m.repo
	m.mu.RUnlock()
	if repo == nil {
		return fmt.Errorf("process %s is running but cannot be controlled (recovered) and no repository is configured", processID)
	}

	ctx := context.Background()
	dbProc, err := repo.GetBackgroundProcess(ctx, processID)
	if err != nil {
		return err
	}

	// If DB says it's not running, align with idempotent semantics.
	if dbProc.Status != db.BgProcessStatusRunning {
		return fmt.Errorf("process %s is not running (status: %s)", processID, dbProc.Status)
	}

	// If we don't have a PID, we cannot kill. Mark stale so it no longer appears running.
	if dbProc.PID == nil || *dbProc.PID <= 0 {
		now := time.Now()
		_ = repo.SetBackgroundProcessStatus(ctx, processID, db.BgProcessStatusStale, nil, &now)
		return nil
	}

	pid := *dbProc.PID
	if !osutil.IsProcessRunning(pid) {
		now := time.Now()
		_ = repo.SetBackgroundProcessStatus(ctx, processID, db.BgProcessStatusStale, nil, &now)
		return nil
	}

	// Validate signature if available to avoid killing a reused PID.
	if dbProc.Signature != nil && *dbProc.Signature != "" {
		if !osutil.ValidateProcessSignature(pid, *dbProc.Signature, dbProc.Command, dbProc.StartedAt) {
			now := time.Now()
			_ = repo.SetBackgroundProcessStatus(ctx, processID, db.BgProcessStatusStale, nil, &now)
			return nil
		}
	}

	logging.Info("Killing recovered background process by PID/process group",
		"id", processID,
		"pid", pid)

	// The whole group, SIGTERM then SIGKILL, until it is empty. The leader
	// is alive and its signature matched, so the group id is its: recorded
	// now. This daemon did not start it, so no reap is waited for.
	if !stopProcessGroup(watchGroup(pid), nil, nil) {
		return fmt.Errorf("recovered process %s: process group %d survived SIGKILL", processID, pid)
	}

	now := time.Now()
	if err := repo.SetBackgroundProcessStatus(ctx, processID, db.BgProcessStatusKilled, nil, &now); err != nil {
		return err
	}

	// Best-effort update in-memory representation.
	m.mu.Lock()
	if p, ok := m.processes[processID]; ok {
		p.outputMu.Lock()
		p.Status = "killed"
		p.EndTime = &now
		p.outputMu.Unlock()
	}
	m.mu.Unlock()

	// Emit killed event so UI updates immediately.
	m.emitEvent(ProcessEvent{
		Type:       "killed",
		ProcessID:  processID,
		ChatID:     dbProcChatID(dbProc),
		SessionID:  "",
		WorktreeID: dbProcWorktreeID(dbProc),
		Command:    dbProc.Command,
		WorkingDir: dbProc.WorkingDir,
		Status:     "killed",
		StartTime:  dbProc.StartedAt,
		EndTime:    &now,
	})

	return nil
}

func dbProcWorktreeID(p *db.BackgroundProcess) string {
	if p.WorktreeID == nil {
		return ""
	}
	return *p.WorktreeID
}

func dbProcChatID(p *db.BackgroundProcess) string {
	if p.ChatID == nil {
		return ""
	}
	return *p.ChatID
}

// AdoptRunningProcessOptions contains options for adopting a running process
type AdoptRunningProcessOptions struct {
	Cmd        *exec.Cmd
	Command    string
	WorkingDir string
	WorktreeID string
	SessionID  string
	ChatID     string
	ThreadID   string
	// Credentials: see BackgroundProcess.
	Credentials string
	KeepAlive   bool
	StartTime   time.Time
	StdoutBuf   *bytes.Buffer // Existing stdout buffer
	StderrBuf   *bytes.Buffer // Existing stderr buffer
	WaitErrCh   <-chan error  // Channel that receives cmd.Wait() result from caller (REQUIRED to avoid double-wait)
	// Tree is the command's process tree (proctree), which the background
	// manager takes over: it releases it, and a kill reaches all of it.
	Tree *proctree.Tree
	// Activity is stamped by the writers that feed StdoutBuf/StderrBuf
	// (OutputActivity.Writer), so output after adoption keeps the process
	// from looking idle. Nil starts a fresh one that only touches stamp.
	Activity *OutputActivity
	// PRReceipt: see BackgroundProcess.prReceipt.
	PRReceipt string
}

// AdoptRunningProcess adopts an already-running command into the background manager.
// This is used when converting a foreground command to background mode.
// Note: The caller must set up proper cancellation handling for the adopted process.
// Note: Adopted processes may or may not have been started with process groups.
// IMPORTANT: The caller MUST pass WaitErrCh - a channel that receives the result of cmd.Wait().
// This prevents calling cmd.Wait() twice which causes undefined behavior.
//
//	The cancelFunc will attempt to kill the process group, falling back to single process kill.
func (m *BackgroundManager) AdoptRunningProcess(opts AdoptRunningProcessOptions) (*BackgroundProcess, error) {
	if opts.Cmd == nil || opts.Cmd.Process == nil {
		return nil, fmt.Errorf("cannot adopt process: command not running")
	}
	if opts.WaitErrCh == nil {
		return nil, fmt.Errorf("cannot adopt process: WaitErrCh is required to avoid calling cmd.Wait() twice")
	}
	if !m.starts.admit() {
		return nil, ErrRestartingForUpdate
	}
	defer m.starts.done()

	processID := uuid.New().String()
	pid := opts.Cmd.Process.Pid

	// Create a cancel function that will kill the process group if possible,
	// falling back to killing just the process
	cancelFunc := func() {
		if opts.Cmd.Process != nil {
			// Try to kill the process group first (works if process was started with Setpgid)
			if err := terminateProcessGroup(pid); err != nil {
				logging.Warn("Failed to terminate process group for adopted process, falling back to direct kill",
					"pid", pid,
					"error", err)
				opts.Cmd.Process.Kill()
			}
		}
	}

	// Use existing buffers or create new ones
	stdout := opts.StdoutBuf
	if stdout == nil {
		stdout = &bytes.Buffer{}
	}
	stderr := opts.StderrBuf
	if stderr == nil {
		stderr = &bytes.Buffer{}
	}
	// The command keeps writing into the caller's buffers; their writers
	// stamp opts.Activity, which becomes this process's activity clock.
	activity := opts.Activity
	if activity == nil {
		activity = NewOutputActivity(m.now)
	}

	process := &BackgroundProcess{
		ID:             processID,
		Command:        opts.Command,
		Status:         "running",
		StartTime:      opts.StartTime,
		WorkingDir:     opts.WorkingDir,
		WorktreeID:     opts.WorktreeID,
		SessionID:      opts.SessionID,
		ChatID:         opts.ChatID,
		ThreadID:       opts.ThreadID,
		Credentials:    opts.Credentials,
		KeepAlive:      opts.KeepAlive,
		prReceipt:      opts.PRReceipt,
		activity:       activity,
		cmd:            opts.Cmd,
		tree:           opts.Tree,
		stdout:         stdout,
		stderr:         stderr,
		combinedOutput: make([]OutputLineWithSeq, 0),
		outputSeq:      0,
		cancelFunc:     cancelFunc,
		done:           make(chan struct{}),
		subscribers:    make(map[string]chan OutputLineWithSeq),
	}

	// Start goroutine to wait for process completion using the caller's wait channel.
	// CRITICAL: We do NOT call cmd.Wait() here - the caller already has a goroutine waiting.
	// Using the passed WaitErrCh avoids calling cmd.Wait() twice which causes panics.
	process.recording.Add(1)
	defer process.recording.Done()
	go m.waitForProcessWithChannel(process, opts.WaitErrCh)

	m.register(process)
	m.recordAdopted(process)
	return process, nil
}

// register makes an adopted process that already runs one of the manager's.
func (m *BackgroundManager) register(process *BackgroundProcess) {
	m.mu.Lock()
	m.processes[process.ID] = process
	m.mu.Unlock()

	logging.Debug("Adopted running process to background",
		"id", process.ID,
		"workingDir", process.WorkingDir,
		"pid", process.cmd.Process.Pid,
		"chatID", process.ChatID)
}

// recordAdopted tells the journal and the event stream of a registered process.
func (m *BackgroundManager) recordAdopted(process *BackgroundProcess) {
	// Persist to database
	m.persistCreate(process)

	// Start output flusher goroutine for DB persistence
	m.persistenceMu.RLock()
	hasOutputCb := m.persistenceCallback != nil && m.persistenceCallback.OnOutput != nil
	m.persistenceMu.RUnlock()
	if hasOutputCb {
		go m.flushOutput(process)
	}

	// Emit process started event (as "adopted")
	m.emitEvent(ProcessEvent{
		Type:       "started",
		ProcessID:  process.ID,
		ChatID:     process.ChatID,
		SessionID:  process.SessionID,
		WorktreeID: process.WorktreeID,
		Command:    process.Command,
		WorkingDir: process.WorkingDir,
		Status:     "running",
		StartTime:  process.StartTime,
		Ports:      process.Ports,
	})
}

// CleanupOldProcesses removes completed/failed processes older than the specified duration
func (m *BackgroundManager) CleanupOldProcesses(maxAge time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Status and EndTime are read under the process's own outputMu. Taking it
	// while already holding m.mu follows the established order (map lock, then
	// process lock) that every write path here uses, so it cannot deadlock.
	now := time.Now()
	for id, process := range m.processes {
		process.outputMu.RLock()
		expired := process.Status != "running" &&
			process.EndTime != nil &&
			now.Sub(*process.EndTime) > maxAge
		process.outputMu.RUnlock()

		if expired {
			delete(m.processes, id)
			logging.Debug("Cleaned up old process", "id", id)
		}
	}
}

// shutdownStopNote is what a background process the daemon's shutdown stopped
// says in its output. Without it the agent waiting on it read "failed, exit
// code -1" and no output (a `| tail` prints nothing until the end), and could
// not tell a restart from the command failing.
const shutdownStopNote = "[reliant] Stopped this background process: the daemon is shutting down " +
	"(it was told to stop or restart, for example by systemctl or `reliant daemon stop`). " +
	"Its work did not finish; re-run it once the machine is back if you still need its result."

// KillAllRunning kills all running background processes.
// This should be called during server shutdown to prevent orphaned processes.
// Each one's output says the shutdown stopped it (shutdownStopNote).
//
// The processes are killed concurrently. KillProcess spends up to three seconds
// waiting for each one to die, and this runs on the shutdown path between
// SIGTERM and process exit — serially that is three seconds PER background
// process, so a daemon holding a handful of dev servers stayed alive for tens of
// seconds after it was told to stop, looking indistinguishable from wedged. The
// processes are independent, so nothing is ordered here.
//
// A second call waits for the first and stops only what still runs: a stop that
// takes long calls it early, beside the shutdown that ends with it.
func (m *BackgroundManager) KillAllRunning() {
	m.killAllMu.Lock()
	defer m.killAllMu.Unlock()
	m.mu.RLock()
	candidates := make(map[string]*BackgroundProcess, len(m.processes))
	for id, process := range m.processes {
		candidates[id] = process
	}
	m.mu.RUnlock()

	// Status is read under each process's own outputMu, not the map lock.
	var runningIDs []string
	for id, process := range candidates {
		if process.StatusSafe() == "running" {
			runningIDs = append(runningIDs, id)
		}
	}

	if len(runningIDs) == 0 {
		logging.Debug("No running background processes to kill during shutdown")
		return
	}

	logging.Info("Killing all running background processes during shutdown", "count", len(runningIDs))

	var wg sync.WaitGroup
	m.ending.Store(int32(len(runningIDs)))
	for _, id := range runningIDs {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			defer m.ending.Add(-1)
			if err := m.StopProcess(id, shutdownStopNote); err != nil {
				logging.Warn("Failed to kill background process during shutdown",
					"id", id,
					"error", err)
			}
		}(id)
	}
	wg.Wait()
}

// NotEnded is how many background processes a daemon that exits now leaves
// behind: those KillAllRunning is still stopping, else those that run.
func (m *BackgroundManager) NotEnded() int {
	if n := int(m.ending.Load()); n > 0 {
		return n
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for _, process := range m.processes {
		if process.StatusSafe() == "running" {
			n++
		}
	}
	return n
}

// processTreeFromSnapshot walks a parent->children map to collect root and all
// its descendants. The snapshot is taken once by the caller, so this costs no
// subprocesses no matter how deep the tree is.
func processTreeFromSnapshot(root int, children map[int][]int) []int {
	pids := []int{root}
	// Guard against a cycle in a snapshot that was taken while the process
	// table was changing under us.
	seen := map[int]bool{root: true}
	for queue := []int{root}; len(queue) > 0; {
		parent := queue[0]
		queue = queue[1:]
		for _, child := range children[parent] {
			if seen[child] {
				continue
			}
			seen[child] = true
			pids = append(pids, child)
			queue = append(queue, child)
		}
	}
	return pids
}

// dedupePortsByNumber keeps the first PortInfo seen for each port number,
// matching the previous per-PID scan's behaviour where a port bound by both a
// parent and a child was reported once.
func dedupePortsByNumber(ports []PortInfo) []PortInfo {
	if len(ports) == 0 {
		return nil
	}
	var out []PortInfo
	seen := make(map[int]bool, len(ports))
	for _, portInfo := range ports {
		if seen[portInfo.Port] {
			continue
		}
		seen[portInfo.Port] = true
		out = append(out, portInfo)
	}
	return out
}

// getProcessPorts gets the ports used by a process and its children.
func getProcessPorts(pid int) ([]PortInfo, error) {
	byRoot, err := getProcessPortsForRoots([]int{pid})
	if err != nil {
		return nil, err
	}
	return byRoot[pid], nil
}

// getProcessPortsForRoots resolves the listening ports of several process trees
// in a fixed number of subprocesses: ONE process-table snapshot to expand every
// tree, and ONE port query covering every PID in all of them.
//
// This is the shape the cost lives in, not the parsing. The previous code forked
// `pgrep -P` once per node while descending each tree and then `lsof -p` once per
// resulting PID, so listing N background processes cost O(sum of tree sizes)
// subprocesses — a handful of dev servers with deep node trees is easily a
// hundred forks, which is what made exec.bg_list take seconds and, once, 15.7s.
func getProcessPortsForRoots(roots []int) (map[int][]PortInfo, error) {
	result := make(map[int][]PortInfo, len(roots))
	if len(roots) == 0 {
		return result, nil
	}

	children := childPIDSnapshot()

	treePids := make(map[int][]int, len(roots))
	allPids := make([]int, 0, len(roots))
	seenPid := make(map[int]bool)
	for _, root := range roots {
		pids := processTreeFromSnapshot(root, children)
		treePids[root] = pids
		for _, pid := range pids {
			if !seenPid[pid] {
				seenPid[pid] = true
				allPids = append(allPids, pid)
			}
		}
	}

	portsByPid, err := getPortsForPids(allPids)
	if err != nil {
		return nil, err
	}

	for root, pids := range treePids {
		var ports []PortInfo
		for _, pid := range pids {
			ports = append(ports, portsByPid[pid]...)
		}
		result[root] = dedupePortsByNumber(ports)
	}
	return result, nil
}

// ProcessOutcome is a consistent snapshot of one process's lifecycle fields.
type ProcessOutcome struct {
	Status   string
	ExitCode *int
	EndTime  *time.Time
	// Usage is what an ended process used; nil when that is not known.
	Usage *commandusage.Usage
	// PRURLs are the pull requests an ended process reported opening.
	PRURLs []string
}

// ProcessOutcomes reports the lifecycle state of the requested processes, and
// which of them this manager has no record of.
//
// Unlike GetProcess / GetAllProcesses it never refreshes ports: that is an OS
// scan per process, and a caller asking only "has this ended?" for many ids
// must not pay for it. Each snapshot is read under the process's own outputMu,
// the lock the completion, kill and external-death paths write under.
func (m *BackgroundManager) ProcessOutcomes(processIDs []string) (map[string]ProcessOutcome, []string) {
	m.mu.RLock()
	tracked := make(map[string]*BackgroundProcess, len(processIDs))
	var unknown []string
	for _, id := range processIDs {
		if process, ok := m.processes[id]; ok {
			tracked[id] = process
		} else {
			unknown = append(unknown, id)
		}
	}
	m.mu.RUnlock()

	outcomes := make(map[string]ProcessOutcome, len(tracked))
	for id, process := range tracked {
		process.outputMu.RLock()
		outcomes[id] = ProcessOutcome{
			Status:   process.Status,
			ExitCode: process.ExitCode,
			EndTime:  process.EndTime,
			Usage:    process.usage,
			PRURLs:   process.prURLs,
		}
		process.outputMu.RUnlock()
	}
	return outcomes, unknown
}

// GetProcessStatus returns the current status and completion state of a process.
//
// It reads lifecycle state only, through ProcessOutcomes, and so never
// refreshes ports. It used to go through GetProcess, which runs a whole-host
// `ps` + `lsof` scan for a running process; a caller polling for completion
// (the daemon's process-output stream) paid that scan on every poll and
// threw the ports away.
func (m *BackgroundManager) GetProcessStatus(processID string) (status string, isComplete bool, exitCode *int, err error) {
	outcomes, _ := m.ProcessOutcomes([]string{processID})
	outcome, ok := outcomes[processID]
	if !ok {
		return "", false, nil, fmt.Errorf("process %s not found", processID)
	}

	isComplete = outcome.Status != "running"
	return outcome.Status, isComplete, outcome.ExitCode, nil
}

// noSpaceScanBytes bounds how much of a finished background process's output
// is searched for an ENOSPC: the failure is at the end, and a long-running dev
// server can hold megabytes.
const noSpaceScanBytes = 64 << 10

// bufferTail is the last noSpaceScanBytes of buf.
func bufferTail(buf *bytes.Buffer) string {
	if buf == nil {
		return ""
	}
	b := buf.Bytes()
	if len(b) > noSpaceScanBytes {
		b = b[len(b)-noSpaceScanBytes:]
	}
	return string(b)
}

// PortInfo contains information about a port used by a process
type PortInfo struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"` // tcp, udp
	State    string `json:"state"`    // LISTEN, ESTABLISHED, etc.
	Address  string `json:"address"`  // bind address
}
