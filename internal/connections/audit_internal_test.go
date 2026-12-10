// Copyright (c) 2025 Reliant Labs

package connections

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/vault"
)

// fakeSink is an auditSink in memory that can be told to fail.
type fakeSink struct {
	mu         sync.Mutex
	rows       []core.ConnectionEvent
	failInsert bool
	failUpdate bool
	updates    map[int64]int
	outcomes   map[int64]string
	ctxErrs    []error
}

func (f *fakeSink) UpdateConnectionEventOutcome(_ context.Context, id int64, outcome string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.outcomes == nil {
		f.outcomes = map[int64]string{}
	}
	f.outcomes[id] = outcome
	return nil
}

func (f *fakeSink) AppendConnectionEvent(ctx context.Context, ev core.ConnectionEvent) error {
	_, err := f.InsertConnectionEvent(ctx, ev)
	return err
}

func (f *fakeSink) InsertConnectionEvent(ctx context.Context, ev core.ConnectionEvent) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ctxErrs = append(f.ctxErrs, ctx.Err())
	if f.failInsert {
		return 0, errors.New("database is down")
	}
	ev.ID = int64(len(f.rows) + 1)
	f.rows = append(f.rows, ev)
	return ev.ID, nil
}

func (f *fakeSink) UpdateConnectionEventStatus(_ context.Context, id int64, status int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failUpdate {
		return errors.New("database is down")
	}
	if f.updates == nil {
		f.updates = map[int64]int{}
	}
	f.updates[id] = status
	return nil
}

func (f *fakeSink) kinds() []string {
	var out []string
	for _, r := range f.rows {
		out = append(out, r.Kind)
	}
	return out
}

type markerAuth struct{ applied int }

func (m *markerAuth) Apply(req *http.Request, _ vault.Secret, _ *Redactor) error {
	m.applied++
	req.Header.Set("Authorization", "Bearer canary")
	return nil
}

func grantsConn() *core.Connection {
	return &core.Connection{ID: "conn-1", AccessMode: core.ConnectionAccessGrants}
}

func resolvedFor(sink auditSink, conn *core.Connection, auth Authenticator, hosts ...string) *Resolved {
	h := map[string]bool{}
	for _, x := range hosts {
		h[x] = true
	}
	use := core.ConnectionEvent{UserID: "alice", RunID: "run-1", NodeID: "n1", ToolCallID: "tc1", Actor: ActorWorker}
	return &Resolved{
		ConnectionID: conn.ID, IntegrationID: "http", Redactor: NewRedactor(), auth: auth,
		secret: vault.NewSecret([]byte("canary")), hosts: h, audit: newResolvedAudit(sink, conn, use),
	}
}

func newReq(t *testing.T, method, raw string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, raw, strings.NewReader("body-with-pii"))
	require.NoError(t, err)
	req.Header.Set("X-Private", "hdr-secret")
	return req
}

func TestAuditStrictIsGrantsModeOnly(t *testing.T) {
	assert.True(t, auditStrict(grantsConn()))
	assert.False(t, auditStrict(&core.Connection{ID: "c", AccessMode: core.ConnectionAccessOwner}))
	assert.False(t, auditStrict(&core.Connection{ID: "c"}), "a row from before access modes")
	assert.False(t, auditStrict(nil))
}

func TestAuditUseBeforeToken_StrictFailsClosed(t *testing.T) {
	sink := &fakeSink{failInsert: true}
	err := auditUseBeforeToken(context.Background(), sink, grantsConn(), core.ConnectionEvent{UserID: "alice"})
	require.Error(t, err)
	require.Equal(t, CodeUnavailable, CodeOf(err))
	assert.NotContains(t, err.Error(), "canary")
	assert.Empty(t, sink.rows)
}

func TestAuditUseBeforeToken_StrictWritesTheRowFirst(t *testing.T) {
	sink := &fakeSink{}
	require.NoError(t, auditUseBeforeToken(context.Background(), sink, grantsConn(), core.ConnectionEvent{UserID: "alice", RunID: "r", GrantID: "g1"}))
	require.Len(t, sink.rows, 1)
	row := sink.rows[0]
	assert.Equal(t, core.ConnectionEventUsed, row.Kind)
	assert.Equal(t, core.ConnectionOutcomeAllowed, row.Outcome)
	assert.Equal(t, "conn-1", row.ConnectionID)
	assert.Equal(t, "g1", row.GrantID)

	// auditUseAfterToken then writes nothing more for a strict connection.
	auditUseAfterToken(context.Background(), sink, grantsConn(), core.ConnectionEvent{UserID: "alice"})
	assert.Len(t, sink.rows, 1)
}

func TestAuditUse_OwnerModeStaysBestEffort(t *testing.T) {
	owner := &core.Connection{ID: "conn-2", AccessMode: core.ConnectionAccessOwner}
	sink := &fakeSink{failInsert: true}
	require.NoError(t, auditUseBeforeToken(context.Background(), sink, owner, core.ConnectionEvent{}), "nothing is written before the token")
	require.NotPanics(t, func() { auditUseAfterToken(context.Background(), sink, owner, core.ConnectionEvent{UserID: "alice"}) }, "a failed write is only logged")

	sink = &fakeSink{}
	auditUseAfterToken(context.Background(), sink, owner, core.ConnectionEvent{UserID: "alice"})
	require.Len(t, sink.rows, 1)
	assert.Equal(t, core.ConnectionEventUsed, sink.rows[0].Kind)
}

func TestApply_SentRowIsWrittenBeforeTheCredential(t *testing.T) {
	sink := &fakeSink{}
	auth := &markerAuth{}
	r := resolvedFor(sink, grantsConn(), auth, "api.example.com")
	req := newReq(t, http.MethodPost, "https://API.example.com/v2/people/rec_12345?email=pii%40example.com")
	require.NoError(t, r.Apply(req))
	assert.Equal(t, 1, auth.applied)
	require.Len(t, sink.rows, 1)
	row := sink.rows[0]
	assert.Equal(t, core.ConnectionEventSent, row.Kind)
	assert.Equal(t, core.ConnectionOutcomeSent, row.Outcome)
	assert.Equal(t, "api.example.com", row.Host)
	assert.Equal(t, "POST", row.Method)
	assert.Equal(t, "run-1", row.RunID)
	assert.Equal(t, "alice", row.UserID)
	assert.Equal(t, ActorWorker, row.Actor)
	assert.Zero(t, row.HTTPStatus, "the status is not known yet")
}

func TestApply_SentRowHoldsNoPathQueryHeaderOrBody(t *testing.T) {
	sink := &fakeSink{}
	r := resolvedFor(sink, grantsConn(), &markerAuth{})
	require.NoError(t, r.Apply(newReq(t, http.MethodGet, "https://api.example.com:443/v2/people/rec_12345?email=pii%40example.com#frag")))
	require.Len(t, sink.rows, 1)
	// Every field of the stored row, flattened: none may hold the path, the
	// query, a header, the body or the credential.
	dump := strings.Join([]string{
		sink.rows[0].Kind, sink.rows[0].ConnectionID, sink.rows[0].UserID, sink.rows[0].RunID, sink.rows[0].NodeID,
		sink.rows[0].ToolCallID, sink.rows[0].Actor, sink.rows[0].Host, sink.rows[0].Method, sink.rows[0].Outcome,
		sink.rows[0].GrantID, sink.rows[0].Reason,
	}, "|")
	for _, banned := range []string{"rec_12345", "people", "email", "pii", "frag", "hdr-secret", "body-with-pii", "canary", "/v2", ":443"} {
		assert.NotContains(t, dump, banned)
	}
	assert.Equal(t, "api.example.com", sink.rows[0].Host)
}

func TestApply_FailedSentInsertSendsNothing(t *testing.T) {
	sink := &fakeSink{failInsert: true}
	auth := &markerAuth{}
	r := resolvedFor(sink, grantsConn(), auth, "api.example.com")
	req := newReq(t, http.MethodGet, "https://api.example.com/x")
	err := r.Apply(req)
	require.Error(t, err)
	assert.Equal(t, CodeUnavailable, CodeOf(err))
	assert.Zero(t, auth.applied, "the credential was never applied")
	assert.Empty(t, req.Header.Get("Authorization"))
}

type failingAuth struct{}

func (failingAuth) Apply(*http.Request, vault.Secret, *Redactor) error {
	return errors.New("no secret")
}

func TestApply_AuthFailureMarksTheSentRowAsAnError(t *testing.T) {
	sink := &fakeSink{}
	r := resolvedFor(sink, grantsConn(), failingAuth{})
	require.Error(t, r.Apply(newReq(t, http.MethodGet, "https://api.example.com/x")))
	require.Len(t, sink.rows, 1)
	assert.Equal(t, map[int64]string{1: core.ConnectionOutcomeError}, sink.outcomes)
}

func TestApply_MethodIsUpperCasedThenTruncated(t *testing.T) {
	sink := &fakeSink{}
	r := resolvedFor(sink, grantsConn(), &markerAuth{})
	req := newReq(t, "get", "https://api.example.com/x")
	require.NoError(t, r.Apply(req))
	req = newReq(t, "propfindpropfindpropfind", "https://api.example.com/x")
	require.NoError(t, r.Apply(req))
	assert.Equal(t, "GET", sink.rows[0].Method)
	assert.Equal(t, "PROPFINDPROPFIND", sink.rows[1].Method)
}

func TestAuditPreflight_RefusesAGrantGatedConnectionThatIsNotAnAPIKey(t *testing.T) {
	for kind, wantErr := range map[string]bool{
		core.ConnectionAuthAPIKey: false, core.ConnectionAuthBasic: false,
		core.ConnectionAuthOAuth2: true, MethodDelegated: true, core.ConnectionAuthNone: true,
	} {
		conn := &core.Connection{ID: "c", Name: "n", AuthKind: kind, AccessMode: core.ConnectionAccessGrants}
		err := auditPreflight(conn)
		assert.Equal(t, wantErr, err != nil, kind)
		if err != nil {
			assert.Equal(t, CodeFailedPrecondition, CodeOf(err))
		}
	}
	assert.NoError(t, auditPreflight(&core.Connection{ID: "c", AuthKind: core.ConnectionAuthOAuth2, AccessMode: core.ConnectionAccessOwner}), "an ordinary connection is not judged")
}

func TestApply_OwnerModeWritesNoSentRow(t *testing.T) {
	sink := &fakeSink{failInsert: true}
	auth := &markerAuth{}
	r := resolvedFor(sink, &core.Connection{ID: "c", AccessMode: core.ConnectionAccessOwner}, auth)
	require.NoError(t, r.Apply(newReq(t, http.MethodGet, "https://api.example.com/x")))
	assert.Equal(t, 1, auth.applied)
	assert.Empty(t, sink.rows)
}

func TestApply_OneSentRowPerRequest(t *testing.T) {
	sink := &fakeSink{}
	r := resolvedFor(sink, grantsConn(), &markerAuth{})
	for range 3 {
		require.NoError(t, r.Apply(newReq(t, http.MethodGet, "https://api.example.com/x")))
	}
	assert.Equal(t, []string{"sent", "sent", "sent"}, sink.kinds())
}

func TestApply_RefusedHostIsAuditedDeniedAndNothingIsSent(t *testing.T) {
	sink := &fakeSink{}
	auth := &markerAuth{}
	r := resolvedFor(sink, grantsConn(), auth, "api.example.com")
	err := r.Apply(newReq(t, http.MethodGet, "https://Evil.example/steal?token=1"))
	require.Error(t, err)
	assert.Zero(t, auth.applied)
	require.Len(t, sink.rows, 1)
	assert.Equal(t, core.ConnectionEventDenied, sink.rows[0].Kind)
	assert.Equal(t, core.ConnectionOutcomeDenied, sink.rows[0].Outcome)
	assert.Equal(t, core.ConnectionReasonHostNotAllowed, sink.rows[0].Reason)
	assert.Equal(t, "evil.example", sink.rows[0].Host)
	assert.Empty(t, sink.rows[0].Method)
}

func TestApply_RefusedHostOfAnOwnerModeConnectionWritesNothingNew(t *testing.T) {
	sink := &fakeSink{}
	r := resolvedFor(sink, &core.Connection{ID: "conn-1", AccessMode: core.ConnectionAccessOwner}, &markerAuth{}, "api.example.com")
	require.Error(t, r.Apply(newReq(t, http.MethodGet, "https://evil.example/")))
	assert.Empty(t, sink.rows)
}

func TestApply_DeniedWriteFailureStillRefuses(t *testing.T) {
	sink := &fakeSink{failInsert: true}
	r := resolvedFor(sink, grantsConn(), &markerAuth{}, "api.example.com")
	err := r.Apply(newReq(t, http.MethodGet, "https://evil.example/"))
	require.Error(t, err)
	assert.Equal(t, CodeFailedPrecondition, CodeOf(err), "refused for the host, not for the audit")
}

func TestAuditDenied_BoundsAndNormalizesTheHost(t *testing.T) {
	sink := &fakeSink{}
	auditDenied(context.Background(), sink, "conn-1", core.ConnectionEvent{UserID: "alice"}, strings.Repeat("A", 400), core.ConnectionReasonNotGranted)
	require.Len(t, sink.rows, 1)
	assert.Len(t, sink.rows[0].Host, maxAuditHostLen)
	assert.Equal(t, strings.Repeat("a", maxAuditHostLen), sink.rows[0].Host)
	assert.Equal(t, core.ConnectionReasonNotGranted, sink.rows[0].Reason)
}

func TestObserve_FillsInTheStatusOfTheRequestsRow(t *testing.T) {
	sink := &fakeSink{}
	r := resolvedFor(sink, grantsConn(), &markerAuth{})
	var reqs []*http.Request
	for range 2 {
		req := newReq(t, http.MethodGet, "https://api.example.com/x")
		require.NoError(t, r.Apply(req))
		reqs = append(reqs, req)
	}
	r.Observe(&http.Response{StatusCode: 201, Request: reqs[0]}, nil)
	r.Observe(&http.Response{StatusCode: 429, Request: reqs[1]}, nil)
	assert.Equal(t, map[int64]int{1: 201, 2: 429}, sink.updates)
}

func TestObserve_BestEffort(t *testing.T) {
	sink := &fakeSink{}
	r := resolvedFor(sink, grantsConn(), &markerAuth{})
	req := newReq(t, http.MethodGet, "https://api.example.com/x")
	require.NoError(t, r.Apply(req))

	sink.failUpdate = true
	require.NotPanics(t, func() { r.Observe(&http.Response{StatusCode: 200, Request: req}, nil) })
	assert.Empty(t, sink.updates)

	// Nothing to record: no response, a response of a request Apply never saw.
	require.NotPanics(t, func() { r.Observe(nil, errors.New("dial failed")) })
	require.NotPanics(t, func() { r.Observe(&http.Response{StatusCode: 200}, nil) })
	other, _ := http.NewRequest(http.MethodGet, "https://api.example.com/x", nil)
	sink.failUpdate = false
	r.Observe(&http.Response{StatusCode: 200, Request: other}, nil)
	assert.Empty(t, sink.updates)
}

func TestObserve_SurvivesTheRequestContextEnding(t *testing.T) {
	sink := &fakeSink{}
	r := resolvedFor(sink, grantsConn(), &markerAuth{})
	ctx, cancel := context.WithCancel(context.Background())
	req := newReq(t, http.MethodGet, "https://api.example.com/x").WithContext(ctx)
	require.NoError(t, r.Apply(req))
	cancel()
	r.Observe(&http.Response{StatusCode: 200, Request: req}, nil)
	assert.Equal(t, map[int64]int{1: 200}, sink.updates)
}

func TestAuditRedirect_RecordsTheHopAndRebindsIt(t *testing.T) {
	sink := &fakeSink{}
	r := resolvedFor(sink, grantsConn(), &markerAuth{})
	first := newReq(t, http.MethodPost, "https://api.example.com/a")
	require.NoError(t, r.Apply(first))

	next := newReq(t, http.MethodPost, "https://api.example.com/b").WithContext(first.Context())
	next.Response = &http.Response{StatusCode: 307, Request: first}
	require.NoError(t, r.AuditRedirect(next))
	assert.Equal(t, map[int64]int{1: 307}, sink.updates, "the redirect's status is on the hop that got it")
	require.Len(t, sink.rows, 2)
	assert.Equal(t, "POST", sink.rows[1].Method)
	assert.Equal(t, "api.example.com", sink.rows[1].Host)

	r.Observe(&http.Response{StatusCode: 201, Request: next}, nil)
	assert.Equal(t, map[int64]int{1: 307, 2: 201}, sink.updates)
}

func TestAuditRedirect_RefusesTheHopWhenTheRowCannotBeWritten(t *testing.T) {
	sink := &fakeSink{}
	r := resolvedFor(sink, grantsConn(), &markerAuth{})
	first := newReq(t, http.MethodGet, "https://api.example.com/a")
	require.NoError(t, r.Apply(first))
	sink.failInsert = true
	next := newReq(t, http.MethodGet, "https://api.example.com/b").WithContext(first.Context())
	next.Response = &http.Response{StatusCode: 302, Request: first}
	err := r.AuditRedirect(next)
	require.Error(t, err)
	assert.Equal(t, CodeUnavailable, CodeOf(err))
}

// A hop that carries no response (so no previous row to update) still carries
// the credential: its own row is written, and a failed write refuses it.
func TestAuditRedirect_AHopWithNoResponseStillGetsARowAndFailsClosed(t *testing.T) {
	sink := &fakeSink{}
	r := resolvedFor(sink, grantsConn(), &markerAuth{})
	next := newReq(t, http.MethodGet, "https://api.example.com/b")
	require.NoError(t, r.AuditRedirect(next))
	require.Len(t, sink.rows, 1)
	assert.Empty(t, sink.updates)

	bare := newReq(t, http.MethodGet, "https://api.example.com/c")
	bare.Response = &http.Response{StatusCode: 302}
	require.NoError(t, r.AuditRedirect(bare))
	assert.Len(t, sink.rows, 2, "a response with no request skips only the status update")

	sink.failInsert = true
	err := r.AuditRedirect(newReq(t, http.MethodGet, "https://api.example.com/d"))
	require.Error(t, err)
	assert.Equal(t, CodeUnavailable, CodeOf(err))
}

func TestResolvedAudited(t *testing.T) {
	sink := &fakeSink{}
	assert.True(t, resolvedFor(sink, grantsConn(), &markerAuth{}).Audited())
	assert.False(t, resolvedFor(sink, &core.Connection{ID: "c", AccessMode: core.ConnectionAccessOwner}, &markerAuth{}).Audited())
	assert.False(t, (&Resolved{}).Audited())
}

func TestAuditRedirect_OwnerModeAndStrayHopsAreInert(t *testing.T) {
	sink := &fakeSink{}
	owner := resolvedFor(sink, &core.Connection{ID: "c", AccessMode: core.ConnectionAccessOwner}, &markerAuth{})
	next := newReq(t, http.MethodGet, "https://api.example.com/b")
	next.Response = &http.Response{StatusCode: 302, Request: newReq(t, http.MethodGet, "https://api.example.com/a")}
	require.NoError(t, owner.AuditRedirect(next))
	require.NoError(t, owner.AuditRedirect(nil))
	assert.Empty(t, sink.rows)
}

func TestAudit_NilAuditIsInert(t *testing.T) {
	var a *resolvedAudit
	require.NoError(t, a.sent(newReq(t, http.MethodGet, "https://api.example.com/x")))
	a.denied(context.Background(), "x", core.ConnectionReasonHostNotAllowed)
	u, _ := url.Parse("https://api.example.com")
	assert.Equal(t, "api.example.com", requestHost(u))
	assert.Empty(t, requestHost(nil))
}

// A session of MCP round-trips (initialize, initialized, tools/call, close)
// is one HTTP request each: this documents the volume the "sent" audit writes
// per session, so a change in the client's chatter is noticed.
func TestApply_SentRowsPerMCPRoundTrip(t *testing.T) {
	sink := &fakeSink{}
	r := resolvedFor(sink, grantsConn(), &markerAuth{})
	for _, m := range []string{http.MethodPost, http.MethodPost, http.MethodPost, http.MethodDelete} {
		require.NoError(t, r.Apply(newReq(t, m, "https://mcp.example.com/mcp")))
	}
	assert.Len(t, sink.rows, 4)
}
