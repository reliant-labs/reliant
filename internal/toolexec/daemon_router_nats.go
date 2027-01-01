// Copyright (c) 2025 Reliant Labs
package toolexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/forge/pkg/observe/natsotel"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"connectrpc.com/connect"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/automationcred"
	"github.com/reliant-labs/reliant/internal/callmachine"
	"github.com/reliant-labs/reliant/internal/daemonliveness"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/nomachine"
	"github.com/reliant-labs/reliant/internal/observability"
	"github.com/reliant-labs/reliant/pkg/daemonwire"
)

// NATS subject patterns for tool execution and daemon routing.
// Subjects now include {userID}.{daemonID} for multi-daemon routing.
//
// Every NATS subject reliant uses is granted per role — the api-server, worker
// and gateway each connect as their own user — in control-plane's
// deploy/nats/permissions.yaml. A subject added here (or anywhere else) must be
// granted there in the same change, or the broker refuses it and natsutil logs
// "NATS refused an operation outside this service's permissions".
const (
	toolRequestSubject = "tools.request"    // tools.request.{userID}.{daemonID}
	toolCancelSubject  = "tools.cancel"     // tools.cancel.{userID}.{daemonID}
	toolBackgroundSubj = "tools.background" // tools.background.{userID}.{daemonID}
	toolOnlineSubject  = "tools.online"     // tools.online.{userID}.{daemonID}

	daemonKillSubject      = "daemon.process.kill" // daemon.process.kill.{userID}.{daemonID}
	daemonCommandSubject   = "daemon.command"      // daemon.command.{userID}.{daemonID}
	toolRequestSyncSubject = "tools.request.sync"  // tools.request.sync.{userID}.{daemonID}

	configLoadSubject  = "daemon.config.load"  // daemon.config.load.{userID}.{daemonID}
	configWatchSubject = "daemon.config.watch" // daemon.config.watch.{userID}.{daemonID}

	// Terminal streaming subjects
	terminalInputSubject     = "daemon.terminal.input"     // daemon.terminal.input.{userID}.{daemonID}.{sessionID}
	terminalResizeSubject    = "daemon.terminal.resize"    // daemon.terminal.resize.{userID}.{daemonID}.{sessionID}
	terminalOutputSubject    = "daemon.terminal.output"    // daemon.terminal.output.{userID}.{daemonID}.{sessionID}
	terminalSubscribeSubject = "daemon.terminal.subscribe" // daemon.terminal.subscribe.{userID}.{daemonID}.{sessionID}

	// Process output streaming subjects
	processOutputSubscribeSubject = "daemon.process.subscribe" // daemon.process.subscribe.{userID}.{daemonID}
	processOutputSubject          = "daemon.process.output"    // daemon.process.output.{userID}.{processID}
)

// daemonSubject builds a NATS subject with the pattern base.{userID}.{daemonID}.
func daemonSubject(base, userID, daemonID string) string {
	return base + "." + userID + "." + daemonID
}

// NATSDaemonRouter implements DaemonRouter using NATS pub/sub.
// Used by workers and api-server replicas in distributed mode to route
// daemon operations to the api-server that holds the daemon's gRPC connection.
type NATSDaemonRouter struct {
	nc          *nats.Conn
	db          DaemonRecords           // the daemon registry's records: resolution reads them directly
	resolver    DaemonResolver          // optional: used to resolve daemonID for a user
	resumer     DaemonResumer           // optional: wakes a suspended managed daemon (control plane)
	credentials ControlPlaneCredentials // optional: token source for resumes
	runResumer  RunResumer              // optional: wakes a resuming run's machine as the worker (daemon_router_run_wake.go)
	runWakes    runWakeGate             // one control-plane wake per daemon for runs resuming together

	// inflight remembers which daemon each tool request went to, so a cancel
	// or background for it reaches THAT daemon rather than the user's default.
	inflight inflightDaemons

	// drops is when gateways dropped daemons' streams (WithStreamDropWatch);
	// nil without it. A call waiting for a dropped daemon counts its grace
	// from the drop (rideOutDisconnect).
	drops *streamDrops

	// endUserChats answers which chats have an end user, and so no machine
	// (refuseNoMachine).
	endUserChats endUserChatCache

	// jsOnce lazily initializes the JetStream context the first time
	// EnqueueDaemonCommand is called. JetStream is only used for the
	// pending-commands stream — the rest of the router is core NATS only,
	// and we don't want to pay the JetStream startup cost on every router
	// that never enqueues.
	jsOnce sync.Once
	js     jetstream.JetStream
	jsErr  error
}

// NewNATSDaemonRouter creates a new NATS-based daemon router.
func NewNATSDaemonRouter(nc *nats.Conn, opts ...NATSRouterOption) *NATSDaemonRouter {
	r := &NATSDaemonRouter{nc: nc}
	for _, o := range opts {
		o(r)
	}
	return r
}

// NATSRouterOption configures a NATSDaemonRouter.
type NATSRouterOption func(*NATSDaemonRouter)

// WithDatabase adds a DB repository for fast daemon-online checks.
func WithDatabase(repo DaemonRecords) NATSRouterOption {
	return func(r *NATSDaemonRouter) {
		r.db = repo
		r.endUserChats.source, _ = repo.(EndUserChats)
	}
}

// WithStreamDropWatch makes the router listen for gateways dropping daemon
// streams (daemonwire.EventDisconnected), so a call that finds its daemon away
// waits DaemonReconnectGrace from the drop as well as from when the daemon was
// last heard (streamDrops). It needs the subscribe grant on
// daemon.v1.state.*.disconnected; until the broker gives it, the router asks
// again in the background and waits as it did without the option.
func WithStreamDropWatch() NATSRouterOption {
	return func(r *NATSDaemonRouter) {
		r.drops = newStreamDrops()
		r.drops.start(r.nc)
	}
}

// WithResolver sets the DaemonResolver for multi-daemon routing.
func WithResolver(resolver DaemonResolver) NATSRouterOption {
	return func(r *NATSDaemonRouter) {
		r.resolver = resolver
	}
}

// DaemonResumer wakes one suspended managed daemon. Only the control plane can:
// the machine's Workspace CR is its, and so is the decision to spend compute
// on it. Declared here, at the consumer; controlplane.Service
// (controlplane.v1.DaemonService/ResumeDaemon) implements it.
//
// token is the raw credential the control plane derives the owner from: the
// user's JWT, or a daemon:resume token bound to daemonID. An error carrying
// connect.CodeFailedPrecondition means the control plane does not hold the
// daemon as suspended.
type DaemonResumer interface {
	ResumeDaemon(ctx context.Context, token, daemonID string) error
}

// WithDaemonResumer lets EnsureAwake wake a suspended managed daemon. Without
// it (no control plane configured) a suspended daemon stays ErrDaemonPending.
//
// There is deliberately no control-plane LOOKUP option: daemon records are the
// registry's (docs/design/one-daemon-list.md), and the router reads them from
// its own database.
func WithDaemonResumer(resumer DaemonResumer) NATSRouterOption {
	return func(r *NATSDaemonRouter) {
		r.resumer = resumer
	}
}

// ControlPlaneCredentials supplies the token for a control-plane resume made
// on a user's behalf. Declared here, at the consumer.
//
// BearerFor returns the user's session or, for an unattended run and only when
// daemonID is non-empty, the delegated token bound to exactly that daemon
// (automationcred.Service has the order); "" when there is neither.
type ControlPlaneCredentials interface {
	BearerFor(ctx context.Context, userID, daemonID string) (string, error)
}

// ErrAutomationAccessNotGranted: a trigger's run has neither a delegated token
// for the pinned daemon nor a user JWT, so the control plane cannot be asked to
// wake it.
var ErrAutomationAccessNotGranted = errors.New(
	"automation access not granted for this machine: sign in to reliant to re-enable the trigger")

// ErrNoSessionToWake is the same for a run no trigger launched: there is no
// trigger to re-enable, only a sign-in the run does not have. It does not say
// to start the run again: a run that failed on it is queued for its machine and
// starts again by itself, so a second one would do its work twice.
var ErrNoSessionToWake = svcerr.WithClass(
	errors.New("This run's machine is asleep and could not be woken for it. Wake it on the machines page"), //nolint:staticcheck // ST1005: shown to the user verbatim, as a sentence.
	svcerr.ClassUser)

// errNoResumeCredential: no user JWT to wake the machine with. The api-server's
// attended path checks for one before asking, so this is a backstop.
var errNoResumeCredential = errors.New("waking this machine needs a signed-in session")

// WithControlPlaneCredentials sets where the router gets resume tokens. Only
// the worker wires this; without it the router uses the user's JWT alone.
func WithControlPlaneCredentials(c ControlPlaneCredentials) NATSRouterOption {
	return func(r *NATSDaemonRouter) { r.credentials = c }
}

// resolveDefaultDaemonID resolves the default daemon ID for a user (no
// selector); see resolveDaemonID.
func (r *NATSDaemonRouter) resolveDefaultDaemonID(ctx context.Context, userID string) (string, error) {
	return r.resolveDaemonID(ctx, userID, nil)
}

// resolveFollowUpDaemonID picks the daemon for an operation that follows
// earlier work (kill, terminal I/O, config load): the run's selector carried
// in ctx, and only then the user's default — the case where nothing about the
// run named a daemon at all.
func (r *NATSDaemonRouter) resolveFollowUpDaemonID(ctx context.Context, userID string) (string, error) {
	return r.resolveDaemonID(ctx, userID, DaemonSelectorFromContext(ctx))
}

// resolveSignalDaemonID picks the daemon for a cancel or a move to the
// background: the machine the caller names (callmachine.With), else the one
// this process sent the request to, else the one resolveFollowUpDaemonID
// would pick. A named machine that is not connected is errDaemonNotConnected,
// because publishing to it would be lost without an error. When its state
// cannot be read the signal is sent to it all the same.
//
// A signal starts nothing: it ends or detaches what was already sent. So it
// does not ask the chat whether it may use a machine (refuseNoMachine), and
// goes out for a chat that is deleted or cannot be read. A context marked
// nomachine.With is still refused when the machine has to be chosen: the mark
// costs no read.
func (r *NATSDaemonRouter) resolveSignalDaemonID(ctx context.Context, userID string, requestIDs ...string) (string, error) {
	daemonID := callmachine.FromContext(ctx)
	if daemonID == "" {
		for _, id := range requestIDs {
			if sentTo, ok := r.inflight.lookup(userID, id); ok {
				return sentTo, nil
			}
		}
		if nomachine.Is(ctx) {
			return "", nomachine.ErrNoMachine
		}
		return r.routeDaemonID(ctx, userID, DaemonSelectorFromContext(ctx))
	}
	online, err := r.IsDaemonOnline(ctx, userID, &DaemonSelector{ID: daemonID})
	if err != nil {
		logging.WarnContext(ctx, "[DaemonRouter] could not tell whether a tool call's machine is connected; signalling it anyway",
			"daemon_id", daemonID, "error", err)
	} else if !online {
		return "", errDaemonNotConnected
	}
	return daemonID, nil
}

// ResolveDaemonID exposes the same default resolution SendDaemonCommand uses,
// so callers can record which daemon an operation targeted.
func (r *NATSDaemonRouter) ResolveDaemonID(ctx context.Context, userID string) (string, error) {
	return r.resolveDefaultDaemonID(ctx, userID)
}

// PlacementDaemonID is ResolveDaemonID for a caller that records the machine
// rather than sending to it (pinning a chat, placing a workspace): daemonID
// names the machine to resolve, "" is default resolution. A machine that is
// starting or suspended answers with its record id instead of
// ErrDaemonPending, because the id is already known and a pin must not wait
// for the machine to come up. Every other outcome is ResolveDaemonID's, so
// "the user has no such machine" is still ErrNoDaemon.
func (r *NATSDaemonRouter) PlacementDaemonID(ctx context.Context, userID, daemonID string) (string, error) {
	var selector *DaemonSelector
	if daemonID != "" {
		selector = &DaemonSelector{ID: daemonID}
	}
	id, err := r.resolveDaemonID(ctx, userID, selector)
	if err == nil || !IsDaemonPending(err) {
		return id, err
	}
	rec, found, _, lookupErr := r.lookupDaemonRecord(ctx, userID, selector)
	if lookupErr != nil || !found {
		return "", err
	}
	return rec.id, nil
}

// resolveDaemonID resolves the daemon work for a user goes to, optionally
// using a selector: routeDaemonID's choice, for work that may use a machine.
func (r *NATSDaemonRouter) resolveDaemonID(ctx context.Context, userID string, selector *DaemonSelector) (string, error) {
	// A run with no machine never resolves one. Every send that runs something
	// and resolves its machine passes here; one that names its machine asks
	// refuseNoMachine itself.
	if err := r.refuseNoMachine(ctx); err != nil {
		return "", err
	}
	return r.routeDaemonID(ctx, userID, selector)
}

// routeDaemonID chooses the daemon, without asking whether the work may use
// one (refuseNoMachine): beside resolveDaemonID, only a signal calls it
// (resolveSignalDaemonID). Resolution order:
//  1. Local resolver (connected daemons on this gateway)
//  2. The daemon registry's own records (lookupDaemonRecord) — read from this
//     process's database, never fetched from anyone
//
// Resolution never wakes anything: a suspended daemon yields ErrDaemonPending.
// Waking is EnsureAwake's job alone.
func (r *NATSDaemonRouter) routeDaemonID(ctx context.Context, userID string, selector *DaemonSelector) (string, error) {
	selector, err := r.routingSelector(ctx, userID, selector)
	if err != nil {
		return "", err
	}

	// Step 1: Try local resolver (connected daemons).
	if r.resolver != nil {
		daemons, err := r.resolver.ResolveDaemons(ctx, userID, selector)
		if err != nil {
			return "", err
		}
		if len(daemons) > 0 {
			// When no selector, prefer local daemons.
			if selector == nil {
				for _, d := range daemons {
					if d.Type == "local" {
						return d.DaemonID, nil
					}
				}
			}
			return daemons[0].DaemonID, nil
		}
		// No connected daemons matched — fall through to the registry's records.
	}

	// Step 2: the registry's records.
	rec, found, sawDaemonRecord, err := r.lookupDaemonRecord(ctx, userID, selector)
	if err != nil {
		return "", err
	}
	return routableDaemonID(userID, selector, rec, found, sawDaemonRecord)
}

// daemonRecordState is how routing reads one of the user's daemon records,
// from the two things the registry knows about it: the attachment lease it
// owns, and the lifecycle phase the control plane mirrors in over
// daemon.v1.state.<id>.lifecycle. It is the same join
// DaemonRegistryService's composeDaemonStatus performs for the UI, with
// attachment winning for the same reason: a stream attached right now is
// observed, the phase is a slightly older mirror.
type daemonRecordState int

const (
	// recordAttached: a fresh attachment lease — routable now.
	recordAttached daemonRecordState = iota
	// recordUnconfirmed: no fresh lease, and no lifecycle phase saying the
	// machine is down — every self-hosted daemon (which never reports one),
	// or a managed one reporting ready or failed. The lease is a decaying
	// hint, so the NATS request decides reachability.
	recordUnconfirmed
	// recordStarting: provisioning or cloning. Coming up; not routable yet.
	recordStarting
	// recordSuspended: suspending or suspended. Parked until EnsureAwake
	// resumes it.
	recordSuspended
)

func daemonRecordStateOf(d *db.Daemon, attached bool) daemonRecordState {
	if attached {
		return recordAttached
	}
	if d.LifecyclePhase == nil {
		return recordUnconfirmed
	}
	switch daemonwire.LifecyclePhase(*d.LifecyclePhase) {
	case daemonwire.LifecyclePhaseProvisioning, daemonwire.LifecyclePhaseCloning:
		return recordStarting
	case daemonwire.LifecyclePhaseSuspending, daemonwire.LifecyclePhaseSuspended:
		return recordSuspended
	default:
		return recordUnconfirmed
	}
}

// daemonRecord is the record routing chose for a request.
type daemonRecord struct {
	id      string
	state   daemonRecordState
	managed bool // a cloud machine the control plane can suspend and resume
	// failed: unattached, and the mirrored lifecycle says the machine failed
	// to start. Routing treats it as unconfirmed (the NATS request decides);
	// MachineState reports it, so a run waiting for this machine can stop.
	failed        bool
	statusMessage string
}

// wakeable reports whether EnsureAwake should ask the control plane to resume
// this daemon.
//
// A suspended record, always. But the registry's lifecycle is a MIRROR of
// controlplane.daemons: it can lag a transition, and a machine suspended
// before the mirror existed has no phase at all. So an unattached managed
// machine is asked about too, unless the mirror says it is already on its way
// up. The control plane is the authority, and refuses a daemon it does not
// hold as suspended — which EnsureAwake reads as "already awake". This is
// what keeps the attended wake from depending on the mirror being current;
// resolution, the hot path, still reads the mirror alone.
func (rec daemonRecord) wakeable() bool {
	switch rec.state {
	case recordSuspended:
		return true
	case recordUnconfirmed:
		return rec.managed
	default:
		return false
	}
}

// lookupDaemonRecord picks the daemon a request targets from the registry's
// own records — the daemons table and daemon_attachment in this process's
// database. It makes no network call: these records are the registry's
// (docs/design/one-daemon-list.md), so there is nobody else to ask.
//
// found is false when no record matches the selector. sawDaemonRecord reports
// whether the user has ANY daemon record, which is what separates "this user
// will never have a daemon" from "their daemon is still coming up" — the
// latter must be ErrDaemonPending (retryable), not a flat error, or the UI
// cannot tell a provisioning machine from a genuinely absent one.
//
// Preference among matches, first match of each:
//  1. attached — routable now;
//  2. starting or suspended — a managed machine whose lifecycle says it is on
//     its way up, or that EnsureAwake can wake. Ranked above (3) because an
//     unattached record with no lifecycle is most often a self-hosted daemon
//     that has gone away, and handing NATS its id for a user whose cloud
//     machine is merely parked would skip the wake entirely;
//  3. unconfirmed — the lease is a decaying hint, not ground truth (NATS
//     answers ErrNoResponders → CodeUnavailable for a daemon with no live
//     subscription), so a connected-but-idle daemon whose lease went stale
//     stays routable rather than erroring here.
func (r *NATSDaemonRouter) lookupDaemonRecord(ctx context.Context, userID string, selector *DaemonSelector) (rec daemonRecord, found, sawDaemonRecord bool, err error) {
	if r.db == nil {
		return daemonRecord{}, false, false, nil
	}
	daemons, err := r.db.ListDaemonsByUserID(ctx, userID)
	if err != nil {
		return daemonRecord{}, false, false, fmt.Errorf("resolving daemon ID from DB: %w", err)
	}
	attachedIDs, err := r.db.ListAttachedDaemonIDsForUser(ctx, userID, daemonStaleThreshold)
	if err != nil {
		return daemonRecord{}, false, false, fmt.Errorf("resolving attached daemon IDs from DB: %w", err)
	}
	attached := make(map[string]bool, len(attachedIDs))
	for _, id := range attachedIDs {
		attached[id] = true
	}
	if selector == nil {
		selector = userDefaultSelector(daemons)
	}

	selector = recordSelector(daemons, selector)
	var lifecycleDown, unconfirmed *daemonRecord
	for _, d := range daemons {
		if !daemonRecordMatches(d, selector) {
			continue
		}
		// Only a record the selector matches means "a machine for this
		// request exists". Counting the user's other daemons would make an id
		// they do not own (or that does not exist) read as "still starting".
		sawDaemonRecord = true
		candidate := daemonRecord{
			id:      d.ID,
			state:   daemonRecordStateOf(d, attached[d.ID]),
			managed: d.DaemonType != nil && canonicalDaemonType(*d.DaemonType) == "managed",
			failed: !attached[d.ID] && d.LifecyclePhase != nil &&
				daemonwire.LifecyclePhase(*d.LifecyclePhase) == daemonwire.LifecyclePhaseFailed,
			statusMessage: d.LastStatusMessage,
		}
		switch candidate.state {
		case recordAttached:
			return candidate, true, true, nil
		case recordStarting, recordSuspended:
			if lifecycleDown == nil {
				lifecycleDown = &candidate
			}
		default:
			if unconfirmed == nil {
				unconfirmed = &candidate
			}
		}
	}
	if lifecycleDown != nil {
		return *lifecycleDown, true, sawDaemonRecord, nil
	}
	if unconfirmed != nil {
		return *unconfirmed, true, sawDaemonRecord, nil
	}
	return daemonRecord{}, false, sawDaemonRecord, nil
}

// defaultSelector is the selector default resolution (a nil selector)
// stands for: the user's chosen default machine (DaemonRegistryService
// SetDefaultDaemon) when they have one, in whatever state it is — a
// suspended default is woken, never passed over for whichever other machine
// happens to be connected. With no default, or no registry to read, it stays
// nil and the machine-state rule applies (lookupDaemonRecord, the local
// resolver's local-first preference). An explicit selector is returned as is.
//
// A registry read failure is returned, never read as "no default": falling
// back to the machine-state rule then would send an unqualified command to
// whichever other machine is connected while the default sleeps, and run it
// in the wrong checkout.
func (r *NATSDaemonRouter) defaultSelector(ctx context.Context, userID string, selector *DaemonSelector) (*DaemonSelector, error) {
	if selector != nil || r.db == nil {
		return selector, nil
	}
	daemons, err := r.db.ListDaemonsByUserID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("reading the user's default machine: %w", err)
	}
	return userDefaultSelector(daemons), nil
}

// routingSelector is the selector both resolution stages read: the user's
// default machine for a nil selector, and a Name that is one of the user's
// machine ids read as that id.
func (r *NATSDaemonRouter) routingSelector(ctx context.Context, userID string, selector *DaemonSelector) (*DaemonSelector, error) {
	selector, err := r.defaultSelector(ctx, userID, selector)
	if err != nil {
		return nil, err
	}
	return r.normalizeSelector(ctx, userID, selector)
}

// userDefaultSelector selects the daemon the user made their default, or is
// nil when none is.
func userDefaultSelector(daemons []*db.Daemon) *DaemonSelector {
	for _, d := range daemons {
		if d.IsDefault {
			return &DaemonSelector{ID: d.ID}
		}
	}
	return nil
}

// daemonRecordMatches applies a selector to a registry record, labels
// included: a record's labels are the machine's durable ones (daemons.labels,
// set by its owner or declared by the daemon at start), which hold while it
// sleeps. Ignoring them let a `daemon: labels:` selector that no machine
// satisfies route to whichever machine the user had — the step ran on a
// machine without the label it asked for. Now a selector with labels fails
// closed (ErrNoDaemon) unless a machine carries every one of them.
func daemonRecordMatches(d *db.Daemon, selector *DaemonSelector) bool {
	if selector == nil {
		return true
	}
	if selector.ID != "" && selector.ID != d.ID {
		return false
	}
	if selector.Name != "" && !recordAnswersToName(d, selector.Name) {
		return false
	}
	if want := canonicalDaemonType(selector.Type); want != "" {
		if d.DaemonType == nil || canonicalDaemonType(*d.DaemonType) != want {
			return false
		}
	}
	return labelsMatch(d.Labels, selector.Labels)
}

// recordAnswersToName reports whether a record is the machine a caller means
// by name: the name its owner gave it, or its hostname. Matching the hostname
// alone missed every named managed machine (`cicd`, hostname ws-ws-…), the
// same rule the registry's own lookup applies (daemonAnswersToName).
func recordAnswersToName(d *db.Daemon, name string) bool {
	if d.Name != "" && d.Name == name {
		return true
	}
	return d.Hostname != nil && *d.Hostname == name
}

// normalizeSelector reads a Name that is one of the user's machine ids as that
// id, against the user's COMPLETE registry, before either resolution stage
// sees the selector. The connected resolver alone cannot decide it: with
// machine A suspended (or attached to another gateway) and a connected
// machine B named A's id, A's id is not among the connected ids, so the
// resolver would keep it a name and route A's requests to B.
func (r *NATSDaemonRouter) normalizeSelector(ctx context.Context, userID string, selector *DaemonSelector) (*DaemonSelector, error) {
	if selector == nil || selector.ID != "" || selector.Name == "" || r.db == nil {
		return selector, nil
	}
	daemons, err := r.db.ListDaemonsByUserID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("listing daemons to resolve %q: %w", selector.Name, err)
	}
	return recordSelector(daemons, selector), nil
}

// recordSelector is the selector as the user's records read it: a Name that
// is one of their daemon ids selects that daemon by id (resolveNameAsID).
func recordSelector(daemons []*db.Daemon, selector *DaemonSelector) *DaemonSelector {
	return resolveNameAsID(selector, func(id string) bool {
		return slices.ContainsFunc(daemons, func(d *db.Daemon) bool { return d.ID == id })
	})
}

// canonicalDaemonType folds the two spellings of daemon type onto the
// record's: selectors say "cloud"/"local", records say "managed"/"self_hosted".
// "" and "any" select every daemon.
func canonicalDaemonType(t string) string {
	switch t = strings.ToLower(strings.TrimSpace(t)); t {
	case "", "any":
		return ""
	case "cloud", "managed":
		return "managed"
	case "local", "self_hosted", "self-hosted":
		return "self_hosted"
	default:
		return t
	}
}

// routableDaemonID turns a looked-up record into the id to send to, or the
// error explaining why there is none yet. It never wakes anything.
func routableDaemonID(userID string, selector *DaemonSelector, rec daemonRecord, found, sawDaemonRecord bool) (string, error) {
	if found {
		switch rec.state {
		case recordAttached, recordUnconfirmed:
			return rec.id, nil
		case recordSuspended:
			logMachineState("suspended", userID, "[DaemonRouter] daemon is suspended; not waking it from tool-time resolution",
				append([]any{"user_id", userID, "daemon_id", rec.id}, selectorLogFields(selector)...)...)
			return "", machineState("the machine for this request is suspended and will wake when you next message it", ErrDaemonSuspended)
		}
		// recordStarting falls through to the "still starting" error below.
	}

	// ── The user id stays in the LOG, never in the message ───────────
	//
	// Both errors below are rendered VERBATIM to the end user:
	// daemonerr.Error / MachineState make them the message the
	// UI prints. The account UUID that used to be interpolated here therefore
	// surfaced as "[internal] resolving daemon for command: no daemon
	// available for user 22302879-fd98-4cde-9e12-532b12a5d3fc" — an internal
	// identifier shown to the person it identifies, describing our plumbing
	// rather than telling them anything they can act on.
	//
	// The id is exactly what an OPERATOR needs, so it is logged with the
	// selector beside it. What crosses to the user is a sentence about their
	// machine.

	// A daemon record exists (provisioning, or created but not yet attached)
	// but nothing above could route to it. The "please wait" case, not a hard
	// failure — ErrDaemonPending lets callers tell it from "no daemon at all",
	// and its own text carries the "no daemon connected" marker the frontend's
	// wait machinery keys on (isDaemonConnectingError / classifyDaemonWait).
	//
	// Both lines below are throttled per user and state (logMachineState): a
	// polling surface hits this on every request, and one line a minute with
	// a count says everything the per-request flood did.
	if sawDaemonRecord {
		logMachineState("starting", userID, "[DaemonRouter] daemon record exists but is not routable yet",
			append([]any{"user_id", userID}, selectorLogFields(selector)...)...)
		if selector != nil {
			return "", machineState("the machine for this request is still starting", ErrDaemonPending)
		}
		return "", machineState("your machine is still starting", ErrDaemonPending)
	}

	logMachineState("none", userID, "[DaemonRouter] no daemon could be resolved",
		append([]any{"user_id", userID}, selectorLogFields(selector)...)...)
	if selector != nil {
		return "", noMachine(noMatchingMachineSentence(selector))
	}
	return "", noMachine("no machine is connected to your account yet")
}

// noMatchingMachineSentence says which selector matched no machine, in the
// words the author wrote it with: the name, type and labels of a workflow's
// `daemon:` block. A bare "the machine this request asked for" left them to
// guess which of a step's criteria failed.
//
// The id is never named. A selector's ID is most often one the server filled
// in (a chat's pin, the user's default), not one the user wrote, and an id
// they wrote that is one of their machines would have matched. An ID-only
// selector keeps its original sentence.
func noMatchingMachineSentence(selector *DaemonSelector) string {
	var criteria []string
	if selector.Name != "" {
		criteria = append(criteria, fmt.Sprintf("name %q", selector.Name))
	}
	switch t := canonicalDaemonType(selector.Type); t {
	case "":
	case "managed":
		criteria = append(criteria, "type cloud")
	case "self_hosted":
		criteria = append(criteria, "type local")
	default:
		criteria = append(criteria, "type "+t)
	}
	if len(selector.Labels) > 0 {
		criteria = append(criteria, "labels "+formatLabels(selector.Labels))
	}
	if len(criteria) == 0 {
		return "the machine this request asked for is not connected"
	}
	sentence := "no machine of yours matches this request's machine selector (" + strings.Join(criteria, ", ") + ")"
	if len(selector.Labels) > 0 {
		sentence += "; a machine gets labels with `reliant machine label <machine> " + formatLabels(selector.Labels) + "`"
	}
	return sentence
}

// formatLabels renders labels as space-separated k=v pairs in key order, the
// form `reliant machine label` takes them in.
func formatLabels(labels map[string]string) string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, k+"="+labels[k])
	}
	return strings.Join(pairs, " ")
}

// machineStateLogWindow is how often the router writes one user's
// machine-state line for the same state.
//
// The line exists for an operator asking "why did this user's requests fail?"
// — and one line a minute, with a count of the ones it stands for, answers
// that. Without the window it was one WARN per request: a user whose Files tab
// polled while their machine booted produced 63 lines a minute (resolution
// and the wake step both resolve), 313 in a day from one account
// (2026-10-08).
const machineStateLogWindow = time.Minute

// routerMachineStateLog is package-scoped because routableDaemonID is a free
// function, called from both resolution and the wake step.
var routerMachineStateLog = logging.NewThrottle(machineStateLogWindow, time.Now)

// logMachineState writes a per-request machine-state line at INFO when the
// (state, user) key admits it, carrying the count of lines it stands for.
// INFO, not WARN: a machine that is starting, asleep or absent is a state the
// product handles, and the request's own outcome is already on the RPC's
// "rpc failed" line.
func logMachineState(state, userID, msg string, args ...any) {
	suppressed, ok := routerMachineStateLog.Allow(state + "|" + userID)
	if !ok {
		return
	}
	if suppressed > 0 {
		args = append(args, "suppressed", suppressed)
	}
	logging.Info(msg, args...)
}

// selectorLogFields renders an optional selector as structured log key/values,
// so a nil selector logs empty strings rather than being dropped or panicking.
func selectorLogFields(selector *DaemonSelector) []any {
	if selector == nil {
		return []any{"selector_type", "", "selector_name", "", "selector_id", ""}
	}
	return []any{
		"selector_type", selector.Type,
		"selector_name", selector.Name,
		"selector_id", selector.ID,
	}
}

// MachineState is the registry's view of the machine a request would route
// to, for a caller deciding whether to keep waiting for it.
type MachineState struct {
	// DaemonID is the machine resolution picks; empty when Exists is false.
	DaemonID string
	// Exists is false when no machine matches the selector at all: it was
	// removed, or the user never had one.
	Exists bool
	// Failed: the machine is not attached and its lifecycle says it failed to
	// start. Nothing will bring it up on its own schedule; the owner has to
	// retry it (or the control plane rebuilds it).
	Failed bool
	// Suspended: the machine is asleep (suspending or suspended). Tool-time
	// traffic never wakes it; the user, or their next message, does.
	Suspended bool
	// Starting: provisioning or cloning — on its way up.
	Starting bool
	// StatusMessage is the control plane's latest reason, shown verbatim.
	StatusMessage string
}

// MachineState reports what the registry knows about the machine a request
// for this selector would route to — the record lookupDaemonRecord picks, so
// it is the machine a waiting run is actually waiting for. Like resolution it
// reads this process's database only, wakes nothing and asks nobody.
func (r *NATSDaemonRouter) MachineState(ctx context.Context, userID string, selector *DaemonSelector) (MachineState, error) {
	selector, err := r.routingSelector(ctx, userID, selector)
	if err != nil {
		return MachineState{}, err
	}
	if r.resolver != nil {
		if daemons, err := r.resolver.ResolveDaemons(ctx, userID, selector); err == nil && len(daemons) > 0 {
			return MachineState{DaemonID: daemons[0].DaemonID, Exists: true}, nil
		}
	}
	if r.db == nil {
		// No registry to read: "no record" would mean nothing here, and must
		// not read as "removed".
		return MachineState{}, errors.New("no daemon registry configured")
	}
	rec, found, _, err := r.lookupDaemonRecord(ctx, userID, selector)
	if err != nil {
		return MachineState{}, err
	}
	if !found {
		return MachineState{}, nil
	}
	return MachineState{
		DaemonID:      rec.id,
		Exists:        true,
		Failed:        rec.failed,
		Suspended:     rec.state == recordSuspended,
		Starting:      rec.state == recordStarting,
		StatusMessage: rec.statusMessage,
	}, nil
}

// attachmentReader is the lease read MachineHealth needs. The registry's
// repository satisfies it; a DaemonRecords that does not leaves health
// unknown, which reads as healthy.
type attachmentReader interface {
	ListFreshDaemonAttachmentsForUser(ctx context.Context, userID string, staleThreshold time.Duration) ([]*db.DaemonAttachment, error)
}

// MachineHealth reports the health the attached daemon a request for this
// selector would route to last reported (the gateway stores it on the
// attachment lease). The zero value — not reported — when no daemon is
// attached or the registry cannot say; callers read that as healthy. Like
// MachineState it reads this process's database only.
func (r *NATSDaemonRouter) MachineHealth(ctx context.Context, userID string, selector *DaemonSelector) (db.MachineHealth, error) {
	reader, ok := r.db.(attachmentReader)
	if !ok {
		return db.MachineHealth{}, nil
	}
	state, err := r.MachineState(ctx, userID, selector)
	if err != nil || state.DaemonID == "" {
		return db.MachineHealth{}, err
	}
	atts, err := reader.ListFreshDaemonAttachmentsForUser(ctx, userID, daemonStaleThreshold)
	if err != nil {
		return db.MachineHealth{}, err
	}
	for _, att := range atts {
		if att.DaemonID == state.DaemonID {
			return att.Health, nil
		}
	}
	return db.MachineHealth{}, nil
}

// DaemonWaker wakes a suspended daemon. It is held only by the callers that
// are allowed to: run preflight, the attended send/start path, and a signed-in
// user's own file and worktree requests (machinewake). Tool-time code
// holds DaemonRouter, which has no such method.
type DaemonWaker interface {
	EnsureAwake(ctx context.Context, userID string, selector *DaemonSelector) (daemonID string, err error)
}

var _ DaemonWaker = (*NATSDaemonRouter)(nil)

// WakeResult is what a wake did.
type WakeResult struct {
	// DaemonID is the daemon the selector resolved to.
	DaemonID string
	// Resumed is true when the control plane accepted a request to resume the
	// daemon: it was asleep, and is now on its way up. False when it was
	// already up, or already on its way (provisioning, or woken by an earlier
	// call).
	Resumed bool
}

// EnsureAwake returns the id of the daemon for the selector, resuming it
// through the control plane when it may be suspended. See Wake.
func (r *NATSDaemonRouter) EnsureAwake(ctx context.Context, userID string, selector *DaemonSelector) (string, error) {
	res, err := r.Wake(ctx, userID, selector)
	return res.DaemonID, err
}

// Wake is EnsureAwake, reporting whether it resumed the daemon
// (daemonRecord.wakeable decides whether to ask). It is the ONLY code in this
// router that resumes anything.
//
// The daemon is chosen from the registry's own records, exactly as resolution
// chooses it; only the wake itself leaves this process, and an attached daemon
// costs no call at all. Success means the wake is under way, not that the
// daemon is attached yet — tool calls in the meantime get ErrDaemonPending
// until it is.
//
// The token is the user's session or, for a ctx marked by automationcred.Allow,
// the delegated token bound to the selector's PINNED daemon.
func (r *NATSDaemonRouter) Wake(ctx context.Context, userID string, selector *DaemonSelector) (WakeResult, error) {
	if err := r.refuseNoMachine(ctx); err != nil {
		return WakeResult{}, err
	}
	selector, err := r.routingSelector(ctx, userID, selector)
	if err != nil {
		return WakeResult{}, err
	}
	if r.resolver != nil {
		if daemons, err := r.resolver.ResolveDaemons(ctx, userID, selector); err == nil && len(daemons) > 0 {
			return WakeResult{DaemonID: daemons[0].DaemonID}, nil
		}
	}
	rec, found, sawDaemonRecord, err := r.lookupDaemonRecord(ctx, userID, selector)
	if err != nil {
		return WakeResult{}, err
	}
	if !found || r.resumer == nil || !rec.wakeable() {
		daemonID, err := routableDaemonID(userID, selector, rec, found, sawDaemonRecord)
		return WakeResult{DaemonID: daemonID}, err
	}

	resumed, err := r.resume(ctx, userID, selector, rec.id)
	if err != nil && rec.state != recordSuspended {
		// Not known to be suspended: the resume only hedged against a lagging
		// mirror, and its failure says nothing the NATS request will not. Route
		// exactly as resolution would have.
		logging.InfoContext(ctx, "[DaemonRouter] speculative resume of an unattached managed daemon failed; routing to it as-is",
			"user_id", userID, "daemon_id", rec.id, "error", err)
		daemonID, err := routableDaemonID(userID, selector, rec, found, sawDaemonRecord)
		return WakeResult{DaemonID: daemonID}, err
	}
	if err != nil {
		return WakeResult{}, err
	}
	return WakeResult{DaemonID: rec.id, Resumed: resumed}, nil
}

// resume asks the control plane to wake daemonID, reporting whether it did. A
// FailedPrecondition refusal means the control plane does not hold the daemon
// as suspended — it is already up or on its way (the registry's mirror lagged,
// e.g. a second message sent seconds after the first) — which is what the
// caller wanted, so it is success, with nothing resumed.
func (r *NATSDaemonRouter) resume(ctx context.Context, userID string, selector *DaemonSelector, daemonID string) (bool, error) {
	pinned := ""
	if selector != nil {
		pinned = selector.ID
	}
	token, err := r.resumeToken(ctx, userID, pinned)
	if err != nil {
		return false, err
	}
	if err := r.resumer.ResumeDaemon(ctx, token, daemonID); err != nil {
		if svcerr.Code(err) == connect.CodeFailedPrecondition {
			logging.InfoContext(ctx, "[DaemonRouter] control plane does not hold the daemon as suspended; treating it as awake",
				"user_id", userID, "daemon_id", daemonID, "error", err)
			return false, nil
		}
		if svcerr.Code(err) == connect.CodeUnauthenticated && r.credentials != nil && auth.HasRunSession(ctx) {
			if !automationcred.Allowed(ctx) {
				// Not a trigger's run: what was refused is the run's session.
				logging.InfoContext(ctx, "[DaemonRouter] control plane refused the run's session; the machine stays asleep",
					"user_id", userID, "daemon_id", daemonID, "error", err)
				return false, ErrNoSessionToWake
			}
			return false, fmt.Errorf("the token this automation wakes machine %s with no longer works; its owner can replace it by saving or enabling a trigger on that machine while signed in: %w", daemonID, err)
		}
		return false, fmt.Errorf("control plane ResumeDaemon(%s): %w", daemonID, err)
	}
	return true, nil
}

// resumeToken picks the credential a resume is sent with. The credentials
// source (worker only) may answer with a trigger's delegated token, and it is
// asked for the PINNED daemon — never whichever daemon default resolution
// chose — so an unattended run can wake only the daemon its trigger names.
func (r *NATSDaemonRouter) resumeToken(ctx context.Context, userID, pinnedDaemonID string) (string, error) {
	if r.credentials != nil {
		token, err := r.credentials.BearerFor(ctx, userID, pinnedDaemonID)
		if err != nil {
			return "", fmt.Errorf("loading control-plane credential: %w", err)
		}
		if token == "" {
			if automationcred.Allowed(ctx) {
				return "", ErrAutomationAccessNotGranted
			}
			return "", ErrNoSessionToWake
		}
		return token, nil
	}
	if jwt, ok := auth.SessionFor(ctx, userID); ok && jwt != "" {
		return jwt, nil
	}
	return "", errNoResumeCredential
}

// daemonStaleThreshold is 6 missed 15s heartbeats, matching the gateway's
// staleConnectionThreshold and daemonliveness.DefaultStaleThreshold. If the
// frontend reports a heartbeat within this window we skip the DB query. The
// old 30s value (2 missed heartbeats) left zero margin over the heartbeat
// interval, so routing intermittently judged a live daemon offline.
const daemonStaleThreshold = 90 * time.Second

// LocalConnectionChecker is implemented by resolvers that can report whether
// any daemon stream is currently held in-process for a given user. It lets the
// router skip DB-based liveness checks for single-replica deployments.
type LocalConnectionChecker interface {
	HasConnectedDaemonsForUser(userID string) bool
}

// IsDaemonOnline answers "is a daemon connected". A nil selector asks about
// the machine a nil-selector send goes to (defaultSelector): the user's
// default machine when they have one, else any of their daemons
// (daemonliveness.ReachableByUser). With a selector it is the daemon(s) the
// selector names, per daemonliveness.Reachable.
//
// Reading a nil selector as "any daemon" while sends go to the default
// (reliant#2812) let run preflight and queued delivery report a run's machine
// up because a different machine was, so the default was never woken and the
// run's first command failed. MachineState reads the selector the same way.
//
// When no DB is configured (OSS single-replica) the router falls back to the
// legacy NATS request-reply path, which enumerates and asks; otherwise the
// daemonliveness package owns the answer.
func (r *NATSDaemonRouter) IsDaemonOnline(ctx context.Context, userID string, selector *DaemonSelector) (bool, error) {
	selector, err := r.defaultSelector(ctx, userID, selector)
	if err != nil {
		return false, err
	}
	if selector != nil {
		return r.isSelectedDaemonOnline(ctx, userID, selector)
	}
	if r.db == nil {
		return r.isDaemonOnlineViaNATS(ctx, userID, nil)
	}
	s, err := daemonliveness.ReachableByUser(ctx, r.nc, dbAdapter{r.db}, userID)
	if err != nil {
		return false, fmt.Errorf("checking daemon liveness: %w", err)
	}
	return s.Live, nil
}

// isSelectedDaemonOnline answers IsDaemonOnline for a non-nil selector: is a
// daemon the selector names connected right now.
func (r *NATSDaemonRouter) isSelectedDaemonOnline(ctx context.Context, userID string, selector *DaemonSelector) (bool, error) {
	selector, err := r.normalizeSelector(ctx, userID, selector)
	if err != nil {
		return false, err
	}
	// The gateway-local resolver sees connected daemons and honours labels.
	if r.resolver != nil {
		if daemons, err := r.resolver.ResolveDaemons(ctx, userID, selector); err == nil && len(daemons) > 0 {
			return true, nil
		}
	}
	if r.db == nil {
		return r.isDaemonOnlineViaNATS(ctx, userID, selector)
	}

	// Otherwise ask about each registry record the selector matches, durable
	// labels included (daemonRecordMatches).
	daemons, err := r.db.ListDaemonsByUserID(ctx, userID)
	if err != nil {
		return false, fmt.Errorf("listing daemons for liveness: %w", err)
	}
	selector = recordSelector(daemons, selector)
	var candidates []string
	for _, d := range daemons {
		if daemonRecordMatches(d, selector) {
			candidates = append(candidates, d.ID)
		}
	}
	if len(candidates) == 0 {
		return false, nil
	}
	var lastErr error
	failed := 0
	for _, id := range candidates {
		st, err := daemonliveness.Reachable(ctx, r.nc, dbAdapter{r.db}, id)
		if err != nil {
			lastErr = err
			failed++
			continue
		}
		if st.Live {
			return true, nil
		}
	}
	if failed == len(candidates) {
		return false, fmt.Errorf("checking daemon liveness: %w", lastErr)
	}
	return false, nil
}

// dbAdapter implements daemonliveness.Repository by delegating to
// DaemonRecords' attachment-lease checks: IsDaemonAttached per user,
// IsDaemonIDAttached per daemon. LastSeen=zero is acceptable for the current
// callers (none read it).
type dbAdapter struct {
	repo DaemonRecords
}

func (a dbAdapter) GetUserLiveness(ctx context.Context, userID string, staleThreshold time.Duration) (daemonliveness.Status, error) {
	live, err := a.repo.IsDaemonAttached(ctx, userID, staleThreshold)
	if err != nil {
		return daemonliveness.Status{}, err
	}
	return daemonliveness.Status{Live: live}, nil
}

func (a dbAdapter) GetDaemonLiveness(ctx context.Context, daemonID string, staleThreshold time.Duration) (daemonliveness.Status, error) {
	live, err := a.repo.IsDaemonIDAttached(ctx, daemonID, staleThreshold)
	if err != nil {
		return daemonliveness.Status{}, err
	}
	return daemonliveness.Status{Live: live}, nil
}

// isDaemonOnlineViaNATS is the legacy NATS request-reply check, used as fallback
// when no DB is configured.
func (r *NATSDaemonRouter) isDaemonOnlineViaNATS(ctx context.Context, userID string, selector *DaemonSelector) (bool, error) {
	daemonID, err := r.resolveDaemonID(ctx, userID, selector)
	if err != nil {
		return false, nil // No daemon found → offline.
	}
	subject := daemonSubject(toolOnlineSubject, userID, daemonID)
	reqMsg := natsotel.NewMsg(ctx, subject, nil)
	start := time.Now()
	msg, err := r.nc.RequestMsg(reqMsg, 2*time.Second)
	observability.NATSRequestDuration.WithLabelValues("tools.online").Observe(time.Since(start).Seconds())
	if err != nil {
		// No subscribers means no api-server holds this daemon's connection.
		// Timeout means the request went out but nobody answered (daemon genuinely offline).
		// Both are definitive "offline" — not infrastructure failures.
		if err == nats.ErrNoResponders || err == nats.ErrTimeout {
			return false, nil
		}
		// Other errors (connection closed, etc.) are infrastructure failures.
		observability.NATSErrorsTotal.WithLabelValues("tools.online", "request").Inc()
		return false, fmt.Errorf("NATS IsDaemonOnline request failed: %w", err)
	}
	return string(msg.Data) == "true", nil
}

func (r *NATSDaemonRouter) SendToolRequest(ctx context.Context, userID string, request *ToolExecutionRequest) error {
	daemonID, err := r.resolveDefaultDaemonID(ctx, userID)
	if err != nil {
		return fmt.Errorf("resolving daemon for tool request: %w", err)
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return err
	}
	subject := daemonSubject(toolRequestSubject, userID, daemonID)
	r.inflight.record(userID, daemonID, request.RequestID, request.ToolCallID)
	msg := natsotel.NewMsg(ctx, subject, payload)
	if err := r.nc.PublishMsg(msg); err != nil {
		observability.NATSErrorsTotal.WithLabelValues("tools.request", "publish").Inc()
		return err
	}
	observability.NATSPublishTotal.WithLabelValues("tools.request").Inc()
	return nil
}

func (r *NATSDaemonRouter) SendToolExecutionCancel(ctx context.Context, userID, requestID, reason string) error {
	daemonID, err := r.resolveSignalDaemonID(ctx, userID, requestID)
	if err != nil {
		return fmt.Errorf("resolving daemon for cancel: %w", err)
	}
	return r.sendCancelToDaemon(ctx, userID, daemonID, requestID, reason)
}

// sendCancelToDaemon publishes a cancel on one named daemon's subject.
func (r *NATSDaemonRouter) sendCancelToDaemon(ctx context.Context, userID, daemonID, requestID, reason string) error {
	payload, err := json.Marshal(map[string]string{
		"request_id": requestID,
		"reason":     reason,
	})
	if err != nil {
		return err
	}
	subject := daemonSubject(toolCancelSubject, userID, daemonID)
	msg := natsotel.NewMsg(ctx, subject, payload)
	if err := r.nc.PublishMsg(msg); err != nil {
		observability.NATSErrorsTotal.WithLabelValues("tools.cancel", "publish").Inc()
		return err
	}
	observability.NATSPublishTotal.WithLabelValues("tools.cancel").Inc()
	return nil
}

// SendToolExecutionBackground publishes a background request for an in-flight
// execution. Fire-and-forget like cancel: the daemon acts on it if the
// execution is still running, and a request that arrives after the command
// finished is simply a no-op there.
func (r *NATSDaemonRouter) SendToolExecutionBackground(ctx context.Context, userID, requestID, toolCallID string) error {
	daemonID, err := r.resolveSignalDaemonID(ctx, userID, requestID, toolCallID)
	if err != nil {
		return fmt.Errorf("resolving daemon for background: %w", err)
	}
	payload, err := json.Marshal(map[string]string{
		"request_id":   requestID,
		"tool_call_id": toolCallID,
	})
	if err != nil {
		return err
	}
	subject := daemonSubject(toolBackgroundSubj, userID, daemonID)
	msg := natsotel.NewMsg(ctx, subject, payload)
	if err := r.nc.PublishMsg(msg); err != nil {
		observability.NATSErrorsTotal.WithLabelValues("tools.background", "publish").Inc()
		return err
	}
	observability.NATSPublishTotal.WithLabelValues("tools.background").Inc()
	return nil
}

// daemonRequestError maps a NATS request/reply error to a caller-facing error.
// nats.ErrNoResponders is authoritative: the NATS server reports that no
// subscription is currently live for the daemon's subject (the gateway
// subscribes on connect and unsubscribes on disconnect), i.e. the daemon is not
// connected. That is the ground-truth reachability signal — we deliberately do
// NOT pre-check a decaying DB freshness timestamp, which produced false
// "offline" for connected-but-idle daemons. A timeout (the request went out to
// a live subscription and no reply came back in time) is ErrDaemonTimeout. Any
// other error (transport failure) is surfaced as-is rather than mislabeled as
// "no daemon connected".
func daemonRequestError(op string, err error) error {
	if err == nats.ErrNoResponders {
		// Returned as a *connect.Error, which some paths hand to the client
		// without svcerr.ToConnect reading the chain; ToConnect puts the
		// reason on it.
		return svcerr.ToConnect(errDaemonNotConnected)
	}
	if errors.Is(err, nats.ErrTimeout) {
		return fmt.Errorf("%s via NATS failed: %w: %w", op, ErrDaemonTimeout, err)
	}
	return fmt.Errorf("%s via NATS failed: %w", op, err)
}

func (r *NATSDaemonRouter) SendKillProcess(ctx context.Context, userID, processID string) error {
	payload, err := json.Marshal(map[string]string{
		"process_id": processID,
	})
	if err != nil {
		return err
	}

	daemonID, err := r.resolveFollowUpDaemonID(ctx, userID)
	if err != nil {
		return fmt.Errorf("resolving daemon for kill: %w", err)
	}
	subject := daemonSubject(daemonKillSubject, userID, daemonID)
	reqMsg := natsotel.NewMsg(ctx, subject, payload)
	start := time.Now()
	msg, err := r.nc.RequestMsg(reqMsg, 10*time.Second)
	observability.NATSRequestDuration.WithLabelValues("daemon.process.kill").Observe(time.Since(start).Seconds())
	if err != nil {
		observability.NATSErrorsTotal.WithLabelValues("daemon.process.kill", "request").Inc()
		return daemonRequestError("kill process", err)
	}

	// Check response for error.
	var resp struct {
		Error string `json:"error,omitempty"`
	}
	if err := json.Unmarshal(msg.Data, &resp); err == nil && resp.Error != "" {
		return fmt.Errorf("remote kill failed: %s", resp.Error)
	}
	return nil
}

func (r *NATSDaemonRouter) SendDaemonCommand(ctx context.Context, userID string, commandType string, payload []byte, timeoutMs int32) ([]byte, error) {
	// Marshal + payload preflight BEFORE daemon resolution: an oversize request
	// is client-constructed and must fail fast with an actionable error even
	// when no daemon is available (see TestNATSDaemonRouter_OversizeRequest_FailsFast).
	data, reqID, err := r.buildDaemonCommand(ctx, commandType, payload, timeoutMs)
	if err != nil {
		return nil, err
	}
	// Default routing: resolve the user's daemon and pin the command to it, so
	// resolution and delivery use the same daemon id (a caller that also records
	// which daemon ran the command can resolve once and reuse SendDaemonCommandToDaemon).
	return r.dispatchDaemonCommand(ctx, userID, commandType, payload, timeoutMs, data, reqID,
		r.commandResolver(ctx, userID, nil))
}

// SendDaemonCommandToDaemon sends a generic command to a SPECIFIC daemon id,
// bypassing default resolution. Use when the target daemon is already known
// (e.g. every worktree.create for one worktree must hit the same daemon that
// will own it on disk) so the operation and any recorded owner id agree.
func (r *NATSDaemonRouter) SendDaemonCommandToDaemon(ctx context.Context, userID string, daemonID string, commandType string, payload []byte, timeoutMs int32) ([]byte, error) {
	if err := r.refuseNoMachine(ctx); err != nil {
		return nil, err
	}
	data, reqID, err := r.buildDaemonCommand(ctx, commandType, payload, timeoutMs)
	if err != nil {
		return nil, err
	}
	return r.dispatchDaemonCommand(ctx, userID, commandType, payload, timeoutMs, data, reqID,
		func() (string, string, error) { return daemonID, "", nil })
}

// commandResolver resolves the daemon a command for selector goes to (default
// resolution for nil), naming a machine that is still starting as the one to
// wait for when resolution fails on it.
func (r *NATSDaemonRouter) commandResolver(ctx context.Context, userID string, selector *DaemonSelector) func() (daemonID, waitFor string, err error) {
	return func() (string, string, error) {
		daemonID, err := r.resolveDaemonID(ctx, userID, selector)
		if err != nil {
			return "", r.startingDaemonID(ctx, userID, selector, err), fmt.Errorf("resolving daemon for command: %w", err)
		}
		return daemonID, "", nil
	}
}

// dispatchDaemonCommand sends a command to the daemon resolve picks and
// returns its reply payload, riding out a short disconnect of that daemon
// (rideOutDisconnect): an undelivered command is sent again once it is back,
// an interrupted one only when it is a read (reissuableDaemonCommands).
//
// data and requestID are the first attempt's envelope, already through the
// oversize preflight. Every later attempt is rebuilt, so it carries its own
// request id and a budget cut to what is left of the caller's deadline
// (callerBoundedTimeoutMs) rather than the one the first attempt started with.
func (r *NATSDaemonRouter) dispatchDaemonCommand(
	ctx context.Context, userID, commandType string, payload []byte, timeoutMs int32,
	data []byte, requestID string,
	resolve func() (daemonID, waitFor string, err error),
) ([]byte, error) {
	var reply []byte
	first := true
	reissue := func(time.Duration) bool { return reissuableDaemonCommands[commandType] }
	waited, err := r.rideOutDisconnect(ctx, userID, reissue, func() (string, dispatchOutcome, error) {
		if !first {
			var err error
			if data, requestID, err = r.buildDaemonCommand(ctx, commandType, payload, timeoutMs); err != nil {
				return "", dispatchFinal, err
			}
		}
		first = false
		daemonID, waitFor, err := resolve()
		if err != nil {
			return waitFor, dispatchUndelivered, err
		}
		reply, err = r.sendDaemonCommandData(ctx, userID, daemonID, commandType, data, requestID, timeoutMs)
		return daemonID, classifyDispatchErr(err), err
	})
	return reply, withWaitNote(err, waited)
}

// buildDaemonCommand marshals a daemon command envelope and runs the oversize
// preflight. Split out so both the default-routing and daemon-pinned entry
// points run the client-side size check before any daemon resolution.
func (r *NATSDaemonRouter) buildDaemonCommand(ctx context.Context, commandType string, payload []byte, timeoutMs int32) (data []byte, requestID string, err error) {
	requestID = newRequestID()
	req := struct {
		RequestID   string                   `json:"request_id"`
		CommandType string                   `json:"command_type"`
		Payload     json.RawMessage          `json:"payload"`
		TimeoutMs   int32                    `json:"timeout_ms"`
		Policy      *daemonpolicy.WirePolicy `json:"policy,omitempty"`
	}{
		RequestID:   requestID,
		CommandType: commandType,
		Payload:     json.RawMessage(payload),
		TimeoutMs:   callerBoundedTimeoutMs(ctx, timeoutMs),
		// Connector callers carry a confinement policy in context; first-party
		// callers carry none and the field is omitted, leaving the daemon's
		// behavior unchanged. Reading it from context rather than taking it as
		// a parameter means an intermediate DaemonRouter implementation cannot
		// silently drop it — which is exactly how the enforcement gate came to
		// be dead code the first time this was wired.
		Policy: daemonpolicy.ToWire(daemonpolicy.FromContext(ctx)),
	}

	data, err = json.Marshal(req)
	if err != nil {
		return nil, "", fmt.Errorf("marshal daemon command: %w", err)
	}

	// A request over the connection's max_payload is CHUNKED, not rejected —
	// see nats_chunked_request.go. Only the absolute per-request cap is a
	// hard failure, and preflighting it here means a genuinely impossible
	// request fails before daemon resolution and before anything hits the
	// wire, rather than after publishing half a stream.
	if len(data) > maxChunkedRequestBytes {
		observability.NATSErrorsTotal.WithLabelValues("daemon.command", "oversize_request").Inc()
		return nil, "", fmt.Errorf("daemon command %s: %s", commandType,
			oversizeNATSPayloadError("request", len(data), maxChunkedRequestBytes, oversizeRequestHint))
	}
	return data, requestID, nil
}

// defaultDaemonCommandTimeout is a daemon command's budget when its caller
// names none.
const defaultDaemonCommandTimeout = 30 * time.Second

// callerBoundedTimeoutMs is the budget a daemon command's envelope carries:
// the caller's, cut to what is left of the caller's deadline. The gateway
// waits that long for the reply and the daemon bounds the handler by it
// (handleDaemonCommand), so neither keeps working for a caller that has
// already given up.
//
// Without the cut, a budget past the caller's deadline was dead on the
// requester side (sendDaemonCommandData already clamps its own wait) and very
// much alive everywhere else: GetFileTree asks for 30s under a 10s rpc
// deadline, and on 2026-10-10 a saturated machine kept walking the tree, and
// the gateway kept waiting, for 20s after each request had failed.
func callerBoundedTimeoutMs(ctx context.Context, timeoutMs int32) int32 {
	deadline, ok := ctx.Deadline()
	if !ok {
		return timeoutMs
	}
	budget := defaultDaemonCommandTimeout
	if timeoutMs > 0 {
		budget = time.Duration(timeoutMs) * time.Millisecond
	}
	remaining := time.Until(deadline)
	if remaining >= budget {
		return timeoutMs
	}
	// Never 0, which the envelope reads as "no budget given": a deadline
	// already past still means "do not start".
	return int32(max(remaining.Milliseconds(), 1))
}

// sendDaemonCommandData performs the NATS round trip for a pre-marshalled,
// pre-checked daemon command envelope addressed to a specific daemon.
func (r *NATSDaemonRouter) sendDaemonCommandData(ctx context.Context, userID, daemonID, commandType string, data []byte, requestID string, timeoutMs int32) ([]byte, error) {
	timeout := defaultDaemonCommandTimeout
	if timeoutMs > 0 {
		timeout = time.Duration(timeoutMs) * time.Millisecond
	}

	// Respect the caller's context deadline if it's sooner than the explicit timeout.
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining < timeout {
			timeout = remaining
		}
	}

	// Run NATS request in a goroutine so we can also select on ctx.Done().
	type natsResult struct {
		msg *nats.Msg
		err error
	}
	subject := daemonSubject(daemonCommandSubject, userID, daemonID)
	reqMsg := natsotel.NewMsg(ctx, subject, data)
	resultCh := make(chan natsResult, 1)
	start := time.Now()
	go func() {
		// Chunk-aware request: transparently reassembles oversize replies
		msg, err := requestWithChunkedReply(r.nc, reqMsg, timeout)
		resultCh <- natsResult{msg, err}
	}()

	var msg *nats.Msg
	select {
	case res := <-resultCh:
		observability.NATSRequestDuration.WithLabelValues("daemon.command").Observe(time.Since(start).Seconds())
		if res.err != nil {
			observability.NATSErrorsTotal.WithLabelValues("daemon.command", "request").Inc()
			// Self-describing failure: the subject names the exact daemon the
			// command was addressed to, which is the first thing to check when
			// a command times out (stale daemon resolution vs. dead stream) —
			// the 2026-07-09 git_changes timeouts were undiagnosable from the
			// bare "nats: timeout" alone.
			//
			// The CLASSIFIED error is what is logged: a daemon that is not
			// connected (no responders) is the user's machine being closed —
			// a user error, written at INFO — while a timeout or a transport
			// failure stays a WARN. Logging the raw NATS error made every
			// file-tree poll of a closed laptop a WARN: 830 in six hours.
			reqErr := daemonRequestError(
				fmt.Sprintf("daemon command %s (subject %s, timeout %s)", commandType, subject, timeout), res.err)
			logging.WarnContext(ctx, "[DaemonRouter] daemon command failed",
				"subject", subject, "commandType", commandType,
				"payloadBytes", len(data), "timeout", timeout.String(),
				"elapsed", time.Since(start).Round(time.Millisecond).String(),
				"nats_error", res.err.Error(),
				"error", reqErr)
			return nil, reqErr
		}
		msg = res.msg
	case <-ctx.Done():
		_ = r.sendCancelToDaemon(context.Background(), userID, daemonID, requestID, "daemon command caller cancelled")
		observability.NATSErrorsTotal.WithLabelValues("daemon.command", "timeout").Inc()
		// Named like the reply-side failure above: "daemon command via NATS
		// failed: context deadline exceeded" said neither which command nor
		// which daemon. The caller's deadline passing is a daemon timeout;
		// the caller going away is a cancellation and stays one.
		op := fmt.Sprintf("daemon command %s (subject %s)", commandType, subject)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("%s via NATS failed: %w: %w", op, ErrDaemonTimeout, ctx.Err())
		}
		return nil, fmt.Errorf("%s via NATS failed: %w", op, ctx.Err())
	}

	var resp struct {
		Success      bool   `json:"success"`
		Payload      []byte `json:"payload"`
		ErrorMessage string `json:"error_message,omitempty"`
		// ErrorCode carries failures the requester can classify without matching prose.
		ErrorCode string `json:"error_code,omitempty"`
	}
	if err := json.Unmarshal(msg.Data, &resp); err != nil {
		return nil, fmt.Errorf("unmarshal daemon command response: %w", err)
	}
	if !resp.Success {
		if commandType == RequestRestartCommand && resp.ErrorCode == restartNotSupportedCode {
			return nil, ErrRestartNotSupported
		}
		switch resp.ErrorCode {
		case ErrorCodeDaemonInterrupted:
			return nil, fmt.Errorf("daemon command %q failed: %w", commandType, interruption(resp.ErrorMessage))
		case ErrorCodeDaemonReconnecting:
			// The gateway held it for a stream that had not answered yet
			// and released it unsent: nothing ran.
			return nil, notDispatched(fmt.Errorf("daemon command %q: %w", commandType, ErrDaemonReconnecting), daemonID)
		case ErrorCodeDaemonRoundTrip:
			// The gateway could not complete the round trip; the daemon
			// said nothing.
			return nil, fmt.Errorf("daemon command %q failed: %s", commandType, resp.ErrorMessage)
		}
		if isRestartRefusal(commandType, resp.ErrorCode, resp.ErrorMessage) {
			// Draining for a restart: nothing ran (daemon_upgrade.go).
			return nil, notDispatched(fmt.Errorf("daemon command %q: %w", commandType,
				&daemonUpdatingError{until: r.daemonUpdatingUntil(ctx, userID, daemonID)}), daemonID)
		}
		if IsRecoveryRefusalText(resp.ErrorMessage) {
			noteRecoveryRefusal(recoveryRefusedCommand)
		}
		return nil, DaemonReportedFailure(commandType, resp.ErrorMessage)
	}
	return resp.Payload, nil
}

// errDaemonReportedFailure matches a daemon command the daemon itself answered
// with a failure, as opposed to one whose round trip failed (the gateway codes
// those ErrorCodeDaemonRoundTrip or ErrorCodeDaemonInterrupted).
var errDaemonReportedFailure = errors.New("daemon reported failure")

// daemonReportedFailure is a command's failure in the daemon's own words.
type daemonReportedFailure string

func (e daemonReportedFailure) Error() string { return string(e) }

// Is matches errDaemonReportedFailure, and ErrRecoveryFinalizing when the
// daemon's words are that refusal: only its text crosses the wire.
func (e daemonReportedFailure) Is(target error) bool {
	switch target {
	case errDaemonReportedFailure:
		return true
	case ErrRecoveryFinalizing:
		return IsRecoveryRefusalText(string(e))
	}
	return false
}

// RetryableRefusal reports whether the daemon refused the command on purpose,
// for a moment, and the caller retries: ErrRecoveryFinalizing. errclass reads
// it anywhere on an error's chain, behind a handler's own WithCause too, so
// the RPC edge and the process logger write the refusal at the user-error
// level whatever code the handler wrapped it in.
func (e daemonReportedFailure) RetryableRefusal() bool {
	return IsRecoveryRefusalText(string(e))
}

// ErrorClass implements svcerr.Classed. A path the daemon reports missing on
// its own disk — a project folder the user moved, a worktree removed, a
// checkout that lives on another machine — is the state of the user's
// machine, not a fault of ours: every layer that logs this error (the
// daemoncmd and machinewake component chains, the RPC edge) writes it at the
// user-error level instead of ERROR. In prod one user's UI polling
// forge.topology and fs.get_tree for a path only their laptop had produced 70
// ERROR issue events in two days (2026-10-23..25). Any other daemon failure
// keeps no opinion (svcerr.ClassNone), so its code decides.
//
// The daemon refusing a credential store (daemonpolicy.ErrCredentialFile,
// ErrViewerCredential) is a user error too: the daemon's own policy said no to
// what a tool or the file viewer asked for, as designed. Logged as a server
// fault it was an ERROR "machinewake.AfterFailure" issue (prod issue
// 1e396220, 2026-11-09) for a refusal that worked.
//
// So is the daemon refusing work while it finalizes a worktree's recovery
// (ErrRecoveryFinalizing): admission control working, retried by every
// caller. At ERROR it was ~170 "rpc failed" and "daemoncmd.Dispatch" lines in
// prod for exec.bg_list and forge.topology polls (reliant#2429); it is counted
// in DaemonRecoveryAdmissionRefusedTotal instead.
func (e daemonReportedFailure) ErrorClass() svcerr.Class {
	if IsMissingPathText(string(e)) || isCredentialRefusalText(string(e)) || IsRecoveryRefusalText(string(e)) {
		return svcerr.ClassUser
	}
	return svcerr.ClassNone
}

// isCredentialRefusalText reports whether a daemon's failure text is its
// refusal to read or write a credential store. The refusal crosses the wire
// as text, so its sentinel's message is what there is to match.
func isCredentialRefusalText(text string) bool {
	return strings.Contains(text, daemonpolicy.ErrCredentialFile.Error()) ||
		strings.Contains(text, daemonpolicy.ErrViewerCredential.Error())
}

// missingPathMarkers are how a daemon's error text says "that path does not
// exist" — the daemon reports failures as text across the wire, so the text
// is what there is to match: Go's ENOENT on Unix, the two Win32 messages for a
// missing file and directory, and the prefixes daemonruntime writes for a
// missing pkg working dir (pkgDirNotExistPrefix) and forge project dir
// (forgeProjectDirNotExistPrefix), and the one fs.preview_info writes for a
// file it could not open ("file not found: <path>"). Without that last one a
// preview of a path that is not on the machine was Internal: an ERROR "rpc
// failed" on the server and a browser issue per click (prod, 2026-11-03..05,
// issues 55ada191, 1e396220, b52cdbdb, 584d1a9a).
var missingPathMarkers = []string{
	"no such file or directory",
	"cannot find the file specified",
	"cannot find the path specified",
	"working dir does not exist",
	"forge project dir does not exist",
	"file not found: ",
}

// IsMissingPathText reports whether a daemon's failure text says the path it
// was asked about does not exist on its machine. A program the daemon could
// not start fails with ENOENT too ("fork/exec /usr/bin/rg: no such file or
// directory"); that is the daemon's install, not the user's files, so it does
// not count.
func IsMissingPathText(text string) bool {
	msg := strings.ToLower(text)
	if strings.Contains(msg, "fork/exec") {
		return false
	}
	for _, marker := range missingPathMarkers {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

// DaemonReportedMissingPath reports whether err carries a daemon's own report
// that the path it was asked about does not exist on its machine.
func DaemonReportedMissingPath(err error) bool {
	text, ok := DaemonReportedText(err)
	return ok && IsMissingPathText(text)
}

// DaemonReportedFailure is the error the router returns for a daemon command
// its daemon answered with failure text, for a stand-in router (a test fake)
// that must fail the way the real one does.
func DaemonReportedFailure(commandType, text string) error {
	return fmt.Errorf("daemon command %q failed: %w", commandType, daemonReportedFailure(text))
}

// DaemonReportedText returns the failure a daemon command's own daemon
// answered with — the daemon's words, from the user's own machine (a git
// rejection, a missing path) — and whether err carries one. A failure of the
// round trip itself (NATS, the gateway, resolution) has none: that text names
// our plumbing, not anything the user can act on.
func DaemonReportedText(err error) (string, bool) {
	var reported daemonReportedFailure
	if errors.As(err, &reported) {
		return string(reported), true
	}
	return "", false
}

func (r *NATSDaemonRouter) SendToolRequestSync(ctx context.Context, userID string, request *ToolExecutionRequest) (*ToolExecutionResponse, error) {
	return r.sendToolRequestSync(ctx, userID, request, nil, "tools.request.sync", "resolving daemon for sync request")
}

// sendToolRequestSync sends a tool request to the daemon selector resolves to
// (default resolution for nil) and waits for its answer, riding out a short
// disconnect of that daemon (rideOutDisconnect). A request that never reached
// it is sent again once it is back; one interrupted in flight only when the
// tool merely observes the daemon's state (tools.ReissueAfterInterruption),
// as a new request with the input that function gives. Any other interrupted
// request comes back as the gateway reported it: ErrorCodeDaemonInterrupted,
// outcome unknown.
func (r *NATSDaemonRouter) sendToolRequestSync(ctx context.Context, userID string, request *ToolExecutionRequest, selector *DaemonSelector, metric, resolveOp string) (*ToolExecutionResponse, error) {
	if _, err := marshalToolRequest(request, metric); err != nil {
		return nil, err
	}

	original := *request
	attempt := request
	reissue := func(elapsed time.Duration) bool {
		input, ok := tools.ReissueAfterInterruption(original.ToolName, original.ToolInput, elapsed)
		if !ok {
			return false
		}
		next := original
		next.RequestID = newRequestID()
		next.ToolInput = input
		attempt = &next
		return true
	}

	var resp *ToolExecutionResponse
	// reached turns true once any round trip may have put the request in
	// front of a daemon; until then a failure proves it never ran.
	reached := false
	// target is the machine the last round trip was addressed to, for a
	// caller that waits for it to come back.
	target := ""
	waited, err := r.rideOutDisconnect(ctx, userID, reissue, func() (string, dispatchOutcome, error) {
		resp = nil
		daemonID, err := r.resolveDaemonID(ctx, userID, selector)
		if err != nil {
			starting := r.startingDaemonID(ctx, userID, selector, err)
			if starting != "" {
				target = starting
			}
			return starting, dispatchUndelivered, fmt.Errorf("%s: %w", resolveOp, err)
		}
		target = daemonID
		var outcome dispatchOutcome
		resp, outcome, err = r.toolRequestRoundTrip(ctx, userID, daemonID, attempt, metric)
		if outcome != dispatchUndelivered {
			reached = true
		}
		return daemonID, outcome, err
	})
	if err != nil {
		err = withWaitNote(err, waited)
		if !reached {
			err = notDispatched(err, target)
		}
		return nil, err
	}
	if resp.ErrorCode == ErrorCodeRecoveryFinalizing {
		noteRecoveryRefusal(recoveryRefusedToolCall)
	}
	if waited > 0 && resp.ErrorMessage != "" {
		resp.ErrorMessage = withWaitNote(errors.New(resp.ErrorMessage), waited).Error()
	}
	return resp, nil
}

// marshalToolRequest encodes a tool request for NATS. Only the absolute cap
// rejects — anything between max_payload and the cap is chunked. See
// buildDaemonCommand for the rationale.
func marshalToolRequest(request *ToolExecutionRequest, metric string) ([]byte, error) {
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("marshal tool request: %w", err)
	}
	if len(payload) > maxChunkedRequestBytes {
		observability.NATSErrorsTotal.WithLabelValues(metric, "oversize_request").Inc()
		return nil, fmt.Errorf("tool request %s: %s", request.ToolName,
			oversizeNATSPayloadError("request", len(payload), maxChunkedRequestBytes, oversizeRequestHint))
	}
	return payload, nil
}

// toolRequestRoundTrip is one tools.request.sync round trip to daemonID, and
// how it ended for rideOutDisconnect.
//
// The reply subject is the request's result subject (toolResultSubject), not
// a private inbox: when the daemon's stream drops under the request, the
// result is still delivered there, by whichever gateway the daemon reaches
// next, and a reply reporting the drop starts the wait for it
// (awaitRedelivery) instead of ending the call.
func (r *NATSDaemonRouter) toolRequestRoundTrip(ctx context.Context, userID, daemonID string, request *ToolExecutionRequest, metric string) (*ToolExecutionResponse, dispatchOutcome, error) {
	payload, err := marshalToolRequest(request, metric)
	if err != nil {
		return nil, dispatchFinal, err
	}

	timeout := 10 * time.Minute
	if request.TimeoutMs > 0 {
		timeout = time.Duration(request.TimeoutMs)*time.Millisecond + 30*time.Second // buffer for daemon overhead
	}
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining < timeout {
			timeout = remaining
		}
	}
	if timeout <= 0 {
		return nil, dispatchFinal, fmt.Errorf("tool request via NATS failed: %w", context.DeadlineExceeded)
	}
	deadline := time.Now().Add(timeout)

	inbox, err := openReplyInbox(r.nc, toolResultSubject(userID, daemonID, request.RequestID))
	if err != nil {
		observability.NATSErrorsTotal.WithLabelValues(metric, "request").Inc()
		return nil, dispatchFinal, daemonRequestError("tool request", err)
	}
	defer inbox.close()

	reqMsg := natsotel.NewMsg(ctx, daemonSubject(toolRequestSyncSubject, userID, daemonID), payload)
	reqMsg.Reply = inbox.subject
	start := time.Now()
	forget := r.inflight.record(userID, daemonID, request.RequestID, request.ToolCallID)
	if _, err := publishChunkedRequest(r.nc, reqMsg); err != nil {
		observability.NATSErrorsTotal.WithLabelValues(metric, "request").Inc()
		err = daemonRequestError("tool request", err)
		return nil, classifyDispatchErr(err), err
	}

	msg, err := inbox.next(ctx, deadline)
	observability.NATSRequestDuration.WithLabelValues(metric).Observe(time.Since(start).Seconds())
	if err != nil {
		if ctx.Err() != nil {
			observability.NATSErrorsTotal.WithLabelValues(metric, "timeout").Inc()
			return nil, dispatchFinal, fmt.Errorf("tool request via NATS failed: %w", ctx.Err())
		}
		observability.NATSErrorsTotal.WithLabelValues(metric, "request").Inc()
		err = daemonRequestError("tool request", err)
		return nil, classifyDispatchErr(err), err
	}
	resp, err := decodeToolReply(msg)
	if err != nil {
		forget()
		return nil, dispatchFinal, err
	}
	if resp.ErrorCode == ErrorCodeDaemonUpdating {
		// The daemon is draining for a restart and did not take it, or its
		// gateway did not send it: nothing ran (daemon_upgrade.go).
		forget()
		return nil, dispatchUndelivered, fmt.Errorf("tool request: %w", ErrDaemonUpdating)
	}
	if resp.ErrorCode == ErrorCodeDaemonInterrupted {
		resp, outcome, err := r.awaitRedelivery(ctx, inbox, userID, daemonID, request, resp, deadline)
		if resp != nil {
			forget()
		}
		return resp, outcome, err
	}
	forget()
	return resp, dispatchFinal, nil
}

func (r *NATSDaemonRouter) SendToolRequestSyncWithSelector(ctx context.Context, userID string, request *ToolExecutionRequest, selector *DaemonSelector) (*ToolExecutionResponse, error) {
	if selector == nil {
		return r.SendToolRequestSync(ctx, userID, request)
	}
	return r.sendToolRequestSync(ctx, userID, request, selector, "tools.request.sync.selector", "resolving daemon for selector")
}

func (r *NATSDaemonRouter) SendLoadProjectConfigs(ctx context.Context, userID string, projectPath string, requestID string) error {
	resolvedDaemonID, err := r.resolveFollowUpDaemonID(ctx, userID)
	if err != nil {
		return fmt.Errorf("resolving daemon for config load: %w", err)
	}
	return r.SendLoadProjectConfigsToDaemon(ctx, userID, resolvedDaemonID, projectPath, requestID)
}

// SendLoadProjectConfigsToDaemon is SendLoadProjectConfigs on one named
// machine: for a checkout path that is true only on that machine's disk.
func (r *NATSDaemonRouter) SendLoadProjectConfigsToDaemon(ctx context.Context, userID, daemonID string, projectPath string, requestID string) error {
	if err := r.refuseNoMachine(ctx); err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]string{
		"project_path": projectPath,
		"request_id":   requestID,
	})
	if err != nil {
		return err
	}
	subject := daemonSubject(configLoadSubject, userID, daemonID)
	msg := natsotel.NewMsg(ctx, subject, payload)
	if err := r.nc.PublishMsg(msg); err != nil {
		observability.NATSErrorsTotal.WithLabelValues("daemon.config.load", "publish").Inc()
		return err
	}
	observability.NATSPublishTotal.WithLabelValues("daemon.config.load").Inc()
	return nil
}

func (r *NATSDaemonRouter) SendWatchProjectConfigs(ctx context.Context, userID string, projectPath string, includeInitial bool) error {
	resolvedDaemonID, err := r.resolveFollowUpDaemonID(ctx, userID)
	if err != nil {
		return fmt.Errorf("resolving daemon for config watch: %w", err)
	}
	return r.SendWatchProjectConfigsToDaemon(ctx, userID, resolvedDaemonID, projectPath, includeInitial)
}

// SendWatchProjectConfigsToDaemon is SendWatchProjectConfigs on one named
// machine.
func (r *NATSDaemonRouter) SendWatchProjectConfigsToDaemon(ctx context.Context, userID, daemonID string, projectPath string, includeInitial bool) error {
	if err := r.refuseNoMachine(ctx); err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]interface{}{
		"project_path":    projectPath,
		"include_initial": includeInitial,
	})
	if err != nil {
		return err
	}
	subject := daemonSubject(configWatchSubject, userID, daemonID)
	msg := natsotel.NewMsg(ctx, subject, payload)
	if err := r.nc.PublishMsg(msg); err != nil {
		observability.NATSErrorsTotal.WithLabelValues("daemon.config.watch", "publish").Inc()
		return err
	}
	observability.NATSPublishTotal.WithLabelValues("daemon.config.watch").Inc()
	return nil
}

func (r *NATSDaemonRouter) SendTerminalInput(ctx context.Context, userID string, sessionID string, data []byte) error {
	payload, err := json.Marshal(struct {
		SessionID string `json:"session_id"`
		Data      []byte `json:"data"`
	}{SessionID: sessionID, Data: data})
	if err != nil {
		return err
	}
	resolvedDaemonID, err := r.resolveFollowUpDaemonID(ctx, userID)
	if err != nil {
		return fmt.Errorf("resolving daemon for terminal input: %w", err)
	}
	subject := daemonSubject(terminalInputSubject, userID, resolvedDaemonID) + "." + sessionID
	msg := natsotel.NewMsg(ctx, subject, payload)
	if err := r.nc.PublishMsg(msg); err != nil {
		observability.NATSErrorsTotal.WithLabelValues("daemon.terminal.input", "publish").Inc()
		return err
	}
	observability.NATSPublishTotal.WithLabelValues("daemon.terminal.input").Inc()
	return nil
}

func (r *NATSDaemonRouter) SendTerminalResize(ctx context.Context, userID string, sessionID string, cols, rows uint32) error {
	payload, err := json.Marshal(struct {
		SessionID string `json:"session_id"`
		Cols      uint32 `json:"cols"`
		Rows      uint32 `json:"rows"`
	}{SessionID: sessionID, Cols: cols, Rows: rows})
	if err != nil {
		return err
	}
	resolvedDaemonID, err := r.resolveFollowUpDaemonID(ctx, userID)
	if err != nil {
		return fmt.Errorf("resolving daemon for terminal resize: %w", err)
	}
	subject := daemonSubject(terminalResizeSubject, userID, resolvedDaemonID) + "." + sessionID
	msg := natsotel.NewMsg(ctx, subject, payload)
	if err := r.nc.PublishMsg(msg); err != nil {
		observability.NATSErrorsTotal.WithLabelValues("daemon.terminal.resize", "publish").Inc()
		return err
	}
	observability.NATSPublishTotal.WithLabelValues("daemon.terminal.resize").Inc()
	return nil
}

func (r *NATSDaemonRouter) SubscribeTerminalOutput(ctx context.Context, userID string, sessionID string) (<-chan *TerminalOutputEvent, func(), error) {
	daemonID, err := r.resolveTerminalDaemonID(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	queue, unsub, err := r.openTerminalOutput(ctx, userID, daemonID, sessionID, "")
	if err != nil {
		return nil, nil, err
	}
	return queue.C(), unsub, nil
}

func (r *NATSDaemonRouter) resolveTerminalDaemonID(ctx context.Context, userID string) (string, error) {
	daemonID, err := r.resolveFollowUpDaemonID(ctx, userID)
	if err != nil {
		return "", fmt.Errorf("resolving daemon for terminal output: %w", err)
	}
	return daemonID, nil
}

// openTerminalOutput subscribes to a session's output on daemonID and asks its
// gateway to forward it. The caller reads the queue until it calls unsub.
// Whether a gateway took the request is said on reply, when that is not empty
// (terminalSubscribeRefusal); nothing here waits for it.
func (r *NATSDaemonRouter) openTerminalOutput(ctx context.Context, userID, daemonID, sessionID, reply string) (_ *TerminalOutputQueue, unsub func(), _ error) {
	queue := NewTerminalOutputQueue(sessionID, TerminalOutputQueueCapacity, terminalOutputSendTimeout)
	subject := daemonSubject(terminalOutputSubject, userID, daemonID) + "." + sessionID

	// The callback runs on this subscription's own goroutine, so waiting in
	// it for the websocket pump holds up only this session. A pump still full
	// after terminalOutputSendTimeout ends the session (TerminalOutputQueue);
	// so does a subscription that NATS itself had to drop messages from as a
	// slow consumer, the one loss the queue cannot see.
	//
	// opened is set once the first message carrying the gateway's trace
	// context is recorded (recordStreamOpened): one span per session, linked
	// to the gateway's forwarder, never one per chunk. The callback runs on
	// this subscription's one goroutine, so it needs no lock.
	opened := false
	sub, err := r.nc.Subscribe(subject, func(msg *nats.Msg) {
		if !opened {
			opened = recordStreamOpened(ctx, msg, "nats.receive daemon.terminal.output")
		}
		if dropped, _ := msg.Sub.Dropped(); dropped > 0 {
			r.terminalOutputOverflowed(ctx, msg.Sub, "nats", userID, sessionID, "dropped", dropped)
			queue.Fail()
			return
		}
		var evt TerminalOutputEvent
		if err := json.Unmarshal(msg.Data, &evt); err != nil {
			return
		}
		if err := queue.Send(&evt); errors.Is(err, ErrTerminalOutputOverflow) {
			r.terminalOutputOverflowed(ctx, msg.Sub, "api", userID, sessionID, "timeout", terminalOutputSendTimeout)
		}
	})
	if err != nil {
		queue.Close()
		return nil, nil, fmt.Errorf("subscribe to terminal output via NATS: %w", err)
	}

	// Only AFTER the local NATS subscription is live do we publish the subscribe
	// request down to the bridge. The bridge starts the terminal output
	// forwarder, which starts the daemon's PTY pump — so the daemon does not read
	// the PTY until the full WS->NATS->bridge->daemon interest chain is
	// established and the initial shell prompt can no longer be dropped. Mirrors
	// SubscribeProcessOutput, but with the publish deliberately ordered after the
	// subscribe (the whole point of the terminal fix).
	unsub = func() {
		_ = sub.Unsubscribe()
		queue.Close()
	}
	reqPayload, err := terminalSubscribePayload(sessionID)
	if err != nil {
		unsub()
		return nil, nil, err
	}
	subscribeSubject := daemonSubject(terminalSubscribeSubject, userID, daemonID) + "." + sessionID
	subMsg := natsotel.NewMsg(ctx, subscribeSubject, reqPayload)
	subMsg.Reply = reply
	if err := r.nc.PublishMsg(subMsg); err != nil {
		observability.NATSErrorsTotal.WithLabelValues("daemon.terminal.subscribe", "publish").Inc()
		unsub()
		return nil, nil, fmt.Errorf("publish terminal output subscribe request via NATS: %w", err)
	}
	observability.NATSPublishTotal.WithLabelValues("daemon.terminal.subscribe").Inc()

	return queue, unsub, nil
}

// terminalOutputSendTimeout bounds how long the api-server's NATS callback
// for a terminal session waits for the websocket pump to take a chunk. A
// variable so tests can shrink it.
var terminalOutputSendTimeout = 5 * time.Second

// terminalOutputOverflowed records a terminal session whose output fell
// behind at stage, and stops its NATS subscription: the queue has failed and
// delivers the overflow error after what it already holds.
func (r *NATSDaemonRouter) terminalOutputOverflowed(ctx context.Context, sub *nats.Subscription, stage, userID, sessionID string, detail ...any) {
	if sub != nil {
		_ = sub.Unsubscribe()
	}
	observability.TerminalOutputOverflowTotal.WithLabelValues(stage).Inc()
	logging.WarnContext(ctx, "[NATSDaemonRouter] Terminal output fell behind; ending the session",
		append([]any{"stage", stage, "user_id", userID, "session_id", sessionID}, detail...)...)
}

func (r *NATSDaemonRouter) SubscribeProcessOutput(ctx context.Context, userID string, processID string, newOnly bool) (<-chan *ProcessOutputEvent, func(), error) {
	// Publish subscribe request so the bridge/gateway knows to start forwarding.
	reqPayload, err := json.Marshal(struct {
		ProcessID string `json:"process_id"`
		NewOnly   bool   `json:"new_only"`
	}{ProcessID: processID, NewOnly: newOnly})
	if err != nil {
		return nil, nil, err
	}
	resolvedDaemonID, err := r.resolveFollowUpDaemonID(ctx, userID)
	if err != nil {
		return nil, nil, fmt.Errorf("resolving daemon for process subscribe: %w", err)
	}
	subject := daemonSubject(processOutputSubscribeSubject, userID, resolvedDaemonID)
	subMsg := natsotel.NewMsg(ctx, subject, reqPayload)
	if err := r.nc.PublishMsg(subMsg); err != nil {
		observability.NATSErrorsTotal.WithLabelValues("daemon.process.subscribe", "publish").Inc()
		return nil, nil, fmt.Errorf("publish process output subscribe request via NATS: %w", err)
	}
	observability.NATSPublishTotal.WithLabelValues("daemon.process.subscribe").Inc()

	ch := make(chan *ProcessOutputEvent, 128)
	subject = processOutputSubject + "." + userID + "." + processID

	// One span per subscription, on its first traced message, as for
	// terminal output.
	opened := false
	sub, err := r.nc.Subscribe(subject, func(msg *nats.Msg) {
		if !opened {
			opened = recordStreamOpened(ctx, msg, "nats.receive daemon.process.output")
		}
		var evt ProcessOutputEvent
		if err := json.Unmarshal(msg.Data, &evt); err != nil {
			return
		}
		select {
		case ch <- &evt:
		default:
		}
	})
	if err != nil {
		return nil, nil, fmt.Errorf("subscribe to process output via NATS: %w", err)
	}

	unsub := func() {
		_ = sub.Unsubscribe()
	}
	return ch, unsub, nil
}

func (r *NATSDaemonRouter) Close() error {
	if r.drops != nil {
		r.drops.stop()
	}
	return nil
}

// pendingCommandsStream and pendingSubjectPrefix mirror the values used by
// control-plane's natsio package (StreamDaemonPendingCommands /
// SubjectDaemonPendingAll) and by the gateway's NATSToolBridge drainer.
// Kept as constants here so we don't take a circular dep on control-plane.
const (
	pendingCommandsStream = "DAEMON_PENDING_COMMANDS"
	pendingSubjectPrefix  = "daemon.pending."
)

// EnqueueDaemonCommand persists a fire-and-forget command to
// DAEMON_PENDING_COMMANDS for every daemon the user owns. The gateway's
// NATSToolBridge.drainPendingCommands consumer picks each message up on
// the daemon's next connect and dispatches it via SendDaemonCommand,
// healing creation-time races where the daemon wasn't yet online.
func (r *NATSDaemonRouter) EnqueueDaemonCommand(ctx context.Context, userID, commandType string, payload []byte, timeoutMs int32) (int, error) {
	if err := r.refuseNoMachine(ctx); err != nil {
		return 0, err
	}
	if userID == "" {
		return 0, fmt.Errorf("userID required")
	}
	if r.db == nil {
		return 0, fmt.Errorf("daemon router has no DB; cannot resolve user's daemons for enqueue")
	}

	daemons, err := r.db.ListDaemonsByUserID(ctx, userID)
	if err != nil {
		return 0, fmt.Errorf("listing daemons for enqueue: %w", err)
	}
	if len(daemons) == 0 {
		return 0, nil
	}

	js, err := r.jetstream()
	if err != nil {
		return 0, err
	}

	envelope, err := json.Marshal(struct {
		RequestID   string                   `json:"request_id"`
		CommandType string                   `json:"command_type"`
		Payload     json.RawMessage          `json:"payload"`
		TimeoutMs   int32                    `json:"timeout_ms"`
		Policy      *daemonpolicy.WirePolicy `json:"policy,omitempty"`
		UserID      string                   `json:"user_id"`
	}{
		RequestID:   "enq-" + newRequestID(),
		CommandType: commandType,
		Payload:     json.RawMessage(payload),
		TimeoutMs:   timeoutMs,
		UserID:      userID,
		// Carried even though no connector path enqueues today: the drain side
		// already decodes it, and an enqueued command that replayed
		// unrestricted would be a policy bypass with a delay fuse. Cheaper to
		// close now than to remember later.
		Policy: daemonpolicy.ToWire(daemonpolicy.FromContext(ctx)),
	})
	if err != nil {
		return 0, fmt.Errorf("marshal pending command envelope: %w", err)
	}

	var enqueued int
	for _, d := range daemons {
		if d == nil || d.ID == "" {
			continue
		}
		// Sanitize the daemonID to keep this subject identical to the one the
		// gateway's drainer filters on (see sanitizePendingSubjectToken) and to
		// control-plane's natsio.SanitizeSubject. A raw daemonID with a '.',
		// '>', '*' or ' ' would publish to a subject the consumer never matches.
		subject := pendingSubjectPrefix + sanitizePendingSubjectToken(d.ID)
		// The enqueuer's trace context rides the message headers, which
		// JetStream stores with it, so the delivery — maybe much later, on
		// another gateway — links back to this enqueue. Headers rather than
		// an envelope field: an older gateway ignores them, and the
		// envelope's JSON stays the contract control-plane also writes.
		msg := &nats.Msg{Subject: subject, Data: envelope}
		injectTraceHeaders(ctx, msg)
		if _, pubErr := js.PublishMsg(ctx, msg); pubErr != nil {
			logging.WarnContext(ctx, "EnqueueDaemonCommand: JetStream publish failed",
				"userID", userID, "daemonID", d.ID, "subject", subject,
				"commandType", commandType, "error", pubErr)
			continue
		}
		enqueued++
	}
	return enqueued, nil
}

// jetstream returns the lazily-initialized JetStream context. Safe to call
// from multiple goroutines; sync.Once guarantees a single init.
func (r *NATSDaemonRouter) jetstream() (jetstream.JetStream, error) {
	r.jsOnce.Do(func() {
		if r.nc == nil {
			r.jsErr = fmt.Errorf("nats connection is nil")
			return
		}
		r.js, r.jsErr = jetstream.New(r.nc)
	})
	return r.js, r.jsErr
}

// Compile-time interface check.
var _ DaemonRouter = (*NATSDaemonRouter)(nil)
