// Copyright (c) 2025 Reliant Labs

package connections

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// The audit of a connection's use. Three kinds of row are written:
//
//   - "used" (or "denied") when a connection is resolved for a call;
//   - "sent", one per HTTP request, when Resolved.Apply signs it, holding the
//     host and method and NEVER the path, query, headers or body (a path can
//     carry a record id, a query string a person's data); the response status
//     is filled in afterwards, best-effort, by Observe;
//   - "denied" when a use is refused (a host the credential may not reach, or
//     before there is a credential: refusals.go).
//
// What a "denied" row means: the CONNECTION'S OWN policy refused the use or the
// request (its host list, its grants), or a member of the organization it
// belongs to named it outside that organization. A refusal by anything outside
// the connection is not audited: the runner's start-host pin (a redirect or
// pagination link to a second host), checkURL (a scheme or a host outside the
// integration's own list), and netguard's address check all refuse a request
// before it reaches the credential, so the audit has no row for them. A host
// the list refuses on a redirect hop is both: the host policy refuses it
// first, and that refusal is the "denied" row.
//
// "One row per request" means one per request attempt the caller makes: a
// redirect hop is a request of its own (AuditRedirect writes its row before
// the client follows it), while the HTTP transport's transparent replay of an
// idempotent request on a dead keep-alive connection is not audited.
//
// How hard the audit binds depends on the connection (auditStrict): a strict
// connection is never used, and no request is sent, unless its row was
// written first. Any other connection keeps the best-effort audit it has
// always had: a failed write is logged and the call goes on.

// Insert and observe write to the database on the request path, so each is
// bounded: a hung database fails a strict use closed instead of hanging it.
const (
	auditInsertTimeout  = 10 * time.Second
	auditObserveTimeout = time.Second
	// maxAuditHostLen is the longest DNS name; a refused request's host is
	// attacker-influenced text, so it is cut before it is stored.
	maxAuditHostLen = 253
)

// auditSink is where audit rows are written. The connection vault satisfies
// it.
type auditSink interface {
	// AppendConnectionEvent writes ev and reports a failure, which a
	// best-effort caller only logs.
	AppendConnectionEvent(ctx context.Context, ev core.ConnectionEvent) error
	// InsertConnectionEvent writes ev and returns its id.
	InsertConnectionEvent(ctx context.Context, ev core.ConnectionEvent) (int64, error)
	// UpdateConnectionEventOutcome sets the outcome of a "sent" row.
	UpdateConnectionEventOutcome(ctx context.Context, id int64, outcome string) error
	// UpdateConnectionEventStatus sets the response status of a "sent" row.
	UpdateConnectionEventStatus(ctx context.Context, id int64, status int) error
}

// auditStrict is the one rule that says which connections are audited
// fail-closed AND per request: those that are host-pinned and grant-gated
// (access_mode 'grants'), the only ones that exist from Phase 1. Every other
// connection keeps its best-effort "used" row and gets no "sent" rows, so an
// existing OAuth connection does not start writing a row per request. Phase 2
// widens the rule to every connection by changing this function alone.
func auditStrict(conn *core.Connection) bool {
	return conn != nil && conn.AccessMode == core.ConnectionAccessGrants
}

// auditPreflight refuses, before anything is read or written, a connection
// that is grant-gated but not an API key or basic credential: only those exist
// from Phase 1, and an OAuth or delegated connection that somehow carries
// access_mode 'grants' must not be used on a path that has not been designed
// for it. Fail closed.
func auditPreflight(conn *core.Connection) error {
	if !auditStrict(conn) {
		return nil
	}
	switch conn.AuthKind {
	case core.ConnectionAuthAPIKey, core.ConnectionAuthBasic:
		return nil
	}
	return newError(CodeFailedPrecondition, "connection %q is grant-gated but is not an API key or basic credential; it cannot be used", conn.Name)
}

func auditUnavailable(err error) error {
	return &Error{Code: CodeUnavailable, Message: "could not record the use of the connection; try again", Err: err}
}

// auditUseBeforeToken writes the "used" row of a strict connection, before
// the secret is read. A failed insert is CodeUnavailable and the caller
// returns it without touching the token: no row, no use. For any other
// connection it does nothing; auditUseAfterToken writes its row.
func auditUseBeforeToken(ctx context.Context, sink auditSink, conn *core.Connection, ev core.ConnectionEvent) error {
	if !auditStrict(conn) {
		return nil
	}
	ev.Kind, ev.ConnectionID, ev.Outcome = core.ConnectionEventUsed, conn.ID, core.ConnectionOutcomeAllowed
	ctx, cancel := context.WithTimeout(ctx, auditInsertTimeout)
	defer cancel()
	if err := sink.AppendConnectionEvent(ctx, ev); err != nil {
		return auditUnavailable(err)
	}
	return nil
}

// auditUseAfterToken is the best-effort "used" row of every connection that
// is not strict, written where it always was: once the token is in hand. It
// must never fail a call that already succeeded, so it only logs.
func auditUseAfterToken(ctx context.Context, sink auditSink, conn *core.Connection, ev core.ConnectionEvent) {
	if auditStrict(conn) {
		return
	}
	ev.Kind, ev.ConnectionID, ev.Outcome = core.ConnectionEventUsed, conn.ID, core.ConnectionOutcomeAllowed
	appendBestEffort(ctx, sink, ev)
}

// auditDenied records a refused use of a connection, best-effort: the use is
// refused whether or not the row is written, so a failed write changes nothing
// for the caller; the write is bounded so a slow database cannot hold the
// refusal. ev carries the attribution
// (run, node, tool call, user, actor) and, where known, the grant and
// principal that were matched.
func auditDenied(ctx context.Context, sink eventLog, connectionID string, ev core.ConnectionEvent, host, reason string) {
	ev.Kind, ev.ConnectionID = core.ConnectionEventDenied, connectionID
	ev.Outcome, ev.Reason = core.ConnectionOutcomeDenied, reason
	ev.Host = auditHost(host)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditInsertTimeout)
	defer cancel()
	// Written directly, so the deadline set above holds.
	if err := sink.AppendConnectionEvent(ctx, ev); err != nil {
		slog.WarnContext(ctx, "connection audit event not recorded", "kind", ev.Kind, "connection_id", ev.ConnectionID, "error", err)
	}
}

// auditHost is a host as it is stored: lower-case, no port, bounded.
func auditHost(h string) string {
	h = strings.ToLower(h)
	if len(h) > maxAuditHostLen {
		h = h[:maxAuditHostLen]
	}
	return h
}

// resolvedAudit is what a Resolved needs to audit its own requests: where
// rows go, who they are attributed to, and whether the connection is strict.
// A nil *resolvedAudit audits nothing.
//
// Its "denied" rows are the connection's own refusals only (host list, grants);
// a refusal by the start-host pin, checkURL or netguard happens before the
// credential is asked and writes nothing.
type resolvedAudit struct {
	sink   auditSink
	base   core.ConnectionEvent
	strict bool
}

func newResolvedAudit(sink auditSink, conn *core.Connection, use core.ConnectionEvent) *resolvedAudit {
	return &resolvedAudit{
		sink:   sink,
		strict: auditStrict(conn),
		base: core.ConnectionEvent{
			ConnectionID: conn.ID, UserID: use.UserID, RunID: use.RunID, NodeID: use.NodeID,
			ToolCallID: use.ToolCallID, Actor: use.Actor, GrantID: use.GrantID, Principal: use.Principal,
			ChatID: use.ChatID,
		},
	}
}

// denied records that the connection's own policy refused a request to host,
// for reason (see the note at the top of this file on what that covers),
// best-effort.
// Only a strict connection writes it: any other keeps the refusal it has
// always had, with no new row.
func (a *resolvedAudit) denied(ctx context.Context, host, reason string) {
	if a == nil || !a.strict {
		return
	}
	auditDenied(ctx, a.sink, a.base.ConnectionID, a.base, host, reason)
}

// sent writes the "sent" row of one request, synchronously, before the
// credential is applied: an error means nothing may be sent. It records the
// host and the method and nothing else of the request. The row's id rides on
// req's context so Observe, which is handed only the response, finds it.
func (a *resolvedAudit) sent(req *http.Request) error {
	if a == nil || !a.strict {
		return nil
	}
	ev := a.base
	ev.Kind, ev.Outcome = core.ConnectionEventSent, core.ConnectionOutcomeSent
	ev.Host, ev.Method = requestHost(req.URL), requestMethod(req)
	ctx, cancel := context.WithTimeout(req.Context(), auditInsertTimeout)
	defer cancel()
	id, err := a.sink.InsertConnectionEvent(ctx, ev)
	if err != nil {
		return auditUnavailable(err)
	}
	*req = *req.WithContext(context.WithValue(req.Context(), sentRowKey{}, &sentRow{sink: a.sink, id: id}))
	return nil
}

// sendFailed marks the "sent" row of req as an error: the credential could not
// be applied, so the request was never made. Best-effort.
func (a *resolvedAudit) sendFailed(req *http.Request) {
	if a == nil || !a.strict {
		return
	}
	row, _ := req.Context().Value(sentRowKey{}).(*sentRow)
	if row == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), auditObserveTimeout)
	defer cancel()
	if err := a.sink.UpdateConnectionEventOutcome(ctx, row.id, core.ConnectionOutcomeError); err != nil {
		slog.WarnContext(ctx, "connection audit outcome not recorded", "event_id", row.id, "error", err)
	}
}

func requestHost(u *url.URL) string {
	if u == nil {
		return ""
	}
	return auditHost(u.Hostname())
}

func requestMethod(req *http.Request) string {
	if req.Method == "" {
		return http.MethodGet
	}
	m := strings.ToUpper(req.Method)
	if len(m) > 16 {
		m = m[:16]
	}
	return m
}

type sentRowKey struct{}

// sentRow is the "sent" row a request's context points at.
type sentRow struct {
	sink auditSink
	id   int64
}

// Observe records the response status on the "sent" row Apply wrote for the
// request that got resp (resp.Request carries it through redirects). It is
// best-effort bookkeeping on a row that already exists: a failure is logged.
// A request that failed before any response leaves the status 0. The
// transports (guardedhttp, the MCP client) call it on a credential that
// implements it.
func (r *Resolved) Observe(resp *http.Response, _ error) {
	if resp == nil || resp.Request == nil {
		return
	}
	recordStatus(resp.Request, resp.StatusCode)
}

// AuditRedirect is called by a client's redirect policy, once it has judged
// the hop acceptable and before the client follows it. The credential rides
// the hop (Go copies a same-host request's headers, a 307 or 308 replays its
// body) without Apply running again, so the hop is a request of its own: its
// "sent" row is written here, synchronously, and an error refuses the hop.
// The redirect's own status goes on the previous hop's row, and next is
// rebound to the new row so Observe lands the final status on it.
func (r *Resolved) AuditRedirect(next *http.Request) error {
	if next == nil {
		return nil
	}
	// A hop with no response to read still carries the credential: skip only
	// the previous row's status, never the new row.
	if next.Response != nil && next.Response.Request != nil {
		recordStatus(next.Response.Request, next.Response.StatusCode)
	}
	return r.audit.sent(next)
}

// Audited reports whether every use of this credential is audited fail-closed
// (a grants-mode connection). A caller that would copy the plaintext out of
// the audited path, instead of sending it through Apply, must refuse one.
func (r *Resolved) Audited() bool { return r.audit != nil && r.audit.strict }

// recordStatus sets the status on the "sent" row req is bound to, best-effort.
func recordStatus(req *http.Request, status int) {
	row, _ := req.Context().Value(sentRowKey{}).(*sentRow)
	if row == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), auditObserveTimeout)
	defer cancel()
	if err := row.sink.UpdateConnectionEventStatus(ctx, row.id, status); err != nil {
		slog.WarnContext(ctx, "connection audit status not recorded", "event_id", row.id, "error", err)
	}
}

// statusRecordingDoer is an HTTPDoer that records each response's status on
// the "sent" row of the request, for the sends the service makes itself (the
// connection test) rather than through a transport that calls Observe.
type statusRecordingDoer struct{ HTTPDoer }

func (d statusRecordingDoer) Do(req *http.Request) (*http.Response, error) {
	resp, err := d.HTTPDoer.Do(req)
	if resp != nil {
		recordStatus(req, resp.StatusCode)
	}
	return resp, err
}
