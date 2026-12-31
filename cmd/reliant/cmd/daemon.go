// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	"github.com/reliant-labs/reliant/cmd/reliant/usercmd"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/cliauth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/daemon/configloader"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/instanceid"
	"github.com/reliant-labs/reliant/internal/llm/tools/shell"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/observability"
	"github.com/reliant-labs/reliant/internal/osutil"
	"github.com/reliant-labs/reliant/internal/stopcause"
	"github.com/reliant-labs/reliant/internal/toolexec/bootstrap"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonruntime"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonstate"
	"github.com/reliant-labs/reliant/internal/version"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

const toolsDaemonLogFilename = "tools-daemon.log"

func toolsDaemonLogPath(dataDir string) string {
	return filepath.Join(dataDir, "logs", toolsDaemonLogFilename)
}

// setupToolsDaemonLogging routes the daemon's structured logs.
//
// The full stream always goes to the rotating file, so `reliant daemon logs`
// and any post-mortem see exactly what they always did. Where else it goes
// depends on who is reading:
//
//   - A hosted daemon (a workspace pod) logs JSON to stdout as well. Nobody
//     watches a pod's terminal; the node log agent reads its stdout, and the
//     file on the workspace volume is unreachable without exec'ing in. Its
//     human status lines become INFO records in that same stream rather than
//     raw text between JSON lines.
//   - A person running `reliant daemon start --token` in a terminal wants to
//     know whether it worked, not read nineteen INFO lines, so stdout carries
//     the stream only with --verbose.
//
// The level is RELIANT_LOG_LEVEL (default INFO) and the format is LOG_FORMAT
// (text, or JSON for a hosted daemon), both from the root config's log
// settings; see logging.SetupDaemon.
// daemonSupervisor is who spawned this daemon and supervises it, as the
// parent declared it (daemonstate.SupervisorEnv; the desktop app sets
// "electron"). Empty when nothing declared itself.
func daemonSupervisor() string {
	return os.Getenv(daemonstate.SupervisorEnv) //nolint:forbidigo // the parent process declaring itself (daemonstate.SupervisorEnv), a process signal, not configuration
}

func setupToolsDaemonLogging(dataDir string, verboseOutput, managed bool, log logging.Settings) {
	logging.SetupDaemon(logging.DaemonLogConfig{
		Rotation: &logging.RotationConfig{
			Filename:   toolsDaemonLogPath(dataDir),
			MaxSizeMB:  50,
			MaxBackups: 3,
			MaxAgeDays: 30,
			Compress:   true,
		},
		Stdout:   verboseOutput || managed,
		Managed:  managed,
		Fields:   logging.DaemonFields{DaemonID: bootstrap.ReadDaemonID(dataDir), Version: version.Version},
		Settings: log,
	})
}

func newDaemonCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "daemon",
		Short: "Manage the local tools daemon",
		Long: `The tools daemon runs on your local machine and provides tool execution
capabilities (shell, file operations, MCP servers, terminal sessions) to
the Reliant cloud platform via a bidirectional gRPC stream.`,
	}

	cmd.AddCommand(newDaemonRegisterCmd())
	cmd.AddCommand(newDaemonStartCmd())
	cmd.AddCommand(newDaemonStatusCmd())
	cmd.AddCommand(newDaemonStopCmd())
	cmd.AddCommand(newDaemonRestartCmd())
	cmd.AddCommand(newDaemonLogsCmd())
	cmd.AddCommand(newDaemonLsCmd())

	return cmd
}

// registerDaemon pairs this machine with an account and stores the daemon
// credential it is given: device authorization (RFC 8628) against the control
// plane, asking for daemon:connect. It prints a short code and the page that
// approves it; the person approves there, or types the code into the Add
// machine sheet already waiting in the web app ("Approve machine <host>?").
// Nothing travels back to this process, so it works over ssh on a headless
// server as well as on a laptop. A control plane that does not offer device
// authorization gets the older browser login (the OAuth code flow with PKCE
// and a loopback redirect) instead. The resulting `rlat_` IS the daemon
// credential, written to the daemon store keyed by conn's server.
//
// The login is consented in the browser, so no session JWT is kept on disk
// (the retired reliant-auth.json). The token is named reliant-cli@<instance
// label>, and the server rotates on that name: re-registering this instance
// replaces its previous token rather than adding one.
//
// daemonNonInteractive decides whether `daemon start` may run an interactive
// login: never when nonInteractive (--non-interactive /
// RELIANT_DAEMON_NON_INTERACTIVE) says so, and never on a managed daemon.
//
// A MANAGED daemon is always non-interactive, and this is not an overridable
// preference. Such a daemon is a pod created by the workspace operator: there
// is no browser, no display, and nobody at a keyboard, so an interactive login
// cannot succeed — it can only print an authorize URL into a container log and
// block until it times out. On 2026-09-30 that is exactly what happened: a
// malformed credentials file sent a managed pod down the interactive path, and
// it crash-looped for 30 minutes on a 5-minute OAuth timeout per restart while
// the owner's UI said "your compute is taking a while to come up". The
// credentials bug is fixed separately; this makes the fallback survivable
// instead of fatal, because the non-interactive path stays resident and picks
// up a credential as soon as one is mounted.
//
// The setting is still honoured for everything else (it is how Electron opts
// its child daemon out of browser login), but neither it nor an explicit
// --non-interactive=false can turn interactivity ON for a managed pod — there
// is nothing there to be interactive with, so permitting that would only
// restore the crash loop.
func daemonNonInteractive(nonInteractive, managed bool) bool {
	return nonInteractive || managed
}

// nonInteractive, when true, forbids opening a browser: registerDaemon returns
// an error wrapping cliauth.ErrInteractiveRequired instead. Callers that must
// idle rather than fail (see waitForCredentialsNonInteractive) detect it with
// errors.Is.
//
// account names which credential this registration writes. It is part of the
// store key, so registering account A cannot overwrite account B's token at
// the same origin. Empty means the default account.
//
// want, when known, is the account the pairing must be approved as — the CLI
// login's (daemonAccountForCLILogin). A pairing approved as anyone else is
// refused and not saved, so the machine never ends up connected as an account
// other than the one it is logged in to the CLI as. A control plane that does
// not name the approving account cannot be checked and is taken as before.
func registerDaemon(ctx context.Context, cmd *cobra.Command, conn *cliconn.Connection, account string, want cliauth.Account, nonInteractive bool) error {
	apiURL, gwURL := conn.ServerURL, conn.GatewayURL
	if nonInteractive {
		return fmt.Errorf("daemon login: %w", cliauth.ErrInteractiveRequired)
	}
	logging.InfoContext(ctx, "Registering daemon via control-plane pairing", "api_url", apiURL, "instance_id", instanceid.ID())
	paired := false
	defer func() { publishPairingDone(ctx, paired) }()
	publishAwaitingPairing(ctx)

	// daemon:connect ALONE. A daemon credential holds every scope its
	// person holds — the control plane keys that on daemon:connect and
	// resolves it at each use, clipped to their current grants
	// (control-plane accesstoken/wildcard.go), exactly as it does for a
	// managed daemon. forge on this daemon exchanges it for an hour-long
	// deploy token, and a scope forge adds later is exchangeable with no
	// re-registration. Listing scopes here is how every daemon used to end
	// up without the newest one.
	scopes := []string{cliauth.ScopeDaemon}
	hostname, _ := os.Hostname()
	cred, err := cliauth.DeviceLogin{
		Server:   apiURL,
		Scopes:   scopes,
		Name:     "daemon-" + instanceid.Label(),
		Hostname: hostname,
		Platform: runtime.GOOS + "/" + runtime.GOARCH,
		Out:      cmd.OutOrStdout(),
		OpenURL:  loginOpener,
	}.Run(ctx)
	if errors.Is(err, cliauth.ErrNoDeviceFlow) {
		fmt.Fprintln(cmd.OutOrStdout(), "Registering this machine — approve the login in your browser.")
		cred, err = cliauth.Login{
			Server:  apiURL,
			Scopes:  scopes,
			Name:    "daemon-" + instanceid.Label(),
			Out:     cmd.OutOrStdout(),
			OpenURL: loginOpener,
		}.Run(ctx)
	}
	if err != nil {
		return fmt.Errorf("daemon login: %w", err)
	}
	if !scopeGranted(cred.Scopes, cliauth.ScopeDaemon) {
		return fmt.Errorf("the control plane did not grant %s (granted: %v)", cliauth.ScopeDaemon, cred.Scopes)
	}
	approved := cliauth.AccountOf(cred)
	if want.Known() && approved.Known() && !approved.Same(want) {
		return fmt.Errorf("this machine was approved as %s, but you are logged in to the CLI as %s, so the sign-in was not saved.\n"+
			"Approve the code while signed in to Reliant as %s, or run 'reliant auth login%s' as %s first",
			approved, want, want, conn.ServerFlagHint(), approved)
	}

	creds := &auth.DaemonCredentials{
		PAT:          cred.Token,
		ServerURL:    apiURL,
		GatewayURL:   gwURL,
		RegisteredAt: time.Now().UTC(),
		Sub:          account,
		ExpiresAt:    cred.ExpiresAt,
		AccountID:    cred.AccountID,
		AccountEmail: cred.AccountEmail,
	}
	if err := auth.WriteDaemonCredentials(creds); err != nil {
		return fmt.Errorf("saving daemon credentials: %w", err)
	}

	paired = true
	credsPath, _ := auth.DaemonCredentialsFilePath()
	fmt.Fprintln(cmd.OutOrStdout(), "Daemon registered successfully")
	if approved.Known() {
		fmt.Fprintf(cmd.OutOrStdout(), "  Account:     %s\n", approved)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "  Credentials: %s\n", credsPath)
	fmt.Fprintf(cmd.OutOrStdout(), "  Server:      %s\n", conn.DescribeServer())
	fmt.Fprintf(cmd.OutOrStdout(), "  Gateway:     %s\n", conn.DescribeGateway())
	return nil
}

// pairingRecordKey carries `daemon start`'s data directory to registerDaemon,
// so an interactive pairing publishes the runtime record a non-interactive
// wait already does (waitForCredentialsNonInteractive). `daemon register`
// pairs with no data directory, and publishes nothing.
type pairingRecordKey struct{}

// withPairingRecord marks ctx as `daemon start`'s, for dataDir.
func withPairingRecord(ctx context.Context, dataDir string) context.Context {
	return context.WithValue(ctx, pairingRecordKey{}, dataDir)
}

// publishAwaitingPairing records that the daemon is running and waiting for
// this machine to be paired, so `daemon status` says so rather than "No
// daemon running" while the code waits for approval (TL-33).
func publishAwaitingPairing(ctx context.Context) {
	dataDir, _ := ctx.Value(pairingRecordKey{}).(string)
	if dataDir == "" {
		return
	}
	if err := daemonstate.SetStream(dataDir, daemonstate.StreamAwaitingCredentials,
		"waiting for this machine to be paired: approve the code `reliant daemon start` printed"); err != nil {
		logging.WarnContext(ctx, "failed to publish awaiting-pairing daemon state", "error", err)
	}
}

// publishPairingDone removes the awaiting-pairing record of a pairing that
// failed, since the process is about to exit; a pairing that succeeded leaves
// it to the runtime, which rewrites it when it starts.
func publishPairingDone(ctx context.Context, paired bool) {
	dataDir, _ := ctx.Value(pairingRecordKey{}).(string)
	if dataDir == "" || paired {
		return
	}
	if state, err := daemonstate.Read(dataDir); err == nil && state.PID == os.Getpid() && state.Stream == daemonstate.StreamAwaitingCredentials {
		_ = daemonstate.Clear(dataDir)
	}
}

func scopeGranted(granted []string, want string) bool {
	for _, s := range granted {
		if s == want {
			return true
		}
	}
	return false
}

// daemonPATRenewBefore is how far ahead of a stored PAT's known expiry the
// daemon proactively re-mints, so it never boots on a credential about to lapse
// mid-run. Only applies to creds that carry an expiry; daemon-kind PATs are
// non-expiring and are unaffected.
const daemonPATRenewBefore = 24 * time.Hour

// daemonCredsExpiringSoon reports whether stored creds carry a known expiry that
// has already lapsed or falls within daemonPATRenewBefore of now. Non-expiring
// creds (nil creds or nil ExpiresAt — every daemon registration / managed mint)
// never expire and always return false.
func daemonCredsExpiringSoon(creds *auth.DaemonCredentials, now time.Time) bool {
	if creds == nil || creds.ExpiresAt == nil {
		return false
	}
	return !creds.ExpiresAt.After(now.Add(daemonPATRenewBefore))
}

// ensureDaemonCredentials returns `daemon start`'s stored daemon credential,
// or registers one.
//
// If none is stored (or it has expired), it runs registerDaemon: a browser
// login of its own that mints a daemon:connect token — unless nonInteractive
// is set, when it returns cliauth.ErrInteractiveRequired instead. A CLI
// session from `reliant auth login` is a different credential and is never
// reused for this.
//
// want, when known, is the CLI login's account: a stored credential is used
// only when it is recorded as that account (daemonAccountForCLILogin recorded
// it), and a registration must be approved as it.
func ensureDaemonCredentials(ctx context.Context, cmd *cobra.Command, conn *cliconn.Connection, account string, want cliauth.Account, nonInteractive bool) (*auth.DaemonCredentials, error) {
	apiURL, gwURL := conn.ServerURL, conn.GatewayURL

	creds, err := auth.ReadDaemonCredentials(apiURL, account)
	if err != nil {
		return nil, fmt.Errorf("reading daemon credentials: %w", err)
	}
	if creds != nil && want.Known() && !daemonSignInAccount(creds).Same(want) {
		// Filed where the login's sign-in would be, but not confirmed as
		// the login's account: pair rather than connect as it.
		creds = nil
	}
	if creds != nil {
		// A stored PAT that carries a known expiry and has lapsed (or is about to)
		// can no longer authenticate the daemon; returning it would fail the
		// gateway reach-out fatally. Proactively drop it and fall through to
		// re-mint a fresh — non-expiring — daemon PAT. Non-expiring creds
		// (ExpiresAt == nil), which is every daemon registration / managed-daemon
		// mint, skip this and are returned as-is.
		if daemonCredsExpiringSoon(creds, time.Now()) {
			logging.WarnContext(ctx, "stored daemon PAT is expired or near expiry — re-minting",
				"expiresAt", creds.ExpiresAt.Format(time.RFC3339))
			if !nonInteractive {
				fmt.Fprintln(cmd.OutOrStdout(), "Daemon credentials expired. Re-registering...")
			}
			_ = auth.DeleteDaemonCredentials(apiURL, account)
		} else {
			// Update gateway URL if it changed (e.g. flag override). The in-memory
			// creds are authoritative for this boot; persisting the drift back to
			// disk is an optimization, so a read-only / mounted credentials file
			// (managed-daemon dial-out mode) must not fail the boot.
			if gwURL != "" && creds.GatewayURL != gwURL {
				creds.GatewayURL = gwURL
				persistDaemonCredentials(creds)
			}
			// Say so: a saved credential prints no pairing code, and a person
			// whose Add machine sheet is waiting for one — a new user on a
			// machine still signed in as someone else — otherwise sees only
			// "connected", as an account that is not theirs.
			if !nonInteractive {
				fmt.Fprint(cmd.OutOrStdout(), savedSignInNotice(creds, conn, want.Known()))
			}
			return creds, nil
		}
	} else if !nonInteractive && !want.Known() {
		// With a CLI login, daemonAccountForCLILogin has already said why
		// this machine is being paired.
		fmt.Fprintln(cmd.OutOrStdout(), "No daemon credentials found. Registering...")
	}

	if err := registerDaemon(ctx, cmd, conn, account, want, nonInteractive); err != nil {
		return nil, fmt.Errorf("daemon registration failed: %w", err)
	}

	// Re-read the credentials we just wrote
	creds, err = auth.ReadDaemonCredentials(apiURL, account)
	if err != nil || creds == nil {
		return nil, fmt.Errorf("failed to read daemon credentials after registration")
	}
	return creds, nil
}

// savedSignInNotice is what `daemon start` prints before connecting with a
// credential saved by an earlier sign-in: whose it is when that is known, that
// it is using it, which is why no pairing code follows, and how to sign in as
// someone else instead. cliLogin says the sign-in was chosen because it is the
// CLI login's account; then logging the CLI in as someone else is the remedy,
// since that retires this sign-in.
func savedSignInNotice(creds *auth.DaemonCredentials, conn *cliconn.Connection, cliLogin bool) string {
	saved := "Using the daemon sign-in saved on this machine"
	if who := daemonSignInAccount(creds).String(); who != "" {
		saved += " for " + who
	}
	if !creds.RegisteredAt.IsZero() {
		saved += " on " + creds.RegisteredAt.Local().Format("2 Jan 2006")
	}
	if cliLogin {
		return fmt.Sprintf("%s, the account you are logged in to the CLI as, so there is no pairing code to approve.\n"+
			"Not you? Run 'reliant auth login%s' and sign in as yourself, then 'reliant daemon start%s' again.\n",
			saved, conn.ServerFlagHint(), conn.ServerFlagHint())
	}
	return fmt.Sprintf("%s, so there is no pairing code to approve.\n"+
		"Not you? Run 'reliant auth logout%s', then 'reliant daemon start%s' again.\n",
		saved, conn.ServerFlagHint(), conn.ServerFlagHint())
}

// daemonCredentialPollInterval is how often a non-interactive daemon with no
// usable credentials re-checks disk for one appearing there. In practice this
// is Electron's own pre-mint path (electron/src/daemon-creds.js) writing
// ~/.reliant/daemon.json after the user signs in through Electron's login
// page and respawns the daemon — but polling also covers the case where the
// daemon is left running and the file simply appears underneath it. A stat
// plus small JSON read is cheap enough to afford every few seconds.
//
// A var, not a const, so tests can shrink it rather than spending real wall
// clock time waiting out the production interval.
var daemonCredentialPollInterval = 3 * time.Second

// waitForCredentialsNonInteractive is what a non-interactive daemon does
// instead of running the OAuth login flow: it stays resident and idle,
// publishing daemonstate.StreamAwaitingCredentials so `daemon status` and
// Electron's own health check can report "waiting for sign-in" honestly
// instead of as a crash, and re-checks the credentials file on disk until one
// appears or ctx is cancelled (SIGINT/SIGTERM are wired to ctx cancellation by
// watchShutdownSignals, so this loop stays responsive to graceful shutdown).
func waitForCredentialsNonInteractive(ctx context.Context, cmd *cobra.Command, conn *cliconn.Connection, account, dataDir string) (*auth.DaemonCredentials, error) {
	fmt.Fprintln(cmd.OutOrStdout(), "No daemon credentials found and running non-interactively — waiting for sign-in...")
	w := credentialWait{dataDir: dataDir, started: time.Now()}

	// Check immediately before the first tick: a credential can already be on
	// disk (e.g. a slow registerDaemon call lost a race with Electron's own
	// pre-mint), and there is no reason to make that case wait a full poll
	// interval.
	if creds := w.poll(ctx, cmd, conn, account); creds != nil {
		return creds, nil
	}

	ticker := time.NewTicker(daemonCredentialPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
			if creds := w.poll(ctx, cmd, conn, account); creds != nil {
				return creds, nil
			}
		}
	}
}

// credentialWait is one non-interactive wait for sign-in. It says why it is
// still waiting: in the runtime record (the stream detail `reliant daemon
// status` and Electron read) and in the log, once per change of reason.
//
// A daemon that sat at "waiting for credentials to appear on disk" could be
// waiting for a file that was never written, one written for another account
// or server, one already expired, or one it could not read. Each has a
// different fix, and the record used to say the same thing for all of them.
type credentialWait struct {
	dataDir  string
	started  time.Time
	attempts int
	reason   string
}

// poll is one check: the credential when there is a usable one, else nil
// with the reason recorded.
func (w *credentialWait) poll(ctx context.Context, cmd *cobra.Command, conn *cliconn.Connection, account string) *auth.DaemonCredentials {
	w.attempts++
	creds, reason, err := checkDaemonCredentials(conn.ServerURL, account, time.Now())
	if creds != nil {
		logging.InfoContext(ctx, "daemon credentials found — resuming startup",
			"waited_ms", time.Since(w.started).Milliseconds(), "attempts", w.attempts)
		fmt.Fprintln(cmd.OutOrStdout(), "Daemon credentials found — resuming startup")
		return creds
	}
	if reason == w.reason {
		return nil
	}
	w.reason = reason
	attrs := []any{"reason", reason, "server", conn.ServerURL, "account", account,
		"waited_ms", time.Since(w.started).Milliseconds(), "attempts", w.attempts}
	if err != nil {
		logging.WarnContext(ctx, "waiting for daemon credentials", append(attrs, "error", err)...)
	} else {
		logging.InfoContext(ctx, "waiting for daemon credentials", attrs...)
	}
	if err := daemonstate.SetStream(w.dataDir, daemonstate.StreamAwaitingCredentials, reason); err != nil {
		logging.WarnContext(ctx, "failed to publish awaiting-credentials daemon state", "error", err)
	}
	return nil
}

// checkDaemonCredentials reads the stored daemon credential for serverURL and
// account: the credential when it is usable at now, else nil and why not
// (err is a failure to read the store, which reason also names).
func checkDaemonCredentials(serverURL, account string, now time.Time) (*auth.DaemonCredentials, string, error) {
	where := "the daemon credential store"
	if p, err := auth.DaemonCredentialsFilePath(); err == nil {
		where = p
	}
	who := "the default account"
	if strings.TrimSpace(account) != "" {
		who = "account " + account
	}
	creds, err := auth.ReadDaemonCredentials(serverURL, account)
	if err != nil {
		return nil, fmt.Sprintf("cannot read %s: %v", where, err), err
	}
	if creds == nil {
		return nil, fmt.Sprintf("waiting for sign-in: %s holds no daemon credential for %s on %s", where, who, serverURL), nil
	}
	// A credential can appear on disk already past its expiry (a stale mount,
	// a slow write racing a clock) — keep waiting for a good one rather than
	// handing the caller something that will fail the very first gateway
	// reach-out.
	if daemonCredsExpiringSoon(creds, now) {
		return nil, fmt.Sprintf("waiting for a fresh credential: the one in %s for %s on %s expires %s, too soon to use; its supervisor (the desktop app, or `reliant daemon start` at a terminal) must sign in again",
			where, who, serverURL, creds.ExpiresAt.UTC().Format(time.RFC3339)), nil
	}
	return creds, "", nil
}

// resolveOrAwaitCredentials calls ensureDaemonCredentials and, when running
// non-interactively with no usable credentials, falls into
// waitForCredentialsNonInteractive instead of surfacing
// cliauth.ErrInteractiveRequired as a fatal error. This is the seam used
// by both the initial credential resolution and the auth-failure retry path
// in `daemon start`, so neither can regress into popping a browser.
func resolveOrAwaitCredentials(ctx context.Context, cmd *cobra.Command, conn *cliconn.Connection, account string, want cliauth.Account, dataDir string, nonInteractive bool) (*auth.DaemonCredentials, error) {
	creds, err := ensureDaemonCredentials(withPairingRecord(ctx, dataDir), cmd, conn, account, want, nonInteractive)
	if err == nil {
		shareDaemonSessionWithForge(conn, creds)
		return creds, nil
	}
	if nonInteractive && errors.Is(err, cliauth.ErrInteractiveRequired) {
		awaited, awaitErr := waitForCredentialsNonInteractive(ctx, cmd, conn, account, dataDir)
		if awaitErr == nil {
			// This is the Electron path: the credential appeared on disk
			// because electron/src/daemon-creds.js minted it, so nothing
			// upstream of here has ever deposited it.
			shareDaemonSessionWithForge(conn, awaited)
		}
		return awaited, awaitErr
	}
	return nil, err
}

// registerOrAwaitCredentials is resolveOrAwaitCredentials's counterpart for
// the auth-failure retry path: the caller has already deleted stale
// credentials and needs a fresh registration, but a non-interactive daemon
// must idle rather than fail when that requires a login it cannot run.
func registerOrAwaitCredentials(ctx context.Context, cmd *cobra.Command, conn *cliconn.Connection, account string, want cliauth.Account, dataDir string, nonInteractive bool) (*auth.DaemonCredentials, error) {
	regErr := registerDaemon(withPairingRecord(ctx, dataDir), cmd, conn, account, want, nonInteractive)
	if regErr == nil {
		newCreds, readErr := auth.ReadDaemonCredentials(conn.ServerURL, account)
		if readErr != nil || newCreds == nil {
			return nil, fmt.Errorf("failed to read credentials after re-registration")
		}
		shareDaemonSessionWithForge(conn, newCreds)
		return newCreds, nil
	}
	if nonInteractive && errors.Is(regErr, cliauth.ErrInteractiveRequired) {
		awaited, awaitErr := waitForCredentialsNonInteractive(ctx, cmd, conn, account, dataDir)
		if awaitErr == nil {
			shareDaemonSessionWithForge(conn, awaited)
		}
		return awaited, awaitErr
	}
	return nil, fmt.Errorf("re-registration failed: %w", regErr)
}

// stoppedAwaitingSignIn reports whether err is a non-interactive daemon's stop
// while it waited to be signed in. That is no failure: `daemon start` exits 0,
// as at any stop somebody asked for (watchShutdownSignals).
func stoppedAwaitingSignIn(err error, nonInteractive bool) bool {
	if !nonInteractive || !errors.Is(err, context.Canceled) || !hotswap.StopAsked() {
		return false
	}
	logging.Info("tools-daemon stopped while waiting for sign-in")
	return true
}

// shareDaemonSessionWithForge makes "this daemon is signed in to Reliant" mean
// "forge on this daemon is signed in to Reliant cloud" — without forge ever
// seeing the daemon's credential.
//
// It exports $FORGE_CREDENTIAL_HELPER, pinned to THIS daemon's session, into
// the daemon's own environment. Every first-party child inherits it — an
// agent's shell, and the Deploy button's `reliant forge deploy` re-exec — so
// forge there asks `reliant auth forge-credential`, which exchanges this
// credential at the server for an hour-long deploy token. Confined
// (connector) children do not inherit it (daemonpolicy's allowlist).
//
// ── WHY HERE, AND NOT ONLY IN registerDaemon ──────────────────────────
//
// registerDaemon only RUNS on an interactive registration, and the two
// populations that matter never reach it: an Electron user's PAT is minted by
// electron/src/daemon-creds.js and written straight to daemon.json, and a
// managed daemon's PAT arrives in a mounted Kubernetes Secret. Every `daemon
// start` passes through here with whatever credential it ended up with, so
// this is where the three mint paths stop mattering.
//
// Best-effort by design: the daemon is functional either way.
func shareDaemonSessionWithForge(conn *cliconn.Connection, creds *auth.DaemonCredentials) {
	if creds == nil || creds.PAT == "" {
		return
	}
	offerSessionToForge(conn, creds.ServerURL, creds.Sub)
}

// persistDaemonCredentials best-effort writes daemon credentials to disk.
//
// Persisting is an optimization: the supplied creds remain authoritative for
// the running daemon whether or not the write lands. In managed-daemon
// dial-out mode the credentials file is a read-only mounted Kubernetes Secret,
// so a write attempt fails with EROFS/EACCES. We must tolerate that and let
// the daemon boot rather than crashing. A genuinely unexpected write error on
// a writable path is still surfaced as a warning (we never have anything to
// fail hard on here — callers that *require* a successful first write call
// auth.WriteDaemonCredentials directly and propagate its error).
func persistDaemonCredentials(creds *auth.DaemonCredentials) {
	err := auth.WriteDaemonCredentials(creds)
	if err == nil {
		return
	}
	if isReadOnlyOrPermissionErr(err) {
		logging.Warn("credentials file is read-only (managed/mounted creds); skipping persist, using provided credentials",
			"error", err)
		return
	}
	logging.Warn("failed to persist daemon credentials; continuing with in-memory credentials",
		"error", err)
}

// isReadOnlyOrPermissionErr reports whether err indicates the target path is
// not writable because the filesystem is read-only or permission was denied —
// the signature of a read-only mounted Secret.
func isReadOnlyOrPermissionErr(err error) bool {
	return errors.Is(err, os.ErrPermission) ||
		errors.Is(err, syscall.EROFS) ||
		errors.Is(err, syscall.EACCES) ||
		errors.Is(err, syscall.EPERM)
}

// readPastedToken reads a PAT from stdin. Supports both interactive (prompt)
// and piped input.
//
// The stdin read runs in a background goroutine and the main path selects on
// ctx.Done() so Ctrl+C unblocks the wait. `bufio.Scanner.Scan` blocks in
// `syscall.read(2)` and cannot itself be canceled — the goroutine outlives
// this function in that case, but the process is on its way out so the leak
// is bounded.
func readPastedToken(ctx context.Context, cmd *cobra.Command) (string, error) {
	stat, _ := os.Stdin.Stat()
	isPiped := (stat.Mode() & os.ModeCharDevice) == 0

	if !isPiped {
		fmt.Fprint(cmd.OutOrStdout(), "Paste your access token: ")
	}

	readCh := make(chan pastedTokenRead, 1)
	// At a terminal the token is read without echo, as a password is: it is a
	// credential, and echoing it leaves it in the scrollback and in any
	// recording of the session (TL-34). term.ReadPassword is what turns echo
	// off: it clears ECHO in the terminal's termios before it reads and puts
	// the termios back when the read returns (golang.org/x/term,
	// term_unix.go readPassword). The state saved here is for the other way
	// out: when ctx is cancelled this function returns while that read is
	// still blocked, so ReadPassword's own restore has not run yet, and this
	// one turns echo back on before the command exits.
	if fd := int(os.Stdin.Fd()); !isPiped && term.IsTerminal(fd) {
		if saved, err := term.GetState(fd); err == nil {
			defer func() { _ = term.Restore(fd, saved) }()
			go func() {
				b, err := term.ReadPassword(fd)
				fmt.Fprintln(cmd.OutOrStdout())
				readCh <- pastedTokenRead{token: strings.TrimSpace(string(b)), err: err}
			}()
			return finishPastedToken(ctx, readCh, isPiped)
		}
	}
	go func() {
		scanner := bufio.NewScanner(os.Stdin)
		if scanner.Scan() {
			readCh <- pastedTokenRead{token: strings.TrimSpace(scanner.Text())}
			return
		}
		if err := scanner.Err(); err != nil {
			readCh <- pastedTokenRead{err: err}
			return
		}
		readCh <- pastedTokenRead{}
	}()
	return finishPastedToken(ctx, readCh, isPiped)
}

// pastedTokenRead is one read of a pasted token, or why it failed.
type pastedTokenRead struct {
	token string
	err   error
}

// finishPastedToken waits for readPastedToken's read, or for ctx, and checks
// the token it got.
func finishPastedToken(ctx context.Context, readCh <-chan pastedTokenRead, isPiped bool) (string, error) {
	var token string
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case res := <-readCh:
		if res.err != nil {
			return "", res.err
		}
		token = res.token
	}

	if token == "" {
		if isPiped {
			return "", fmt.Errorf("no token provided via stdin")
		}
		return "", fmt.Errorf("no token provided")
	}

	if !accesstoken.HasFormat(token) {
		return "", fmt.Errorf("invalid token format (expected an rlat_ daemon token)")
	}
	return token, nil
}

// credentialsFromToken stores a pasted token as account's daemon credential.
//
// account is the token's owner as the gateway named it (accountForPastedToken),
// so each account's token is its own store entry — pasting account B's token
// no longer overwrites account A's — and it becomes the origin's default, which
// is what later no-flag `daemon status`/`stop` resolve their instance from.
// verified says whether the gateway has accepted the token yet; the message
// says only what is true.
func credentialsFromToken(cmd *cobra.Command, conn *cliconn.Connection, token, account string, verified bool) (*auth.DaemonCredentials, error) {
	creds := &auth.DaemonCredentials{
		PAT:          token,
		ServerURL:    conn.ServerURL,
		GatewayURL:   conn.GatewayURL,
		RegisteredAt: time.Now().UTC(),
		Sub:          account,
	}

	if err := auth.WriteDaemonCredentials(creds); err != nil {
		return nil, fmt.Errorf("saving daemon credentials: %w", err)
	}

	// A token pasted from the web UI carries no issuer either, so it needs the
	// same discovery-based deposit as the other two mint paths.
	shareDaemonSessionWithForge(conn, creds)

	if verified {
		fmt.Fprintf(cmd.OutOrStdout(), "\u2713 Token accepted for account %s (host: %s)\n", account, instanceid.Label())
	} else {
		fmt.Fprintf(cmd.OutOrStdout(), "\u2713 Token saved (host: %s) — the gateway checks it when the daemon connects\n", instanceid.Label())
	}
	return creds, nil
}

func newDaemonRegisterCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "register",
		Short: "Register this machine as a daemon",
		Long: `Registers this machine to connect to the Reliant cloud platform as a daemon.

Opens your browser to sign in and approve a long-lived daemon credential, which
is stored locally. This is its own login: a 'reliant auth login' session is a
different credential and is not reused.

After registering, run 'reliant daemon start' to connect.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			// Registration mints a credential for a specific server — the
			// daemon store is keyed by it. Not cliconn.ResolveConnection: registering
			// is how you GET a credential; requiring one first would be
			// circular.
			conn, err := cliconn.ResolveServer(cmd)
			if err != nil {
				return err
			}
			cfg, err := config.LoadDaemonRegisterConfig(cmd)
			if err != nil {
				return err
			}
			account := cfg.GetAccount()

			// Check if already registered
			creds, err := auth.ReadDaemonCredentials(conn.ServerURL, account)
			if err != nil {
				return fmt.Errorf("reading daemon credentials: %w", err)
			}
			if creds != nil {
				credsPath, _ := auth.DaemonCredentialsFilePath()
				fmt.Fprintln(cmd.OutOrStdout(), "Daemon is already registered")
				fmt.Fprintf(cmd.OutOrStdout(), "  Credentials: %s\n", credsPath)
				fmt.Fprintf(cmd.OutOrStdout(), "  Server:      %s\n", creds.ServerURL)
				fmt.Fprintf(cmd.OutOrStdout(), "\nTo re-register, run 'reliant auth logout%s' and then this command again.\n", conn.ServerFlagHint())
				return nil
			}

			// `daemon register` is always an explicit, interactive CLI
			// invocation — never spawned by Electron — so it never passes
			// nonInteractive.
			return registerDaemon(cmd.Context(), cmd, conn, account, cliauth.Account{}, false)
		},
	}

	// --account / RELIANT_INSTANCE_ACCOUNT: proto/reliant/config/v1 DaemonRegisterConfig.
	config.RegisterDaemonRegisterConfigFlags(cmd)

	return cmd
}

// daemonCredentialRefused reports whether the gateway refused the daemon's
// credential itself — the one failure a new token or a re-registration fixes.
//
// A daemon id owned by another user arrives as PermissionDenied too, and is
// excluded: the credential was accepted and only the asserted identity was
// refused. Treating it as a credential failure is what told a user with two
// accounts on one laptop to re-mint a token that was fine, and — without
// --token — deleted their good credential and opened a browser login. A
// daemon id reserved for daemon-bound credentials is excluded for the same
// reason: the login token was accepted, only the id it asserted was refused.
func daemonCredentialRefused(err error) bool {
	if bootstrap.IsForeignDaemonIDError(err) || bootstrap.IsReservedDaemonIDError(err) {
		return false
	}
	code := connect.CodeOf(err)
	return code == connect.CodeUnauthenticated || code == connect.CodePermissionDenied
}

// daemonStartFailure turns the error that stopped the daemon into what the
// user is told, and reports whether a fresh registration could fix it.
//
// A refused daemon id is passed through as the runtime described it — the
// runtime knows whether it already set a saved id aside and why that did not
// help. A refused --token is a token problem and says so. A refused stored
// credential is re-minted (reRegister). Everything else is reported as is.
func daemonStartFailure(err error, useToken bool, conn *cliconn.Connection) (failure error, reRegister bool) {
	switch {
	case errors.Is(err, daemonruntime.ErrUpgradeExit):
		// Not a failure: the daemon drained and exited so it is restarted
		// for an update. It carries its own exit code (75).
		logging.Info("tools-daemon exited to be restarted for an update")
		return err, false
	case bootstrap.IsForeignDaemonIDError(err), bootstrap.IsReservedDaemonIDError(err):
		return fmt.Errorf("tools-daemon stopped: %w", err), false
	case !daemonCredentialRefused(err):
		return fmt.Errorf("tools-daemon exited with error: %w", err), false
	case useToken:
		// The user pasted this token explicitly; silently flipping into a
		// browser login would surprise them.
		return tokenRejectedError(conn, err), false
	default:
		return nil, true
	}
}

// resolveDaemonGateway decides where the daemon dials and over what transport.
//
// The URL is the --grpc-url flag, else the credential's gateway, else a local
// gateway on --port; grpc:// and grpcs:// are normalized first because the TLS
// inference below keys off the scheme (`forge dev cluster urls` prints grpc://).
// TLS mode is the explicit flag, else TLS when a cert and key are given (which
// also points an unflagged URL at the local TLS listener), else TLS for an
// https:// URL, else h2c.
func resolveDaemonGateway(cmd *cobra.Command, grpcURL, credsGatewayURL string, port int, tlsMode, tlsCert, tlsKey string) (daemonGateway, error) {
	url := grpcURL
	if url == "" {
		url = credsGatewayURL
	}
	if url == "" {
		url = fmt.Sprintf("http://localhost:%d", port)
	}
	url, err := bootstrap.NormalizeGatewayURL(url)
	if err != nil {
		return daemonGateway{}, err
	}

	mode := bootstrap.TLSModeH2C
	switch {
	case tlsMode != "":
		mode = bootstrap.TLSMode(tlsMode)
	case tlsCert != "" && tlsKey != "":
		mode = bootstrap.TLSModeTLS
		if !cmd.Flags().Changed("grpc-url") {
			url = fmt.Sprintf("https://localhost:%d", port)
		}
	case strings.HasPrefix(url, "https://"):
		mode = bootstrap.TLSModeTLS
	}
	return daemonGateway{url: url, tlsMode: mode}, nil
}

// daemonShutdownGrace bounds the whole graceful shutdown. It is shorter than
// daemonStopGrace so the daemon's own exit normally beats `daemon stop`'s
// deadline and stop never has to escalate.
const daemonShutdownGrace = 10 * time.Second

// daemonEndCommandsAfter is when a shutdown that is still not done ends the
// background commands beside it. It leaves them time to be killed
// (shell.KillGraceTimeout) before daemonShutdownGrace.
const daemonEndCommandsAfter = 6 * time.Second

// shutdownWatch is what watchShutdownSignals does about a stop.
type shutdownWatch struct {
	cancel context.CancelFunc // starts the graceful shutdown
	exit   func(int)
	grace  time.Duration
	// Optional timer channels let tests control deadline delivery.
	endTimer, graceTimer <-chan time.Time
	// endCommands ends the background commands, endAfter into a shutdown;
	// notEnded is how many are left.
	endAfter    time.Duration
	endCommands func()
	notEnded    func() int
	// clearRecord removes the runtime record, which the shutdown did not get to.
	clearRecord func()
	// describe, when set, explains the first signal before anything shuts
	// down (stopcause): a clean exit nobody asked for is otherwise
	// indistinguishable from one somebody did, and the commands in flight —
	// often including the one that sent the signal — are gone a moment later.
	describe func(os.Signal) string
}

// within waits for f, but no longer than limit: f takes locks and uses the disk
// that may be what holds the shutdown up, and the exit does not wait for those.
func within[T any](limit time.Duration, f func() T) (got T, ok bool) {
	done := make(chan T, 1)
	go func() { done <- f() }()
	select {
	case got = <-done:
		return got, true
	case <-time.After(limit):
		return got, false
	}
}

// countNotEnded is notEnded for the log line.
func (s shutdownWatch) countNotEnded() string {
	if n, ok := within(100*time.Millisecond, s.notEnded); ok {
		return strconv.Itoa(n)
	}
	return "unknown"
}

// clearOwnRecord removes dataDir's runtime record if it is this process's.
func clearOwnRecord(dataDir string) {
	if state, err := daemonstate.Read(dataDir); err == nil && state.PID == os.Getpid() {
		_ = daemonstate.Clear(dataDir)
	}
}

// endBackgroundCommands ends them as the end of a graceful shutdown does, once
// no update can be taking them along.
func endBackgroundCommands() {
	hotswap.AwaitNoSwap()
	shell.GetBackgroundManager().KillAllRunning()
}

// watchShutdownSignals turns SIGINT/SIGTERM into cancellation and guarantees
// the process actually exits.
//
//	first signal  → cancel ctx (graceful shutdown)
//	second signal → exit 130 (the interactive escape hatch)
//	endAfter      → end the background commands, beside the shutdown
//	grace elapses → exit 0
//
// 0 although the shutdown did not finish: the stop was asked for, and what
// started the daemon (systemd with Restart=on-failure, the desktop app) takes
// any other status for a crash and starts it again.
//
// The deadline is the part that matters for an unattended daemon, which no one
// is sitting at a terminal to Ctrl+C twice. Graceful shutdown walks code that
// can block on a peer that stopped reading, on a child that ignores SIGTERM, or
// on any future defer nobody audited — and a shutdown path that can hang
// forever is exactly what makes "signal it and assume" look acceptable in the
// tools that drive it. Bounding the whole path is cheaper and more durable than
// proving every step inside it terminates. Ending the commands is bounded with
// it: it runs on its own, and the exit waits for it no longer than a second
// after it began. That matters only to a process that was held up for seconds
// and finds both times over; otherwise it began long before.
func watchShutdownSignals(sigCh <-chan os.Signal, w io.Writer, s shutdownWatch) {
	sig := <-sigCh
	if s.describe != nil {
		report := s.describe(sig)
		fmt.Fprint(w, "\n"+report)
		slog.Warn("tools-daemon received a stop signal", "signal", sig.String(), "report", report)
	}
	fmt.Fprintln(w, "\nShutting down — press Ctrl+C again to force-exit")
	s.cancel()

	endCommands, graceOver := s.endTimer, s.graceTimer
	if endCommands == nil {
		endCommands = time.After(s.endAfter)
	}
	if graceOver == nil {
		graceOver = time.After(s.grace)
	}
	var ended chan struct{}
	var endLimit <-chan time.Time
	end := func() {
		ended, endLimit = make(chan struct{}), time.After(time.Second)
		go func() { defer close(ended); s.endCommands() }()
	}
	for {
		select {
		case <-sigCh:
			fmt.Fprintln(w, "Force-exiting")
			s.exit(130)
			return
		case <-endCommands:
			end()
		case <-graceOver:
			select {
			case <-endCommands: // due as well
				end()
			default:
			}
			if ended != nil {
				select {
				case <-ended:
				case <-endLimit:
				}
			}
			fmt.Fprintf(w, "Graceful shutdown did not finish within %s — force-exiting (commands not ended in time: %s)\n", s.grace, s.countNotEnded())
			if s.clearRecord != nil {
				within(500*time.Millisecond, func() struct{} { s.clearRecord(); return struct{}{} })
			}
			s.exit(0)
			return
		}
	}
}

func newDaemonStartCmd() *cobra.Command {
	var (
		useToken   bool
		daemonName string
		attachDir  string
		labelFlag  = &usercmd.LabelsFlag{Name: "label"}
	)

	cmd := &cobra.Command{
		Use:   "start",
		Short: "Start the tools daemon",
		Long: `Starts the tools daemon in the foreground. It runs until interrupted
(Ctrl+C) or stopped with 'reliant daemon stop'; to keep it running after the
terminal closes, run it under your OS's service manager, tmux, or nohup.

The daemon connects to the Reliant cloud platform and provides local tool
execution capabilities.

Credential resolution order:
  1. --token: an access token read from stdin (create one under Settings →
     Access Tokens in the app).
  2. The stored daemon credential in ~/.reliant/daemon.json (written by an
     earlier 'daemon start' or 'reliant daemon register'). It says so, and
     whose it is, before connecting; 'reliant auth logout' removes it, to sign
     in as someone else. When you are logged in to the CLI ('reliant auth
     login'), only the daemon credential of that same account is used: one
     of another account is passed over, said so, and the machine is paired
     as you instead, so the daemon never connects as someone else.
  3. Otherwise it pairs the machine: it prints a short code and a link, and
     you approve "this machine" in the Reliant app — on the link, or by typing
     the code into the Add machine window. Nothing has to reach back to this
     terminal, so it works over ssh. The credential it is given is separate
     from 'reliant auth login', which is never reused here. With --non-interactive (or RELIANT_DAEMON_NON_INTERACTIVE)
     the daemon never opens a browser: it stays resident and idle, publishing
     "awaiting_credentials" in its runtime state (see 'reliant daemon
     status'), and polls for a credential to appear on disk. Electron spawns
     the daemon this way: its own login page owns interactive sign-in.

One machine can serve several accounts. Each account keeps its own daemon
identity (under ~/.reliant/instances/<server>/<account>/<workspace>/): with
--token the gateway is asked whose token was pasted and the daemon runs as
that account; otherwise --account, else the most recently connected account,
applies. Two accounts can run side by side, even in the same workspace.
To switch back to an account whose token is already stored:
  reliant daemon start --account <user-id>

--label key=value declares a durable label for this machine (repeat it, or
separate pairs with commas). On every connect the server merges the declared
labels into the machine's labels: each key is set to its value, and labels
you did not declare are left alone. Labels decide machine-pool membership, so
a box started with
  reliant daemon start --label pool=pipeline --label gate=yes
joins the pool "pipeline" as soon as it connects, with no one labelling it.
RELIANT_DAEMON_LABELS (comma-separated) declares the same without the flag.

--auto-update (RELIANT_DAEMON_AUTO_UPDATE) has the daemon install new signed
releases by itself: it stages each one in the background and installs it as
soon as nothing running would notice, restarting in place. Running shell
commands, background processes and, on Linux, terminals go on across it. It
waits for what cannot: other tool calls, and on macOS a terminal used in the
last ten minutes. Only a reliant nothing else owns does: one
unpacked from a release archive into a directory you can write. The desktop
app's, Homebrew's or a system package's is left to them, and the log says so.
Off by default; 'reliant update' updates by hand.

--attach <dir> links a checkout to Reliant once the daemon is connected: the
folder becomes a project on this machine. When it is a checkout of an existing
project's git remote (say, an app you just deployed), that project is attached
here; otherwise a local project is created. It prints one line naming the
project. Re-running is harmless, and a failure is only a warning: the daemon
keeps running.
  reliant daemon start --attach .`,
		RunE: func(cmd *cobra.Command, args []string) (err error) {
			// Swapped in by the daemon this process was: anything that keeps
			// it from starting puts the previous binary back.
			swap := bootSwappedDaemon()
			defer func() { swap.revertOn(err) }()

			base, err := loadRootConfig(cmd)
			if err != nil {
				return err
			}
			dcfg, err := loadDaemonConfig(cmd)
			if err != nil {
				return err
			}
			machineLabels, err := daemonMachineLabels(cmd, dcfg, labelFlag)
			if err != nil {
				return err
			}
			webOrigins, err := cliconn.CLIWebOrigins(cmd)
			if err != nil {
				return err
			}
			var (
				instance   = daemonInstance(dcfg.GetInstance())
				grpcURL    = dcfg.GetGatewayUrl()
				port       = int(dcfg.GetGatewayPort())
				tlsMode    = dcfg.GetTlsMode()
				tlsCert    = dcfg.GetTlsCertFile()
				tlsKey     = dcfg.GetTlsKeyFile()
				serverMode = dcfg.GetServerMode()
				listenPort = int(dcfg.GetListenPort())
				host       = daemonHost(dcfg)
				// Electron spawns the daemon with --non-interactive so it
				// never opens a browser — Electron's own login page owns
				// interactive sign-in. See registerDaemon /
				// waitForCredentialsNonInteractive.
				nonInteractive = daemonNonInteractive(dcfg.GetNonInteractive(), host.Managed())
			)
			// Process-wide daemon settings, before the daemon spawns or
			// loads anything.
			osutil.ConfigureChildPriority(dcfg.GetChildPriority() == "normal")
			configloader.ConfigureWorktreeDir(strings.TrimSpace(dcfg.GetWorktreeDir()))

			// The target server is resolved before anything else because the
			// data directory is derived from it: the instance is (origin,
			// account, workspace), and every subsequent step — logging, the
			// runtime record, the stable daemon id — lives inside that
			// directory.
			//
			// cliconn.ResolveServer, not cliconn.ResolveConnection: the daemon authenticates
			// with its own daemon:connect token from the daemon store, keyed
			// by this server, so it needs no CLI credential.
			conn, err := cliconn.ResolveServer(cmd)
			if err != nil {
				return err
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			started := time.Now()
			var recordDir atomic.Pointer[string] // the data directory, once it is this daemon's
			go watchShutdownSignals(hotswap.StopSignals(), cmd.ErrOrStderr(), shutdownWatch{
				cancel: cancel, exit: os.Exit, grace: daemonShutdownGrace,
				endAfter: daemonEndCommandsAfter, endCommands: endBackgroundCommands,
				notEnded: func() int { return shell.GetBackgroundManager().NotEnded() + daemonruntime.CommandsNotEnded() },
				clearRecord: func() {
					if dir := recordDir.Load(); dir != nil {
						clearOwnRecord(*dir)
					}
				},
				describe: func(sig os.Signal) string {
					return stopcause.Capture(sig, "/proc", os.Getpid(), started, time.Now()).String()
				},
			})
			// Its owner's `reliant daemon restart` (daemon_restart.go), and
			// what starts the daemon again after it exits for one.
			restartRequests, stopRestartRequests := restartRequestSignals()
			defer stopRestartRequests()
			supervisor := restartSupervisor()

			// The instance account is the account this daemon's credential
			// belongs to, and it has to be settled before the data directory
			// is: the directory — and the saved daemon id inside it — is per
			// account. A pasted token names no account on its face, so it is
			// read and the gateway is asked whose it is first; otherwise the
			// stored credential's account applies (resolveInstanceAccount).
			var pastedToken string
			tokenVerified := false
			// want is the CLI login's account when the daemon is kept to it.
			var want cliauth.Account
			if useToken && !serverMode {
				pastedToken, err = readPastedToken(ctx, cmd)
				if err != nil {
					return err
				}
				gateway, err := resolveDaemonGateway(cmd, grpcURL, conn.GatewayURL, port, tlsMode, tlsCert, tlsKey)
				if err != nil {
					return err
				}
				owner, verified, err := accountForPastedToken(ctx, cmd, conn, gateway, pastedToken, nonInteractive)
				if err != nil {
					return err
				}
				tokenVerified = verified
				if strings.TrimSpace(instance.account) == "" {
					instance.account = owner
				}
			} else if !serverMode && !nonInteractive && strings.TrimSpace(instance.account) == "" {
				// A person at a terminal with no --account: keep the daemon
				// to the account the CLI is logged in as, when it names one
				// (account_in_step.go). Electron and managed pods run
				// non-interactively and name their account themselves, so
				// they never get here.
				gatewayFor := func(c *auth.DaemonCredentials) (daemonGateway, error) {
					saved := c.GatewayURL
					if saved == "" {
						saved = conn.GatewayURL
					}
					return resolveDaemonGateway(cmd, grpcURL, saved, port, tlsMode, tlsCert, tlsKey)
				}
				instance.account, want = daemonAccountForCLILogin(ctx, cmd, conn, gatewayFor)
				if !want.Known() {
					instance.account = resolveInstanceAccount("", conn.ServerURL)
				}
			} else {
				instance.account = resolveInstanceAccount(instance.account, conn.ServerURL)
			}
			dataDir, err := daemonDataDir(instance, conn.ServerURL)
			if err != nil {
				return err
			}
			// Before this daemon writes anything into the directory, and held
			// until the command returns: the runtime runs under it
			// (StartOptions.DataDirClaim), so there is no gap between this
			// check and the runtime in which a competing start could take
			// the directory (claimDataDir).
			claim, err := claimDataDir(dataDir)
			if err != nil {
				return err
			}
			defer claim.Release() //nolint:errcheck // safe on a nil claim
			recordDir.Store(&dataDir)

			// Keep the foreground stdout stream used by Electron/task while also
			// persisting an independently rotated tools-daemon log. Do not share
			// reliant.log with the API server: dev-electron can run both processes
			// against the same data root, and separate lumberjack writers must not
			// rotate the same file.
			setupToolsDaemonLogging(dataDir, verbose, host.Managed(), logSettings(base))
			defer logging.Close() //nolint:errcheck
			// Propagation always; the span relay (on unless --no-trace-relay
			// or the OTEL_* switches turn it off) is the runtime's
			// (daemonruntime/trace_relay.go).
			observability.InstallPropagation()

			// The daemon runtime publishes the record `daemon status` and
			// `daemon stop` read (PID, binary identity, gateway-stream state);
			// see internal/toolexec/daemonstate.

			// Clean up background processes on shutdown.
			defer shell.GetBackgroundManager().KillAllRunning()
			// Before that: the previous binary takes them back.
			defer func() { swap.revertOn(err) }()

			// A person's daemon: confirm or revert a swap `reliant update` or
			// an auto-update made, and update itself when its owner opted in
			// (--auto-update). A cloud machine's image is its version.
			selfUpdater := daemonSelfUpdater(ctx, host.Managed(), dcfg.GetAutoUpdate(), swap.pending)
			var selfUpdate daemonruntime.SelfUpdate
			var selfExec selfUpdateExec
			if selfUpdater != nil {
				selfUpdate, selfExec = selfUpdater, selfUpdater
			}

			// NOTE: the localhost OAuth helper is NOT started here. It is
			// opened ON DEMAND by the `auth.open_oauth_helper` daemon command
			// (internal/toolexec/daemonruntime/cmd_oauth_helper.go) when the
			// web app asks for it, and closed when the linking session ends.
			// A port that starts browsers and returns authorization codes
			// should exist for the seconds it is needed, not for the life of
			// every daemon on every machine.

			// In server mode, skip credential resolution — the gateway dials
			// into us and already knows our identity from the NATS connect command.
			if serverMode {
				logging.Info("Starting tools-daemon in server mode",
					"listen_port", listenPort, "data_dir", dataDir)

				err = runSelfUpdating(dataDir, func() error {
					return daemonruntime.Start(ctx, daemonruntime.StartOptions{
						DataDirClaim:    claim,
						StorageReaper:   storageReaperConfig(base, host.Managed()),
						WorktreeReclaim: worktreeReclaimConfig(base),
						IdleReclaim:     idleReclaimConfig(base),
						BootstrapConfig: bootstrap.DaemonBootstrapConfig{
							ServerMode:    true,
							ListenPort:    listenPort,
							DataDir:       dataDir,
							Name:          daemonName,
							MachineLabels: machineLabels,
							Verbose:       verbose,
							Supervisor:    daemonSupervisor(),
						},
						Host:               host,
						ChromeBrowserURL:   dcfg.GetChromeBrowserUrl(),
						Guards:             daemonGuards(dcfg),
						OAuthHelperOrigins: webOrigins,
						SelfUpdate:         selfUpdate,
						RestartRequests:    restartRequests,
						Supervisor:         supervisor,
						NoTraceRelay:       dcfg.GetNoTraceRelay(),
						NoPreviewTunnel:    dcfg.GetNoPreviewTunnel(),
					})
				}, selfExec)
				if errors.Is(err, daemonruntime.ErrUpgradeExit) {
					// Drained and exited to be restarted for an update; the
					// error carries its own exit code (75).
					logging.Info("tools-daemon exited to be restarted for an update")
					return err
				}
				if err != nil && !errors.Is(err, context.Canceled) {
					return fmt.Errorf("tools-daemon exited with error: %w", err)
				}
				logging.Info("tools-daemon shut down gracefully")
				return nil
			}

			// --- Client mode: resolve credentials for outbound connection ---
			logging.Info("Daemon target resolved", "server", conn.DescribeServer(), "gateway", conn.DescribeGateway())

			var creds *auth.DaemonCredentials
			if useToken {
				logging.Info("Daemon token identified by gateway",
					"account", instance.account, "verified", tokenVerified)
				creds, err = credentialsFromToken(cmd, conn, pastedToken, instance.account, tokenVerified)
				if err != nil {
					return err
				}
			} else {
				creds, err = resolveOrAwaitCredentials(ctx, cmd, conn, instance.account, want, dataDir, nonInteractive)
				if stoppedAwaitingSignIn(err, nonInteractive) {
					return nil
				}
				if err != nil {
					return err
				}
			}

			gateway, err := resolveDaemonGateway(cmd, grpcURL, creds.GatewayURL, port, tlsMode, tlsCert, tlsKey)
			if err != nil {
				return err
			}
			daemonGRPCURL, parsedTLSMode := gateway.url, gateway.tlsMode

			logging.Info("Starting tools-daemon", "port", port, "tls_mode", string(parsedTLSMode), "gateway_url", daemonGRPCURL, "data_dir", dataDir)

			startDaemon := func(c *auth.DaemonCredentials) error {
				return runSelfUpdating(dataDir, func() error {
					return daemonruntime.Start(ctx, daemonruntime.StartOptions{
						DataDirClaim:    claim,
						StorageReaper:   storageReaperConfig(base, host.Managed()),
						WorktreeReclaim: worktreeReclaimConfig(base),
						IdleReclaim:     idleReclaimConfig(base),
						BootstrapConfig: bootstrap.DaemonBootstrapConfig{
							AuthToken: c.PAT,
							GRPCURL:   daemonGRPCURL,
							TLSMode:   parsedTLSMode,
							DataDir:   dataDir,
							Name:      daemonName,
							// Declared on every registration; the server merges
							// them into the machine's durable labels.
							MachineLabels: machineLabels,
							ServerURL:     conn.ServerURL,
							// Per-instance identity, read from this instance's own
							// data directory. Keyed by origin it was shared by
							// every worktree on the machine, and the gateway —
							// which trusts the asserted id verbatim — evicted one
							// daemon on every registration.
							DaemonID:   bootstrap.ReadDaemonID(dataDir),
							ServerMode: false,
							ListenPort: listenPort,
							Verbose:    verbose,
							Supervisor: daemonSupervisor(),
						},
						Host:               host,
						ChromeBrowserURL:   dcfg.GetChromeBrowserUrl(),
						Guards:             daemonGuards(dcfg),
						OAuthHelperOrigins: webOrigins,
						SelfUpdate:         selfUpdate,
						RestartRequests:    restartRequests,
						Supervisor:         supervisor,
						NoTraceRelay:       dcfg.GetNoTraceRelay(),
						NoPreviewTunnel:    dcfg.GetNoPreviewTunnel(),
					})
				}, selfExec)
			}

			if attachDir != "" {
				// The daemon's own credential, read once connected (a
				// re-registration replaces it): it is the account this
				// machine serves, so the project lands where its agents run.
				account := instance.account
				go attachCheckoutWhenConnected(ctx, cmd.ErrOrStderr(), dataDir, attachDir, func() (projectCreator, error) {
					c, err := auth.ReadDaemonCredentials(conn.ServerURL, account)
					if err != nil || c == nil || strings.TrimSpace(c.PAT) == "" {
						return nil, errors.New("no daemon credential for this server")
					}
					return usercmd.NewProjectServiceClient(&cliconn.Connection{ServerURL: conn.ServerURL, SkipTLSVerify: conn.SkipTLSVerify, Token: c.PAT}), nil
				}, daemonAttachPoll)
			}

			logging.Info("Connecting daemon to gateway", "gateway_url", daemonGRPCURL)
			err = startDaemon(creds)
			if err != nil {
				failure, reRegister := daemonStartFailure(err, useToken, conn)
				if !reRegister {
					// A pasted token the gateway refused is gone for good; a
					// refused daemon id says nothing about the credential, which
					// is kept.
					if useToken && daemonCredentialRefused(err) {
						_ = auth.DeleteDaemonCredentials(conn.ServerURL, instance.account)
					}
					return failure
				}

				// Register flow: stale creds get cleaned up and we re-run the
				// daemon's own browser login (registerDaemon).
				logging.Warn("Daemon gateway authentication failed — deleting stale credentials and re-registering",
					"error", err, "code", connect.CodeOf(err).String(), "gateway_url", daemonGRPCURL)
				_ = auth.DeleteDaemonCredentials(conn.ServerURL, instance.account)

				// The next runtime does not know the commands of this one's
				// calls: it answers the calls as interrupted, and a stop would
				// miss the commands. So they end here. Background commands go
				// on: their manager is this process's.
				daemonruntime.EndCommands()

				if !nonInteractive {
					fmt.Fprintln(cmd.OutOrStdout(), "Credentials expired or revoked. Re-registering...")
				}
				newCreds, regErr := registerOrAwaitCredentials(ctx, cmd, conn, instance.account, want, dataDir, nonInteractive)
				if stoppedAwaitingSignIn(regErr, nonInteractive) {
					return nil
				}
				if regErr != nil {
					return fmt.Errorf("re-registration failed: %w (original: %v)", regErr, err)
				}

				logging.Info("Re-registered successfully, retrying connection...")
				if retryErr := startDaemon(newCreds); retryErr != nil {
					return fmt.Errorf("tools-daemon exited with error after re-registration: %w", retryErr)
				}

				logging.Info("tools-daemon shut down gracefully")
				return nil
			}

			logging.Info("tools-daemon shut down gracefully")
			return nil
		},
	}

	// --port, --grpc-url, --tls-*, --server-mode, --listen-port,
	// --non-interactive, the instance flags (--data-dir, --account,
	// --workspace) and the pod-only env settings: proto/reliant/config/v1 DaemonConfig.
	config.RegisterDaemonConfigFlags(cmd)

	cmd.Flags().BoolVar(&useToken, "token", false, "Read a PAT from stdin and use it as the daemon credential")
	cmd.Flags().StringVar(&daemonName, "name", "", "Human-friendly daemon name (default: <instance-id>@<hostname>)")
	cmd.Flags().StringVar(&attachDir, "attach", "", "Once connected, link this folder (a checkout) as a project on this machine")
	// Hand-registered: the generated flag of DaemonConfig.labels (a repeated
	// field) would keep only its last use. It replaces that field's value.
	cmd.Flags().Var(labelFlag, "label", "Durable machine label key=value, merged into this machine's labels on every connect (repeatable, or comma-separated; replaces RELIANT_DAEMON_LABELS). pool=<name> joins that machine pool")

	return cmd
}

// daemonProcessAlive reports whether pid names a live process. Signal 0 is the
// existence check.
func daemonProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return process.Signal(syscall.Signal(0)) == nil
}

// printDaemonRuntimeRecord writes the identifying detail behind the headline:
// which process, which binary, which gateway, and how long the stream has been
// in its current state.
func printDaemonRuntimeRecord(w io.Writer, state daemonstate.State, recordPath string) {
	now := time.Now().UTC()
	fmt.Fprintf(w, "  PID:      %d\n", state.PID)

	if state.Executable != "" {
		binary := state.Executable
		if !state.BinaryModTime.IsZero() {
			binary = fmt.Sprintf("%s (built %s, %s ago)",
				binary,
				state.BinaryModTime.Local().Format(time.RFC3339),
				now.Sub(state.BinaryModTime).Round(time.Second))
		}
		fmt.Fprintf(w, "  Binary:   %s\n", binary)
	}
	if state.Revision != "" {
		revision := state.Revision
		if state.Dirty {
			revision += " (built from a dirty tree)"
		}
		fmt.Fprintf(w, "  Revision: %s\n", revision)
	}
	if state.GatewayURL != "" {
		gateway := state.GatewayURL
		if state.TLSMode != "" {
			gateway = fmt.Sprintf("%s (%s)", gateway, state.TLSMode)
		}
		fmt.Fprintf(w, "  Gateway:  %s\n", gateway)
	}

	stream := string(state.Stream)
	if stream == "" {
		stream = "unknown"
	}
	if !state.StreamChangedAt.IsZero() {
		stream = fmt.Sprintf("%s for %s", stream, now.Sub(state.StreamChangedAt).Round(time.Second))
	}
	fmt.Fprintf(w, "  Stream:   %s\n", stream)
	if !state.Stream.Established() {
		if state.ConnectedAt.IsZero() {
			fmt.Fprintln(w, "            never connected since this daemon started")
		} else {
			fmt.Fprintf(w, "            last connected %s\n", state.ConnectedAt.Local().Format(time.RFC3339))
		}
	}
	printDaemonStreamStability(w, state, now)
	if state.StreamDetail != "" {
		fmt.Fprintf(w, "  Error:    %s\n", state.StreamDetail)
	}
	if up := state.Upgrade; up != nil {
		// A restart the platform asked for (the drain protocol).
		line := fmt.Sprintf("%s for %s", up.State, now.Sub(up.Since).Round(time.Second))
		if up.TargetVersion != "" {
			line += ", to " + up.TargetVersion
		}
		if !up.Deadline.IsZero() {
			line += ", deadline " + up.Deadline.Local().Format(time.RFC3339)
		}
		fmt.Fprintf(w, "  Restart:  %s\n", line)
		if up.Detail != "" {
			fmt.Fprintf(w, "            %s\n", up.Detail)
		}
	}
	if r := state.Rejected; r != nil {
		// The stream line says "connecting"; this says it is the credential.
		fmt.Fprintf(w, "  Auth:     the gateway has refused this daemon's credential %d times since %s ago (%s), last %s ago\n",
			r.Count, now.Sub(r.Since).Round(time.Second), r.Code, now.Sub(r.Last).Round(time.Second))
		fmt.Fprintln(w, "            the supervisor (the desktop app, or `reliant daemon start` at a terminal) must sign in again,")
		fmt.Fprintln(w, "            or the gateway is checking tokens against another database than the one that minted it")
	}
	if st := state.LastStall; st != nil {
		// The daemon's own side of a disconnect the gateway reads as the
		// machine going away: it did not run (internal/stallwatch).
		fmt.Fprintf(w, "  Stalls:   %d since this daemon started; the last, %s ago, for %s (%s)\n",
			state.Stalls, now.Sub(st.At).Round(time.Second), (time.Duration(st.DurationMS) * time.Millisecond).Round(time.Second), st.Cause)
		if st.Detail != "" {
			fmt.Fprintf(w, "            %s\n", st.Detail)
		}
	}
	fmt.Fprintf(w, "  Record:   %s\n", recordPath)
}

// printDaemonStreamStability reports whether the stream has HELD, not just
// whether it is up right now. An instantaneous sample of a stream that flaps
// every few seconds says "connected" nearly every time it is taken.
func printDaemonStreamStability(w io.Writer, state daemonstate.State, now time.Time) {
	if state.Sessions <= 1 && state.LastDisconnectAt.IsZero() {
		if state.Stream.Established() {
			fmt.Fprintf(w, "  Stability: stable — no reconnects since this daemon started\n")
		}
		return
	}
	verdict := "stable"
	if !state.Stable(now) {
		verdict = "UNSTABLE"
	}
	fmt.Fprintf(w, "  Stability: %s — %d stream sessions since this daemon started",
		verdict, state.Sessions)
	if !state.LastDisconnectAt.IsZero() {
		fmt.Fprintf(w, ", last dropped %s ago", now.Sub(state.LastDisconnectAt).Round(time.Second))
	}
	fmt.Fprintln(w)
	if verdict == "UNSTABLE" {
		fmt.Fprintf(w, "             a stream that dropped within the last %s will lose in-flight\n", daemonstate.StabilityWindow)
		fmt.Fprintln(w, "             tool calls; do not start long work against it")
	}
}

func newDaemonStatusCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Check daemon status",
		Long: `Reports whether a tools daemon process exists, whether its gateway stream is
actually established, and which binary it is running.

Tool execution happens inside the daemon, over that stream — a daemon process
whose stream never came up serves nothing. "Running" therefore means
"connected", not "a PID exists", and this command exits non-zero whenever the
stream is not established.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()

			cfg, err := config.LoadDaemonStatusConfig(cmd)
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
			recordPath := daemonstate.Path(dataDir)

			state, status, err := readDaemonRecord(dataDir)
			if err != nil {
				return fmt.Errorf("reading daemon runtime record: %w", err)
			}
			if status == daemonRecordMissing {
				fmt.Fprintln(out, "No daemon running (no runtime record found)")
				fmt.Fprintf(out, "  Record:   %s\n", recordPath)
				return fmt.Errorf("daemon not running")
			}
			if status == daemonRecordStale {
				fmt.Fprintf(out, "Daemon PID %d is not running (stale runtime record)\n", state.PID)
				fmt.Fprintf(out, "  Record:   %s\n", recordPath)
				return fmt.Errorf("daemon not running")
			}

			now := time.Now().UTC()
			switch {
			case state.Stream == daemonstate.StreamConnected && !state.Stable(now):
				fmt.Fprintln(out, "Daemon's gateway stream is established but FLAPPING — it is not serving reliably")
			case state.Stream == daemonstate.StreamConnected:
				fmt.Fprintln(out, "Daemon is running and its gateway stream is established")
			case state.Stream == daemonstate.StreamUnknown:
				fmt.Fprintln(out, "Daemon process exists but its gateway stream state is unknown")
			case state.Stream == daemonstate.StreamAwaitingCredentials:
				fmt.Fprintln(out, "Daemon is running but has no usable credentials — waiting for sign-in")
			default:
				fmt.Fprintf(out, "Daemon process exists but its gateway stream is NOT established (%s)\n", state.Stream)
			}
			printDaemonRuntimeRecord(out, state, recordPath)

			if state.Stream == daemonstate.StreamUnknown {
				return fmt.Errorf("daemon gateway stream state is unknown — it may be serving nothing")
			}
			if !state.Stream.Established() {
				return fmt.Errorf("daemon gateway stream is not established (%s) — it can serve no tool calls", state.Stream)
			}
			// Established is not the same as usable. A stream that dropped
			// moments ago will drop again mid-run and take every in-flight tool
			// call with it, so exit non-zero: this command is used as a
			// pre-flight, and a pre-flight that passes on a flapping stream is
			// worse than no pre-flight.
			if !state.Stable(now) {
				return fmt.Errorf(
					"daemon gateway stream is flapping — %d sessions, last dropped %s ago (needs %s unbroken)",
					state.Sessions, now.Sub(state.LastDisconnectAt).Round(time.Second), daemonstate.StabilityWindow)
			}
			return nil
		},
	}

	// --data-dir, --account, --workspace: proto/reliant/config/v1 DaemonStatusConfig.
	config.RegisterDaemonStatusConfigFlags(cmd)

	return cmd
}

// Stop timings. The daemon force-exits itself at daemonShutdownGrace, so a
// daemon running current code always beats daemonStopGrace and `stop` never
// needs to escalate; escalation exists for a daemon so wedged that even its own
// watchdog cannot run, and for older binaries that have none.
//
// The two graces are variables only so the tests can shrink them
// (setDaemonStopGraces): the escalation logic is the same at 50ms as at 12s,
// and waiting out the real values cost ~34s a run. Nothing else assigns them.
var (
	daemonStopGrace = 12 * time.Second
	daemonKillGrace = 5 * time.Second
)

const daemonStopPoll = 50 * time.Millisecond

// processControl is the seam over signalling and liveness. It exists so the
// stop path can be tested against a process that survives SIGKILL — the one
// case where `stop` must refuse to claim success, and a case no real process
// can be made to reproduce.
type processControl struct {
	alive  func(pid int) bool
	signal func(pid int, sig syscall.Signal) error
}

func realProcessControl() processControl {
	return processControl{
		alive: daemonProcessAlive,
		signal: func(pid int, sig syscall.Signal) error {
			process, err := os.FindProcess(pid)
			if err != nil {
				return err
			}
			return process.Signal(sig)
		},
	}
}

// awaitExit polls until pid is gone or timeout elapses, reporting whether it
// went. Polling with signal 0 is the ONLY way to observe a non-child process
// exiting: os.Process.Wait works on children, and against anything else it
// returns ECHILD in about 20 microseconds. `stop` used to wait on it in a
// goroutine and discard the error, so the "wait up to 10 seconds" it advertised
// was a 20-microsecond no-op, the escalation branch behind it was unreachable,
// and "Daemon stopped" was printed over a daemon that was still running.
func awaitExit(pc processControl, pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if !pc.alive(pid) {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(daemonStopPoll)
	}
}

// stopDaemonProcess signals the daemon and does not return success until the
// process is gone.
//
// The runtime record is cleared only once the process is confirmed dead. A
// missing record over a live process is strictly worse than a stale one: it
// makes the daemon invisible to `daemon status` (which reports "no daemon
// running") and to `daemon start` (which then starts a second one against the
// same gateway identity, and the pair evict each other indefinitely).
func stopDaemonProcess(w io.Writer, pc processControl, dataDir string, pid int, force bool) error {
	if pid <= 0 || !pc.alive(pid) {
		fmt.Fprintf(w, "Daemon PID %d is not running (stale runtime record)\n", pid)
		return clearDaemonRecord(w, dataDir)
	}

	sig, verb, grace := syscall.SIGTERM, "Stopping", daemonStopGrace
	if force {
		sig, verb, grace = syscall.SIGKILL, "Force killing", daemonKillGrace
	}

	fmt.Fprintf(w, "%s daemon (PID %d)...\n", verb, pid)
	if err := pc.signal(pid, sig); err != nil {
		if !pc.alive(pid) {
			fmt.Fprintf(w, "Daemon PID %d had already exited\n", pid)
			return clearDaemonRecord(w, dataDir)
		}
		return fmt.Errorf("signalling daemon PID %d with %v: %w", pid, sig, err)
	}

	if awaitExit(pc, pid, grace) {
		fmt.Fprintf(w, "Daemon stopped (PID %d exited)\n", pid)
		return clearDaemonRecord(w, dataDir)
	}

	if !force {
		fmt.Fprintf(w, "Daemon PID %d did not exit within %s — escalating to SIGKILL\n", pid, grace)
		if err := pc.signal(pid, syscall.SIGKILL); err != nil && pc.alive(pid) {
			return fmt.Errorf("daemon PID %d ignored SIGTERM and could not be killed: %w", pid, err)
		}
		if awaitExit(pc, pid, daemonKillGrace) {
			fmt.Fprintf(w, "Daemon killed (PID %d did not exit on SIGTERM)\n", pid)
			return clearDaemonRecord(w, dataDir)
		}
	}

	// Nothing was cleared. Say what is still true so the next command can act
	// on it rather than rediscovering it.
	fmt.Fprintf(w, "Daemon PID %d is STILL RUNNING after SIGKILL\n", pid)
	fmt.Fprintf(w, "  Record:   %s (kept — a live daemon must stay visible)\n", daemonstate.Path(dataDir))
	fmt.Fprintf(w, "  It still holds its gateway registration. Starting another daemon now\n")
	fmt.Fprintf(w, "  would make the two evict each other. Investigate PID %d first.\n", pid)
	return fmt.Errorf("daemon PID %d is still running after SIGTERM and SIGKILL", pid)
}

// refuseToStop is the check `daemon stop` makes on WHAT it is about to stop,
// whatever path led it to the record.
//
// Which record stop reads is decided by --data-dir, DAEMON_DATA_DIR, or the
// derived instance — and every one of those can name the daemon the command is
// running under. A cloud machine exports DAEMON_DATA_DIR to every shell its
// daemon starts; on a laptop, an agent working in the same worktree derives
// the same instance as the daemon that runs it. Narrowing how the directory is
// chosen therefore cannot make stop safe. Looking at the target does:
//
//   - the daemon is this process or one of its ancestors: stopping it ends the
//     session that asked, mid-command, with nobody left to restart it;
//   - the daemon is managed: the platform runs it, the CLI did not start it,
//     and stopping it takes the machine offline.
//
// Neither has an override. --force chooses the signal, not whether to send it.
// A record whose process is already gone is not refused: clearing it is
// harmless.
func refuseToStop(state daemonstate.State, dataDir string) error {
	if !daemonProcessAlive(state.PID) {
		return nil
	}
	if osutil.IsSelfOrAncestor(state.PID) {
		return fmt.Errorf("refusing to stop daemon PID %d: this command runs inside it (record %s). "+
			"Stopping it would end this session and everything else it is running; "+
			"stop it from a terminal of your own, outside Reliant",
			state.PID, daemonstate.Path(dataDir))
	}
	if state.Managed {
		return fmt.Errorf("refusing to stop daemon PID %d: it is a managed daemon (record %s). "+
			"Reliant runs this machine's daemon and restarts it; stopping it takes the machine offline. "+
			"Restart the machine from its page under Settings → Machines in the Reliant app instead",
			state.PID, daemonstate.Path(dataDir))
	}
	return nil
}

// claimDataDir is `daemon start`'s claim on dataDir, taken before the new
// daemon logs into the directory or touches its runtime record, and held while
// it waits to be paired or signed in.
//
// The runtime would claim the directory too (daemonstate.Acquire), but only
// once it starts, and `daemon start` writes first: its log, and the
// awaiting-credentials record while it waits to sign in. So a second daemon
// pointed at a running one's directory overwrote that daemon's record with
// awaiting_credentials while it was still connected (#2823). A probe alone
// fixed that, but a daemon still waiting for its credentials held nothing, so
// a second start in the same directory ran alongside it (TL-48). The claim is
// handed to daemonruntime.Start (StartOptions.DataDirClaim), which runs under
// it rather than taking its own, and released only when the command returns:
// there is no instant in which the directory is unclaimed, so a competing
// start is always refused here, before it logs in or registers. A claim that
// cannot be checked at all is logged and returned nil, and the runtime then
// takes its own.
func claimDataDir(dataDir string) (*daemonstate.Lock, error) {
	lock, err := daemonstate.Acquire(dataDir)
	if err == nil {
		return lock, nil
	}
	if !errors.Is(err, daemonstate.ErrLocked) {
		logging.Warn("Could not check whether another daemon holds the data directory", "data_dir", dataDir, "error", err)
		return nil, nil
	}
	who := "a running daemon"
	if state, readErr := daemonstate.Read(dataDir); readErr == nil && state.PID != 0 {
		who = fmt.Sprintf("daemon PID %d", state.PID)
		if state.Stream == daemonstate.StreamAwaitingCredentials {
			who += " (waiting to be signed in or paired)"
		}
	}
	return nil, fmt.Errorf("refusing to start: %s already runs in data directory %s (%w). "+
		"Stop it with `reliant daemon stop` first, or start this daemon in a directory of its own with --data-dir",
		who, dataDir, daemonstate.ErrLocked)
}

// clearDaemonRecord removes the runtime record of a process confirmed dead.
func clearDaemonRecord(w io.Writer, dataDir string) error {
	if err := daemonstate.Clear(dataDir); err != nil {
		fmt.Fprintf(w, "Warning: could not remove the runtime record: %v\n", err)
		return fmt.Errorf("removing daemon runtime record: %w", err)
	}
	return nil
}

func newDaemonStopCmd() *cobra.Command {
	var (
		force bool
	)

	cmd := &cobra.Command{
		Use:   "stop",
		Short: "Stop the tools daemon",
		Long: `Sends a graceful shutdown signal to the running tools daemon and waits for it
to actually exit. Use --force to SIGKILL immediately.

If the daemon does not exit within the grace period this escalates to SIGKILL,
and if it survives that, the command exits non-zero and leaves the runtime
record in place. A daemon reported as stopped while it is still running keeps
its gateway registration, and the next 'daemon start' then registers a second
daemon under the same identity — the two evict each other until one is killed.

Stop refuses two daemons outright, --force included: the one this command is
running inside (an agent's shell is a descendant of the daemon running the
agent, so stopping it ends the session that asked), and a managed daemon —
a cloud machine's, which Reliant runs and restarts. Restart a cloud machine from
Settings → Machines in the Reliant app.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.LoadDaemonStopConfig(cmd)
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
					fmt.Fprintln(cmd.OutOrStdout(), "No daemon running (no runtime record found)")
					fmt.Fprintf(cmd.OutOrStdout(), "  Record:   %s\n", daemonstate.Path(dataDir))
					return nil
				}
				return fmt.Errorf("reading daemon runtime record: %w", err)
			}
			if err := refuseToStop(state, dataDir); err != nil {
				return err
			}
			return stopDaemonProcess(cmd.OutOrStdout(), realProcessControl(), dataDir, state.PID, force)
		},
	}

	cmd.Flags().BoolVar(&force, "force", false, "Force kill (SIGKILL) instead of graceful shutdown")
	// --data-dir, --account, --workspace: proto/reliant/config/v1 DaemonStopConfig.
	config.RegisterDaemonStopConfigFlags(cmd)

	return cmd
}

func newDaemonLogsCmd() *cobra.Command {
	var (
		follow bool
		lines  int
	)

	cmd := &cobra.Command{
		Use:   "logs",
		Short: "Tail daemon logs",
		Long:  `Streams daemon log output. Defaults to the last 50 lines with live follow.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.LoadDaemonLogsConfig(cmd)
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
			logPath := toolsDaemonLogPath(dataDir)

			f, err := os.Open(logPath)
			if err != nil {
				return fmt.Errorf("opening log file %s: %w", logPath, err)
			}
			defer f.Close()

			// Read the last N lines
			tailLines, err := readLastLines(f, lines)
			if err != nil {
				return fmt.Errorf("reading log file: %w", err)
			}
			for _, line := range tailLines {
				fmt.Fprintln(cmd.OutOrStdout(), line)
			}

			if !follow {
				return nil
			}

			// Follow mode: poll for new content
			ctx, cancel := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer cancel()

			scanner := bufio.NewScanner(f)
			ticker := time.NewTicker(200 * time.Millisecond)
			defer ticker.Stop()

			for {
				select {
				case <-ctx.Done():
					return nil
				case <-ticker.C:
					for scanner.Scan() {
						fmt.Fprintln(cmd.OutOrStdout(), scanner.Text())
					}
				}
			}
		},
	}

	cmd.Flags().BoolVarP(&follow, "follow", "f", true, "Follow log output")
	cmd.Flags().IntVarP(&lines, "lines", "n", 50, "Number of lines to show")
	// --data-dir, --account, --workspace: proto/reliant/config/v1 DaemonLogsConfig.
	config.RegisterDaemonLogsConfigFlags(cmd)

	return cmd
}

// readLastLines reads the last n lines from a file, reading backwards from its
// end a chunk at a time until it has them (or reaches the start), so -n is
// honoured however long the log or its lines are. It leaves f's offset at the
// end, where --follow continues. It used to read only the last 1MB, so a
// large -n silently showed fewer lines (TL-10).
func readLastLines(f *os.File, n int) ([]string, error) {
	stat, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := stat.Size()
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		return nil, err
	}
	if size == 0 || n <= 0 {
		return nil, nil
	}

	const chunk = 64 << 10
	var buf []byte
	for off := size; off > 0; {
		readLen := int64(chunk)
		if off < readLen {
			readLen = off
		}
		off -= readLen
		b := make([]byte, readLen)
		if _, err := f.ReadAt(b, off); err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		buf = append(b, buf...)
		// n complete lines need n line breaks before the end (a final
		// newline ends the last line rather than starting another).
		if off > 0 && bytes.Count(bytes.TrimSuffix(buf, []byte("\n")), []byte("\n")) >= n {
			break
		}
	}

	allLines := strings.Split(strings.TrimSuffix(string(buf), "\n"), "\n")
	if len(allLines) <= n {
		return allLines, nil
	}
	return allLines[len(allLines)-n:], nil
}
