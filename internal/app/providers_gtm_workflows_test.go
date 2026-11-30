// Copyright (c) 2026 Reliant Labs
package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// gtmOrgMembers is an authz.Membership: each user is a member of the orgs
// listed for them.
type gtmOrgMembers map[string][]string

func (m gtmOrgMembers) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	for _, o := range m[userID] {
		if o == orgID {
			return true, true, nil
		}
	}
	return false, true, nil
}

// The linked-workflow adapters over a migrated Postgres.
func TestGtmWorkflowAdapters(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	const owner, mate = storetest.SeedUserID, "gtm-mate"
	org := gtmTestOrg
	other := "11111111-2222-3333-4444-555555555555"

	draft := func(id, slug string, orgID *string) {
		t.Helper()
		require.NoError(t, store.InsertWorkflowDraft(ctx, env.ORM, &core.WorkflowDraft{
			ID: id, UserID: owner, OrgID: orgID, Name: slug, Slug: slug, Definition: "name: " + slug,
			Status: core.WorkflowDraftStatusComplete, CreatedAt: now, UpdatedAt: now,
		}))
	}
	draft("wf-orgless", "orgless", nil)
	draft("wf-private", "private", &org)
	draft("wf-shared", "shared", &org)
	_, err := env.SQL.Exec(`UPDATE workflow_drafts SET visibility = 'org', shared_at = now() WHERE id = 'wf-shared'`)
	require.NoError(t, err)

	t.Run("gtmWorkflowCatalog.Get: the owner reads all; a teammate only a shared one", func(t *testing.T) {
		members := gtmOrgMembers{owner: {org}, mate: {org}}
		person := func(userID string) context.Context {
			return auth.WithCredential(authz.WithMembership(auth.WithUser(ctx, userID, "user", ""), members), auth.CredentialSession)
		}
		cat := gtmWorkflowCatalog{db: env.ORM}
		for _, id := range []string{"wf-orgless", "wf-private", "wf-shared"} {
			info, err := cat.Get(person(owner), owner, id)
			require.NoError(t, err, id)
			assert.Equal(t, owner, info.OwnerID, id)
		}
		for _, id := range []string{"wf-orgless", "wf-private", "wf-missing"} {
			_, err := cat.Get(person(mate), mate, id)
			require.ErrorIs(t, err, gtmsvc.ErrNotFound, "%s is not a teammate's to read", id)
		}
		info, err := cat.Get(person(mate), mate, "wf-shared")
		require.NoError(t, err, "a viewer reads a workflow shared with the org")
		assert.Equal(t, org, info.OrgID)
	})

	t.Run("gtmTriggerStatus.ForWorkflows: another org's trigger is ignored", func(t *testing.T) {
		config, err := json.Marshal(core.ScheduleConfig{Cron: []string{"0 9 * * 1"}, Timezone: "UTC", Overlap: core.ScheduleOverlapSkip})
		require.NoError(t, err)
		trigger := func(id, orgID string, enabled bool) {
			t.Helper()
			require.NoError(t, store.InsertTrigger(ctx, env.ORM, &core.Trigger{
				ID: id, UserID: owner, ProjectID: storetest.SeedProjectID, OrgID: &orgID, Name: id,
				Kind: core.TriggerKindSchedule, Enabled: enabled, Workflow: "private", Message: "go",
				NoMachine: true, Config: config, ActingIdentity: core.ActingIdentityOwner, CreatedAt: now, UpdatedAt: now,
			}))
		}
		trigger("trg-in-org", org, false)
		trigger("trg-other-org", other, true)
		acts, err := gtmTriggerStatus{db: env.ORM}.ForWorkflows(ctx, org, []string{"wf-private", "wf-shared"})
		require.NoError(t, err)
		require.Contains(t, acts, "wf-private")
		assert.Equal(t, 1, acts["wf-private"].Activations, "only the org's own activation counts")
		assert.False(t, acts["wf-private"].Enabled, "the other org's enabled trigger is not this org's")
		assert.NotContains(t, acts, "wf-shared")
	})
}
