// Copyright (c) 2025 Reliant Labs
package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/reliant-labs/forge/pkg/serverkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/checkoutstate"
	"github.com/reliant-labs/reliant/internal/daemonerr"
	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
	"github.com/reliant-labs/reliant/internal/projectcheckout"
	"github.com/reliant-labs/reliant/internal/telemetry"
	"github.com/reliant-labs/reliant/internal/terminal"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

const (
	// wsPingInterval is how often the server sends a websocket ping frame.
	wsPingInterval = 30 * time.Second
	// wsPongTimeout is how long the server waits for a pong before closing
	// (terminalWSConfig.pongTimeout's default).
	wsPongTimeout = 45 * time.Second
	// wsDrainCloseGrace bounds how long a connection the server is closing
	// for shutdown waits for the browser's answering close frame.
	wsDrainCloseGrace = 2 * time.Second
	// wsWriteTimeout bounds one frame written by the output pump. Past it the
	// browser is not reading, and the connection ends (the browser
	// reconnects) instead of the pump blocking behind it while the output
	// hops behind the pump fill up.
	wsWriteTimeout = 15 * time.Second
)

// wsBearerProtocol is the subprotocol a browser offers in front of its token,
// ["bearer", <token>], as a voice call does: a browser WebSocket cannot set an
// Authorization header. The handshake answers "bearer" (a browser drops a
// connection whose offer goes unanswered) and never the token.
const wsBearerProtocol = "bearer"

var wsUpgrader = websocket.Upgrader{
	CheckOrigin:  func(r *http.Request) bool { return true },
	Subprotocols: []string{wsBearerProtocol},
}

// How a connection authenticated: the credential attribute of the
// sessions.started metric. A closed set that holds nothing of the credential.
const (
	credentialSubprotocol = "subprotocol"
	credentialQuery       = "query"
	credentialCookie      = "cookie"
)

// presentedToken is the token a connection carries and how it was sent: the
// one after "bearer" in its subprotocols, else the token query parameter,
// which clients released before the subprotocol send. Both are empty when it
// carries none.
func presentedToken(r *http.Request) (token, credential string) {
	protocols := websocket.Subprotocols(r)
	for i := 0; i+1 < len(protocols); i++ {
		if protocols[i] == wsBearerProtocol {
			return protocols[i+1], credentialSubprotocol
		}
	}
	if token = r.URL.Query().Get("token"); token != "" {
		return token, credentialQuery
	}
	return "", ""
}

// wsMessage is the JSON envelope sent from server to browser.
//
// SessionID is the DAEMON's session id, and the browser needs it to close the
// session later. The browser mints its own local id first (it needs a React key
// before the socket exists), so without this field it had no way to learn the
// real one — and CloseSession was called with the local id, which the daemon
// has never heard of. That failed every close and leaked the PTY.
//
// Code classifies an "error" the browser must handle differently from a
// broken session. See wsErrorWorkingDirUnavailable.
//
// DaemonID names the machine the terminal went to, on "init" and on every
// machine-specific error, and MachineName is what to call it. The browser
// shows it on every terminal, closes the session there, and names that machine
// when it is not up, not answering, or the folder is not on it. Both are empty
// only when no machine resolved at all.
type wsMessage struct {
	Type        string `json:"type"`
	Data        string `json:"data,omitempty"`
	Code        string `json:"code,omitempty"`
	PID         int32  `json:"pid,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
	DaemonID    string `json:"daemon_id,omitempty"`
	MachineName string `json:"machine_name,omitempty"`
	// Resumable, on "init": when the machine's stream drops, this server says
	// "paused", keeps the shell's session, and says "resumed" once it is
	// subscribed to it again. A browser that knows this waits for the same
	// shell; one that does not replaces it, as before.
	Resumable bool `json:"resumable,omitempty"`
}

// Messages of a resumable terminal (wsMessage.Resumable). Browsers that
// predate them ignore a type they do not know.
const (
	wsPaused  = "paused"
	wsResumed = "resumed"
)

// Codes of an "error" sent when the daemon refused the requested working
// directory. Neither is a server fault, so neither is logged as an error.
const (
	// wsErrorWorkingDirUnavailable: the directory may still appear — most
	// often a project whose clone has not finished, a workspace still being
	// created, or one the server cannot classify. The browser waits for the
	// directory and retries, instead of spending its reconnect budget as it
	// would on a broken session.
	wsErrorWorkingDirUnavailable = "working_dir_unavailable"

	// wsErrorWorkingDirMissing: nothing is going to create the directory —
	// its workspace was archived or deleted, failed to set up, or finished
	// setting up and the directory has since been removed. Retrying cannot
	// succeed; the browser stops and says so. In prod one persisted terminal
	// for a removed worktree retried every ~12s for five hours (905 refusals
	// on 2026-10-08) while the server answered working_dir_unavailable.
	wsErrorWorkingDirMissing = "working_dir_missing"
)

// Codes of an "error" sent when the machine, not the command, is why no
// terminal opened. The browser keys on these, never on the message text
// (13-p9-frontend-plan.md §7, R3w2).
const (
	// wsErrorNoMachine: the account has no machine at all. Nothing to wait
	// for; the browser offers to connect one and stops retrying.
	wsErrorNoMachine = "no_machine"
	// wsErrorDaemonUnavailable: the machine is starting, asleep or not
	// connected. The browser shows the wait and retries.
	wsErrorDaemonUnavailable = "daemon_unavailable"
	// wsErrorMachineNotAnswering: the machine is connected but did not open
	// the shell within terminalCreateTimeout — saturated or wedged. The
	// browser says so, naming the machine, and offers a retry instead of
	// spinning: asking a machine at load 220 again every few seconds only
	// adds to its load.
	wsErrorMachineNotAnswering = "machine_not_answering"
	// wsErrorCheckoutMissing: the terminal's machine has no checkout of the
	// project. Retrying cannot create one; the message names the machine and
	// the way out (switch to a machine that has it, or clone it there).
	wsErrorCheckoutMissing = "checkout_missing"
	// wsErrorSessionGone: the machine no longer has the shell, most often
	// because its daemon restarted while it was away. The browser opens a new
	// one; that is not worth an error in the user's scrollback.
	wsErrorSessionGone = "session_gone"
)

// terminalCreateTimeout bounds terminal.create, the part of the browser's
// wait for "init" or "error" that depends on the machine. The browser's own
// bound (TERMINAL_CONNECT_TIMEOUT_MS in Terminal.tsx) sits above it. Tests
// shrink it per handler with withTerminalCreateTimeout.
const terminalCreateTimeout = 30 * time.Second

// terminalCheckouts is what TerminalWSHandler reads to tell a working
// directory that may still appear from one that will not. The api-server
// cannot see the filesystem, so this is the workspace's recorded state.
//
// It is also where the terminal's machine comes from: GetChat with GetWorktree
// is daemonplacement.WorkspaceReader.
type terminalCheckouts interface {
	GetWorktree(ctx context.Context, id string) (*db.Worktree, error)
	GetChat(ctx context.Context, id string) (*db.Chat, error)
	GetProject(ctx context.Context, id string) (*db.Project, error)
	ListProjectDaemonsForProject(ctx context.Context, projectID string) ([]*db.ProjectDaemon, error)
	// GetDaemon names the terminal's machine, and confirms a checkout's
	// machine is the caller's (projectcheckout).
	GetDaemon(ctx context.Context, id string) (*db.Daemon, error)
}

// TerminalWSOption configures TerminalWSHandler.
type TerminalWSOption func(*terminalWSConfig)

type terminalWSConfig struct {
	checkouts     terminalCheckouts
	createTimeout time.Duration
	telemetry     terminalTelemetryProviders
	// pongTimeout is wsPongTimeout; a test shortens it to prove a ping
	// timeout without waiting 45s.
	pongTimeout time.Duration
	// session authenticates a connection by its sign-in session cookie
	// (WithSessionCookie); nil accepts a token only.
	session SessionAuthenticator
}

// withTerminalCreateTimeout replaces terminalCreateTimeout for one handler,
// so a test can shrink the bound without touching any other handler.
func withTerminalCreateTimeout(d time.Duration) TerminalWSOption {
	return func(c *terminalWSConfig) { c.createTimeout = d }
}

// WithTerminalCheckouts lets the handler open the terminal on the machine that
// holds its workspace (see terminalMachine), and classify a missing working
// directory as one that may still appear (working_dir_unavailable) or one that
// will not (working_dir_missing). Without it the terminal goes to the default
// machine and every missing directory is working_dir_unavailable, which the
// browser waits on.
func WithTerminalCheckouts(checkouts terminalCheckouts) TerminalWSOption {
	return func(c *terminalWSConfig) { c.checkouts = checkouts }
}

// SessionAuthenticator authenticates a request by its sign-in session cookie
// and answers the caller's user id (grpcserver passes UserAuth.AuthenticateHTTP).
type SessionAuthenticator func(r *http.Request) (string, error)

// WithSessionCookie lets a connection that sends no token authenticate with
// the sign-in session cookie instead, when the upgrade comes from this API's
// own origin (sameOriginUpgrade). Without it a connection needs a token
// (presentedToken).
func WithSessionCookie(authenticate SessionAuthenticator) TerminalWSOption {
	return func(c *terminalWSConfig) { c.session = authenticate }
}

// hasSessionCookie reports whether r carries the sign-in session cookie, by
// either name (the plain one is honoured only in local development, by the
// authenticator).
func hasSessionCookie(r *http.Request) bool {
	for _, name := range []string{auth.SecureSessionCookieName, auth.SessionCookieName} {
		if c, err := r.Cookie(name); err == nil && c.Value != "" {
			return true
		}
	}
	return false
}

// sameOriginUpgrade reports whether a WebSocket handshake comes from this
// API's own origin. A browser always sends Origin on a handshake and, when it
// can, Sec-Fetch-Site; a request with no Origin is no browser's, so it carries
// no victim's cookie. Same-origin is the browser's own verdict (the web app's
// /_api/@reliant proxy, where Host is the upstream's); any other verdict it
// gives (same-site, cross-site) is final. A browser that sends no verdict is
// judged by its Origin, which must be this request's whole origin: scheme,
// host and port. A same-site sibling host is not this origin, and neither is
// http://<this host> on an https API: a page served over plain HTTP must not
// ride the secure session cookie. When the request's scheme cannot be
// established, the upgrade is refused.
func sameOriginUpgrade(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin":
		return true
	case "":
	default:
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	scheme, ok := requestScheme(r)
	if !ok || u.Scheme != scheme {
		return false
	}
	// The browser sends the Secure (__Host-) cookie only over a secure
	// connection, so an insecure origin presenting it is never this API's,
	// whatever the request's scheme was taken to be.
	if c, err := r.Cookie(auth.SecureSessionCookieName); err == nil && c.Value != "" && u.Scheme != "https" {
		return false
	}
	return canonicalHostPort(scheme, u.Host) == canonicalHostPort(scheme, r.Host)
}

// requestScheme is the scheme the client reached this API on: https when
// this process terminated TLS, else the X-Forwarded-Proto the ingress that
// terminated it set (a page cannot set that header on a WebSocket
// handshake), else http. ok is false when the forwarded scheme is neither.
func requestScheme(r *http.Request) (scheme string, ok bool) {
	if r.TLS != nil {
		return "https", true
	}
	proto := r.Header.Get("X-Forwarded-Proto")
	if proto == "" {
		return "http", true
	}
	// A chain of proxies appends; the first is the client-facing one.
	proto, _, _ = strings.Cut(proto, ",")
	switch proto = strings.ToLower(strings.TrimSpace(proto)); proto {
	case "http", "https":
		return proto, true
	}
	return "", false
}

// canonicalHostPort is hostport lowercased with the scheme's default port
// made explicit, so https://h and Host h:443 name the same origin.
func canonicalHostPort(scheme, hostport string) string {
	u := url.URL{Host: hostport}
	port := u.Port()
	if port == "" {
		port = "80"
		if scheme == "https" {
			port = "443"
		}
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// withTerminalTelemetry sends the handler's spans and metrics to p instead of
// the process's global providers. For tests.
func withTerminalTelemetry(p terminalTelemetryProviders) TerminalWSOption {
	return func(c *terminalWSConfig) { c.telemetry = p }
}

// withPongTimeout overrides wsPongTimeout. For tests.
func withPongTimeout(d time.Duration) TerminalWSOption {
	return func(c *terminalWSConfig) { c.pongTimeout = d }
}

// workingDirMayAppear reports whether a working directory the daemon could
// not find may still be created. When the answer cannot be known it is true:
// waiting on a directory that never appears costs a retry loop, while giving
// up on a clone that is about to land strands the user.
//
// daemonID is the machine the terminal reached ("" when default resolution
// picked it).
func (c terminalWSConfig) workingDirMayAppear(ctx context.Context, router toolexec.DaemonRouter, userID, daemonID, worktreeID string) bool {
	if c.checkouts == nil || worktreeID == "" {
		return true
	}
	wt, err := c.checkouts.GetWorktree(ctx, worktreeID)
	switch {
	case errors.Is(err, core.ErrWorktreeNotFound):
		return false
	case err != nil || wt == nil:
		return true
	case wt.DeletedAt != nil:
		return false // archived
	}
	switch reliantv1.WorktreeStatus(wt.Status) {
	case reliantv1.WorktreeStatus_WORKTREE_STATUS_CREATING:
		return true
	case reliantv1.WorktreeStatus_WORKTREE_STATUS_FAILED:
		return false
	}
	if !wt.IsMain {
		// Set up and since removed: nothing recreates a worktree directory.
		return false
	}
	// The main checkout is the project's clone; only a clone still installing
	// on the machine this terminal reached will create it.
	rows, err := c.checkouts.ListProjectDaemonsForProject(ctx, wt.ProjectID)
	if err != nil {
		return true
	}
	if daemonID == "" {
		daemonID, _ = router.ResolveDaemonID(ctx, userID)
	}
	state, _ := checkoutstate.On(rows, daemonID)
	return state == reliantv1.ProjectCheckoutState_PROJECT_CHECKOUT_STATE_CLONING
}

// terminalPlacement is where a terminal opens: the machine every command of
// the connection goes to, and the directory ON THAT MACHINE its shell starts
// in.
type terminalPlacement struct {
	daemonID   string
	workingDir string
}

// placementRefusal is a terminal that cannot open on its machine for a reason
// the user can act on: the project is not checked out there. It is said to
// the browser with its code and the machine, and is not a server fault.
type placementRefusal struct {
	code     string
	message  string
	daemonID string
}

func (r *placementRefusal) Error() string { return r.message }

// terminalCheckoutPurpose finishes projectcheckout's refusal sentence ("clone
// it onto <machine> to <purpose>").
const terminalCheckoutPurpose = "open a terminal in it"

// place picks the terminal's machine and working directory.
//
// The machine is the rule the Files tab reads by
// (daemonplacement.WorkspaceDaemon): an owned worktree's owner, else the
// chat's machine — where the chat's agent runs, so the terminal sees the same
// disk. A branch workspace exists on one machine's disk; opening its terminal
// on the default machine reported the workspace as archived or removed.
//
// The project's main checkout is on every machine that holds the project, at
// a path of THAT machine's (projects.path, which the browser sends, is the
// path on the machine that created it). So for the main checkout the machine
// and the directory come from that machine's project_daemons row
// (projectcheckout.ForMachine), and a machine without a checkout is refused by
// name rather than opened in a directory that is not there. With no chat, the
// machine is the one the project's work is placed on, never the account's
// arbitrary default: a terminal opened with no chat used to land on whichever
// of the user's machines answered first.
//
// Whatever decides it, the machine is resolved here and pinned, so the
// browser is told which machine the terminal is on and every later command
// goes to the same one.
func (c terminalWSConfig) place(ctx context.Context, router toolexec.DaemonRouter, userID, projectID, worktreeID, chatID, workingDir string) (terminalPlacement, error) {
	p := terminalPlacement{workingDir: workingDir}
	if c.checkouts != nil {
		ws, err := daemonplacement.WorkspaceDaemon(ctx, c.checkouts, userID, projectID, worktreeID, chatID)
		if err != nil {
			return terminalPlacement{}, err
		}
		p.daemonID = ws.DaemonID
		if projectID != "" && c.isMainCheckout(ctx, worktreeID) {
			if err := c.placeOnCheckout(ctx, router, userID, projectID, &p); err != nil {
				return terminalPlacement{}, err
			}
		}
		if err := c.requireFolder(ctx, router, userID, projectID, worktreeID, &p); err != nil {
			return terminalPlacement{}, err
		}
	}
	if p.daemonID == "" {
		// Pinned to what default resolution names now. When nothing
		// resolves, the create below reports the machine's state.
		if resolved, err := router.ResolveDaemonID(ctx, userID); err == nil {
			p.daemonID = resolved
		}
	}
	return p, nil
}

// requireFolder gives a terminal opened for a project or workspace without a
// directory that workspace's own, or refuses: the daemon starts a shell with
// none in the user's home. One opened for neither keeps doing so.
func (c terminalWSConfig) requireFolder(ctx context.Context, router toolexec.DaemonRouter, userID, projectID, worktreeID string, p *terminalPlacement) error {
	if p.workingDir != "" || (projectID == "" && worktreeID == "") {
		return nil
	}
	if worktreeID != "" {
		if wt, err := c.checkouts.GetWorktree(ctx, worktreeID); err == nil && wt != nil {
			if wt.IsMain {
				return c.placeOnCheckout(ctx, router, userID, wt.ProjectID, p)
			}
			p.workingDir = wt.Path
		}
	}
	if p.workingDir == "" {
		return &placementRefusal{code: wsErrorWorkingDirMissing, message: "this workspace has no folder on record, so no terminal was opened", daemonID: p.daemonID}
	}
	return nil
}

// orgStamp is the org policy stamp of a terminal opened for this chat,
// project or workspace (daemonpolicy.OrgStamp; control-plane
// docs/design/org-policies.md §5.4): the org's forced `credentials: none`
// when its machines rule is enforced, else nil.
//
// The org is that of the workspace the terminal opens in, judged as
// placement judges it (daemonplacement.WorkspaceDaemon): the project named,
// else the workspace's project, else the chat's. A chat of another project
// is stale UI context and decides nothing, so naming a chat of a relaxed org
// beside a forced org's project cannot shed the project's stamp, nor can a
// stale chat impose its org on another project's terminal. The project's org
// wins; the chat's counts only when the project records none.
func (c terminalWSConfig) orgStamp(ctx context.Context, projectID, worktreeID, chatID string) map[string]interface{} {
	if c.checkouts == nil {
		return nil
	}
	if projectID == "" && worktreeID != "" {
		if wt, err := c.checkouts.GetWorktree(ctx, worktreeID); err == nil && wt != nil {
			projectID = wt.ProjectID
		}
	}
	var chat *db.Chat
	if chatID != "" {
		if got, err := c.checkouts.GetChat(ctx, chatID); err == nil && got != nil && (projectID == "" || got.ProjectID == projectID) {
			chat = got
			if projectID == "" {
				projectID = got.ProjectID
			}
		}
	}
	org := ""
	if projectID != "" {
		if project, err := c.checkouts.GetProject(ctx, projectID); err == nil && project != nil && project.OrgID != nil {
			org = *project.OrgID
		}
	}
	if org == "" && chat != nil && chat.OrgID != nil {
		org = *chat.OrgID
	}
	d := orgpolicy.ForceCredentialsNone(ctx, org)
	d.Record(ctx, "terminal", true)
	if !d.Enforced {
		return nil
	}
	stamp := &daemonpolicy.OrgStamp{OrgID: org, Version: d.Version, Credentials: daemonpolicy.CredentialsNone}
	return stamp.ContextValue()
}

// isMainCheckout reports whether worktreeID names the project's main checkout
// ("" is the main checkout too). A branch workspace, or one whose row cannot
// be read, is not.
func (c terminalWSConfig) isMainCheckout(ctx context.Context, worktreeID string) bool {
	if worktreeID == "" {
		return true
	}
	wt, err := c.checkouts.GetWorktree(ctx, worktreeID)
	return err == nil && wt != nil && wt.IsMain
}

// placeOnCheckout moves p onto the project's main checkout on p.daemonID ("":
// the machine the project's work is placed on), or refuses with the machine
// named.
func (c terminalWSConfig) placeOnCheckout(ctx context.Context, router toolexec.DaemonRouter, userID, projectID string, p *terminalPlacement) error {
	project, err := c.checkouts.GetProject(ctx, projectID)
	if err != nil || !authz.CanWriteProject(ctx, userID, project) {
		return daemonplacement.ErrForeignWorkspace
	}
	machines, _ := router.(daemonplacement.Machines)
	target, err := projectcheckout.ForMachine(ctx, c.checkouts, machines, userID, project, p.daemonID, terminalCheckoutPurpose)
	if err != nil {
		if !projectcheckout.IsMissing(err) {
			return err
		}
		code := wsErrorCheckoutMissing
		if rows, rowsErr := c.checkouts.ListProjectDaemonsForProject(ctx, projectID); rowsErr == nil {
			if state, _ := checkoutstate.On(rows, p.daemonID); state == reliantv1.ProjectCheckoutState_PROJECT_CHECKOUT_STATE_CLONING {
				// A clone landing will create it: the browser waits.
				code = wsErrorWorkingDirUnavailable
			}
		}
		return &placementRefusal{code: code, message: err.Error(), daemonID: p.daemonID}
	}
	p.daemonID = target.DaemonID
	p.workingDir = target.Rebase(p.workingDir)
	return nil
}

// machineName is what the browser calls the terminal's machine, by the rule
// every server-side sentence uses (daemonplacement.MachineName), as a label
// rather than inside a sentence: a name the owner gave is unquoted. Only the
// caller's own machines are named; anything else is its short id.
func (c terminalWSConfig) machineName(ctx context.Context, userID, daemonID string) string {
	if daemonID == "" {
		return ""
	}
	var names daemonplacement.DaemonReader
	if c.checkouts != nil {
		names = ownMachines{r: c.checkouts, userID: userID}
	}
	name := daemonplacement.MachineName(ctx, names, daemonID)
	if label, err := strconv.Unquote(name); err == nil {
		return label
	}
	return name
}

// ownMachines reads only userID's machine records.
type ownMachines struct {
	r      daemonplacement.DaemonReader
	userID string
}

func (o ownMachines) GetDaemon(ctx context.Context, id string) (*db.Daemon, error) {
	d, err := o.r.GetDaemon(ctx, id)
	if err != nil || !authz.CanWriteMachine(ctx, o.userID, d) {
		return nil, err
	}
	return d, nil
}

// wsMessagePong answers a browser "ping". The browser cannot see protocol-level
// ping frames, and a laptop that slept can keep a dead socket in OPEN state
// until TCP notices; it pings after waking and replaces the socket when no
// answer (or anything else) arrives.
const (
	wsClientPing = "ping"
	wsServerPong = "pong"
)

// wsResizeMessage is the JSON message the browser sends for resize events and
// liveness pings (Type "resize" / "ping").
type wsResizeMessage struct {
	Type string `json:"type"`
	Cols uint32 `json:"cols"`
	Rows uint32 `json:"rows"`
}

// TerminalWSHandler returns an http.HandlerFunc that upgrades to WebSocket and
// proxies terminal I/O through the DaemonRouter interface.
//
// Query parameters:
//   - token:      (deprecated) the token, from clients released before the
//     "bearer" subprotocol (see presentedToken)
//   - workingDir: directory to start the shell in
//   - worktreeId: (optional) worktree identifier
//   - projectId:  (optional) the project the terminal belongs to
//   - chatId:     (optional) the chat the terminal was opened beside; on the
//     main checkout its machine is the terminal's (see place)
//   - reconnect:  (optional) "1" when the browser is replacing a connection
//     this terminal already had; recorded on the connection's telemetry
//   - traceparent, tracestate: (optional) the browser's W3C trace context,
//     which a browser WebSocket cannot send as headers
//
// Each authenticated connection is one terminal.session server span,
// continuing the browser's trace, and the reliant.terminal.* metrics
// (terminal_ws_telemetry.go). A request refused before authentication is
// counted, never traced: an unauthenticated caller chooses no trace parent and
// no attribute.
//
// The handler works identically with NATSDaemonRouter (daemon-gateway) and
// LocalDaemonRouter.
func TerminalWSHandler(router toolexec.DaemonRouter, validator auth.TokenValidator, opts ...TerminalWSOption) http.HandlerFunc {
	cfg := terminalWSConfig{createTimeout: terminalCreateTimeout, pongTimeout: wsPongTimeout}
	for _, opt := range opts {
		opt(&cfg)
	}
	tel := newTerminalWSTelemetry(cfg.telemetry)
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		token, credential := presentedToken(r)
		workingDir := q.Get("workingDir")
		worktreeID := q.Get("worktreeId")
		projectID := q.Get("projectId")
		chatID := q.Get("chatId")
		reconnect := q.Get("reconnect") == "1"

		// --- Authenticate ---
		// Before the token is valid nothing the caller sent reaches
		// telemetry: a refusal is counted, not traced (see reject).
		if validator == nil {
			tel.reject(r.Context(), outcomeUnauthenticated)
			http.Error(w, "auth not configured", http.StatusInternalServerError)
			return
		}
		var userID string
		switch {
		case token == "" && cfg.session != nil && hasSessionCookie(r):
			// The sign-in session cookie (forge sign-in: the web app's
			// same-origin /_api/@reliant, the desktop app's main process).
			// A browser attaches a cookie to a WebSocket handshake from ANY
			// page that opens one here, and CheckOrigin admits every origin,
			// so a cookie-authenticated upgrade must come from this API's
			// own origin: cross-site WebSocket hijacking otherwise.
			if !sameOriginUpgrade(r) {
				tel.reject(r.Context(), outcomeUnauthenticated)
				http.Error(w, "a terminal connection authenticated by the session cookie must come from the app's own origin", http.StatusForbidden)
				return
			}
			uid, err := cfg.session(r)
			if err != nil || uid == "" {
				tel.reject(r.Context(), outcomeUnauthenticated)
				logging.WarnContext(r.Context(), "[TerminalWS] Invalid session", "error", err)
				http.Error(w, "invalid or expired session", http.StatusUnauthorized)
				return
			}
			userID, credential = uid, credentialCookie
		case token == "":
			tel.reject(r.Context(), outcomeUnauthenticated)
			http.Error(w, "missing credential", http.StatusUnauthorized)
			return
		default:
			claims, err := validator.ValidateToken(token)
			if err != nil {
				tel.reject(r.Context(), outcomeUnauthenticated)
				logging.WarnContext(r.Context(), "[TerminalWS] Invalid token", "error", err)
				http.Error(w, "invalid or expired token", http.StatusUnauthorized)
				return
			}
			userID = claims.Sub
		}

		// Everything this connection logs and sends to the daemon runs under
		// its span, so each line carries the trace id and the daemon's
		// commands continue the trace.
		spanCtx, sess := tel.begin(r, reconnect)
		// Deferred first, so it runs last: after the daemon session is
		// closed and the socket with it.
		defer sess.finish(spanCtx)
		spanCtx = telemetry.BindUser(spanCtx, userID)
		// Every line this connection logs says whose terminal it was.
		logFields := []any{"user_id", userID, "project_id", projectID, "worktree_id", worktreeID, "chat_id", chatID}

		// --- Upgrade to WebSocket ---
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			sess.end(outcomeUpgradeFailed, err)
			logging.ErrorContext(spanCtx, "[TerminalWS] WebSocket upgrade failed", append([]any{"error", err}, logFields...)...)
			return
		}
		defer conn.Close()
		sess.opened(spanCtx, credential)

		ctx, cancel := context.WithCancel(spanCtx)
		defer cancel()

		// The server is draining (the route is serverkit.LongLived): close
		// with 1012, service restart, which the browser reconnects on — not
		// 1000, which it reads as "the shell exited". The alternative was the
		// process exit dropping the TCP connection, with
		// closeDaemonTerminalSession below never running and the daemon's PTY
		// leaked. The read deadline bounds the wait for the browser's
		// answering close frame, which is what returns the input pump's read;
		// the drain waits for this handler to return, with ctx still live for
		// the session close.
		var draining atomic.Bool
		stopDrainClose := serverkit.AfterDrain(r.Context(), func() {
			draining.Store(true)
			deadline := time.Now().Add(wsDrainCloseGrace)
			_ = conn.WriteControl(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseServiceRestart, "server restarting"), deadline)
			_ = conn.SetReadDeadline(deadline)
		})
		defer stopDrainClose()

		// --- Pick the machine ---
		// Every command of this connection — create, input, resize, output,
		// close — goes to the one machine holding the workspace.
		placement, err := cfg.place(ctx, router, userID, projectID, worktreeID, chatID, workingDir)
		var refusal *placementRefusal
		switch {
		case errors.As(err, &refusal):
			// The user's state, said with the machine: INFO, not an error.
			sess.end(refusal.code, nil) // the outcome is the code the browser is sent
			logging.InfoContext(ctx, "[TerminalWS] Project not checked out on the terminal's machine",
				append([]any{"code", refusal.code, "machine", refusal.daemonID, "error", err}, logFields...)...)
			writeWSJSON(conn, wsMessage{Type: "error", Code: refusal.code, Data: refusal.message,
				DaemonID: refusal.daemonID, MachineName: cfg.machineName(ctx, userID, refusal.daemonID)})
			return
		case errors.Is(err, daemonplacement.ErrForeignChat):
			sess.end(outcomeWorkspaceNotFound, nil)
			writeWSRefusal(ctx, conn, "chat not found", logFields...)
			return
		case errors.Is(err, daemonplacement.ErrForeignWorkspace):
			sess.end(outcomeWorkspaceNotFound, nil)
			writeWSRefusal(ctx, conn, "worktree not found", logFields...)
			return
		case err != nil:
			sess.end(outcomePlacementFailed, err)
			writeWSError(ctx, conn, "resolve the workspace's machine", append([]any{"error", err}, logFields...)...)
			return
		}
		if cfg.checkouts != nil {
			// Placement checked the ids are the caller's; without checkouts
			// nothing did, and an unchecked id stays off the span.
			sess.placed(projectID, worktreeID)
		}
		daemonID := placement.daemonID
		machineName := cfg.machineName(ctx, userID, daemonID)
		if daemonID != "" {
			logFields = append(logFields, "daemon_id", daemonID)
			ctx = toolexec.WithDaemonSelector(ctx, &toolexec.DaemonSelector{ID: daemonID})
		}

		// --- Create terminal session via daemon ---
		createReq := map[string]any{
			"working_dir": placement.workingDir,
		}
		if worktreeID != "" {
			createReq["worktree_id"] = worktreeID
		}
		// The org of the work the terminal is opened for may force
		// `credentials: none` on its machines; a daemon that reads the stamp
		// then starts the shell without credentials (one that predates it
		// ignores the key).
		if stamp := cfg.orgStamp(ctx, projectID, worktreeID, chatID); stamp != nil {
			createReq[daemonpolicy.OrgStampContextKey] = stamp
		}
		payload, err := json.Marshal(createReq)
		if err != nil {
			sess.end(outcomeCreateFailed, err)
			writeWSError(ctx, conn, fmt.Sprintf("marshal create request: %v", err), logFields...)
			return
		}

		// Bounded as a whole: a saturated machine must end in an answer the
		// browser can show, not a spinner (see terminalCreateTimeout).
		createCtx, cancelCreate := context.WithTimeout(ctx, cfg.createTimeout)
		respBytes, err := sendToMachine(createCtx, router, userID, daemonID, "terminal.create", payload, int32(cfg.createTimeout/time.Millisecond))
		cancelCreate()
		if err != nil {
			if terminal.IsWorkingDirUnavailable(err) {
				// The user's own state — a directory that is not there — so
				// INFO, not an error.
				mayAppear := cfg.workingDirMayAppear(ctx, router, userID, daemonID, worktreeID)
				code := wsErrorWorkingDirMissing
				if mayAppear {
					code = wsErrorWorkingDirUnavailable
				}
				sess.end(code, nil) // the outcome is the code the browser is sent
				logging.InfoContext(ctx, "[TerminalWS] Working directory unavailable",
					append([]any{"requested_working_dir", workingDir, "working_dir", placement.workingDir, "may_appear", mayAppear, "error", err}, logFields...)...)
				writeWSJSON(conn, wsMessage{Type: "error", Code: code, Data: err.Error(), DaemonID: daemonID, MachineName: machineName})
				return
			}
			message := fmt.Sprintf("create terminal session: %v", err)
			// No machine, one that is not up yet, or one that is up but not
			// answering is the machine's state: the browser shows it, naming
			// the machine. Said once per window (see logTerminalMachineState).
			if state, ok := terminalMachineState(err); ok {
				sess.end(outcomeMachineUnavailable, err)
				sess.machineState(state)
				logTerminalMachineState(ctx, router, userID, daemonID, state, err, logFields)
				writeWSJSON(conn, wsMessage{Type: "error", Code: terminalMachineStateCode(state), Data: message, DaemonID: daemonID, MachineName: machineName})
				return
			}
			sess.end(outcomeCreateFailed, err)
			writeWSError(ctx, conn, message, append([]any{"error", err}, logFields...)...)
			return
		}

		var createResp struct {
			SessionID string `json:"session_id"`
			PID       int32  `json:"pid"`
			// Where the shell actually started. Empty only from a daemon
			// that predates reporting it.
			WorkingDir string `json:"working_dir"`
		}
		if err := json.Unmarshal(respBytes, &createResp); err != nil {
			sess.end(outcomeCreateFailed, err)
			writeWSError(ctx, conn, fmt.Sprintf("unmarshal create response: %v", err), logFields...)
			return
		}

		sessionID := createResp.SessionID
		sess.created(sessionID)
		// This connection owns the session, so it closes it however the
		// connection ends — including every early return below.
		defer closeDaemonTerminalSession(ctx, router, userID, daemonID, sessionID)
		// Both directories, so a terminal in the wrong place is diagnosable
		// from this line alone: this server cannot see the filesystem.
		logFields = append(logFields, "session_id", sessionID)
		logging.InfoContext(ctx, "[TerminalWS] Session created",
			append([]any{
				"pid", createResp.PID,
				"requested_working_dir", workingDir,
				"working_dir", createResp.WorkingDir,
				"reconnect", reconnect,
			}, logFields...)...)

		// --- Subscribe to terminal output ---
		// Before "init", which says whether the terminal survives its
		// machine's reconnects.
		outputCh, unsub, resumable, err := subscribeTerminal(ctx, router, userID, sessionID)
		if err != nil {
			sess.end(outcomeSubscribeFailed, err)
			writeWSError(ctx, conn, fmt.Sprintf("subscribe terminal output: %v", err), logFields...)
			return
		}
		defer unsub()

		// Send init message to browser, carrying the daemon's session id so the
		// browser can address this session on close. See wsMessage.SessionID.
		writeWSJSON(conn, wsMessage{Type: "init", PID: createResp.PID, SessionID: sessionID, DaemonID: daemonID, MachineName: machineName, Resumable: resumable})

		// --- WebSocket keepalive ---
		// Set initial pong deadline; each pong resets it.
		_ = conn.SetReadDeadline(time.Now().Add(cfg.pongTimeout))
		conn.SetPongHandler(func(string) error {
			// Once the connection is ending, a late pong must not push back
			// the drain's close deadline.
			if ctx.Err() != nil {
				return nil
			}
			_ = conn.SetReadDeadline(time.Now().Add(cfg.pongTimeout))
			return nil
		})

		// --- Pump goroutines ---
		var wg sync.WaitGroup
		wg.Add(3)

		// endSession records why the connection ended — the first pump to
		// end it names the outcome — and stops the others.
		endSession := func(outcome string, err error) {
			sess.end(outcome, err)
			cancel()
		}

		size := &terminalSize{send: func(cols, rows uint32) error {
			return router.SendTerminalResize(ctx, userID, sessionID, cols, rows)
		}}

		// Ping pump: sends periodic pings to keep the connection alive
		// through proxies and to detect dead clients.
		go func() {
			defer wg.Done()
			ticker := time.NewTicker(wsPingInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)); err != nil {
						endSession(outcomeClientGone, nil)
						return
					}
				}
			}
		}()

		// pongCh hands a browser ping to the output pump, the only goroutine
		// that writes data frames: gorilla allows one concurrent writer.
		pongCh := make(chan struct{}, 1)

		// Output pump: daemon -> WebSocket. Every chunk already queued goes
		// out in one frame (coalesceOutput), in order. Each write is bounded
		// by wsWriteTimeout: a browser that takes nothing for that long is
		// gone, and the connection ends rather than the pump blocking forever
		// behind it.
		go func() {
			defer wg.Done()
			// carry holds the start of a UTF-8 character whose remaining
			// bytes are still to come (splitIncompleteUTF8).
			var carry []byte
			// pending is an event coalesceOutput read but did not take.
			var pending *toolexec.TerminalOutputEvent
			write := func(msg wsMessage) bool {
				if err := writeWSJSONWithin(conn, msg, wsWriteTimeout); err != nil {
					logging.WarnContext(ctx, "[TerminalWS] Write to the browser failed; ending the session",
						append([]any{"error", err, "type", msg.Type}, logFields...)...)
					endSession(outcomeClientGone, nil)
					return false
				}
				return true
			}
			// closeFromServer ends the connection once this pump has ended
			// the session: nothing else would. The input pump's read only
			// returns when the browser closes or the pong deadline passes,
			// and with the ping pump stopped that was up to wsPongTimeout
			// (45s) — a browser told "reconnecting" sat on a dead socket
			// that long, and one whose shell exited never got the 1000 it
			// reads as "Session ended". 1000 for an exit; anything else
			// makes the browser reconnect. The read deadline bounds the
			// wait for the browser's answering close frame, as the drain's
			// does.
			closeFromServer := func(code int, reason string) {
				deadline := time.Now().Add(wsDrainCloseGrace)
				_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), deadline)
				_ = conn.SetReadDeadline(deadline)
			}
			// flushCarry sends bytes held for a character that will now
			// never be completed, before the session's last message.
			flushCarry := func() {
				if len(carry) > 0 {
					write(wsMessage{Type: "output", Data: string(carry)})
					carry = nil
				}
			}
			for {
				evt := pending
				pending = nil
				if evt == nil {
					var ok bool
					select {
					case <-ctx.Done():
						return
					case <-pongCh:
						if !write(wsMessage{Type: wsServerPong}) {
							return
						}
						continue
					case evt, ok = <-outputCh:
						if !ok {
							flushCarry()
							endSession(outcomeOutputEnded, nil)
							closeFromServer(websocket.CloseInternalServerErr, "terminal output ended")
							return
						}
					}
				}
				switch evt.Stream {
				case toolexec.TerminalStreamPaused:
					// carry stays: the rest of its character may still come.
					if !write(wsMessage{Type: wsPaused}) {
						return
					}
					continue
				case toolexec.TerminalStreamResumed:
					if !write(wsMessage{Type: wsResumed}) {
						return
					}
					wg.Add(1) // within a pump, so never after wg.Wait returned
					go func() {
						defer wg.Done()
						if err := size.repaint(ctx); err != nil {
							logging.WarnContext(ctx, "[TerminalWS] Could not restore the terminal's size after a reconnect",
								append([]any{"error", err}, logFields...)...)
						}
					}()
					continue
				}
				if evt.Overflow {
					flushCarry()
					// No code: the browser prints it and reconnects.
					write(wsMessage{Type: "error", Data: evt.Error})
					endSession(outcomeOutputOverflow, nil)
					closeFromServer(websocket.CloseInternalServerErr, "terminal output fell behind")
					return
				}
				if evt.Error != "" {
					flushCarry()
					msg, outcome := wsMessage{Type: "error", Data: evt.Error}, outcomeDaemonError
					if strings.Contains(evt.Error, terminalSessionNotFound) {
						msg.Code, outcome = wsErrorSessionGone, outcomeSessionGone
					}
					write(msg)
					endSession(outcome, nil)
					closeFromServer(websocket.CloseInternalServerErr, "terminal session error")
					return
				}
				if evt.Closed {
					flushCarry()
					write(wsMessage{
						Type: "exit",
						Data: fmt.Sprintf("Process exited with code %d", evt.ExitCode),
					})
					sess.shellExited(evt.ExitCode)
					endSession(outcomeShellExited, nil)
					closeFromServer(websocket.CloseNormalClosure, "shell exited")
					return
				}
				if len(evt.Data) == 0 {
					continue
				}
				frame := append(carry, evt.Data...)
				frame, next, closed := coalesceOutput(frame, outputCh, wsOutputFrameMax)
				pending = next
				frame, carry = splitIncompleteUTF8(frame)
				// carry aliases frame's backing array; copy it before the
				// next frame is built on top of it.
				carry = append([]byte(nil), carry...)
				if len(frame) > 0 {
					sess.output(ctx, len(frame))
					if !write(wsMessage{Type: "output", Data: string(frame)}) {
						return
					}
				}
				if closed {
					flushCarry()
					endSession(outcomeOutputEnded, nil)
					closeFromServer(websocket.CloseInternalServerErr, "terminal output ended")
					return
				}
			}
		}()

		// Input pump: WebSocket -> daemon
		go func() {
			defer wg.Done()
			for {
				_, raw, err := conn.ReadMessage()
				if err != nil {
					if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
						logging.DebugContext(ctx, "[TerminalWS] WebSocket read error", append([]any{"error", err}, logFields...)...)
					}
					endSession(readEndOutcome(err, draining.Load()), nil)
					return
				}

				// Try to parse as a JSON control message.
				var ctl wsResizeMessage
				ctlOK := json.Unmarshal(raw, &ctl) == nil
				if ctlOK && ctl.Type == wsClientPing {
					select {
					case pongCh <- struct{}{}:
					default: // a pong is already queued; it answers this ping too
					}
					continue
				}
				if ctlOK && ctl.Type == "resize" {
					if err := size.set(ctl.Cols, ctl.Rows); err != nil {
						logging.ErrorContext(ctx, "[TerminalWS] Send resize failed", append([]any{"error", err}, logFields...)...)
						endSession(outcomeInputFailed, err)
						return
					}
					continue
				}

				// Otherwise treat as raw PTY input.
				if err := router.SendTerminalInput(ctx, userID, sessionID, raw); err != nil {
					logging.ErrorContext(ctx, "[TerminalWS] Send input failed", append([]any{"error", err}, logFields...)...)
					endSession(outcomeInputFailed, err)
					return
				}
				sess.input(ctx, len(raw))
			}
		}()

		wg.Wait()
		// spanCtx, not ctx: ctx is cancelled by now, and the line belongs
		// to the connection's span either way.
		endFields := append(sess.logFields(), logFields...)
		if _, pumpErr := sess.ended(); pumpErr != nil {
			logging.ErrorContext(spanCtx, "[TerminalWS] Session ended with error", append([]any{"error", pumpErr}, endFields...)...)
		} else {
			logging.InfoContext(spanCtx, "[TerminalWS] Session ended", endFields...)
		}
	}
}

// readEndOutcome names why the input pump's read ended the connection: the
// server draining (its close frame, or the grace deadline it set), the
// browser closing, the pong deadline passing, or the connection dropping.
func readEndOutcome(err error, draining bool) string {
	var netErr net.Error
	switch {
	case draining:
		return outcomeServerDraining
	case websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway):
		return outcomeClientClosed
	case errors.As(err, &netErr) && netErr.Timeout():
		return outcomePingTimeout
	default:
		return outcomeClientGone
	}
}

// writeWSJSON marshals msg and writes it as a text message. Errors are logged but not returned
// because the WebSocket may already be closing.
func writeWSJSON(conn *websocket.Conn, msg wsMessage) {
	data, err := json.Marshal(msg)
	if err != nil {
		logging.Error("[TerminalWS] Failed to marshal WS message", "error", err)
		return
	}
	if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
		logging.Debug("[TerminalWS] Failed to write WS message", "error", err)
	}
}

// writeWSJSONWithin is writeWSJSON for the output pump: the write must finish
// within timeout, and its error is returned.
func writeWSJSONWithin(conn *websocket.Conn, msg wsMessage, timeout time.Duration) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if err := conn.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	return conn.WriteMessage(websocket.TextMessage, data)
}

// writeWSError sends an error message to the browser and logs it at ERROR
// with the connection's context. Only for real failures: the machine not being
// there, not being up, or not answering goes through logTerminalMachineState
// instead.
func writeWSError(ctx context.Context, conn *websocket.Conn, msg string, logFields ...any) {
	logging.ErrorContext(ctx, "[TerminalWS] Error", append([]any{"message", msg}, logFields...)...)
	writeWSJSON(conn, wsMessage{Type: "error", Data: msg})
}

// writeWSRefusal sends the browser an error for ids the caller may not use —
// a chat or worktree that is not theirs, or not of the project they named —
// and logs it at INFO. It is the browser's stale context (a tab still naming a
// worktree of another project), refused correctly; nobody operating the server
// can act on it. As an ERROR, one user's tab retrying every few seconds was 64
// issue events in one afternoon (prod 51be6199, 2026-11-05).
func writeWSRefusal(ctx context.Context, conn *websocket.Conn, msg string, logFields ...any) {
	logging.InfoContext(ctx, "[TerminalWS] Refused", append([]any{"message", msg}, logFields...)...)
	writeWSJSON(conn, wsMessage{Type: "error", Data: msg})
}

// terminalMachineStateLogWindow bounds how often one user's terminal logs the
// same machine state. The browser retries a terminal it could not open every
// 10–20 s for as long as the machine is down: one user's crash-looping machine
// produced 1,019 ERROR lines in five hours on 2026-10-09, each with no user,
// project or machine id to say whose.
const terminalMachineStateLogWindow = 5 * time.Minute

var terminalMachineStateLog = logging.NewThrottle(terminalMachineStateLogWindow, time.Now)

// Machine states (terminal.machine_state) named in more than one place.
const (
	// terminalMachineNotAnswering is the machine state of a daemon that is
	// connected but did not answer terminal.create before its deadline.
	terminalMachineNotAnswering = "not_answering"
	// terminalMachineReconnecting is a machine back online whose fresh
	// stream has not answered yet.
	terminalMachineReconnecting = "reconnecting"
	// terminalMachineRecoveringWorktree is a daemon finalizing the recovery
	// of the worktree the terminal would start in.
	terminalMachineRecoveringWorktree = "recovering_worktree"
)

// terminalMachineState names why a terminal could not be created when the
// reason is the machine's state rather than the command itself — the
// distinctions daemonerr.MachineState draws for every daemon-proxy
// RPC. ok is false for anything else, which is a real failure.
//
//   - no_machine, starting_or_asleep, not_connected (NATS had no responder):
//     the machine is not up. The UI already shows that; it is not an error.
//   - not_connected also covers a connection that closed while terminal.create
//     was in flight (toolexec.ErrDaemonConnectionInterrupted): the machine
//     dropped and is redialling, and the browser retries.
//   - reconnecting: the machine is back online but its fresh stream has not
//     answered yet (toolexec.ErrDaemonReconnecting), so the gateway released
//     terminal.create unsent — a laptop waking from sleep. Nothing ran; the
//     browser waits and retries.
//   - recovering_worktree: the daemon refused to start a shell in a worktree
//     whose recovery it is finalizing (toolexec.ErrRecoveryFinalizing), for a
//     moment. Nothing ran; the browser waits and retries.
//   - not_answering: the machine is connected — NATS delivered the request to
//     its live subscription — but did not answer in time
//     (toolexec.ErrDaemonTimeout): a saturated or stuck daemon. It is a WARN
//     (see logTerminalMachineState).
//
// Unrecognised, the two retryable refusals were create_failed: an ERROR
// span, and a red "Error:" line written into the user's terminal, for a
// machine that answered as designed (prod, 2026-11-29: "your machine is
// reconnecting", recorded as terminal.session create_failed).
func terminalMachineState(err error) (state string, ok bool) {
	switch {
	case toolexec.IsNoDaemon(err):
		return "no_machine", true
	case toolexec.IsDaemonPending(err):
		return "starting_or_asleep", true
	case daemonerr.Unreachable(err), errors.Is(err, toolexec.ErrDaemonConnectionInterrupted):
		return "not_connected", true
	case toolexec.IsDaemonReconnecting(err):
		return terminalMachineReconnecting, true
	case toolexec.IsRecoveryFinalizing(err):
		return terminalMachineRecoveringWorktree, true
	case toolexec.IsDaemonTimeout(err), errors.Is(err, context.DeadlineExceeded):
		// The second: terminalCreateTimeout ended the wait somewhere the
		// router does not wrap as its own timeout.
		return terminalMachineNotAnswering, true
	default:
		return "", false
	}
}

// terminalMachineStateCode is the wsMessage code the browser reads for a
// machine state.
func terminalMachineStateCode(state string) string {
	switch state {
	case "no_machine":
		return wsErrorNoMachine
	case "starting_or_asleep", "not_connected", terminalMachineReconnecting, terminalMachineRecoveringWorktree:
		return wsErrorDaemonUnavailable
	case terminalMachineNotAnswering:
		return wsErrorMachineNotAnswering
	default:
		return ""
	}
}

// logTerminalMachineState logs a machine state at most once per window per
// user and state, with how many were suppressed since and the machine: the one
// the terminal was sent to, else the one default resolution names, when it
// names one.
//
// A machine that is not up is INFO. A connected machine that did not answer
// is WARN: it is the state of the user's machine — a daemon too busy or stuck
// to open a shell — which the browser shows, naming the machine, and retries.
// Nobody operating the server can act on it, and as an ERROR it was an issue
// that never stopped firing (prod a049e56b: 81 events in a week from two
// users' busy machines). It is still said once per window rather than once
// per browser retry: one such machine produced 24 "[TerminalWS] Error" events
// in five minutes (ELECTRON-CZ, 2026-10-11) — four terminals, each retrying
// every ~62s, the 30s timeout plus the browser's backoff.
func logTerminalMachineState(ctx context.Context, router toolexec.DaemonRouter, userID, daemonID, state string, err error, logFields []any) {
	suppressed, ok := terminalMachineStateLog.Allow(userID + "|" + state)
	if !ok {
		return
	}
	fields := append([]any{"machine_state", state, "error", err, "suppressed_since_last", suppressed}, logFields...)
	if daemonID == "" {
		if resolved, resolveErr := router.ResolveDaemonID(ctx, userID); resolveErr == nil {
			fields = append(fields, "daemon_id", resolved)
		}
	}
	if state == terminalMachineNotAnswering {
		logging.WarnContext(ctx, "[TerminalWS] Machine is connected but did not answer; the browser retries", fields...)
		return
	}
	logging.InfoContext(ctx, "[TerminalWS] Machine not ready; the browser shows it and retries", fields...)
}
