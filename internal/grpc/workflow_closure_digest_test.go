package grpc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/workflow/closuredigest"
	"github.com/reliant-labs/reliant/internal/workflow/workflowsource"
)

func workflowYAML(name string, refs ...string) string {
	var b strings.Builder
	b.WriteString("name: " + name + "\nentry: [s]\nnodes:\n  - id: s\n    type: compact\n")
	for i, ref := range refs {
		b.WriteString("  - id: r" + string(rune('0'+i)) + "\n    type: workflow\n    ref: \"" + ref + "\"\n")
	}
	return b.String()
}

// digestStore is a one-user catalog: saved workflows, one project's synced
// files, and the pin they are read back by.
type digestStore struct {
	drafts   map[string]*db.WorkflowDraft
	projects map[string]*db.Project
	files    []config.StoredWorkflow
	pinErr   error
	pinned   *db.PinnedCatalog
	pins     int
}

func (s *digestStore) GetWorkflowDraft(_ context.Context, id string) (*db.WorkflowDraft, error) {
	return s.drafts[id], nil
}
func (s *digestStore) GetProject(_ context.Context, id string) (*db.Project, error) {
	return s.projects[id], nil
}
func (s *digestStore) GetUsableWorkflowBySlug(_ context.Context, userID, slug string) (*db.WorkflowDraft, error) {
	return s.GetWorkflowDraftBySlug(context.Background(), userID, slug)
}
func (s *digestStore) GetWorkflowDraftBySlug(_ context.Context, userID, slug string) (*db.WorkflowDraft, error) {
	for _, d := range s.drafts {
		if d.UserID == userID && d.Slug == slug {
			return d, nil
		}
	}
	return nil, nil
}
func (s *digestStore) GetProjectWorkflowsJSON(context.Context, string) (*string, error) {
	raw, _ := json.Marshal(s.files)
	out := string(raw)
	return &out, nil
}
func (s *digestStore) PinProjectCatalog(context.Context, db.CatalogPinScope) (string, error) {
	s.pins++
	if s.pinErr != nil {
		return "", s.pinErr
	}
	user := map[string]db.PinnedUserWorkflow{}
	for _, d := range s.drafts {
		user[d.Slug] = db.PinnedUserWorkflow{Definition: d.Definition}
	}
	raw, _ := json.Marshal(s.files)
	files := string(raw)
	s.pinned = &db.PinnedCatalog{Workflows: &files, UserWorkflows: user}
	return "pin-1", nil
}
func (s *digestStore) GetPinnedProjectCatalog(_ context.Context, pin string) (*db.PinnedCatalog, bool, error) {
	return s.pinned, s.pinned != nil && pin == "pin-1", nil
}

func newDigestStore() *digestStore {
	return &digestStore{
		drafts: map[string]*db.WorkflowDraft{
			"d-mine":    {ID: "d-mine", UserID: "alice", Slug: "trader-bot", Name: "Trader Bot", Definition: workflowYAML("trader-bot", "project://helper"), Status: db.WorkflowDraftStatusComplete},
			"d-theirs":  {ID: "d-theirs", UserID: "bob", Slug: "bobs", Definition: workflowYAML("bobs"), Status: db.WorkflowDraftStatusComplete},
			"d-dynamic": {ID: "d-dynamic", UserID: "alice", Slug: "dynamic", Definition: workflowYAML("dynamic", "{{ inputs.child }}"), Status: db.WorkflowDraftStatusComplete},
		},
		projects: map[string]*db.Project{"p1": {ID: "p1", UserID: "alice"}, "p-other": {ID: "p-other", UserID: "bob"}},
		files: []config.StoredWorkflow{
			{Slug: "helper", Name: "helper", RelativePath: ".reliant/workflows/helper.yaml", YAMLContent: workflowYAML("helper")},
			{Slug: "shipper", Name: "shipper", RelativePath: ".reliant/workflows/shipper.yaml", YAMLContent: workflowYAML("shipper", "project://helper")},
		},
	}
}

// everyone is a live member of every org, so only a credential's own binding
// can refuse an org's workflow.
type everyone struct{}

func (everyone) IsMember(context.Context, string, string) (bool, bool, error) { return true, true, nil }

// askDigestAs asks through a credential: bound is the org it is bound to ("" for
// none), as the interceptor binds it to the context it returns.
func askDigestAs(t *testing.T, store ClosureDigestStore, user, bound, body string) (int, closureDigestResponse) {
	t.Helper()
	h := NewWorkflowClosureDigestHandler(store, func(r *http.Request) (context.Context, string, error) {
		if r.Header.Get("Authorization") == "" {
			return nil, "", errors.New("no credential")
		}
		ctx := authz.WithMembership(r.Context(), everyone{})
		ctx = authz.WithCredentialKind(ctx, authz.CredentialKindPerson)
		return authz.WithCredentialOrg(ctx, bound), user, nil
	})
	req := httptest.NewRequest(http.MethodPost, WorkflowClosureDigestPath, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer x")
	// The request's own context carries the same org membership and person
	// credential kind, but not the credential's org binding: only the context
	// the authenticator returns has that, so a handler that reads the request's
	// reaches every org the user belongs to, and the cross-org refusals below
	// rest on the binding alone.
	reqCtx := authz.WithCredentialKind(authz.WithMembership(req.Context(), everyone{}), authz.CredentialKindPerson)
	req = req.WithContext(reqCtx)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var out closureDigestResponse
	if w.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	}
	return w.Code, out
}

func askDigest(t *testing.T, store ClosureDigestStore, user string, body string) (int, closureDigestResponse) {
	t.Helper()
	return askDigestAs(t, store, user, "", body)
}

// The digest a caller is told is the one a run's root load would record for
// the same workflow: the same closuredigest over the same pinned catalog.
func TestClosureDigestEndpointAgreesWithTheDigestARunRecords(t *testing.T) {
	store := newDigestStore()

	code, got := askDigest(t, store, "alice", `{"source":"account","workflow_id":"d-mine","project_id":"p1"}`)
	require.Equal(t, http.StatusOK, code)
	require.True(t, strings.HasPrefix(got.DefinitionDigest, closuredigest.Prefix), "%+v", got)

	opts := workflowsource.Options{UserID: "alice", ProjectID: "p1", CatalogPin: "pin-1"}
	root, err := workflowsource.Resolve(context.Background(), store, opts, "trader-bot")
	require.NoError(t, err)
	want, reason, err := closuredigest.Compute(context.Background(), root, closuredigest.StoreSource(store, opts))
	require.NoError(t, err)
	require.Empty(t, reason)
	assert.Equal(t, want, got.DefinitionDigest)

	// A project workflow, by the file it lives in.
	code, got = askDigest(t, store, "alice", `{"source":"project","project_id":"p1","path":".reliant/workflows/shipper.yaml"}`)
	require.Equal(t, http.StatusOK, code)
	require.True(t, strings.HasPrefix(got.DefinitionDigest, closuredigest.Prefix), "%+v", got)
	opts.ProjectFirst = true
	projectRoot, err := workflowsource.Resolve(context.Background(), store, opts, "project://shipper")
	require.NoError(t, err)
	want, _, err = closuredigest.Compute(context.Background(), projectRoot, closuredigest.StoreSource(store, opts))
	require.NoError(t, err)
	assert.Equal(t, want, got.DefinitionDigest)

	// An edit to a child the workflow runs changes the digest.
	before := got.DefinitionDigest
	store.files[0].YAMLContent += "# edited\n"
	_, got = askDigest(t, store, "alice", `{"source":"project","project_id":"p1","path":".reliant/workflows/shipper.yaml"}`)
	assert.NotEqual(t, before, got.DefinitionDigest)
}

// A workflow that runs a sub-workflow chosen at run time has no digest, and
// the answer says why: the caller then cannot pin it.
func TestClosureDigestEndpointSaysWhyThereIsNoDigest(t *testing.T) {
	code, got := askDigest(t, newDigestStore(), "alice", `{"source":"account","workflow_id":"d-dynamic","project_id":"p1"}`)
	require.Equal(t, http.StatusOK, code)
	assert.Empty(t, got.DefinitionDigest)
	assert.Equal(t, closuredigest.ReasonDynamicRef, got.DigestUnavailableReason)
}

// A project file and an account workflow of one name are two definitions, each
// asked about by what names it: the project file by its path (a run resolves
// project-first for an automation, so the file is the root), the account
// workflow by its id.
func TestClosureDigestEndpointKeepsAProjectFileAndAnAccountWorkflowApart(t *testing.T) {
	store := newDigestStore()
	store.files = append(store.files, config.StoredWorkflow{Slug: "trader-bot", Name: "trader-bot", RelativePath: ".reliant/workflows/trader-bot.yaml", YAMLContent: workflowYAML("trader-bot")})

	code, project := askDigest(t, store, "alice", `{"source":"project","project_id":"p1","path":".reliant/workflows/trader-bot.yaml"}`)
	require.Equal(t, http.StatusOK, code)
	require.NotEmpty(t, project.DefinitionDigest)

	code, account := askDigest(t, store, "alice", `{"source":"account","workflow_id":"d-mine","project_id":"p1"}`)
	require.Equal(t, http.StatusOK, code)
	require.NotEmpty(t, account.DefinitionDigest)
	assert.NotEqual(t, project.DefinitionDigest, account.DefinitionDigest)
}

// Whoever cannot read the workflow or the project learns nothing: not even
// that it exists. Malformed asks are refused; no credential is 401.
func TestClosureDigestEndpointAnswersOnlyForWhatTheCallerMayRead(t *testing.T) {
	store := newDigestStore()
	for name, tc := range map[string]struct {
		user, body string
		want       int
	}{
		"another user's saved workflow":            {"alice", `{"source":"account","workflow_id":"d-theirs"}`, http.StatusNotFound},
		"an unknown saved workflow":                {"alice", `{"source":"account","workflow_id":"nope"}`, http.StatusNotFound},
		"another user's project":                   {"alice", `{"source":"project","project_id":"p-other","path":".reliant/workflows/helper.yaml"}`, http.StatusNotFound},
		"an account workflow in a foreign project": {"alice", `{"source":"account","workflow_id":"d-mine","project_id":"p-other"}`, http.StatusNotFound},
		"a file the project does not have":         {"alice", `{"source":"project","project_id":"p1","path":".reliant/workflows/none.yaml"}`, http.StatusNotFound},
		"an unknown source":                        {"alice", `{"source":"builtin","workflow_id":"x"}`, http.StatusBadRequest},
		"a parent step":                            {"alice", `{"source":"project","project_id":"p1","path":"../x/.reliant/workflows/a.yaml"}`, http.StatusBadRequest},
		"a rooted path":                            {"alice", `{"source":"project","project_id":"p1","path":"/.reliant/workflows/helper.yaml"}`, http.StatusBadRequest},
		"a backslash":                              {"alice", `{"source":"project","project_id":"p1","path":".reliant\\workflows\\helper.yaml"}`, http.StatusBadRequest},
		"a project ask with an id":                 {"alice", `{"source":"project","project_id":"p1","path":".reliant/workflows/helper.yaml","workflow_id":"d-mine"}`, http.StatusBadRequest},
		"an account ask with a path":               {"alice", `{"source":"account","workflow_id":"d-mine","path":"x"}`, http.StatusBadRequest},
		"a project ask with no project":            {"alice", `{"source":"project","path":".reliant/workflows/helper.yaml"}`, http.StatusBadRequest},
		"an unknown field":                         {"alice", `{"source":"account","workflow_id":"d-mine","owner":"bob"}`, http.StatusBadRequest},
		"trailing data":                            {"alice", `{"source":"account","workflow_id":"d-mine"} {}`, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			code, _ := askDigest(t, store, tc.user, tc.body)
			assert.Equal(t, tc.want, code)
		})
	}

	h := NewWorkflowClosureDigestHandler(store, func(*http.Request) (context.Context, string, error) { return nil, "", errors.New("no") })
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, WorkflowClosureDigestPath, strings.NewReader(`{}`)))
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, WorkflowClosureDigestPath, nil))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	w = httptest.NewRecorder()
	NewWorkflowClosureDigestHandler(nil, nil).ServeHTTP(w, httptest.NewRequest(http.MethodPost, WorkflowClosureDigestPath, strings.NewReader(`{}`)))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code, "closed when it has no store")
}

// A store that cannot be read is a retryable 503, never an answer about the
// workflow.
func TestClosureDigestEndpointFailsClosedWhenTheStoreIsDown(t *testing.T) {
	store := newDigestStore()
	store.pinErr = errors.New("db down: password=hunter2")
	code, _ := askDigest(t, store, "alice", `{"source":"account","workflow_id":"d-mine","project_id":"p1"}`)
	assert.Equal(t, http.StatusServiceUnavailable, code)
}

func inOrg(org string) *string { return &org }

// A credential bound to one org reaches that org's workflows and projects and
// no other's, though its user belongs to both: the answer for the other org is
// the same 404 as for a workflow that does not exist, and nothing is read or
// pinned on its behalf.
func TestClosureDigestEndpointHonoursTheCredentialsOrgBinding(t *testing.T) {
	newStore := func() *digestStore {
		store := newDigestStore()
		store.drafts["d-a"] = &db.WorkflowDraft{ID: "d-a", UserID: "alice", OrgID: inOrg("org-a"), Slug: "in-a", Name: "In A", Definition: workflowYAML("in-a"), Status: db.WorkflowDraftStatusComplete}
		store.drafts["d-b"] = &db.WorkflowDraft{ID: "d-b", UserID: "alice", OrgID: inOrg("org-b"), Slug: "in-b", Name: "In B", Definition: workflowYAML("in-b"), Status: db.WorkflowDraftStatusComplete}
		store.projects["p-a"] = &db.Project{ID: "p-a", UserID: "alice", OrgID: inOrg("org-a")}
		store.projects["p-b"] = &db.Project{ID: "p-b", UserID: "alice", OrgID: inOrg("org-b")}
		return store
	}
	for name, tc := range map[string]struct {
		bound, body string
		want        int
	}{
		"its own org's saved workflow":                    {"org-a", `{"source":"account","workflow_id":"d-a"}`, http.StatusOK},
		"another org's saved workflow":                    {"org-a", `{"source":"account","workflow_id":"d-b"}`, http.StatusNotFound},
		"its own org's workflow in another org's project": {"org-a", `{"source":"account","workflow_id":"d-a","project_id":"p-b"}`, http.StatusNotFound},
		"its own org's project":                           {"org-a", `{"source":"project","project_id":"p-a","path":".reliant/workflows/helper.yaml"}`, http.StatusOK},
		"another org's project":                           {"org-a", `{"source":"project","project_id":"p-b","path":".reliant/workflows/helper.yaml"}`, http.StatusNotFound},
		"another org's saved workflow, no binding":        {"", `{"source":"account","workflow_id":"d-b"}`, http.StatusOK},
		"another org's project, no binding":               {"", `{"source":"project","project_id":"p-b","path":".reliant/workflows/helper.yaml"}`, http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			store := newStore()
			code, got := askDigestAs(t, store, "alice", tc.bound, tc.body)
			assert.Equal(t, tc.want, code)
			if tc.want == http.StatusNotFound {
				assert.Empty(t, got.DefinitionDigest)
				assert.Zero(t, store.pins, "nothing is pinned for a caller who may not read it")
			}
		})
	}
}
