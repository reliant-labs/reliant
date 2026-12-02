// Copyright (c) 2026 Reliant Labs

package crmactions_test

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/gtm/crmactions"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
)

const attioKey = "attio-key-canary-41f2"

// fakeAttio answers Attio's REST API as its reference documents it: the
// deals' stage statuses and the workspace members. It records every
// request it is sent.
type fakeAttio struct {
	mu       sync.Mutex
	statuses []map[string]any
	members  []map[string]any
	reqs     []string
	bodies   []string
	auth     []string
}

func (a *fakeAttio) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reqs = append(a.reqs, r.Method+" "+r.URL.RequestURI())
	a.bodies = append(a.bodies, string(b))
	a.auth = append(a.auth, r.Header.Get("Authorization"))
	w.Header().Set("Content-Type", "application/json")
	reply := func(code int, v any) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	const statuses = "/v2/objects/deals/attributes/stage/statuses"
	switch {
	case r.Method == http.MethodGet && r.URL.Path == statuses:
		data := []any{}
		for _, s := range a.statuses {
			data = append(data, map[string]any{
				"id":    map[string]any{"workspace_id": "ws-1", "object_id": "obj-deals", "attribute_id": "attr-stage", "status_id": s["id"]},
				"title": s["title"], "is_archived": s["archived"], "celebration_enabled": false, "target_time_in_status": nil,
			})
		}
		reply(200, map[string]any{"data": data})
	case r.Method == http.MethodPost && r.URL.Path == statuses:
		var in struct {
			Data struct {
				Title string `json:"title"`
			} `json:"data"`
		}
		_ = json.Unmarshal(b, &in)
		for _, s := range a.statuses {
			if strings.EqualFold(s["title"].(string), in.Data.Title) {
				reply(409, map[string]any{"status_code": 409, "type": "invalid_request_error", "code": "slug_conflict", "message": "A status with title \"" + in.Data.Title + "\" already exists"})
				return
			}
		}
		id := "st-" + strings.ToLower(strings.ReplaceAll(in.Data.Title, " ", "-"))
		a.statuses = append(a.statuses, map[string]any{"id": id, "title": in.Data.Title, "archived": false})
		reply(200, map[string]any{"data": map[string]any{
			"id":    map[string]any{"workspace_id": "ws-1", "object_id": "obj-deals", "attribute_id": "attr-stage", "status_id": id},
			"title": in.Data.Title, "is_archived": false, "celebration_enabled": false,
		}})
	case r.Method == http.MethodGet && r.URL.Path == "/v2/workspace_members":
		data := []any{}
		for _, m := range a.members {
			data = append(data, map[string]any{
				"id":         map[string]any{"workspace_id": "ws-1", "workspace_member_id": m["id"]},
				"first_name": "A", "last_name": "B", "avatar_url": nil,
				"email_address": m["email"], "created_at": "2026-01-01T00:00:00.000000000Z", "access_level": m["access_level"],
			})
		}
		reply(200, map[string]any{"data": data})
	default:
		reply(404, map[string]any{"status_code": 404, "type": "invalid_request_error", "code": "not_found", "message": "Not found"})
	}
}

// pointedCatalog resolves the shipped attio actions with the base URL
// moved to the fake, keeping the shipped path prefix (/v2), so the request
// that reaches it is the one the shipped manifest builds.
type pointedCatalog struct{ base string }

func (c pointedCatalog) Resolve(uses string) (*catalog.Action, error) {
	a, err := catalog.MustBuiltin().Resolve(uses)
	if err != nil {
		return nil, err
	}
	m := proto.Clone(a.Manifest).(*reliantv1.IntegrationManifest)
	m.Connection.BaseUrl = c.base + strings.TrimPrefix(m.Connection.BaseUrl, "https://api.attio.com")
	for _, s := range m.GetActions() {
		if s.GetId() == a.Spec.GetId() {
			return &catalog.Action{Manifest: m, Spec: s}, nil
		}
	}
	return nil, errors.New("no action")
}

type keyCred struct{}

func (keyCred) ConnectionID() string      { return "conn_attio" }
func (keyCred) Params() map[string]string { return nil }
func (keyCred) Scrub(s string) string     { return strings.ReplaceAll(s, attioKey, "[redacted]") }
func (keyCred) Apply(r *http.Request) error {
	r.Header.Set("Authorization", "Bearer "+attioKey)
	return nil
}

// creds is the connection source: the run owner's key, or none.
type creds struct {
	err  error
	reqs []httpaction.CredentialRequest
}

func (c *creds) Credential(_ context.Context, req httpaction.CredentialRequest) (httpaction.Credential, error) {
	c.reqs = append(c.reqs, req)
	if c.err != nil {
		return nil, c.err
	}
	return keyCred{}, nil
}

type runs struct{ owner, org string }

func (r runs) OwnerOf(context.Context, string) (string, error)  { return r.owner, nil }
func (r runs) RunOrgOf(context.Context, string) (string, error) { return r.org, nil }

var (
	actor = gtm.Actor{UserID: "u-1", OrgID: "org-1", Kind: gtm.ActorAgent}
	run   = gtm.EmailRun{RunID: "run-1", ToolCallID: "call-1"}
	attr  = map[string]any{"target": "objects", "identifier": "deals", "attribute": "stage"}
)

func newRunner(t *testing.T, fake *fakeAttio, c *creds) (crmactions.Service, *httptest.Server) {
	t.Helper()
	srv := netguardtest.NewTLSServer(t, fake)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	r, err := crmactions.New(crmactions.Deps{
		Runner:      httpaction.NewRunner(netguardtest.Guard()).WithRootCAs(pool),
		Credentials: c,
		Runs:        runs{owner: "u-1", org: "org-1"},
		Catalog:     pointedCatalog{base: srv.URL},
	})
	require.NoError(t, err)
	return r, srv
}

func TestRunAction_AttioStatusesAndMembers(t *testing.T) {
	fake := &fakeAttio{
		statuses: []map[string]any{{"id": "st-lead", "title": "Lead", "archived": false}, {"id": "st-old", "title": "Old", "archived": true}},
		members:  []map[string]any{{"id": "wm-1", "email": "jared@reliantlabs.io", "access_level": "admin"}},
	}
	c := &creds{}
	r, _ := newRunner(t, fake, c)

	out, err := r.RunAction(context.Background(), actor, run, "attio/status.list@1", attr)
	require.NoError(t, err)
	assert.Equal(t, []any{
		map[string]any{"id": "st-lead", "title": "Lead", "archived": false},
		map[string]any{"id": "st-old", "title": "Old", "archived": true},
	}, out["statuses"])

	out, err = r.RunAction(context.Background(), actor, run, "attio/status.create@1", map[string]any{
		"target": "objects", "identifier": "deals", "attribute": "stage", "title": "Meeting booked",
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"id": "st-meeting-booked", "title": "Meeting booked", "archived": false}, out)

	out, err = r.RunAction(context.Background(), actor, run, "attio/workspace_member.list@1", map[string]any{})
	require.NoError(t, err)
	assert.Equal(t, []any{map[string]any{"id": "wm-1", "email": "jared@reliantlabs.io", "access_level": "admin"}}, out["members"])

	assert.Equal(t, []string{
		"GET /v2/objects/deals/attributes/stage/statuses?show_archived=true",
		"POST /v2/objects/deals/attributes/stage/statuses",
		"GET /v2/workspace_members",
	}, fake.reqs)
	assert.JSONEq(t, `{"data":{"title":"Meeting booked"}}`, fake.bodies[1])
	for _, a := range fake.auth {
		assert.Equal(t, "Bearer "+attioKey, a, "the run owner's key, as Attio's bearer token")
	}
	require.Len(t, c.reqs, 3)
	assert.Equal(t, "run-1", c.reqs[0].RunID, "the credential is resolved for the run")
	assert.True(t, c.reqs[1].Mutates, "creating a status is a write")
	assert.False(t, c.reqs[0].Mutates)
}

func TestRunAction_Refusals(t *testing.T) {
	t.Run("a duplicate title is the CRM's refusal, in the manifest's words, never the key", func(t *testing.T) {
		fake := &fakeAttio{statuses: []map[string]any{{"id": "st-lead", "title": "Lead", "archived": false}}}
		r, _ := newRunner(t, fake, &creds{})
		_, err := r.RunAction(context.Background(), actor, run, "attio/status.create@1", map[string]any{
			"target": "objects", "identifier": "deals", "attribute": "stage", "title": "lead",
		})
		require.ErrorIs(t, err, gtm.ErrCRMRefused)
		var refusal *gtm.CRMRefusalError
		require.ErrorAs(t, err, &refusal)
		assert.Contains(t, refusal.CallerDetail(), "already has that")
		assert.NotContains(t, refusal.CallerDetail(), attioKey)
	})
	t.Run("a run that is not the actor's calls nothing", func(t *testing.T) {
		fake := &fakeAttio{}
		r, _ := newRunner(t, fake, &creds{})
		other := gtm.Actor{UserID: "u-2", OrgID: "org-1"}
		_, err := r.RunAction(context.Background(), other, run, "attio/status.list@1", attr)
		require.ErrorIs(t, err, gtm.ErrCRMNotRunOwner)
		assert.Empty(t, fake.reqs)
	})
	t.Run("no saved connection", func(t *testing.T) {
		fake := &fakeAttio{}
		r, _ := newRunner(t, fake, &creds{err: &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Message: "no attio connection"}})
		_, err := r.RunAction(context.Background(), actor, run, "attio/status.list@1", attr)
		require.ErrorIs(t, err, gtm.ErrCRMNotConnected)
		assert.Empty(t, fake.reqs)
	})
	t.Run("a slug cannot add a path segment", func(t *testing.T) {
		fake := &fakeAttio{}
		r, _ := newRunner(t, fake, &creds{})
		_, err := r.RunAction(context.Background(), actor, run, "attio/status.list@1", map[string]any{"target": "objects", "identifier": "deals/../../workspace_members", "attribute": "stage"})
		require.Error(t, err)
		assert.Empty(t, fake.reqs)
	})
	t.Run("no run", func(t *testing.T) {
		r, _ := newRunner(t, &fakeAttio{}, &creds{})
		_, err := r.RunAction(context.Background(), actor, gtm.EmailRun{}, "attio/status.list@1", attr)
		require.Error(t, err)
	})
}

func TestNew_RequiresItsDeps(t *testing.T) {
	_, err := crmactions.New(crmactions.Deps{Runner: httpaction.NewRunner(netguardtest.Guard()), Credentials: &creds{}, Runs: nil})
	require.Error(t, err, "run records are required")
}
