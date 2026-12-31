// Copyright (c) 2026 Reliant Labs
package cmd

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	config "github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/stopcause"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonruntime"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonstate"
)

// `reliant daemon restart`: the owner of a self-hosted daemon restarts it
// onto the binary now installed — after `reliant update`, say — optionally
// letting what runs finish first (--drain). The daemon's half is
// daemonruntime's upgrade_owner.go; the contract between the two is
// daemonstate's restart.go.
//
// The CLI does not start the new daemon itself: `daemon start` runs in the
// foreground, and the process that started it — systemd, the desktop app —
// is what starts it again. The daemon exits with UpgradeExitCode, which every
// such supervisor treats as a failure to restart on (systemd's
// Restart=on-failure included), where a plain stop exits 0 and stays stopped.
// So a daemon with no supervisor is refused rather than left offline.

// maxRestartDrain is the longest --timeout: the daemon's own drain limit
// (daemonruntime upgradeMaxDrain, owner decision D5), which caps it anyway.
const maxRestartDrain = 10 * time.Minute

// Exit statuses of `reliant daemon restart` beyond 0 (restarted) and 1
// (refused or failed; the daemon was not stopped).
const (
	// restartExitNotBack: the daemon exited for the restart, and no new
	// daemon started within restartComeBackWait.
	restartExitNotBack = 3
	// restartExitStillRunning: the daemon did not exit by its drain
	// deadline (plus its own teardown bound).
	restartExitStillRunning = 4
)

// restartExitError carries one of the exit statuses above out of the command.
type restartExitError struct {
	code int
	err  error
}

func (e *restartExitError) Error() string { return e.err.Error() }
func (e *restartExitError) Unwrap() error { return e.err }

// ExitCode is the process exit status the CLI exits with.
func (e *restartExitError) ExitCode() int { return e.code }

// restartWaits are how long a restart waits on the daemon at each step; the
// tests shrink them.
type restartWaits struct {
	// ack: for the daemon to record the request (Upgrade.RequestID).
	ack time.Duration
	// exitSlack: past the drain deadline, for the daemon to exit; it covers
	// the daemon's own teardown bound (upgradeExitBackstop, 20s).
	exitSlack time.Duration
	// comeBack: for the supervisor to start a new daemon.
	comeBack time.Duration
	poll     time.Duration
}

var defaultRestartWaits = restartWaits{
	ack:       10 * time.Second,
	exitSlack: 30 * time.Second,
	comeBack:  time.Minute,
	poll:      250 * time.Millisecond,
}

// restartRequest is what the command asks for.
type restartRequest struct {
	drain   bool
	timeout time.Duration // 0: the daemon's own limit
	// interruptChats accepts pausing other chats' running tool calls
	// (--interrupting-chats); fromChat is the chat this command runs in
	// (RELIANT_CHAT_ID), whose own calls do not count.
	interruptChats bool
	fromChat       string
	// confirm asks the person at the terminal whether to pause the chats a
	// guarding daemon named; nil where there is no one to ask (no terminal,
	// or inside a chat, where an agent must pass --interrupting-chats).
	confirm func(chats []daemonstate.ChatCalls) bool
}

// restartDaemonProcess asks the daemon in state (read from dataDir) to restart
// and follows it until a new daemon is up. It never stops the daemon any
// other way: whatever it refuses, the daemon keeps running untouched.
func restartDaemonProcess(ctx context.Context, w io.Writer, pc processControl, dataDir string, state daemonstate.State, req restartRequest, waits restartWaits) error {
	pid := state.PID
	if !state.RestartRequests || daemonstate.RestartSignal == nil {
		build := ""
		if state.Revision != "" {
			build = " (build " + shortRevision(state.Revision) + ")"
		}
		return fmt.Errorf("daemon PID %d%s does not take restart requests: it predates `reliant daemon restart`, runs on Windows, "+
			"or is still waiting to be signed in. Nothing was stopped. Restart it the way it was started — "+
			"`sudo systemctl restart reliant-daemon` for a systemd service — which interrupts running commands", pid, build)
	}
	if state.Supervisor == "" {
		return fmt.Errorf("refusing to restart daemon PID %d: nothing would start it again. It was not started by a systemd service "+
			"or the desktop app, so once it exits this machine stays offline. Nothing was stopped. Stop it and start it again yourself "+
			"(`reliant daemon stop`, then `reliant daemon start`), or run it as a systemd service with Restart=on-failure. "+
			"If another supervisor restarts it when it exits non-zero, declare it in the daemon's environment: %s=<name>",
			pid, daemonstate.SupervisorEnv)
	}

	if !state.RestartGuard && !req.interruptChats {
		return fmt.Errorf("refusing to restart daemon PID %d: it predates the check for other chats' running tool calls, "+
			"so this cannot tell whose work a restart would pause. Nothing was stopped. "+
			"Run it again with --interrupting-chats to restart it anyway", pid)
	}

	id, err := newRestartRequestID()
	if err != nil {
		return err
	}
	if err := daemonstate.WriteRestartRequest(dataDir, daemonstate.RestartRequest{
		ID:             id,
		Drain:          req.drain,
		TimeoutMs:      req.timeout.Milliseconds(),
		RequestedAt:    time.Now().UTC(),
		InterruptChats: req.interruptChats,
		FromChat:       req.fromChat,
	}); err != nil {
		return fmt.Errorf("writing the restart request into %s: %w (run this as the user the daemon runs as)", dataDir, err)
	}
	if err := pc.signal(pid, daemonstate.RestartSignal.(syscall.Signal)); err != nil {
		_ = daemonstate.RemoveRestartRequest(dataDir)
		return fmt.Errorf("signalling daemon PID %d: %w. Nothing was stopped", pid, err)
	}
	announced := false
	announce := func() {
		if announced {
			return
		}
		announced = true
		if req.drain {
			window := maxRestartDrain
			if req.timeout > 0 {
				window = req.timeout
			}
			fmt.Fprintf(w, "Asked daemon PID %d to restart once its running tool calls and commands finish (at most %s)...\n", pid, window)
		} else {
			fmt.Fprintf(w, "Asked daemon PID %d to restart now...\n", pid)
		}
	}

	// The acknowledgement: the request's id in the record, or a daemon that
	// already restarted.
	acked, gone := false, false
	ackBy := time.Now().Add(waits.ack)
	var last *daemonstate.Upgrade
	for !acked {
		cur, readErr := daemonstate.Read(dataDir)
		switch {
		case readErr == nil && cur.Upgrade != nil && cur.Upgrade.RequestID == id:
			acked, last = true, cur.Upgrade
		case readErr == nil && cur.PID != pid:
			acked, gone = true, true
		case !pc.alive(pid):
			acked, gone = true, true
		}
		if acked {
			break
		}
		if !time.Now().Before(ackBy) {
			_ = daemonstate.RemoveRestartRequest(dataDir)
			return fmt.Errorf("daemon PID %d did not acknowledge the restart request within %s; nothing was stopped. "+
				"`reliant daemon logs` shows what it is doing", pid, waits.ack)
		}
		if err := sleepCtx(ctx, waits.poll); err != nil {
			_ = daemonstate.RemoveRestartRequest(dataDir)
			return fmt.Errorf("stopped waiting before daemon PID %d acknowledged the request: %w", pid, err)
		}
	}
	// Refused: other chats have calls running, and the request did not
	// accept pausing them. The daemon keeps serving untouched.
	if last != nil && last.State == daemonstate.UpgradeRefused {
		if req.confirm != nil && req.confirm(last.Chats) {
			req.interruptChats, req.confirm = true, nil
			return restartDaemonProcess(ctx, w, pc, dataDir, state, req, waits)
		}
		return fmt.Errorf("refusing to restart daemon PID %d: %s.\n%sNothing was stopped. "+
			"A restart pauses these chats' tool calls until the daemon is back (up to the drain's limit); "+
			"to do that anyway, run it again with --interrupting-chats", pid, otherChatsSummary(last.Chats), otherChatsList(last.Chats))
	}
	announce()
	if last != nil {
		printRestartProgress(w, last)
	}

	// The drain, until the process is gone. A daemon that has not said
	// when its drain ends is held to the longest one.
	fallback := time.Now().Add(maxRestartDrain)
	for !gone {
		if !pc.alive(pid) {
			break
		}
		cur, readErr := daemonstate.Read(dataDir)
		if readErr == nil && cur.PID != pid {
			break
		}
		if readErr == nil && cur.Upgrade != nil && cur.Upgrade.RequestID == id && restartProgressChanged(last, cur.Upgrade) {
			last = cur.Upgrade
			printRestartProgress(w, last)
		}
		deadline := fallback
		if last != nil && !last.Deadline.IsZero() {
			deadline = last.Deadline
		}
		if time.Now().After(deadline.Add(waits.exitSlack)) {
			return &restartExitError{code: restartExitStillRunning, err: fmt.Errorf(
				"daemon PID %d is still running %s past its drain deadline (%s), and refuses new tool calls until it exits. "+
					"`reliant daemon logs` shows why; `reliant daemon stop` stops it now, interrupting what runs",
				pid, waits.exitSlack, deadline.Local().Format(time.TimeOnly))}
		}
		if err := sleepCtx(ctx, waits.poll); err != nil {
			return fmt.Errorf("stopped waiting; daemon PID %d goes on with the restart by itself (`reliant daemon status` shows it): %w", pid, err)
		}
	}
	fmt.Fprintf(w, "Daemon PID %d exited to be restarted (status %d)\n", pid, daemonruntime.UpgradeExitCode)

	// The supervisor starts the next one, which rewrites the record.
	backBy := time.Now().Add(waits.comeBack)
	for {
		cur, readErr := daemonstate.Read(dataDir)
		if readErr == nil && cur.PID != pid && cur.PID > 0 && pc.alive(cur.PID) {
			fmt.Fprintf(w, "Daemon restarted: PID %d → %d (%s)\n", pid, cur.PID, cur.Supervisor)
			if cur.Executable != "" {
				binary := cur.Executable
				if cur.Revision != "" {
					binary += " @ " + shortRevision(cur.Revision)
				}
				fmt.Fprintf(w, "  Binary:   %s\n", binary)
			}
			fmt.Fprintln(w, "  `reliant daemon status` shows when it is connected again")
			return nil
		}
		if !time.Now().Before(backBy) {
			return &restartExitError{code: restartExitNotBack, err: fmt.Errorf(
				"daemon PID %d exited for the restart, but no new daemon started within %s. %s",
				pid, waits.comeBack, comeBackHint(state.Supervisor))}
		}
		if err := sleepCtx(ctx, waits.poll); err != nil {
			return fmt.Errorf("stopped waiting for the new daemon (`reliant daemon status` shows it): %w", err)
		}
	}
}

// otherChatsSummary is "3 other chats have 15 tool calls running here".
func otherChatsSummary(chats []daemonstate.ChatCalls) string {
	calls := 0
	for _, c := range chats {
		calls += c.Calls
	}
	return fmt.Sprintf("%d other chat(s) have %d tool call(s) running here", len(chats), calls)
}

// otherChatsList is one line per chat, for the refusal and the prompt.
func otherChatsList(chats []daemonstate.ChatCalls) string {
	var b strings.Builder
	for _, c := range chats {
		fmt.Fprintf(&b, "  chat %s: %d tool call(s)\n", c.ChatID, c.Calls)
	}
	return b.String()
}

// confirmInterruptingChats asks the person at the terminal whether to pause
// the chats a guarding daemon named. Anything but yes is no.
func confirmInterruptingChats(in io.Reader, w io.Writer) func([]daemonstate.ChatCalls) bool {
	return func(chats []daemonstate.ChatCalls) bool {
		fmt.Fprintf(w, "%s:\n%sA restart pauses their tool calls until the daemon is back. Restart anyway? [y/N] ",
			otherChatsSummary(chats), otherChatsList(chats))
		line, _ := bufio.NewReader(in).ReadString('\n')
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "y", "yes":
			return true
		}
		return false
	}
}

// restartProgressChanged reports whether the record says something new.
func restartProgressChanged(prev, cur *daemonstate.Upgrade) bool {
	return prev == nil || prev.State != cur.State || prev.Running != cur.Running || !prev.Deadline.Equal(cur.Deadline)
}

// printRestartProgress prints one line of the drain's progress.
func printRestartProgress(w io.Writer, up *daemonstate.Upgrade) {
	by := ""
	if !up.Deadline.IsZero() {
		by = ", restarting by " + up.Deadline.Local().Format(time.TimeOnly) + " at the latest"
	}
	switch up.State {
	case "updating":
		fmt.Fprintf(w, "  Draining: %d tool call(s) or command(s) running%s; new ones are refused and sent again after the restart\n", up.Running, by)
	case "drained":
		fmt.Fprintf(w, "  Drained: %s\n", up.Detail)
	default:
		fmt.Fprintf(w, "  %s: %s\n", up.State, up.Detail)
	}
}

// comeBackHint is what to check when no new daemon started.
func comeBackHint(supervisor string) string {
	if unit, ok := strings.CutPrefix(supervisor, "systemd:"); ok {
		return fmt.Sprintf("Check that %s restarts on failure (Restart=on-failure or Restart=always): "+
			"`systemctl status %s` (`systemctl --user status %s` for a user service)", unit, unit, unit)
	}
	if supervisor == daemonstate.SupervisorElectron {
		return "The desktop app starts it again while it runs; open Reliant"
	}
	return fmt.Sprintf("Check %s, which should have started it again", supervisor)
}

func shortRevision(rev string) string {
	if len(rev) > 12 {
		return rev[:12]
	}
	return rev
}

func newRestartRequestID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("naming the restart request: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// restartRequestSignals is how `daemon start` hears its owner's restart
// requests: daemonstate.RestartSignal, nil where there is none (Windows).
// stop ends the subscription.
func restartRequestSignals() (signals <-chan os.Signal, stop func()) {
	if daemonstate.RestartSignal == nil {
		return nil, func() {}
	}
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, daemonstate.RestartSignal)
	return ch, func() { signal.Stop(ch) }
}

// restartSupervisor is what starts this daemon again after it exits for a
// restart (daemonstate.State.Supervisor): the parent that declared itself
// (daemonstate.SupervisorEnv), else the systemd service running it, else ""
// (nothing known).
func restartSupervisor() string {
	if s := strings.TrimSpace(daemonSupervisor()); s != "" {
		return s
	}
	if unit := stopcause.ServiceUnit("/proc", os.Getpid(), os.Getppid()); unit != "" {
		return "systemd:" + unit
	}
	return ""
}

func newDaemonRestartCmd() *cobra.Command {
	var (
		drain          bool
		timeout        time.Duration
		interruptChats bool
	)

	cmd := &cobra.Command{
		Use:   "restart",
		Short: "Restart the tools daemon onto the installed binary, optionally letting running commands finish",
		Long: `Asks the running tools daemon to restart, and waits until a new daemon has
started. Run it after 'reliant update' to move a daemon onto the new binary.

With --drain the daemon first stops taking new tool calls (they are sent again
once it is back) and lets the running tool calls and commands finish, for at
most --timeout (10 minutes, also the most allowed). Without --drain it restarts
at once, interrupting them as a stop would. Either way background processes end
with the daemon, as at any stop.

The daemon exits with status 75, and what started it starts it again: a systemd
service with Restart=on-failure (or always), or the desktop app. So restart
refuses a daemon nothing would start again — one run in a terminal, tmux or
nohup — and stops nothing; stop and start that one yourself. A daemon whose
supervisor is something else (runit, a container restart policy) can declare it
with RELIANT_SUPERVISOR=<name> in its environment.

Restart refuses, and stops nothing, while other chats have tool calls running
on the daemon: a restart pauses each of them until it is back, up to the
drain's limit. It lists those chats; --interrupting-chats restarts anyway. At a
terminal it asks instead. Inside a Reliant chat it never asks, and the chat's
own calls do not count. The daemon makes this check, so it holds however the
request reaches it (sudo, systemd-run, a bare SIGUSR2).

Like stop, restart refuses the daemon this command runs inside and a managed
(cloud) daemon. A daemon from before this command is refused too, with nothing
stopped. Run it as the user the daemon runs as (it writes the request into that
user's daemon data directory): for a system service with User=, sudo -u <user>.

Exit status:
  0  the daemon restarted: a new daemon process is running
  1  refused or failed; the daemon was not stopped
  3  the daemon exited for the restart, but no new daemon started within a minute
  4  the daemon did not exit by its drain deadline`,
		Example: `  reliant update && reliant daemon restart --drain
  reliant daemon restart --drain --timeout 2m
  reliant daemon restart --drain --interrupting-chats`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if timeout < 0 || timeout > maxRestartDrain {
				return fmt.Errorf("--timeout must be between 0 and %s", maxRestartDrain)
			}
			if timeout > 0 && !drain {
				return errors.New("--timeout bounds a drain: use it with --drain")
			}
			cfg, err := config.LoadDaemonRestartConfig(cmd)
			if err != nil {
				return err
			}
			conn, err := cliconn.ResolveServer(cmd)
			if err != nil {
				return err
			}
			dataDir, err := resolveDaemonDataDir(daemonInstance(cfg.GetInstance()), conn.ServerURL)
			if err != nil {
				return err
			}

			state, err := daemonstate.Read(dataDir)
			if err != nil {
				if os.IsNotExist(err) {
					return fmt.Errorf("no daemon running (no runtime record at %s): nothing to restart. "+
						"Start it with `reliant daemon start`, or with your service manager", daemonstate.Path(dataDir))
				}
				return fmt.Errorf("reading daemon runtime record: %w", err)
			}
			if !daemonProcessAlive(state.PID) {
				return fmt.Errorf("daemon PID %d is not running (stale runtime record %s): nothing to restart. "+
					"Start it with `reliant daemon start`, or with your service manager", state.PID, daemonstate.Path(dataDir))
			}
			if err := refuseToStop(state, dataDir); err != nil {
				return err
			}

			req := restartRequest{
				drain: drain, timeout: timeout,
				interruptChats: interruptChats,
				// The chat this command runs in, if any: its own calls do not
				// count, and an agent is never prompted (it would answer).
				fromChat: os.Getenv(daemonstate.ChatIDEnv), //nolint:forbidigo // the chat the shell command runs for, set on every chat command (llm/tools.ChatIDEnv), not configuration
			}
			if req.fromChat == "" && term.IsTerminal(int(os.Stdin.Fd())) {
				req.confirm = confirmInterruptingChats(cmd.InOrStdin(), cmd.OutOrStdout())
			}
			ctx, cancel := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer cancel()
			return restartDaemonProcess(ctx, cmd.OutOrStdout(), realProcessControl(), dataDir, state, req, defaultRestartWaits)
		},
	}

	cmd.Flags().BoolVar(&drain, "drain", false, "Let running tool calls and commands finish first (new ones are refused and sent again after the restart)")
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "With --drain, the longest to wait for running work (default and maximum 10m)")
	cmd.Flags().BoolVar(&interruptChats, "interrupting-chats", false,
		"Restart even though other chats have tool calls running on this daemon, pausing them until it is back")
	// --data-dir, --account, --workspace: proto/reliant/config/v1 DaemonRestartConfig.
	config.RegisterDaemonRestartConfigFlags(cmd)

	return cmd
}
