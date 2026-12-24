// Copyright (c) 2025 Reliant Labs
package connectiongrants_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/reliant/internal/approvalwrite"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/connectiongrants"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

// roles is org -> user -> role. A user absent from an org is no member of it.
type roles map[string]map[string]string

func (r roles) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	_, ok := r[orgID][userID]
	return ok, true, nil
}

func (r roles) RoleFresh(_ context.Context, userID, orgID string) (string, bool, error) {
	return r[orgID][userID], true, nil
}

// outage is a membership that cannot answer.
type outage struct{}

func (outage) IsMember(context.Context, string, string) (bool, bool, error) {
	return false, false, fmt.Errorf("control plane unreachable")
}
func (outage) RoleFresh(context.Context, string, string) (string, bool, error) {
	return "", false, fmt.Errorf("control plane unreachable")
}

const (
	orgA = "org-a"
	orgB = "org-b"
)

// fixture is one database with the grants service over it, an organization
// whose admin is ada and member is mel, and another organization.
type fixture struct {
	t    *testing.T
	repo *db.TestDB
	svc  *connectiongrants.Service
	m    roles
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	repo := db.NewTestRepo(t)
	orm := repo.ORM()
	svc, err := connectiongrants.New(connectiongrants.Deps{
		Connections: store.NewConnectionExtStore(orm), Grants: store.NewConnectionGrantExtStore(orm),
		Requests: store.NewConnectionGrantRequestExtStore(orm), Drafts: store.NewWorkflowDraftExtStore(orm),
		Projects: store.NewProjectExtStore(orm), Runs: store.NewWorkflowExtStore(orm), Chats: store.NewChatsWithActivityExtStore(orm),
		Source: catalogpintest.Repo(t, repo), Pins: catalogpintest.Repo(t, repo), Tx: repo, Cards: rowreads.WithRepo(repo), ApprovalWrites: approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)), Approvals: store.NewApprovalExtStore(orm),
		Logger: testkit.DiscardLogger(),
	})
	require.NoError(t, err)
	return &fixture{t: t, repo: repo, svc: svc, m: roles{
		orgA: {"ada": "admin", "olga": "owner", "mel": "member", "wes": "member"},
		orgB: {"bob": "admin", "ada": "member"},
	}}
}

// as is ctx acting as user through a credential.
func (f *fixture) as(user string, c auth.Credential) context.Context {
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, user)
	return auth.WithCredential(authz.WithMembership(ctx, f.m), c)
}

func (f *fixture) person(user string) context.Context { return f.as(user, auth.CredentialSession) }

func (f *fixture) access(user string) connectiongrants.Access {
	return connectiongrants.Access{Caller: user}
}

// connection inserts a live grants-mode API-key connection owned by org (or by
// owner, personally, when org is empty).
func (f *fixture) connection(org, owner, name string) *core.Connection {
	f.t.Helper()
	c := &core.Connection{
		ID: uuid.NewString(), OwnerKind: core.ConnectionOwnerUser, UserID: owner, IntegrationID: "http",
		AuthKind: core.ConnectionAuthAPIKey, Name: name, Status: core.ConnectionStatusActive,
		AllowedHosts: []string{"api.example.com"}, AccessMode: core.ConnectionAccessGrants,
	}
	if org != "" {
		c.OwnerKind, c.OrgID = core.ConnectionOwnerOrg, &org
	}
	require.NoError(f.t, store.InsertUserConnection(context.Background(), f.repo.ORM(), c, nil,
		core.ConnectionEvent{UserID: owner, Kind: core.ConnectionEventCreated, Actor: "user:" + owner}))
	return c
}

// draft saves an account workflow of owner in org (shared with it when shared).
func (f *fixture) draft(owner, org, slug, yaml string, shared bool) *core.WorkflowDraft {
	f.t.Helper()
	d := &core.WorkflowDraft{
		ID: uuid.NewString(), UserID: owner, Name: slug, Slug: slug, Definition: yaml,
		Status: core.WorkflowDraftStatusComplete,
	}
	if org != "" {
		d.OrgID = &org
	}
	require.NoError(f.t, workflowdraftstest.New(f.t, f.repo).CreateWorkflowDraft(context.Background(), d))
	if shared {
		_, err := f.repo.ORM().Bun().ExecContext(context.Background(),
			`UPDATE workflow_drafts SET visibility = 'org', shared_at = now() WHERE id = ?`, d.ID)
		require.NoError(f.t, err)
	}
	return d
}

func (f *fixture) editDraft(id, yaml string) {
	f.t.Helper()
	_, err := f.repo.ORM().Bun().ExecContext(context.Background(), `UPDATE workflow_drafts SET definition = ?, version = version + 1 WHERE id = ?`, yaml, id)
	require.NoError(f.t, err)
}

func account(id string) core.GrantPrincipal {
	return core.GrantPrincipal{Kind: core.GrantPrincipalWorkflow, Source: core.WorkflowSourceAccount, WorkflowID: id}
}

// A workflow that sends through connection id, over input defaults and
// literally, and one that does not touch it.
func workflowYAML(name, connection string) string {
	return fmt.Sprintf(`name: %s
description: sends a request
inputs:
  crm_connection:
    type: string
    default: %q
nodes:
  - id: first
    type: action
    uses: http/request@1
    connection: "{{ inputs.crm_connection }}"
    with:
      url: https://api.example.com/v1/items
      method: GET
  - id: second
    type: action
    uses: http/request@1
    connection: %q
    with:
      url: https://api.example.com/v1/other
      method: POST
entry: [first]
edges:
  - from: first
    to: second
`, name, connection, connection)
}

// run makes a chat and a run of it owned by user, and returns their ids.
func (f *fixture) run(user string) (chatID, runID string) {
	f.t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	projectID := uuid.NewString()
	require.NoError(f.t, rowreads.Of(f.repo).CreateProject(ctx, &db.Project{ID: projectID, UserID: user, Name: "p", Path: "/tmp/" + projectID,
		CreatedAt: now, UpdatedAt: now, LastActive: now}))
	chatID, runID = uuid.NewString(), uuid.NewString()
	require.NoError(f.t, rowreads.Of(f.repo).CreateChat(ctx, &db.Chat{ID: chatID, Title: "chat", ProjectID: projectID, UserID: user, CreatedAt: now, UpdatedAt: now}))
	require.NoError(f.t, rowreads.WorkflowsOf(f.repo).CreateWorkflow(ctx, &db.Workflow{ID: runID, ChatID: chatID, WorkflowName: "w", Thread: runID, Status: db.Active(), CreatedAt: now, OwnerUserID: &user}))
	return chatID, runID
}

// project makes a project of owner in org (none when empty) and returns its id.
func (f *fixture) project(owner, org string) string {
	f.t.Helper()
	now := time.Now().UTC()
	pr := &db.Project{ID: uuid.NewString(), UserID: owner, Name: "p", CreatedAt: now, UpdatedAt: now, LastActive: now}
	pr.Path = "/tmp/" + pr.ID
	if org != "" {
		pr.OrgID = &org
	}
	require.NoError(f.t, rowreads.Of(f.repo).CreateProject(context.Background(), pr))
	return pr.ID
}
