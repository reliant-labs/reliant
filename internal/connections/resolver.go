// Copyright (c) 2025 Reliant Labs

package connections

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/idna"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/connections/hostlist"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
	"github.com/reliant-labs/reliant/internal/vault"
)

// Placement says where the action asking for a connection runs. The zero value
// is deliberately NOT a permitted placement: a caller that forgets to say is
// refused rather than granted (decision 6, CONNECTIONS_VAULT.md §8.2).
type Placement int

const (
	PlacementUnspecified Placement = iota
	// PlacementServer: the worker process. The only placement that may use a connection.
	PlacementServer
	// PlacementDaemon: the user's machine or workspace. Never allowed, so a
	// token cannot leave the server.
	PlacementDaemon
)

// Ref names the connection a call wants.
type Ref struct {
	// ConnectionID is explicit: the acting user's own connection, or a
	// connection of the run's org (org-sharing.md §7.3). When empty the
	// acting user's own default for IntegrationID is used, never the org's:
	// an unnamed reference does not change whose identity a call carries
	// (D10).
	ConnectionID  string
	IntegrationID string
	// Via is the integration whose connection IntegrationID authenticates
	// through, when its manifest declares connection.use ("google" for
	// google_docs): the default resolved, and the connection a named id must
	// be, is Via's. The catalog is the authority; a Via it disagrees with is
	// refused, and a consumer resolves through its owner even with Via unset.
	Via string
	// RequiredScopes are the scopes the use needs on Via's grant
	// (connection.use.scopes). A connection without them is refused with
	// ReasonMissingScopes, not CodeNeedsReauth.
	RequiredScopes Scopes
}

// CallSite identifies one call for authorization and audit. UserID is
// deliberately absent: the owner is read from the run record, never supplied.
type CallSite struct {
	RunID      string
	NodeID     string
	ToolCallID string
	Placement  Placement
	// TriggerID, when set, attributes the use to an unattended fire.
	TriggerID string
}

// TriggerSite identifies one use of a trigger's connection outside any run: a
// poll. It carries the trigger id and nothing else. The owner, the connection
// and the integration are read from the trigger row, so there is no field a
// forged poll input could set to reach another user's connection.
type TriggerSite struct {
	TriggerID string
	Placement Placement
}

// runLoader reads the run a use is made for. store.WorkflowExtStore
// satisfies it.
type runLoader interface {
	LoadWorkflow(ctx context.Context, id string) (*core.Workflow, error)
}

// runOwners reads who a thread, chat or trigger belongs to. Satisfied by
// Owners.
type runOwners interface {
	GetThread(ctx context.Context, id string) (*core.Thread, error)
	GetChat(ctx context.Context, id string) (*core.Chat, error)
	GetTrigger(ctx context.Context, id string) (*core.Trigger, error)
}

type resolverStore interface {
	tokenStore
	auditSink
	// GetConnection and DefaultConnection read the user's PERSONAL
	// connections; an org's are read through GetOwnedConnection.
	GetConnection(ctx context.Context, userID, id string) (*core.Connection, error)
	DefaultConnection(ctx context.Context, userID, integrationID string) (*core.Connection, error)
	TouchOwnedConnectionUsed(ctx context.Context, owner core.ConnectionOwner, id string) error
	// GetLiveConnection reads a connection whoever owns it. Only recording a
	// refusal uses it, never deciding a use.
	GetLiveConnection(ctx context.Context, id string) (*core.Connection, error)
}

// actor is who a use acts as: the user a run, trigger or picker belongs to,
// and the org it runs in ("" for none). The org decides which org's
// connections the use may name; the user is the one it is attributed to. The
// chat ("" for none) is the run's, as its row says: no caller states it.
type actor struct {
	userID string
	orgID  string
	chatID string
}

// Resolver turns (run, connection reference) into an authenticated request
// (CONNECTIONS_VAULT.md §3.1).
type Resolver struct {
	owners runOwners
	runs   runLoader
	store  resolverStore
	tokens *TokenSource
	// now is the clock the unpinned-connection deadline is judged by, and
	// unpinnedAfter the deadline itself (UnpinnedRefuseAfter).
	now           func() time.Time
	unpinnedAfter string
	// grantGate decides whether the connection may be used at all, after
	// ownership. Nil is refuseGrantsMode. Only tests set it.
	grantGate func(*core.Connection) error
	// refusals records the uses lookup refuses.
	refusals *refusals
}

// ResolverDeps is what NewResolver needs.
type ResolverDeps struct {
	// Owners reads the thread, chat or trigger a use belongs to.
	Owners runOwners
	// Runs reads the run a use is made for.
	Runs   runLoader
	Store  resolverStore
	Tokens *TokenSource
}

// NewResolver builds the resolver. Credential placement comes from the
// integrations the token source's registry was compiled from.
func NewResolver(d ResolverDeps) *Resolver {
	return &Resolver{owners: d.Owners, runs: d.Runs, store: d.Store, tokens: d.Tokens, now: time.Now, unpinnedAfter: UnpinnedRefuseAfter, refusals: newRefusals(d.Store)}
}

// Resolved is a connection ready to authenticate one call. The plaintext is
// held as a vault.Secret and reaches a request only through Apply.
type Resolved struct {
	ConnectionID string
	// IntegrationID is the integration the use is for: for one resolved
	// through connection.use, the consumer (google_docs), not the owner whose
	// connection it is.
	IntegrationID string
	// Redactor scrubs the applied credential out of anything the caller is
	// about to return or log.
	Redactor *Redactor

	auth   Authenticator
	secret vault.Secret
	// owner and generation identify the token for RefreshAfterRejection.
	owner      core.ConnectionOwner
	generation int64
	tokens     *TokenSource
	params     map[string]string
	// hosts are the hosts this integration's catalog entry lets a request
	// reach: base_url's (with the connection's params expanded) and
	// allowed_hosts. Apply refuses any other. Empty means the integration
	// takes any public host (the generic HTTP one), where the runtime's
	// start-host pin is the guard.
	hosts map[string]bool
	// audit writes this connection's "sent" and "denied" rows (audit.go).
	audit *resolvedAudit
	// name is the connection's name, for a refusal's message.
	name string
	// pinned is the host list the connection was saved with (hostlist
	// form). When non-nil it replaces hosts: only these hosts, https, port
	// 443. A non-nil empty list matches nothing.
	pinned []string
}

// Params are the connection's non-secret settings (a Shopify shop).
func (r *Resolved) Params() map[string]string {
	out := make(map[string]string, len(r.params))
	for k, v := range r.params {
		out[k] = v
	}
	return out
}

// Value receivers, so both Resolved and *Resolved redact. fmt cannot call
// Format on an unexported Secret field, so without these a %v of a Resolved
// VALUE would print the plaintext bytes the Secret type exists to hide.
func (r *Resolved) String() string            { return "connections.Resolved{" + r.ConnectionID + "}" }
func (r *Resolved) GoString() string          { return r.String() }
func (r Resolved) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, r.String()) }
func (r Resolved) LogValue() slog.Value {
	return slog.GroupValue(slog.String("connection_id", r.ConnectionID), slog.String("integration_id", r.IntegrationID))
}

// Apply writes the credential into req, and only into a request to one of the
// integration's own hosts over https. The declarative runner already pins a
// credential to the host its call started at; this pin is the credential's
// own, so a Go executor or a poller that builds its own URL cannot send it
// anywhere the catalog did not name.
//
// A request whose Host differs from its URL's host is refused for every
// credential: a CDN or proxy routes on that header, not on the address that
// was dialled.
func (r *Resolved) Apply(req *http.Request) error {
	if req == nil || req.URL == nil {
		return newError(CodeFailedPrecondition, "a %s credential is only sent over https", r.IntegrationID)
	}
	if err := r.allows(req); err != nil {
		r.auditRefusal(req.Context(), err)
		return err
	}
	if err := r.audit.sent(req); err != nil {
		return err
	}
	if err := r.auth.Apply(req, r.secret, r.Redactor); err != nil {
		r.audit.sendFailed(req)
		return err
	}
	return nil
}

// AllowsURL reports whether a request to u may carry this credential: the
// same rule Apply enforces, for a caller that must judge a URL before a
// request exists (a redirect's Location, a pagination link). nil allows.
//
// It WRITES AUDIT ROWS: a refusal of a grants-mode connection is recorded as a
// "denied" row (host_not_allowed). Call it only on a send path, for a hop the
// client is about to follow, never as a yes/no check ("could this go there?"),
// or the audit fills with refusals nobody tried to send.
func (r *Resolved) AllowsURL(u *url.URL) error {
	if u == nil {
		return newError(CodeFailedPrecondition, "a %s credential is only sent over https", r.IntegrationID)
	}
	err := r.allows(&http.Request{URL: u})
	if err != nil {
		// A redirect hop or a pagination link: the credential was about to
		// ride to a host it may not reach, and no request exists to audit.
		r.auditRefusal(context.Background(), err)
	}
	return err
}

// HostListBound reports whether the connection was saved with a host list,
// which AllowsURL then enforces exactly.
func (r *Resolved) HostListBound() bool { return r.pinned != nil }

func (r *Resolved) allows(req *http.Request) error {
	u := req.URL
	if u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return newError(CodeFailedPrecondition, "a %s credential is only sent over https", r.IntegrationID)
	}
	if r.pinned != nil {
		if !hostlist.MatchesRequest(r.pinned, req) {
			if hostlist.Matches(r.pinned, u) && req.Host != "" {
				// The URL is listed; the Host header is what is not.
				return r.refuseHeaderOf(req.Host)
			}
			return r.refuse(u)
		}
		return nil
	}
	if req.Host != "" && !strings.EqualFold(req.Host, u.Host) {
		return r.refuseHeader(req.Host, newError(CodeFailedPrecondition, "a %s credential is never sent when the Host header does not match the URL", r.IntegrationID))
	}
	if len(r.hosts) > 0 && !r.hosts[strings.ToLower(u.Host)] && !r.hosts[strings.ToLower(u.Hostname())] {
		e := newError(CodeFailedPrecondition, "a %s credential is never sent to %q: it is not one of the integration's hosts", r.IntegrationID, u.Host)
		e.Reason = core.ConnectionReasonHostNotAllowed
		return &HostRefusedError{ConnectionID: r.ConnectionID, Host: u.Hostname(), err: e}
	}
	return nil
}

// refuseHeaderOf is the pinned refusal for a URL on the list whose Host header
// is not the URL's host (a different site, or the same name with a port). The
// message says so and does not name a listed host as the refused one. Host,
// which a denied audit row records, is the header's host name: where the
// request would have been routed.
func (r *Resolved) refuseHeaderOf(header string) error {
	host := strings.ToLower(header)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if len(host) > maxRefusedHostLen {
		host = host[:maxRefusedHostLen]
	}
	return &HostRefusedError{ConnectionID: r.ConnectionID, Host: host, err: &Error{
		Code: CodeFailedPrecondition, Reason: core.ConnectionReasonHostNotAllowed,
		Message: fmt.Sprintf("connection %q may only be sent to %s: the Host header does not match the URL", r.name, strings.Join(r.pinned, ", ")),
	}}
}

// refuseHeader is a host refusal for a Host header that names another site.
func (r *Resolved) refuseHeader(header string, e *Error) error {
	e.Reason = core.ConnectionReasonHostNotAllowed
	host := strings.ToLower(header)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return &HostRefusedError{ConnectionID: r.ConnectionID, Host: strings.Trim(host, "[]"), err: e}
}

// auditRefusal records a host refusal as P7's "denied" row (reason
// host_not_allowed), best-effort and only for a grants-mode connection, which
// is what Resolved.audit decides. Anything that is not a host refusal (http,
// userinfo) writes nothing, as before.
func (r *Resolved) auditRefusal(ctx context.Context, err error) {
	var refused *HostRefusedError
	if errors.As(err, &refused) {
		r.audit.denied(ctx, refused.Host, core.ConnectionReasonHostNotAllowed)
	}
}

// HostRefusedError is a pinned connection's refusal to send its credential to
// a host outside its list. It is a FailedPrecondition *Error (errors.As finds
// either), and carries the connection and the host so a caller can record the
// refusal. Its message names hosts only, never a value.
type HostRefusedError struct {
	ConnectionID string
	// Host is the host name that was refused (no port, userinfo or path): the
	// URL's, or, when the URL is listed and its Host header is not, the header's.
	Host string
	err  *Error
}

func (e *HostRefusedError) Error() string { return e.err.Error() }
func (e *HostRefusedError) Unwrap() error { return e.err }

const maxRefusedHostLen = 253

func (r *Resolved) refuse(u *url.URL) error { return r.refuseHost(u.Hostname()) }

func (r *Resolved) refuseHost(host string) error {
	if len(host) > maxRefusedHostLen {
		host = host[:maxRefusedHostLen] + "..."
	}
	msg := fmt.Sprintf("connection %q may only be sent to %s; refused %s", r.name, strings.Join(r.pinned, ", "), host)
	for i := 0; i < len(host); i++ {
		if host[i] >= 0x80 {
			if ascii, err := idna.Lookup.ToASCII(host); err == nil {
				msg += fmt.Sprintf(" (a listed host is matched in its xn-- form; this one is %s)", ascii)
			}
			break
		}
	}
	return &HostRefusedError{ConnectionID: r.ConnectionID, Host: host, err: &Error{Code: CodeFailedPrecondition, Message: msg, Reason: core.ConnectionReasonHostNotAllowed}}
}

// RefreshAfterRejection replaces a credential the provider refused (a 401 for
// a token that had not expired) and returns the replacement, held to the same
// hosts and scrubbing into the same Redactor (so text that echoed the old
// token is still scrubbed). A grant that is dead returns CodeNeedsReauth and
// marks the connection. Call it once per rejection: a second 401 with the
// replacement means the connection is not usable.
func (r *Resolved) RefreshAfterRejection(ctx context.Context) (*Resolved, error) {
	if r.tokens == nil {
		return nil, newError(CodeNeedsReauth, "connection %q was refused and cannot be refreshed", r.ConnectionID)
	}
	secret, gen, err := r.tokens.refreshAfterRejection(ctx, r.owner, r.ConnectionID, r.generation)
	if err != nil {
		return nil, err
	}
	next := *r
	next.secret, next.generation = secret, gen
	return &next, nil
}

// OwnerOf returns the user a run belongs to, read from the database. It tries
// the run's recorded owner first and the chat second, the same order the rest
// of the engine uses while both sources exist.
//
// runID is the id an integration call identifies its run by, which is the
// call's THREAD (see tools.integrationRunID). That is a workflow id for the
// root run and for a spawned agent, but not for a nested `type: workflow` node
// with `thread: {mode: new}`: it runs inline under its parent's workflow row on
// a thread of its own, so the thread id names no workflow at all. Such an id is
// resolved through the thread's recorded workflow, then its chat.
func (r *Resolver) OwnerOf(ctx context.Context, runID string) (string, error) {
	a, err := r.actorOf(ctx, runID)
	return a.userID, err
}

// RunOrgOf returns the org a run belongs to: its recorded org, else its
// chat's; "" for a run of no org. The run is read exactly as OwnerOf reads it.
func (r *Resolver) RunOrgOf(ctx context.Context, runID string) (string, error) {
	a, err := r.actorOf(ctx, runID)
	return a.orgID, err
}

// actorOf is OwnerOf plus the org the run belongs to: the run's recorded org,
// else its chat's ("" when neither has one).
func (r *Resolver) actorOf(ctx context.Context, runID string) (actor, error) {
	if runID == "" {
		return actor{}, newError(CodeFailedPrecondition, "no run to resolve a connection for")
	}
	run, err := r.runs.LoadWorkflow(ctx, runID)
	if err == nil && run != nil {
		return r.actorOfWorkflow(ctx, run)
	}
	if thread, terr := r.owners.GetThread(ctx, runID); terr == nil && thread != nil {
		if thread.WorkflowID != nil && *thread.WorkflowID != "" {
			if run, werr := r.runs.LoadWorkflow(ctx, *thread.WorkflowID); werr == nil && run != nil {
				return r.actorOfWorkflow(ctx, run)
			}
		}
		if chat := r.actorOfChat(ctx, thread.ChatID); chat.userID != "" {
			return chat, nil
		}
	}
	return actor{}, newError(CodeFailedPrecondition, "run %q not found", runID)
}

func (r *Resolver) actorOfWorkflow(ctx context.Context, run *core.Workflow) (actor, error) {
	org := derefOr(run.OrgID, "")
	if run.OwnerUserID != nil && *run.OwnerUserID != "" {
		if org == "" {
			org = r.actorOfChat(ctx, run.ChatID).orgID
		}
		return actor{userID: *run.OwnerUserID, orgID: org, chatID: run.ChatID}, nil
	}
	if chat := r.actorOfChat(ctx, run.ChatID); chat.userID != "" {
		return actor{userID: chat.userID, orgID: derefOr(run.OrgID, chat.orgID), chatID: run.ChatID}, nil
	}
	return actor{}, newError(CodeFailedPrecondition, "run %q has no owner", run.ID)
}

func (r *Resolver) actorOfChat(ctx context.Context, chatID string) actor {
	if chatID == "" {
		return actor{}
	}
	if chat, err := r.owners.GetChat(ctx, chatID); err == nil && chat != nil {
		return actor{userID: chat.UserID, orgID: derefOr(chat.OrgID, ""), chatID: chat.ID}
	}
	return actor{}
}

// derefOr is *p, or fallback when p is nil or empty.
func derefOr(p *string, fallback string) string {
	if p == nil || *p == "" {
		return fallback
	}
	return *p
}

// ForCall resolves ref for the run's owner.
//
// Order (INTEGRATIONS §4.3, v1): the explicit connection id, then the owner's
// default for the integration. A foreign or missing id answers exactly like no
// connection at all, so a workflow cannot probe for another user's ids.
func (r *Resolver) ForCall(ctx context.Context, call CallSite, ref Ref) (*Resolved, error) {
	if call.Placement != PlacementServer {
		return nil, &Error{Code: CodeFailedPrecondition, Message: ErrDaemonPlacement.Error(), Err: ErrDaemonPlacement}
	}
	a, err := r.actorOf(ctx, call.RunID)
	if err != nil {
		return nil, err
	}
	by := ActorWorker
	if call.TriggerID != "" {
		by = ActorTrigger(call.TriggerID)
	}
	return r.resolve(ctx, a, ref, core.ConnectionEvent{
		RunID: call.RunID, NodeID: call.NodeID, ToolCallID: call.ToolCallID, Actor: by,
	})
}

// ForUser resolves ref for userID acting as themselves, outside any run: a
// picker listing the values of a typed input. It applies every rule ForCall
// does (the user's own connection only — there is no run, so no org's
// connection either — a foreign or missing id reads like
// none, for that integration, active, refreshed, the use audited with the user
// as actor); only the owner differs, being the authenticated caller instead of
// a run record's. Server placement is the caller's to enforce, as ForCall's is
// by CallSite.
func (r *Resolver) ForUser(ctx context.Context, userID string, ref Ref) (*Resolved, error) {
	if userID == "" {
		return nil, newError(CodeFailedPrecondition, "no user to resolve a connection for")
	}
	return r.resolve(ctx, actor{userID: userID}, ref, core.ConnectionEvent{Actor: ActorUser(userID)})
}

// ForMember resolves ref for userID acting as themselves in orgID, outside
// any run: a person's own act (a GTM ads press). It is ForUser with the org
// ForCall reads from a run: the user's own connection, or one owned by orgID
// that the user is a live member of (another org's, or a foreign or missing
// id, reads like none), for that integration, active, refreshed, the use
// audited with the user as actor. orgID "" is ForUser. Server placement is
// the caller's to enforce.
func (r *Resolver) ForMember(ctx context.Context, userID, orgID string, ref Ref) (*Resolved, error) {
	if userID == "" {
		return nil, newError(CodeFailedPrecondition, "no user to resolve a connection for")
	}
	return r.resolve(ctx, actor{userID: userID, orgID: orgID}, ref, core.ConnectionEvent{Actor: ActorUser(userID)})
}

// ForTrigger resolves the connection a trigger listens through, for a use
// that has no run: a poll.
//
// Everything that decides WHOSE credential this is comes from the trigger
// row — its owner (user_id), its org (org_id), its connection
// (connection_id) and its integration (config.integration) — exactly as
// ForCall reads them from the run row. The connection is then held to every
// rule ForCall applies: server placement only, the owner's own connection or
// one of the trigger's org that the owner is a live member of (a foreign or
// missing id reads like none), for that integration, active (needs_reauth is a typed
// CodeNeedsReauth), refreshed through the TokenSource, and the use audited
// with the trigger as actor.
func (r *Resolver) ForTrigger(ctx context.Context, site TriggerSite) (*Resolved, error) {
	if site.Placement != PlacementServer {
		return nil, &Error{Code: CodeFailedPrecondition, Message: ErrDaemonPlacement.Error(), Err: ErrDaemonPlacement}
	}
	if site.TriggerID == "" {
		return nil, newError(CodeFailedPrecondition, "no trigger to resolve a connection for")
	}
	trigger, err := r.owners.GetTrigger(ctx, site.TriggerID)
	if err != nil || trigger == nil {
		return nil, newError(CodeFailedPrecondition, "trigger %q not found", site.TriggerID)
	}
	if trigger.UserID == "" {
		return nil, newError(CodeFailedPrecondition, "trigger %q has no owner", site.TriggerID)
	}
	if trigger.Kind != core.TriggerKindIntegration {
		return nil, newError(CodeFailedPrecondition, "trigger %q is a %s trigger, which listens through no connection", site.TriggerID, trigger.Kind)
	}
	var cfg core.IntegrationConfig
	if err := json.Unmarshal(trigger.Config, &cfg); err != nil || cfg.Integration == "" {
		return nil, newError(CodeFailedPrecondition, "trigger %q names no integration", site.TriggerID)
	}
	if trigger.ConnectionID == nil || *trigger.ConnectionID == "" {
		// The connection was deleted (the FK nulls it). Never fall back to the
		// owner's default: the owner picked a specific account to listen to.
		return nil, noConnection(Ref{})
	}
	return r.resolve(ctx, actor{userID: trigger.UserID, orgID: derefOr(trigger.OrgID, "")},
		Ref{ConnectionID: *trigger.ConnectionID, IntegrationID: cfg.Integration},
		core.ConnectionEvent{Actor: ActorTrigger(trigger.ID)})
}

// Usable answers, for each ref, what ForCall would for a call from this run,
// short of reading the secret: nil when the run's owner has a connection a call
// could authenticate with, else the typed error ForCall would return (no
// connection, CodeNeedsReauth, a kind the catalog no longer offers, ...). The
// owner is read once, from the run record, exactly as ForCall reads it; an
// owner that cannot be read is the returned error.
//
// It records no use and decrypts nothing, so it is safe to ask before every
// model turn — which is what it is for: offering an integration's tools only
// to a run that can authenticate them. The one outcome it cannot foresee is a
// token refresh that fails at call time.
func (r *Resolver) Usable(ctx context.Context, call CallSite, refs []Ref) (map[Ref]error, error) {
	if call.Placement != PlacementServer {
		return nil, &Error{Code: CodeFailedPrecondition, Message: ErrDaemonPlacement.Error(), Err: ErrDaemonPlacement}
	}
	a, err := r.actorOf(ctx, call.RunID)
	if err != nil {
		return nil, err
	}
	out := make(map[Ref]error, len(refs))
	for _, ref := range refs {
		// Asked before every model turn with no use behind it, so it applies
		// the org's integrations policy without counting it.
		found, err := r.lookup(ctx, a, ref, nil)
		if err == nil {
			err = auditPreflight(found.conn)
		}
		out[ref] = err
	}
	return out, nil
}

// UsableBy answers, before any run exists, what Usable would for a call that
// names ref from a run userID owns in orgID ("" for none): nil when it could
// authenticate with it, else the typed error (no connection, needs re-auth,
// the org's policy refuses the integration, ...). It is how a workflow that
// names a connection for an agent (a call_llm node's `connections`) is checked when
// it is enabled: the connection must be the owner's own or one of orgID's,
// which only a live member of orgID may use, and never another org's. It
// records no use and decrypts nothing.
func (r *Resolver) UsableBy(ctx context.Context, userID, orgID string, ref Ref) error {
	if userID == "" {
		return newError(CodeFailedPrecondition, "no user to resolve a connection for")
	}
	found, err := r.lookup(ctx, actor{userID: userID, orgID: orgID}, ref, nil)
	if err != nil {
		return err
	}
	return auditPreflight(found.conn)
}

// OrgConnectionUsable is UsableBy for a connection that must be orgID's own:
// a run of a Reliant Engine app belongs to the app's service account, which
// has no connections of its own, so a published workflow may name only one
// of its org's (a person publishing it must not bake in their own). userID is
// the publisher, held to the org-membership rule a call applies. nil when a
// run of orgID could authenticate with ref; else the typed error, a personal
// connection reading like none.
func (r *Resolver) OrgConnectionUsable(ctx context.Context, userID, orgID string, ref Ref) error {
	if userID == "" || orgID == "" {
		return noConnection(ref)
	}
	found, err := r.lookup(ctx, actor{userID: userID, orgID: orgID}, ref, nil)
	if err != nil {
		return err
	}
	if found.conn.Owner().Kind != core.ConnectionOwnerOrg {
		return noConnection(ref)
	}
	return nil
}

// AdmitIntegration answers whether the org runID belongs to allows
// integrationID in its runs (control-plane docs/design/org-policies.md
// §4.3): nil when it does, or when nothing refuses it (no org, no policy on
// integrations, audit); the typed refusal IntegrationNotAllowed when the
// policy refuses it; CodeUnavailable when the policy must be read and cannot
// be. It is the boundary of one use, before any credential is chosen (a
// catalog action whatever authenticates it: a saved connection, a declared
// secret, a delegated identity, nothing at all), and counts the use once: the
// returned context marks it judged (orgpolicy.WithJudged), so lookup, asked
// again below it, refuses alike without counting again.
func (r *Resolver) AdmitIntegration(ctx context.Context, runID, integrationID string) (context.Context, error) {
	a, err := r.actorOf(ctx, runID)
	if err != nil {
		return ctx, err
	}
	d, err := admitIntegration(ctx, a, integrationID, false)
	return orgpolicy.WithJudged(ctx, d), err
}

// admitIntegration applies the org's integrations policy to a use of
// integrationID that acts as a. quiet judges without counting (Usable).
func admitIntegration(ctx context.Context, a actor, integrationID string, quiet bool) (orgpolicy.Decision, error) {
	d, err := orgpolicy.JudgeIntegration(ctx, a.orgID, integrationID, quiet)
	if err != nil {
		return d, &Error{Code: CodeUnavailable, Message: "could not read your organization's policy; try again", Err: err}
	}
	if d.Refused {
		return d, IntegrationNotAllowed(integrationID)
	}
	return d, nil
}

// IntegrationNotAllowed is the refusal of a use of integrationID that the
// run's org's policy does not allow: FailedPrecondition, reason
// ReasonIntegrationNotAllowed, a message the node shows as the reason.
// Permanent until an admin changes the policy, so a workflow must not retry
// it.
func IntegrationNotAllowed(integrationID string) *Error {
	return &Error{
		Code:    CodeFailedPrecondition,
		Reason:  ReasonIntegrationNotAllowed,
		Message: fmt.Sprintf("your organization's policy does not allow the %s integration in its runs; ask an org admin to allow it", integrationID),
	}
}

// usableConnection is what lookup establishes: the connection a ref names for
// its owner, and how this deployment authenticates with it.
type usableConnection struct {
	conn  *core.Connection
	auth  Authenticator
	hosts map[string]bool
	// pinned is the connection's own host list, nil when it has none.
	pinned []string
	// integrationID is the integration the use is for: the consumer's id for
	// a ref resolved through connection.use, else the connection's own.
	integrationID string
}

// lookup is the half of resolve that decides WHICH connection (actor, ref)
// names and whether it can authenticate a call — every rule short of reading
// the secret. resolve and Usable share it, so a connection Usable reports is
// one resolve would hand out.
//
// An explicit id names the actor's own connection, or else one of the org the
// use runs in, which only a live member of that org may use (org-sharing.md
// §7.3). An integration alone names the actor's own default and nothing else:
// it never falls back to the org's (D10), so a call that used to fail with
// "no connection" does not start acting as the org's account.
//
// The org's integrations policy is applied here (org-policies §4.3), for
// every door: an integration the use's org does not allow is refused with
// IntegrationNotAllowed before any connection is looked for, so the refusal
// is never mistaken for "no connection" and redirected to a delegated
// authority. A ref that names only a connection id is judged by the
// connection's integration once it is found.
//
// use is the use being resolved, or nil when nothing is used yet (Usable): then
// the policy is applied without counting the decision, and no refusal is
// recorded.
//
// A ref for an integration that connects through another's grant
// (connection.use; use.go) resolves the owner's connection instead: the
// default is the owner's, a named id must be one of the owner's, the
// connection must carry every scope the use needs (else ReasonMissingScopes),
// and the credential is pinned to the consumer's hosts, not the owner's. The
// policy admits the use by the consumer's id, the integration it is for.
func (r *Resolver) lookup(ctx context.Context, a actor, ref Ref, use *core.ConnectionEvent) (*usableConnection, error) {
	quiet := use == nil
	if ref.IntegrationID != "" {
		if _, err := admitIntegration(ctx, a, ref.IntegrationID, quiet); err != nil {
			return nil, err
		}
	}
	var reg *Registry
	if r.tokens != nil {
		reg = r.tokens.providers
	}
	through, err := useOf(reg, ref)
	if err != nil {
		return nil, err
	}
	// connRef is the ref as the connection's own integration reads it.
	connRef := Ref{ConnectionID: ref.ConnectionID, IntegrationID: ref.IntegrationID}
	if through != nil {
		connRef.IntegrationID = through.consumer.Owner
	}
	var conn *core.Connection
	switch {
	case connRef.ConnectionID != "":
		conn, err = r.store.GetConnection(ctx, a.userID, connRef.ConnectionID)
		if isNotFound(err) && a.orgID != "" {
			conn, err = r.store.GetOwnedConnection(ctx, core.OrgConnectionOwner(a.orgID), connRef.ConnectionID)
		}
	case connRef.IntegrationID != "":
		conn, err = r.store.DefaultConnection(ctx, a.userID, connRef.IntegrationID)
		// A host-pinned key is used only where a step names it. Creation never
		// makes one the default, but a row a release without that rule (or a
		// hand-run UPDATE) marked default must not make it implicit.
		if err == nil && conn != nil && conn.AllowedHosts != nil {
			return nil, noConnection(connRef)
		}
	default:
		return nil, newError(CodeFailedPrecondition, "the action names no connection or integration")
	}
	if err != nil {
		if isNotFound(err) {
			if use != nil && connRef.ConnectionID != "" {
				r.refusals.notFound(ctx, a, connRef.ConnectionID, *use)
			}
			return nil, noConnection(connRef)
		}
		return nil, mapStoreErr(err)
	}
	if err := mayUse(ctx, a, conn); err != nil {
		if errors.Is(err, authz.ErrMembershipUnavailable) {
			return nil, &Error{Code: CodeUnavailable, Message: "could not check organization membership; try again", Err: err}
		}
		return nil, noConnection(connRef)
	}
	if err := r.gate(conn); err != nil {
		if use != nil {
			r.refusals.notGranted(ctx, a, conn, *use)
		}
		return nil, err
	}
	if connRef.IntegrationID != "" && conn.IntegrationID != connRef.IntegrationID {
		return nil, newError(CodeFailedPrecondition, "connection %q is for %q, not %q", conn.Name, conn.IntegrationID, connRef.IntegrationID)
	}
	if ref.IntegrationID == "" {
		if _, err := admitIntegration(ctx, a, conn.IntegrationID, quiet); err != nil {
			return nil, err
		}
	}
	switch conn.Status {
	case core.ConnectionStatusActive:
	case core.ConnectionStatusNeedsReauth:
		return nil, newError(CodeNeedsReauth, "connection %q needs to be reconnected", conn.Name)
	default:
		return nil, noConnection(ref)
	}

	// Auth and refresh are always the connection's own provider's: the
	// owner's, for a use.
	prov, ok := reg.Get(conn.IntegrationID)
	if !ok {
		return nil, newError(CodeFailedPrecondition, "integration %q is not in this deployment's catalog", conn.IntegrationID)
	}
	if through != nil {
		if missing := MissingScopes(through.scopes, conn.Scopes); len(missing) > 0 {
			return nil, missingScopesError(through.consumer, prov.DisplayName, conn.Name, missing)
		}
	}
	auth, err := authenticatorFor(prov, conn)
	if err != nil {
		return nil, err
	}
	var hosts map[string]bool
	integrationID := conn.IntegrationID
	if through != nil {
		hosts, err = through.consumer.hosts(conn.Params)
		integrationID = through.consumer.ID
	} else {
		hosts, err = prov.hosts(conn.Params)
	}
	if err != nil {
		return nil, err
	}
	// A connection saved with hosts is held to exactly those, in place of
	// whatever the integration's catalog entry allows (nothing, for the
	// generic HTTP one).
	var pinned []string
	if conn.AllowedHosts != nil {
		pinned = append([]string{}, conn.AllowedHosts...)
	} else if err := r.judgeUnpinned(ctx, prov, conn, quiet); err != nil {
		return nil, err
	}
	return &usableConnection{conn: conn, auth: auth, hosts: hosts, pinned: pinned, integrationID: integrationID}, nil
}

// UnpinnedRefuseAfter (RFC 3339) is when a connection of an integration that
// requires allowed hosts, saved before it did and so carrying none, stops
// being used. Until then it behaves as it always did (https and the host its
// call started at) and each use is counted and logged.
//
// Empty means NOT SCHEDULED: such a connection is never refused, only counted
// and logged. It is empty until the last Phase 1 PR sets the real date, about
// four weeks after Phase 1 ships (the owner's decision), so that a slip in
// Phase 1 cannot cut users off on a date nobody announced. A non-empty value
// that does not parse as RFC 3339 refuses every such connection: a damaged
// deadline fails closed.
const UnpinnedRefuseAfter = ""

// unpinnedRefusal says whether a legacy connection is refused at now, given the
// configured deadline. scheduled is false for an empty deadline, which never
// refuses; a malformed one refuses.
func unpinnedRefusal(deadline string, now time.Time) (refuse, scheduled bool) {
	if deadline == "" {
		return false, false
	}
	t, err := time.Parse(time.RFC3339, deadline)
	if err != nil {
		return true, true
	}
	return !now.Before(t), true
}

// ReasonUnpinnedExpired is the error reason of the refusal after
// UnpinnedRefuseAfter.
const ReasonUnpinnedExpired = core.ConnectionReasonUnpinnedExpired

// judgeUnpinned handles a connection with no host list: nil while it is
// still allowed (counting the use unless quiet), a refusal once it is not.
func (r *Resolver) judgeUnpinned(ctx context.Context, prov *Provider, conn *core.Connection, quiet bool) error {
	if !prov.RequiresAllowedHosts() || (conn.AuthKind != core.ConnectionAuthAPIKey && conn.AuthKind != core.ConnectionAuthBasic) {
		return nil
	}
	now := time.Now
	if r.now != nil {
		now = r.now
	}
	refuse, scheduled := unpinnedRefusal(r.unpinnedAfter, now())
	if refuse {
		return &Error{
			Code: CodeFailedPrecondition, Reason: ReasonUnpinnedExpired,
			Message: "this connection has no allowed hosts; create a new one with allowed hosts",
		}
	}
	if !quiet {
		unpinnedUses().Add(ctx, 1)
		when := "no refusal date is set yet"
		if scheduled {
			when = "it stops working after " + r.unpinnedAfter
		}
		slog.WarnContext(ctx, "connection without allowed hosts used; "+when,
			"connection_id", conn.ID, "integration_id", conn.IntegrationID)
	}
	return nil
}

// refuseGrantsMode is the grant gate until the grant check lands (P5b-REPLACE):
// a grants-mode connection is used by no one. Every door (ForCall, ForUser,
// ForTrigger, Usable, UsableBy) comes through lookup, and a mode this code does
// not know is refused with it. Replace this function with the check of the
// caller's grant.
func refuseGrantsMode(conn *core.Connection) error {
	if conn.AccessMode == core.ConnectionAccessOwner {
		return nil
	}
	return &Error{
		Code: CodeFailedPrecondition, Reason: core.ConnectionReasonNotGranted,
		Message: fmt.Sprintf("connection %q is used only by workflows an admin has granted it to", conn.Name),
	}
}

// refuseTest is the gate of Service.Test: a connection that is grants-mode, or
// that carries allowed hosts, is not tested until the grant check exists
// (P5b-REPLACE). Testing reads the secret before anything else, so this must not
// depend on a manifest having no probe: the refusal comes first.
func refuseTest(conn *core.Connection) error {
	if err := refuseGrantsMode(conn); err != nil {
		return err
	}
	if conn.AllowedHosts != nil {
		return &Error{
			Code: CodeFailedPrecondition, Reason: core.ConnectionReasonNotGranted,
			Message: fmt.Sprintf("connection %q has allowed hosts and is used only where a step names it; it cannot be tested", conn.Name),
		}
	}
	return nil
}

// gate is the resolver's grant gate. It is refuseGrantsMode unless a test in
// this package replaced it, and a resolver with none refuses too.
func (r *Resolver) gate(conn *core.Connection) error {
	if r.grantGate == nil {
		return refuseGrantsMode(conn)
	}
	return r.grantGate(conn)
}

// mayUse is the ownership rule of a use: a personal connection is its owner's
// alone; an org's is usable by a live member of that org, in a use that runs
// in that org. nil allows; a denial is authz's (ErrMembershipUnavailable is
// an outage, not an answer).
func mayUse(ctx context.Context, a actor, conn *core.Connection) error {
	switch owner := conn.Owner(); owner.Kind {
	case core.ConnectionOwnerUser:
		if authz.CanAccessPersonal(ctx, a.userID, conn.UserID) {
			return nil
		}
	case core.ConnectionOwnerOrg:
		if a.orgID != "" && owner.ID == a.orgID {
			return authz.OrgMemberDenial(ctx, a.userID, owner.ID)
		}
	}
	return authz.ErrDenied
}

// resolve turns (actor, ref) into a credential. It is the one implementation
// of the rules every door shares; use carries the audit attribution, always to
// the acting user, also for an org's connection, so an admin can answer "who
// posted as our bot".
func (r *Resolver) resolve(ctx context.Context, a actor, ref Ref, use core.ConnectionEvent) (*Resolved, error) {
	use.ChatID = a.chatID
	found, err := r.lookup(ctx, a, ref, &use)
	if err != nil {
		return nil, err
	}
	conn, auth, hosts := found.conn, found.auth, found.hosts
	if err := auditPreflight(conn); err != nil {
		return nil, err
	}
	owner := conn.Owner()
	use.ConnectionID, use.UserID, use.Kind = conn.ID, a.userID, core.ConnectionEventUsed
	if err := auditUseBeforeToken(ctx, r.store, conn, use); err != nil {
		return nil, err
	}
	secret, gen, err := r.tokens.token(ctx, owner, conn.ID)
	if err != nil {
		return nil, err
	}
	auditUseAfterToken(ctx, r.store, conn, use)
	r.touchUsed(ctx, owner, conn.ID)

	return &Resolved{
		ConnectionID: conn.ID, IntegrationID: found.integrationID, Redactor: NewRedactor(),
		auth: auth, secret: secret, owner: owner, generation: gen, tokens: r.tokens,
		params: conn.Params, hosts: hosts, pinned: found.pinned, name: conn.Name, audit: newResolvedAudit(r.store, conn, use),
	}, nil
}

// touchUsed stamps the last use, best-effort like the "used" row.
func (r *Resolver) touchUsed(ctx context.Context, owner core.ConnectionOwner, id string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditInsertTimeout)
	defer cancel()
	_ = r.store.TouchOwnedConnectionUsed(ctx, owner, id)
}

func noConnection(ref Ref) error {
	if ref.IntegrationID != "" {
		return newError(CodeFailedPrecondition, "no %s connection", ref.IntegrationID)
	}
	return newError(CodeFailedPrecondition, "no such connection")
}

func isNotFound(err error) bool {
	return err != nil && (err == core.ErrConnectionNotFound || CodeOf(mapStoreErr(err)) == CodeNotFound)
}
