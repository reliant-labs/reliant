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
//   - "denied" when a use is refused (a host the credential may not reach).
//
// How hard the audit binds depends on the connection (auditStrict): a strict
// connection is never used, and no request is sent, unless its row was
// written first. Any other connection keeps the best-effort audit it has
// always had: a failed write is logged and the call goes on.

// Insert and observe write to the database on the request path, so each is
// bounded: a hung database fails a strict use closed instead of hanging it.
const (
	auditInsertTimeout  = 10 * time.Second
	auditObserveTimeout = 5 * time.Second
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

// auditDenied records a refused use of a connection, best-effort for every
// connection: the use is refused whether or not the row is written, so a
// failed write changes nothing for the caller. ev carries the attribution
// (run, node, tool call, user, actor) and, where known, the grant and
// principal that were matched.
func auditDenied(ctx context.Context, sink eventLog, connectionID string, ev core.ConnectionEvent, host, reason string) {
	ev.Kind, ev.ConnectionID = core.ConnectionEventDenied, connectionID
	ev.Outcome, ev.Reason = core.ConnectionOutcomeDenied, reason
	ev.Host = auditHost(host)
	appendBestEffort(ctx, sink, ev)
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
		},
	}
}

// denied records that a request to host was refused for reason, best-effort.
func (a *resolvedAudit) denied(ctx context.Context, host, reason string) {
	if a == nil {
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
	if len(req.Method) > 16 {
		return req.Method[:16]
	}
	return strings.ToUpper(req.Method)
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
	row, _ := resp.Request.Context().Value(sentRowKey{}).(*sentRow)
	if row == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(resp.Request.Context()), auditObserveTimeout)
	defer cancel()
	if err := row.sink.UpdateConnectionEventStatus(ctx, row.id, resp.StatusCode); err != nil {
		slog.WarnContext(ctx, "connection audit status not recorded", "event_id", row.id, "error", err)
	}
}
