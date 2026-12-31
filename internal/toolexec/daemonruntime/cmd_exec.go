// Copyright (c) 2025 Reliant Labs
package daemonruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/diskwatch"
	"github.com/reliant-labs/reliant/internal/ghshim"
	"github.com/reliant-labs/reliant/internal/heavyjob"
	"github.com/reliant-labs/reliant/internal/llm/tools/shell"
	"github.com/reliant-labs/reliant/internal/osutil"
	"github.com/reliant-labs/reliant/internal/proctree"
)

// heavyGateRef is the gate exec.run and exec.bg_start queue heavy commands
// behind; nil queues nothing. Set once by the runtime at start.
var heavyGateRef atomic.Pointer[heavyjob.Gate]

// SetHeavyGate sets the gate exec.run and exec.bg_start queue heavy commands
// behind. Safe for concurrent use.
func SetHeavyGate(g *heavyjob.Gate) {
	heavyGateRef.Store(g)
}

func init() {
	RegisterCommand("exec.run", handleExecRun)
	RegisterCommand("exec.bg_start", handleExecBGStart)
	RegisterCommand("exec.bg_output", handleExecBGOutput)
	RegisterCommand("exec.bg_kill", handleExecBGKill)
	RegisterCommand("exec.bg_list", handleExecBGList)
	RegisterCommand("exec.bg_status", handleExecBGStatus)
	RegisterCommand("exec.bg_touch", handleExecBGTouch)
}

// =============================================================================
// exec.run — synchronous command execution
// =============================================================================

const defaultExecTimeout = 60_000 // 60 seconds

// buildExecCommand constructs the child process for a run request.
//
// Two shapes, and the difference is a security boundary rather than a
// convenience: Argv execs the binary directly with no interpreter, so a
// caller's command allowlist actually binds. Command goes through the
// platform shell, which is what first-party callers want (pipelines,
// redirection, expansion) and what a confined caller must not get.
func buildExecCommand(ctx context.Context, req daemon.RunCommandRequest) *exec.Cmd {
	if len(req.Argv) > 0 {
		return exec.CommandContext(ctx, req.Argv[0], req.Argv[1:]...)
	}
	if runtime.GOOS == "windows" {
		return exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", req.Command)
	}
	return exec.CommandContext(ctx, "bash", "-c", req.Command)
}

// execDir is the directory a command starts in. A confined caller's absent one
// is its allowed root. Anyone else must name one: the alternative is the
// daemon's own cwd, which is no folder the caller chose.
func execDir(ctx context.Context, dir string) (string, error) {
	resolved, err := daemonpolicy.ResolveDir(ctx, dir)
	if err != nil {
		return "", err
	}
	if resolved == "" {
		return "", errors.New("no working directory was given for the command, so it was not run")
	}
	return resolved, nil
}

func handleExecRun(ctx context.Context, payload []byte) ([]byte, error) {
	var req daemon.RunCommandRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}
	// Set only for a command with secrets; nil records nothing.
	var secretAudit *secretExecAudit

	// An absent working directory would mean the process inherits the
	// DAEMON's cwd (execDir).
	workingDir, err := execDir(ctx, req.WorkingDir)
	if err != nil {
		return nil, err
	}
	req.WorkingDir = workingDir
	// Admitted where it runs, before it starts: it holds only a worktree it
	// runs inside, and a worktree being retired refuses it.
	releaseRecovery, err := beginRecoveryWorkIn(req.WorkingDir)
	if err != nil {
		return nil, err
	}
	defer releaseRecovery()

	// Name a bad working directory before spawning, or the kernel's ENOENT
	// comes back attributed to the shell binary instead of the directory.
	if wdErr := osutil.ValidateWorkingDir(req.WorkingDir); wdErr != nil {
		msg := wdErr.Error()
		return json.Marshal(daemon.CommandResult{ExitCode: 1, Stderr: msg, Combined: msg})
	}

	// A command with stored secrets (run_with_secrets): checked against what
	// was approved before anything is opened, then opened once.
	var secrets *openedSecrets
	var approvedFiles []*os.File
	var snapshots []credsandbox.Snapshot
	execReq := req
	if req.SecretEnv != nil {
		audit := newSecretExecAudit(req)
		defer audit.record()
		if err := checkSecretExec(ctx, req); err != nil {
			audit.refuse(err.Error())
			return nil, err
		}
		execReq.Argv, approvedFiles, snapshots, err = snapshotSecretExec(req)
		if err != nil {
			audit.refuse(err.Error())
			return nil, err
		}
		defer closeSecretSnapshots(approvedFiles)
		if secrets, err = openSecretExec(req.SecretEnv); err != nil {
			audit.refuse(err.Error())
			return nil, err
		}
		// The bytes opened are zeroed once the child has exited. The copies
		// in cmd.Env are Go strings and cannot be.
		defer secrets.zero()
		secretAudit = audit
	}

	timeoutMs := req.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = defaultExecTimeout
	}

	// Not context.WithTimeout: that deadline runs on the monotonic clock, which
	// stops while the machine sleeps, and its deferred cancel would kill a
	// command adopted into the background below. Shared with
	// LocalClient.RunCommand — see daemon.ExecDeadline.
	deadline := daemon.StartExecDeadline(ctx, time.Duration(timeoutMs)*time.Millisecond)
	defer deadline.Release()
	// A stop of the daemon ends the command, unless it ended by itself.
	running, err := daemon.BeginCommand(ctx, deadline)
	if err != nil {
		return nil, err
	}
	defer running.End()

	cmd := buildExecCommand(deadline.Context(), execReq)
	cmd.ExtraFiles = approvedFiles

	if req.WorkingDir != "" {
		cmd.Dir = req.WorkingDir
	}

	// Put child in its own process group
	setExecProcessGroup(cmd)

	// A confined caller gets a constructed environment rather than the
	// daemon's. The daemon's environment holds the user's git token and the
	// deployment's internal URLs, and any allowlisted program can print its
	// own environment straight back to the model. Unconfined callers inherit
	// everything, as before.
	credentials, err := daemonpolicy.ParseCredentials(req.Credentials)
	if err != nil {
		return nil, err
	}
	cmd.Env = execChildEnv(ctx, req.Env, credentials, secrets)

	// A heavy command runs under the slot wrapper, waiting for one of the
	// machine's heavy slots first; its timeout counts the wait. On a nearly
	// full disk a heavy command is refused instead.
	gate := heavyGateRef.Load()
	job := heavyjob.Job{Command: req.Command, Argv: req.Argv, Declared: req.Heavy, Timeout: time.Duration(timeoutMs) * time.Millisecond}
	var laneNote string
	cmd.Env, laneNote = gate.HoldLane(cmd.Env, job)
	heavy, err := gate.Prepare(cmd, job)
	if err != nil {
		// Refused (a nearly full disk): it never starts, and says why.
		secretAudit.refuse(err.Error())
		return json.Marshal(daemon.CommandResult{ExitCode: heavyjob.RefusedExitCode, Stderr: err.Error(), Combined: err.Error()})
	}

	// credentials: none is a sandbox, not just a scrubbed environment: the
	// command runs where the daemon's credential files are absent. It wraps
	// OUTSIDE the heavy-slot rewrite above, so the slot wrapper runs inside it.
	var refusal string
	if secrets != nil {
		refusal = credsandbox.WrapSecret(cmd, credentials, req.SandboxWritable(), snapshots)
	} else {
		refusal = credsandbox.Wrap(cmd, credentials, req.SandboxWritable())
	}
	if refusal != "" {
		secretAudit.refuse(refusal)
		return json.Marshal(daemon.CommandResult{ExitCode: credsandbox.RefusedExitCode, Stderr: refusal, Combined: refusal})
	}
	// A return before Start must not keep the sandbox's descriptors open.
	defer credsandbox.Release(cmd)

	var stdoutBuf, stderrBuf bytes.Buffer
	stderrBuf.WriteString(laneNote)
	// Output stamps activity, so if the command is detached into the
	// background its idle time starts from its last output, not the detach.
	activity := shell.NewOutputActivity(nil)
	var stdoutW, stderrW io.Writer = &stdoutBuf, &stderrBuf
	if secrets != nil {
		// Masked as it is written, so no buffer ever holds a value.
		stdoutW, stderrW = secrets.writer(&stdoutBuf), secrets.writer(&stderrBuf)
	}
	cmd.Stdout = activity.Writer(stdoutW)
	cmd.Stderr = activity.Writer(stderrW)

	// A bytes.Buffer stdout means os/exec reads through an OS pipe, and
	// cmd.Wait() blocks until the LAST holder of that pipe exits — which is not
	// the shell if the shell spawned something that outlives it. Bound that
	// wait, or a finished command hangs for a grandchild's lifetime and
	// TimeoutMs stops bounding anything. Shared with LocalClient.RunCommand so
	// the two paths cannot bound it differently.
	cmd.WaitDelay = daemon.ExecWaitDelay

	// Its own cgroup with a process limit where the machine allows, so a
	// runaway command fails alone (internal/proctree), and a cancel's
	// escalation reaches everything it started, wherever it went (below).
	// After the heavy-slot and sandbox rewrites above, which change what cmd
	// execs.
	tree := proctree.Default().Prepare(cmd, proctree.Owner{ChatID: req.ChatID, Command: req.Command, CPUWeight: req.CPUWeight, CPUTier: req.CPUTier})

	// Cancellation terminates the process GROUP (set just above) and escalates
	// to a kill only after ExecGraceDelay, instead of os/exec's default of an
	// immediate SIGKILL that runs no signal handler and loses every cleanup
	// the child would have done. Shared with LocalClient.RunCommand so the two
	// exec paths cannot drift on cancellation behaviour either.
	//
	// Not stopped with defer: this command may be ADOPTED into the background
	// manager below, outliving this function, and the timer must stay armed
	// for as long as cancellation can still fire. It is stopped on every path
	// where this function owns the command through to completion.
	stopGrace := osutil.ApplyGracefulCancelIn(cmd, daemon.ExecGraceDelay, tree)

	// Snapshot the cgroup's oom_kill counter so a SIGKILL during the
	// command's lifetime can be attributed to the kernel OOM killer.
	// Invalid (and therefore inert) on hosts without cgroup v2 accounting.
	oomSnap := memReader.SnapshotOOMKills()

	start := time.Now()
	err = tree.Start(deadline.Context(), cmd)
	// The child holds its own copies of the sandbox's descriptors now.
	credsandbox.Release(cmd)
	if err == nil {
		running.Started(cmd.Process)
		// Steer the OOM killer toward the workload, away from the daemon.
		steerOOMKiller(cmd)

		// Wait in a goroutine so the command can be detached into a background
		// process while it is still running. cmd.Wait() may be called exactly
		// once, so its result travels on this channel and is handed to the
		// background manager on adoption — never waited on twice.
		waitCh := make(chan error, 1)
		go func() { waitCh <- cmd.Wait() }()

		// A command with secrets is never moved to the background: the
		// background manager keeps output unmasked and outlives the values.
		if secrets != nil {
			err = <-waitCh
			tree.Release()
		} else if bgResp, backgrounded := daemon.PollForBackgroundDetach(ctx, daemon.DetachOptions{
			Cmd:         cmd,
			Command:     req.Command,
			WorkingDir:  req.WorkingDir,
			StartTime:   start,
			StdoutBuf:   &stdoutBuf,
			StderrBuf:   &stderrBuf,
			WaitErrCh:   waitCh,
			Tree:        tree,
			ChatID:      req.ChatID,
			ThreadID:    req.ThreadID,
			Credentials: credentials,
			KeepAlive:   req.KeepAlive,
			Activity:    activity,
		}); backgrounded {
			// Adopted: the background manager owns the command now. Release
			// the foreground deadline so neither the timeout nor this return
			// stops it; the grace timer stays armed rather than being stopped.
			deadline.Release()
			return json.Marshal(bgResp)
		} else {
			err = <-waitCh
			tree.Release()
		}
	}
	// Finished: nothing may stop it now, and Err() below stays the reason it
	// was stopped, if it was.
	deadline.Release()
	stopGrace()
	duration := time.Since(start)
	if secrets != nil {
		// Write back what the maskers held for a match across writes, before
		// the buffers are read.
		secrets.flush()
	}

	// Shared with LocalClient.RunCommand so the two exec paths cannot drift on
	// what a failure looks like — see daemon.ClassifyExecOutcome.
	outcome := daemon.ClassifyExecOutcome(err, deadline.Err(), stdoutBuf.String(), stderrBuf.String(), memReader, oomSnap, diskwatch.Default())
	outcome.NoteHeavyTimeout(heavy)
	outcome.NoteThreadLimit(tree.LimitNote())
	if outcome.ExitCode != 0 {
		// The idle reclaim removed this directory's node_modules or build
		// output: say so, or "Cannot find module" reads like a broken checkout.
		outcome.NoteRemovedOutput(idleReclaimNote(req.WorkingDir))
	}

	logExecFinished(outcome, duration)

	resp := daemon.CommandResult{
		Stdout:           stdoutBuf.String(),
		Stderr:           outcome.Stderr,
		DurationMs:       duration.Milliseconds(),
		ExitCode:         outcome.ExitCode,
		TimedOut:         outcome.TimedOut,
		OOMKilled:        outcome.OOMKilled,
		OutputIncomplete: outcome.OutputIncomplete,
		Usage:            tree.Usage(cmd.ProcessState),
	}
	resp.Combined = daemon.CombineOutput(resp.Stdout, resp.Stderr)
	if secrets != nil {
		// The streams were masked as written; the notes classification
		// added to stderr were not.
		resp.Stderr = secrets.masker.String(resp.Stderr)
		resp.Combined = secrets.masker.String(resp.Combined)
		secretAudit.finish(resp.ExitCode, duration, resp.TimedOut)
	}

	return json.Marshal(resp)
}

// execChildEnv is exec.run's child environment: the daemon's, constructed for
// the credentials mode, then the gh shim, then the stored secrets.
func execChildEnv(ctx context.Context, reqEnv map[string]string, credentials string, secrets *openedSecrets) []string {
	env := daemonpolicy.ChildEnv(ctx, reqEnv, credentials)
	// A chat's command finds the gh shim first on PATH, so a pull request it
	// opens with `gh pr create` names the chat (internal/ghshim).
	env = ghshim.Default().Env(env)
	// The secrets go last, after credentials were stripped above, so
	// `credentials: none` cannot strip them; os/exec uses a key's last value.
	if secrets != nil {
		env = append(env, secrets.env...)
	}
	return env
}

// =============================================================================
// exec.bg_start — start a background process
// =============================================================================

func handleExecBGStart(ctx context.Context, payload []byte) ([]byte, error) {
	var req daemon.RunCommandRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}
	// The background manager keeps output unmasked and outlives the values,
	// so a command with secrets runs in the foreground only (exec.run).
	if req.SecretEnv != nil {
		return nil, errSecretExecBackground
	}

	workingDir, err := execDir(ctx, req.WorkingDir)
	if err != nil {
		return nil, err
	}
	req.WorkingDir = workingDir
	// Held until the process is in the background registry, which then
	// holds the worktree it runs in for its whole lifetime (managedRecoveryUse).
	releaseRecovery, err := beginRecoveryWorkIn(req.WorkingDir)
	if err != nil {
		return nil, err
	}
	defer releaseRecovery()
	credentials, err := daemonpolicy.ParseCredentials(req.Credentials)
	if err != nil {
		return nil, err
	}

	mgr := shell.GetBackgroundManager()
	process, err := mgr.StartProcess(ctx, shell.StartProcessOptions{
		Command:     req.Command,
		Argv:        req.Argv,
		WorkingDir:  req.WorkingDir,
		Env:         req.Env,
		Credentials: credentials,
		Writable:    req.SandboxWritable(),
		// Tag the process with the grant that started it, so a later
		// bg_output/bg_kill from a different connector cannot reach it.
		// Empty for first-party callers.
		GrantID:        daemonpolicy.GrantIDFromContext(ctx),
		HeavyGate:      heavyGateRef.Load(),
		Heavy:          req.Heavy,
		WorktreeID:     req.WorktreeID,
		PackageCommand: req.PackageCommand,
		AgentID:        req.ChatID,
		// The chat that started it, so the idle reaper may stop it once
		// that chat has finished (shell/background_reaper.go).
		ChatID:    req.ChatID,
		ThreadID:  req.ThreadID,
		KeepAlive: req.KeepAlive,
		// Its run's CPU weight and tier, for its cgroup.
		CPUWeight: req.CPUWeight,
		CPUTier:   req.CPUTier,
	})
	if err != nil {
		return nil, fmt.Errorf("start background: %w", err)
	}

	resp := struct {
		ProcessID string `json:"process_id"`
	}{
		ProcessID: process.ID,
	}
	return json.Marshal(resp)
}

// =============================================================================
// exec.bg_output — retrieve output from a background process
// =============================================================================

type execBGOutputRequest struct {
	ProcessID string             `json:"process_id"`
	Opts      *daemon.OutputOpts `json:"opts,omitempty"`

	Scope *daemonpolicy.ProcessScope `json:"process_scope,omitempty"`
}

func handleExecBGOutput(ctx context.Context, payload []byte) ([]byte, error) {
	var req execBGOutputRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	mgr := shell.GetBackgroundManager()

	// Ownership first: process ids are not secrets, and a connector must not
	// be able to read the output of the user's own build or test run, nor an
	// agent that of a process outside its scope.
	if _, err := mgr.GetProcessFor(req.ProcessID, daemonpolicy.GrantIDFromContext(ctx), req.Scope); err != nil {
		return nil, err
	}

	combined, err := mgr.GetCombinedOutput(req.ProcessID)
	if err != nil {
		return nil, fmt.Errorf("get output: %w", err)
	}

	if req.Opts != nil && req.Opts.Lines {
		lines := make([]daemon.ProcessOutputLine, len(combined))
		total := 0
		for i, line := range combined {
			lines[i] = daemon.ProcessOutputLine{Stream: line.Type, Text: line.Text}
			total += len(line.Text) + 1
		}
		return json.Marshal(daemon.ProcessOutput{Lines: lines, NextOffset: total, TotalBytes: total})
	}

	// Build the full combined output string
	var sb strings.Builder
	for _, line := range combined {
		sb.WriteString(line.Text)
		sb.WriteByte('\n')
	}
	fullOutput := sb.String()
	totalBytes := len(fullOutput)

	// Apply opts
	var offset, limit int
	if req.Opts != nil {
		offset = req.Opts.Offset
		limit = req.Opts.Limit

		if req.Opts.TailLines > 0 {
			lines := strings.Split(strings.TrimRight(fullOutput, "\n"), "\n")
			start := len(lines) - req.Opts.TailLines
			if start < 0 {
				start = 0
			}
			fullOutput = strings.Join(lines[start:], "\n") + "\n"
			return json.Marshal(daemon.ProcessOutput{
				Output:     fullOutput,
				HasMore:    false,
				NextOffset: totalBytes,
				TotalBytes: totalBytes,
			})
		}

		if req.Opts.Regex != "" {
			// Filter by regex
			re, err := compileRegexForOutput(req.Opts.Regex)
			if err != nil {
				return nil, fmt.Errorf("invalid regex: %w", err)
			}
			lines := strings.Split(strings.TrimRight(fullOutput, "\n"), "\n")
			var filtered []string
			for _, l := range lines {
				if re.MatchString(l) {
					filtered = append(filtered, l)
				}
			}
			fullOutput = strings.Join(filtered, "\n") + "\n"
			totalBytes = len(fullOutput)
		}
	}

	// Apply offset/limit
	result := fullOutput
	if offset > 0 {
		if offset >= len(fullOutput) {
			result = ""
		} else {
			result = fullOutput[offset:]
		}
	}

	hasMore := false
	if limit > 0 && len(result) > limit {
		result = result[:limit]
		hasMore = true
	}

	nextOffset := offset + len(result)

	resp := daemon.ProcessOutput{
		Output:     result,
		HasMore:    hasMore,
		NextOffset: nextOffset,
		TotalBytes: totalBytes,
	}
	return json.Marshal(resp)
}

func compileRegexForOutput(pattern string) (*regexp.Regexp, error) {
	return regexp.Compile(pattern)
}

// =============================================================================
// exec.bg_kill — kill a background process
// =============================================================================

type execBGKillRequest struct {
	ProcessID string                     `json:"process_id"`
	Scope     *daemonpolicy.ProcessScope `json:"process_scope,omitempty"`
}

func handleExecBGKill(ctx context.Context, payload []byte) ([]byte, error) {
	var req execBGKillRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	mgr := shell.GetBackgroundManager()

	// Killing someone else's process is worse than reading its output, so the
	// same ownership check applies.
	if _, err := mgr.GetProcessFor(req.ProcessID, daemonpolicy.GrantIDFromContext(ctx), req.Scope); err != nil {
		return nil, err
	}

	if err := mgr.KillProcess(req.ProcessID); err != nil {
		return nil, fmt.Errorf("kill process: %w", err)
	}
	return json.Marshal(struct{}{})
}

// =============================================================================
// exec.bg_status — lifecycle state of specific background processes
// =============================================================================

// handleExecBGStatus reports whether the named background processes are still
// running. The server's reconciler calls it to close backgrounded tool calls:
// the process lives only in this daemon's memory, so this is the only place
// its end can be learned.
//
// A process started under a different connector grant is reported Unknown,
// the same answer a missing one gets, so this cannot be used to probe for the
// existence of the user's own processes. First-party callers (no grant) see
// everything, which is the reconciler's case.
func handleExecBGStatus(ctx context.Context, payload []byte) ([]byte, error) {
	var req daemon.ProcessStatusRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	mgr := shell.GetBackgroundManager()
	grantID := daemonpolicy.GrantIDFromContext(ctx)

	// The server's word on each process's chat, for the idle reaper. Only
	// the server's own (first-party) poll may give it: a connector could
	// otherwise talk the reaper into stopping the user's processes.
	if grantID == "" && len(req.Chats) > 0 {
		verdicts := make(map[string]shell.ChatVerdict, len(req.Chats))
		for _, c := range req.Chats {
			verdicts[c.ProcessID] = shell.ChatVerdict{Running: c.Running, WorkspaceArchived: c.WorkspaceArchived}
		}
		mgr.RecordChatVerdicts(verdicts)
	}

	visible := req.ProcessIDs
	var hidden []string
	if grantID != "" {
		visible = visible[:0:0]
		for _, id := range req.ProcessIDs {
			if _, err := mgr.GetProcessFor(id, grantID, nil); err != nil {
				hidden = append(hidden, id)
				continue
			}
			visible = append(visible, id)
		}
	}

	outcomes, unknown := mgr.ProcessOutcomes(visible)
	resp := daemon.ProcessStatusResponse{
		Processes: make([]daemon.ProcessStatusInfo, 0, len(outcomes)),
		Unknown:   append(unknown, hidden...),
	}
	for _, id := range visible {
		outcome, ok := outcomes[id]
		if !ok {
			continue
		}
		resp.Processes = append(resp.Processes, daemon.ProcessStatusInfo{
			ID:       id,
			Status:   outcome.Status,
			ExitCode: outcome.ExitCode,
			EndTime:  outcome.EndTime,
			Usage:    outcome.Usage,
			PRURLs:   outcome.PRURLs,
		})
	}
	return json.Marshal(resp)
}

// =============================================================================
// exec.bg_list — list the background processes the caller may use
// =============================================================================

func handleExecBGList(_ context.Context, payload []byte) ([]byte, error) {
	var req daemon.ListProcessesRequest
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, fmt.Errorf("invalid payload: %w", err)
		}
	}
	mgr := shell.GetBackgroundManager()
	processes := mgr.GetAllProcesses()

	// Stamp the daemon's control-plane identity so the orchestrator can build
	// the env-aware proxied preview URL for a detected dev-server port.
	daemonID := DaemonIdentity()

	result := make([]*daemon.ProcessInfo, 0, len(processes))
	for _, p := range processes {
		if !req.Scope.Allows(p.Owner()) {
			continue
		}
		live := p.Live()
		info := &daemon.ProcessInfo{
			ID:             p.ID,
			Command:        p.Command,
			Status:         live.Status,
			ExitCode:       live.ExitCode,
			StartTime:      p.StartTime,
			EndTime:        live.EndTime,
			Ports:          shellPortsToDaemon(live.Ports),
			DaemonID:       daemonID,
			WorkingDir:     p.WorkingDir,
			WorktreeID:     p.WorktreeID,
			PackageCommand: p.PackageCommand,
		}
		daemon.StampReapOutlook(info, mgr, p)
		result = append(result, info)
	}
	return json.Marshal(result)
}

// =============================================================================
// exec.bg_touch — an agent used these background processes
// =============================================================================

// handleExecBGTouch resets the idle time of the named processes: an agent
// read, waited on, listed or killed them, so they are not left behind. A
// connector or an agent reaches only what bg_output and bg_kill let it.
func handleExecBGTouch(ctx context.Context, payload []byte) ([]byte, error) {
	var req daemon.TouchProcessesRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}
	shell.GetBackgroundManager().TouchFor(daemonpolicy.GrantIDFromContext(ctx), req.Scope, req.ProcessIDs...)
	return json.Marshal(struct{}{})
}

// shellPortsToDaemon converts the shell package's PortInfo to the daemon wire
// type so listening-port info (with bind address) survives the RPC to the
// orchestrator, which decides which are publicly bound and previewable.
func shellPortsToDaemon(ports []shell.PortInfo) []daemon.PortInfo {
	if len(ports) == 0 {
		return nil
	}
	out := make([]daemon.PortInfo, len(ports))
	for i, p := range ports {
		out[i] = daemon.PortInfo{
			Port:     p.Port,
			Protocol: p.Protocol,
			State:    p.State,
			Address:  p.Address,
		}
	}
	return out
}
