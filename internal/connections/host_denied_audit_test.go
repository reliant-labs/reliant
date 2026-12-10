// Copyright (c) 2025 Reliant Labs

package connections_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// A grants-mode connection's host refusal is the use audit's "denied" row,
// reason host_not_allowed, with the refused host (never a path, query or key)
// and no "sent" row: the credential was never applied.

func (e *env) rowsOfKind(connID, kind string) []core.ConnectionEvent {
	e.t.Helper()
	var out []core.ConnectionEvent
	for _, ev := range e.eventsOf(connID) {
		if ev.Kind == kind {
			out = append(out, ev)
		}
	}
	return out
}

func TestHostRefusal_IsAuditedDeniedForAGrantsModeConnection(t *testing.T) {
	e, _ := newAuditEnv(t)
	conn := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-denied-1")
	got, err := e.forCall(e.newRun("alice"), connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err)

	u, err := url.Parse("https://Evil.Example.NET:8443/v2/people/rec_12345?email=pii@example.com")
	require.NoError(t, err)
	err = got.Apply(&http.Request{Method: http.MethodPost, URL: u, Header: http.Header{}})
	var refused *connections.HostRefusedError
	require.ErrorAs(t, err, &refused)

	denied := e.rowsOfKind(conn.ID, core.ConnectionEventDenied)
	require.Len(t, denied, 1)
	assert.Equal(t, "evil.example.net", denied[0].Host, "the host only: lower case, no port")
	assert.Equal(t, core.ConnectionReasonHostNotAllowed, denied[0].Reason)
	assert.Equal(t, core.ConnectionOutcomeDenied, denied[0].Outcome)
	assert.Empty(t, e.rowsOfKind(conn.ID, core.ConnectionEventSent), "nothing was sent, so no sent row")
	for _, ev := range denied {
		assert.NotContains(t, ev.Host+ev.Method+ev.Reason, "rec_12345")
		assert.NotContains(t, ev.Host+ev.Method+ev.Reason, "pii@example.com")
		assert.NotContains(t, ev.Host+ev.Method+ev.Reason, "key-canary-denied-1")
	}
}

// The listed URL with a Host header for another site is refused, and the row
// names the header's host: that is where the request would have been routed.
func TestHostRefusal_AHostHeaderForAnotherSiteIsAuditedDenied(t *testing.T) {
	e, _ := newAuditEnv(t)
	conn := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-denied-2")
	got, err := e.forCall(e.newRun("alice"), connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err)

	req := mustReq(t, "https://api.example.com/x")
	req.Host = "evil.example.net:443"
	var refused *connections.HostRefusedError
	require.ErrorAs(t, got.Apply(req), &refused)
	assert.Equal(t, "evil.example.net", refused.Host)

	denied := e.rowsOfKind(conn.ID, core.ConnectionEventDenied)
	require.Len(t, denied, 1)
	assert.Equal(t, "evil.example.net", denied[0].Host)
	assert.Equal(t, core.ConnectionReasonHostNotAllowed, denied[0].Reason)
	assert.Empty(t, e.rowsOfKind(conn.ID, core.ConnectionEventSent))
	assert.Empty(t, req.Header.Get("Authorization"))
}

// A redirect hop or pagination link that the host list refuses is judged
// through AllowsURL, before any request exists: it is the same denied row, and
// still no sent row.
func TestHostRefusal_ARefusedHopIsAuditedDeniedWithoutASentRow(t *testing.T) {
	e, _ := newAuditEnv(t)
	conn := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-denied-3")
	got, err := e.forCall(e.newRun("alice"), connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err)

	require.NoError(t, got.AllowsURL(mustURL(t, "https://api.example.com/next?page=2")), "a listed hop is judged, not recorded")
	require.Empty(t, e.rowsOfKind(conn.ID, core.ConnectionEventDenied))

	var refused *connections.HostRefusedError
	require.ErrorAs(t, got.AllowsURL(mustURL(t, "https://evil.example.net/steal")), &refused)
	denied := e.rowsOfKind(conn.ID, core.ConnectionEventDenied)
	require.Len(t, denied, 1)
	assert.Equal(t, "evil.example.net", denied[0].Host)
	assert.Equal(t, core.ConnectionReasonHostNotAllowed, denied[0].Reason)
	assert.Empty(t, e.rowsOfKind(conn.ID, core.ConnectionEventSent))
}

// Only a host refusal is a denied row. The scheme and userinfo refusals keep
// what they were, and an owner-mode connection never writes one.
func TestHostRefusal_OnlyAHostRefusalOfAStrictConnectionWritesADeniedRow(t *testing.T) {
	e, _ := newAuditEnv(t)
	conn := e.apiKeyConnection("alice", "", core.ConnectionAccessGrants, "key-canary-denied-4")
	got, err := e.forCall(e.newRun("alice"), connections.Ref{ConnectionID: conn.ID})
	require.NoError(t, err)

	for _, raw := range []string{"http://api.example.com/x", "https://user:pw@api.example.com/x"} {
		u, perr := url.Parse(raw)
		require.NoError(t, perr)
		require.Error(t, got.Apply(&http.Request{Method: http.MethodGet, URL: u, Header: http.Header{}}), raw)
	}
	assert.Empty(t, e.rowsOfKind(conn.ID, core.ConnectionEventDenied), "not a host refusal")

	owner := e.apiKeyConnection("alice", "", core.ConnectionAccessOwner, "key-canary-denied-5")
	ogot, err := e.forCall(e.newRun("alice"), connections.Ref{ConnectionID: owner.ID})
	require.NoError(t, err)
	require.NoError(t, ogot.Apply(mustReq(t, "https://api.example.com/x")), "an owner-mode row is unpinned in this fixture")
	assert.Empty(t, e.rowsOfKind(owner.ID, core.ConnectionEventDenied))
	assert.Empty(t, e.rowsOfKind(owner.ID, core.ConnectionEventSent))
}
