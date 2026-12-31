// Copyright (c) 2025 Reliant Labs. All rights reserved.
package reconciliation

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/reliant/internal/commandusage"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/daemonactivity"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

// BackgroundProcessDaemons is how the reconciler reaches the daemons that run
// backgrounded tool calls. Declared here, at the consumer, and kept to the two
// questions the sweep asks: "what happened to these processes" and "which
// daemons could be running them".
type BackgroundProcessDaemons interface {
	// SendDaemonCommandToDaemon runs a command on ONE named daemon of the user.
	SendDaemonCommandToDaemon(ctx context.Context, userID, daemonID, commandType string, payload []byte, timeoutMs int32) ([]byte, error)
	// ConnectedDaemonIDs lists the user's daemons that are reachable now.
	ConnectedDaemonIDs(ctx context.Context, userID string) ([]string, error)
}

// backgroundProcessDaemonsHolder boxes the interface so it can sit behind an
// atomic.Pointer.
type backgroundProcessDaemonsHolder struct {
	daemons BackgroundProcessDaemons
}

// SetBackgroundProcessDaemons enables the backgrounded-process sweep. Without
// it the sweep is skipped: the reconciler then has no way to learn that a
// process ended, and must not guess. Safe to call while the poll loop runs.
func (r *Reconciler) SetBackgroundProcessDaemons(d BackgroundProcessDaemons) {
	if d == nil {
		r.bgDaemons.Store(nil)
		return
	}
	r.bgDaemons.Store(&backgroundProcessDaemonsHolder{daemons: d})
}

// backgroundProcessDaemons returns the configured daemons, or nil.
func (r *Reconciler) backgroundProcessDaemons() BackgroundProcessDaemons {
	if h := r.bgDaemons.Load(); h != nil {
		return h.daemons
	}
	return nil
}

const (
	// bgStatusTimeoutMs bounds one exec.bg_status round trip. The command
	// reads an in-memory table and does no OS work, so anything slower is a
	// daemon that is not answering; the next pass asks again.
	bgStatusTimeoutMs int32 = 5_000

	// bgStatusBatchSize bounds the ids in one exec.bg_status payload, keeping
	// the request far below the transport's chunking threshold however many
	// calls one daemon owns.
	bgStatusBatchSize = 500

	// followUnreachableFor is how long the process of a call that is over is
	// followed while its daemon cannot be reached. A person's own machine can
	// be away for weeks.
	followUnreachableFor = 30 * 24 * time.Hour

	// processGoneMessage is recorded on a call whose daemon no longer tracks
	// its process. Every way to get there ends the process: a daemon restart
	// kills its children on the way down (KillAllRunning) and starts with an
	// empty registry, and a deleted daemon's machine is gone.
	processGoneMessage = "background process is no longer running on its machine; it was stopped when the daemon restarted or was removed"
)

// reconcileBackgroundedProcesses closes backgrounded tool calls whose process
// has ended.
//
// A backgrounded call (status 6) hands its command to a process that lives in
// ONE daemon's memory. Nothing told the server when that process exited: the
// daemon has no database, and no code path ever moved these rows. Every
// backgrounded shell call therefore stayed at status 6 forever — 4,213 of them
// on one dev database, the oldest two months old — and every chat snapshot
// shipped them as live work, 647 on a single chat open.
//
// This is the one place that settles them, and it is durable by construction:
// it re-derives each call's fate from the daemon that owns it on every pass,
// so a daemon that was offline when its process exited is caught on the pass
// after it reconnects, and a missed message cannot strand a call.
//
// Per call, keyed on (daemon_id, background_process_id):
//
//   - the daemon reports the process ended → close with its real outcome
//     (exit 0 → Completed; anything else → Failed);
//   - the daemon does not know the process → Cancelled. The registry is
//     in-memory, so a daemon that restarted has forgotten it, and the restart
//     killed it;
//   - the daemon row is gone → Cancelled. The owner went away;
//   - the daemon is unreachable → left alone. Unknown is not ended.
//
// A call without a process id is left alone while its chat has a run in
// progress: the id may still be on its way (awaitsProcessID).
//
// A call that something closed while its command moved to the background is
// asked about in the same way (FollowedSince), so its process is not orphaned.
// Where another call would be closed, only the following ends. It also ends
// while the daemon is unreachable, followUnreachableFor after it began.
//
// Rows from before daemon_id was recorded name no daemon. Those close only
// when EVERY connected daemon of the user affirmatively does not know the
// process (or the user has no daemon at all), and never on an error: closing a
// live dev server would be a lie the user cannot undo.
//
// The same question carries the server's word on each process's chat to its
// owning daemon (chatStates): whether the chat has a run in progress, and
// whether its workspace is archived. The daemon's idle reaper stops a
// process left idle by a finished chat only while it keeps hearing that, so
// the chat's state costs no round trip of its own (shell/background_reaper.go).
func (r *Reconciler) reconcileBackgroundedProcesses(ctx context.Context, stats *passStats) (int, error) {
	daemons := r.backgroundProcessDaemons()
	if daemons == nil {
		return 0, nil
	}
	calls, err := r.toolCalls.ListBackgroundedProcessToolCalls(ctx)
	if err != nil {
		logPassFailure(ctx, "[Reconciler] Failed to list backgrounded process tool calls", err)
		return 0, fmt.Errorf("failed to list backgrounded process tool calls: %w", err)
	}
	if len(calls) == 0 {
		return 0, nil
	}

	// Group by owner. A call with a recorded daemon is asked of that daemon;
	// one without is asked of every connected daemon of its user.
	type daemonKey struct{ userID, daemonID string }
	byDaemon := map[daemonKey][]*db.BackgroundedProcessCall{}
	unattributedByUser := map[string][]*db.BackgroundedProcessCall{}
	for _, call := range calls {
		if call.DaemonID != nil && *call.DaemonID != "" {
			k := daemonKey{call.UserID, *call.DaemonID}
			byDaemon[k] = append(byDaemon[k], call)
			continue
		}
		unattributedByUser[call.UserID] = append(unattributedByUser[call.UserID], call)
	}

	closed := 0
	for k, owned := range byDaemon {
		closed += r.settleOwnedProcesses(ctx, stats, daemons, k.userID, k.daemonID, owned)
	}
	for userID, unattributed := range unattributedByUser {
		closed += r.settleUnattributedProcesses(ctx, stats, daemons, userID, unattributed)
	}

	if closed > 0 {
		logging.InfoContext(ctx, "[Reconciler] Closed backgrounded tool calls whose process had ended", "rows", closed)
	}
	return closed, nil
}

// settleOwnedProcesses closes the calls whose process ran on daemonID.
func (r *Reconciler) settleOwnedProcesses(ctx context.Context, stats *passStats, daemons BackgroundProcessDaemons, userID, daemonID string, calls []*db.BackgroundedProcessCall) int {
	row, err := r.daemons.GetDaemon(ctx, daemonID)
	if svcerr.IsNotFound(err) {
		// The daemon was deleted, and its processes with it.
		closed := 0
		for _, call := range calls {
			if r.closeBackgroundedCall(ctx, stats, call, core.ToolCallStatusCancelled, processGoneMessage, nil) {
				closed++
			}
		}
		return closed
	}

	withoutProcess, byProcess := splitByProcessID(calls)
	statuses, unknown, ok := askDaemon(ctx, daemons, userID, daemonID, keys(byProcess), chatStates(byProcess))
	if !ok {
		// Unreachable: ask again next pass, but not for ever about a call
		// that is over.
		for _, call := range calls {
			if call.FollowedSince != nil && r.clock().Sub(*call.FollowedSince) > followUnreachableFor {
				r.stopFollowing(ctx, call)
			}
		}
		return 0
	}

	closed := 0
	var running []*db.BackgroundedProcessCall
	for processID, info := range statuses {
		status, message, ended := outcomeOfProcess(info)
		if !ended {
			running = append(running, byProcess[processID]...)
			continue
		}
		for _, call := range byProcess[processID] {
			r.linkProcessPRs(ctx, call, info.PRURLs)
			if r.closeBackgroundedCall(ctx, stats, call, status, message, info.Usage) {
				closed++
			}
		}
	}
	for _, processID := range unknown {
		for _, call := range byProcess[processID] {
			if r.closeBackgroundedCall(ctx, stats, call, core.ToolCallStatusCancelled, processGoneMessage, nil) {
				closed++
			}
		}
	}
	daemonType := ""
	if err == nil && row != nil && row.DaemonType != nil {
		daemonType = *row.DaemonType
	}
	r.reassertHeldRunWork(ctx, userID, daemonID, daemonType, running)
	// A recorded daemon but no process id: the backgrounding never reported
	// one. The daemon is reachable, so it is up — but nothing addressable is
	// left to ask about, and nothing will ever report for this call, unless
	// its chat still runs (awaitsProcessID).
	for _, call := range withoutProcess {
		if awaitsProcessID(call) {
			continue
		}
		if r.closeBackgroundedCall(ctx, stats, call, core.ToolCallStatusCancelled, processGoneMessage, nil) {
			closed++
		}
	}
	return closed
}

// settleUnattributedProcesses closes calls that name no daemon, on proof only.
func (r *Reconciler) settleUnattributedProcesses(ctx context.Context, stats *passStats, daemons BackgroundProcessDaemons, userID string, calls []*db.BackgroundedProcessCall) int {
	daemonIDs, err := daemons.ConnectedDaemonIDs(ctx, userID)
	if err != nil {
		logging.WarnContext(ctx, "[Reconciler] Could not list connected daemons; leaving unattributed backgrounded calls alone",
			"userID", userID, "error", err)
		return 0
	}
	if len(daemonIDs) == 0 {
		// Nothing is connected right now. Absence of a connection is not
		// proof the process ended (the machine may be asleep), so wait.
		return 0
	}

	withoutProcess, byProcess := splitByProcessID(calls)
	processIDs := keys(byProcess)

	// A process is provably gone only if EVERY connected daemon answered and
	// none of them is tracking it. One silent daemon could be the owner.
	running := map[string]*daemon.ProcessStatusInfo{}
	for _, daemonID := range daemonIDs {
		// No chat states: nothing says which daemon runs these, and the
		// word on a chat is meant for the one that does.
		statuses, _, ok := askDaemon(ctx, daemons, userID, daemonID, processIDs, nil)
		if !ok {
			return 0
		}
		for id, info := range statuses {
			running[id] = info
		}
	}

	closed := 0
	for processID, owned := range byProcess {
		status, message := core.ToolCallStatusCancelled, processGoneMessage
		var used *commandusage.Usage
		var prURLs []string
		if info, tracked := running[processID]; tracked {
			var ended bool
			if status, message, ended = outcomeOfProcess(info); !ended {
				continue
			}
			used, prURLs = info.Usage, info.PRURLs
		}
		for _, call := range owned {
			r.linkProcessPRs(ctx, call, prURLs)
			if r.closeBackgroundedCall(ctx, stats, call, status, message, used) {
				closed++
			}
		}
	}
	// No process id and no daemon: nothing names the process at all, and
	// every daemon that could own it is reachable — nothing will ever report,
	// unless its chat still runs (awaitsProcessID).
	for _, call := range withoutProcess {
		if awaitsProcessID(call) {
			continue
		}
		if r.closeBackgroundedCall(ctx, stats, call, core.ToolCallStatusCancelled, processGoneMessage, nil) {
			closed++
		}
	}
	return closed
}

// awaitsProcessID: call names no process, and may be about to.
// ConvertToBackground marks a call BACKGROUNDED when it asks the daemon to move
// the command to the background; the process id comes with the tool's result,
// through the run of its chat. While that run goes on the command may be
// running, and closing its call would report a live process as gone.
func awaitsProcessID(call *db.BackgroundedProcessCall) bool {
	return call.ChatRunning
}

// chatStates is the word on each process's chat that exec.bg_status carries to
// the daemon's idle reaper: a process is "running" while ANY call behind it
// belongs to a chat with a run in progress, and its workspace archived when
// any says so (one process backs one call in practice).
func chatStates(byProcess map[string][]*db.BackgroundedProcessCall) map[string]daemon.ProcessChatState {
	states := make(map[string]daemon.ProcessChatState, len(byProcess))
	for processID, calls := range byProcess {
		state := daemon.ProcessChatState{ProcessID: processID}
		for _, call := range calls {
			state.Running = state.Running || call.ChatRunning
			state.WorkspaceArchived = state.WorkspaceArchived || call.WorkspaceArchived
		}
		states[processID] = state
	}
	return states
}

// askDaemon runs exec.bg_status on one daemon, telling it what chats holds
// about each process's chat. With no process to ask about it still asks, for
// the answer that the daemon is up. ok is false when the daemon could not answer;
// the caller must then treat every process as unknown-fate, NOT as gone.
func askDaemon(ctx context.Context, daemons BackgroundProcessDaemons, userID, daemonID string, processIDs []string, chats map[string]daemon.ProcessChatState) (map[string]*daemon.ProcessStatusInfo, []string, bool) {
	statuses := map[string]*daemon.ProcessStatusInfo{}
	var unknown []string
	for start := 0; start == 0 || start < len(processIDs); start += bgStatusBatchSize {
		end := min(start+bgStatusBatchSize, len(processIDs))
		req := daemon.ProcessStatusRequest{ProcessIDs: processIDs[start:end]}
		for _, id := range req.ProcessIDs {
			if state, ok := chats[id]; ok {
				req.Chats = append(req.Chats, state)
			}
		}
		payload, err := json.Marshal(req)
		if err != nil {
			return nil, nil, false
		}
		raw, err := daemons.SendDaemonCommandToDaemon(ctx, userID, daemonID, "exec.bg_status", payload, bgStatusTimeoutMs)
		if err != nil {
			logging.DebugContext(ctx, "[Reconciler] Daemon did not answer exec.bg_status; will retry next pass",
				"daemonID", daemonID, "error", err)
			return nil, nil, false
		}
		var resp daemon.ProcessStatusResponse
		if err := json.Unmarshal(raw, &resp); err != nil {
			logging.WarnContext(ctx, "[Reconciler] Unreadable exec.bg_status response", "daemonID", daemonID, "error", err)
			return nil, nil, false
		}
		for i := range resp.Processes {
			statuses[resp.Processes[i].ID] = &resp.Processes[i]
		}
		unknown = append(unknown, resp.Unknown...)
	}
	return statuses, unknown, true
}

// outcomeOfProcess maps a daemon-reported process state to the terminal status
// of the tool call that started it. ended is false while it still runs.
func outcomeOfProcess(info *daemon.ProcessStatusInfo) (status core.ToolCallStatus, message string, ended bool) {
	switch info.Status {
	case "running", "":
		return 0, "", false
	case "completed":
		if info.ExitCode == nil || *info.ExitCode == 0 {
			return core.ToolCallStatusCompleted, "", true
		}
		return core.ToolCallStatusFailed, fmt.Sprintf("background process exited with code %d", *info.ExitCode), true
	case "failed":
		if info.ExitCode != nil {
			return core.ToolCallStatusFailed, fmt.Sprintf("background process exited with code %d", *info.ExitCode), true
		}
		return core.ToolCallStatusFailed, "background process failed", true
	case "killed", "killed_externally":
		// A kill is something someone did to the process, not an error it
		// produced: the same reading CancelToolCall gives a user's stop.
		return core.ToolCallStatusCancelled, "background process was killed", true
	case "stale":
		// A record the daemon restored after a restart that lost the process
		// (shell/background_journal.go): the same fate as an id it has no
		// record of at all.
		return core.ToolCallStatusCancelled, processGoneMessage, true
	default:
		return core.ToolCallStatusFailed, fmt.Sprintf("background process ended (%s)", info.Status), true
	}
}

// linkProcessPRs links call's chat to the pull requests its ended process
// reported opening. It comes before the close, which is the last time anyone
// asks about the process, and also for a call that was over before its process
// (FollowedSince). A failure is logged and the call still closes: a call must
// not stay open over a link.
func (r *Reconciler) linkProcessPRs(ctx context.Context, call *db.BackgroundedProcessCall, urls []string) {
	if r.prLinks == nil || len(urls) == 0 {
		return
	}
	runID, err := r.toolCalls.ToolCallRunID(ctx, call.ChatID, call.ToolCallID)
	if err != nil {
		logging.WarnContext(ctx, "[Reconciler] Could not read the run of a background command that opened a pull request; linking without it",
			"toolCallID", call.ToolCallID, "error", err)
	}
	if _, err := r.prLinks.LinkShellPRs(ctx, call.ChatID, runID, urls); err != nil {
		logging.WarnContext(ctx, "[Reconciler] Could not link a background command's pull requests to its chat",
			"toolCallID", call.ToolCallID, "error", err)
	}
}

// closeBackgroundedCall moves one call off BACKGROUNDED and tells any open
// client. Returns whether the row was written.
//
// Only a row still BACKGROUNDED is closed: one that ended since it was listed,
// a user's cancel for example, needs no status event. The read decides that
// alone. If the call ends after it, UpsertToolCallStatus keeps that end.
//
// Through UpsertToolCallStatus, so the write inherits what earlier transitions
// recorded (started_at, the process and daemon ids). A status event follows
// the write: without it an open chat keeps showing the process as running
// until reload.
//
// A call that was over before its process (FollowedSince) keeps the end it has;
// only the following of its process ends.
func (r *Reconciler) closeBackgroundedCall(ctx context.Context, stats *passStats, call *db.BackgroundedProcessCall, status core.ToolCallStatus, message string, used *commandusage.Usage) bool {
	if call.FollowedSince != nil {
		r.stopFollowing(ctx, call)
		return false
	}
	if existing, err := r.repo.GetToolCall(ctx, call.ToolCallID); err == nil && existing != nil &&
		existing.Status != core.ToolCallStatusBackgrounded {
		return false
	}

	now := time.Now().UTC()
	row := &db.ToolCall{
		ID:          call.ToolCallID,
		ChatID:      call.ChatID,
		ToolName:    call.ToolName,
		Status:      status,
		CompletedAt: &now,
		UpdatedAt:   now,
	}
	if message != "" {
		row.ErrorMessage = &message
	}
	if used != nil {
		// Through Add: a negative figure is not one.
		var u commandusage.Usage
		u.Add(*used)
		row.CPUMs, row.PeakMemoryBytes, row.WrittenBytes = u.CPUMs, u.PeakMemoryBytes, u.WrittenBytes
	}
	if err := db.UpsertToolCallStatus(ctx, r.repo, row); err != nil {
		logging.ErrorContext(ctx, "[Reconciler] Failed to close backgrounded tool call",
			"toolCallID", call.ToolCallID, "status", status, "error", err)
		return false
	}

	if err := db.EmitToolCallUpdate(ctx, r.repo, call.ChatID, db.ToolCallUpdate{
		ToolCallID:  call.ToolCallID,
		ToolName:    call.ToolName,
		Status:      db.ToolCallStatus(toolCallStatusEventName(status)),
		Timestamp:   now.Format(time.RFC3339),
		CompletedAt: now.Format(time.RFC3339Nano),
	}); err != nil {
		// The durable row is what a reload and the snapshot read; the event
		// only spares an open client the wait.
		logging.WarnContext(ctx, "[Reconciler] Closed backgrounded tool call but could not emit its status",
			"toolCallID", call.ToolCallID, "error", err)
	}
	r.recordAnomaly(stats, anomalyBackgroundedProcessClosed)
	return true
}

// stopFollowing ends the following of a call's process. The call itself was
// over before.
func (r *Reconciler) stopFollowing(ctx context.Context, call *db.BackgroundedProcessCall) {
	if err := r.toolCalls.StopFollowingProcess(ctx, call.ToolCallID, call.BackgroundProcessID, call.DaemonID); err != nil {
		logging.ErrorContext(ctx, "[Reconciler] Failed to stop following a background process; the next pass tries again",
			"toolCallID", call.ToolCallID, "error", err)
	}
}

// toolCallStatusEventName is the chat_updates status string for a terminal
// durable status — the vocabulary the live stream uses.
func toolCallStatusEventName(status core.ToolCallStatus) string {
	switch status {
	case core.ToolCallStatusCompleted:
		return string(db.ToolCallStatusCompleted)
	case core.ToolCallStatusCancelled:
		return string(db.ToolCallStatusCancelled)
	default:
		return string(db.ToolCallStatusFailed)
	}
}

// splitByProcessID separates calls that name a process from those that do not.
func splitByProcessID(calls []*db.BackgroundedProcessCall) (without []*db.BackgroundedProcessCall, byProcess map[string][]*db.BackgroundedProcessCall) {
	byProcess = map[string][]*db.BackgroundedProcessCall{}
	for _, call := range calls {
		if call.BackgroundProcessID == nil || *call.BackgroundProcessID == "" {
			without = append(without, call)
			continue
		}
		id := *call.BackgroundProcessID
		byProcess[id] = append(byProcess[id], call)
	}
	return without, byProcess
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// ── A held run's background work keeps its machine awake ──────────────

// HeldRunActivity is where a held run's background work is published as
// machine activity. *daemonstate.Publisher is one; declared here, at the
// consumer.
type HeldRunActivity interface {
	Activity(ctx context.Context, daemonID, userID, daemonType, reason string)
}

// UsageLimitHolds says which chats have a thread parked on a provider usage
// limit. store.ProviderBackoffExtStore satisfies it.
type UsageLimitHolds interface {
	ListChatsHeldOnUsageLimit(ctx context.Context, chatIDs []string, since time.Time) ([]string, error)
}

type heldRunActivityHolder struct {
	pub   HeldRunActivity
	holds UsageLimitHolds
}

// SetHeldRunActivity enables reassertHeldRunWork: pub publishes the activity
// of a machine whose held run still has background work, and holds says which
// runs are held. Safe to call while the poll loop runs.
func (r *Reconciler) SetHeldRunActivity(pub HeldRunActivity, holds UsageLimitHolds) {
	if pub == nil || holds == nil {
		r.heldRunActivity.Store(nil)
		return
	}
	r.heldRunActivity.Store(&heldRunActivityHolder{pub: pub, holds: holds})
}

const (
	// heldRunAwakeFor bounds how long one usage-limit hold keeps its
	// background work's machine awake: a little over the 5-hour window most
	// holds are. A longer hold (a weekly limit) lets the machine sleep; the
	// run wakes it when it resumes.
	heldRunAwakeFor = 6 * time.Hour
	// heldRunProcessMaxAge bounds the process side: a backgrounded process
	// older than this (a dev server, a `while true` loop) is not the kind of
	// finite work a hold should keep alive.
	heldRunProcessMaxAge = 12 * time.Hour
)

// reassertHeldRunWork keeps daemonID awake while a process an agent
// backgrounded on it is still running and the agent's run is held on a
// provider usage limit (daemonactivity.ReasonHeldRunBackgroundWork).
//
// Without it the machine went idle 30 minutes into every hold: a held run
// sends the machine nothing, and a backgrounded process's own traffic is
// rightly not activity. On 2026-10-28 that suspended the machine three times
// in one night and killed a prod deploy mid-apply. running is the calls whose
// process the daemon just reported running, so this costs one SELECT on a pass
// that found running processes, and none otherwise.
func (r *Reconciler) reassertHeldRunWork(ctx context.Context, userID, daemonID, daemonType string, running []*db.BackgroundedProcessCall) {
	h := r.heldRunActivity.Load()
	if h == nil || len(running) == 0 {
		return
	}
	now := time.Now().UTC()
	var chatIDs []string
	seen := map[string]bool{}
	for _, call := range running {
		if call.RequestedAt.Before(now.Add(-heldRunProcessMaxAge)) || seen[call.ChatID] {
			continue
		}
		seen[call.ChatID] = true
		chatIDs = append(chatIDs, call.ChatID)
	}
	if len(chatIDs) == 0 {
		return
	}
	held, err := h.holds.ListChatsHeldOnUsageLimit(ctx, chatIDs, now.Add(-heldRunAwakeFor))
	if err != nil {
		logging.WarnContext(ctx, "[Reconciler] Could not read usage-limit holds; not keeping a held run's machine awake this pass",
			"daemonID", daemonID, "error", err)
		return
	}
	if len(held) == 0 {
		return
	}
	h.pub.Activity(ctx, daemonID, userID, daemonType, daemonactivity.ReasonHeldRunBackgroundWork)
	logging.DebugContext(ctx, "[Reconciler] Held run's background work keeps its machine awake",
		"daemonID", daemonID, "chats", held)
}
