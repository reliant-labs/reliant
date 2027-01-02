// Copyright (c) 2025 Reliant Labs
package trigger

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/ghaccess"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
	"github.com/reliant-labs/reliant/internal/store"
)

// fakeAccess stands in for the GitHub access refresher: it records whose
// access was refreshed and answers with a configured error.
type fakeAccess struct {
	mu        sync.Mutex
	refreshed []string
	err       error
	permanent bool
}

func (f *fakeAccess) Refresh(_ context.Context, userID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refreshed = append(f.refreshed, userID)
	return f.err
}

func (f *fakeAccess) IsPermanent(error) bool { return f.permanent }

func (f *fakeAccess) users() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.refreshed...)
}

func setupAccessTriggerTest(t *testing.T) (*triggerTestEnv, *fakeAccess) {
	t.Helper()
	env, _ := setupInboundTriggerTest(t)
	access := &fakeAccess{}
	env.configure(t, func(d *Deps) {
		d.Integrations = &configv1.IntegrationsConfig{PublicUrl: "https://api.example.com/"}
		d.Sealer = fakeSealer{}
		d.Catalog = fakeCatalog{"test": true, "gh": true}
		d.Intake = &fakeIntake{}
		d.Access = map[string]IntegrationAccess{"gh": access}
	})
	return env, access
}

func ghDefinition(env *triggerTestEnv, mutate func(*reliantv1.TriggerDefinition)) *reliantv1.TriggerDefinition {
	return env.definition(func(d *reliantv1.TriggerDefinition) {
		d.Name = "on issue " + uuid.NewString()[:6]
		d.Source = &reliantv1.TriggerDefinition_Integration{Integration: &reliantv1.IntegrationSource{
			Integration: "gh", Events: []string{"issues.opened"}, Match: map[string]string{"repository": "acme/app"},
		}}
		if mutate != nil {
			mutate(d)
		}
	})
}

// An access-gated integration (GitHub, hosted) has no connection row: its
// token lives at control-plane. Creating a trigger needs no connection, and
// refreshes the owner's access so the first event routes.
func TestAccessGatedTriggerNeedsNoConnectionAndRefreshesAccess(t *testing.T) {
	t.Parallel()

	env, access := setupAccessTriggerTest(t)
	created := env.create(t, ghDefinition(env, nil))
	assert.Empty(t, created.GetConnectionId(), "delegated: no connection row")
	assert.Equal(t, []string{env.userID}, access.users(), "the OWNER's access, refreshed at activation")

	stored, err := store.GetTrigger(context.Background(), env.repo.ORM(), created.GetId())
	require.NoError(t, err)
	assert.Nil(t, stored.ConnectionID)
}

// With a saved connection the trigger still binds it (self-hosted), and an
// explicitly named one must be the caller's.
func TestAccessGatedTriggerBindsASavedConnectionWhenThereIsOne(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	env, _ := setupAccessTriggerTest(t)
	mine := env.createConnection(t, env.userID, "gh", "11", core.ConnectionStatusActive)
	created := env.create(t, ghDefinition(env, nil))
	assert.Equal(t, mine.ID, created.GetConnectionId())

	theirs := env.createConnection(t, uuid.NewString(), "gh", "22", core.ConnectionStatusActive)
	_, err := env.svc.CreateTrigger(env.ctx, connect.NewRequest(&reliantv1.CreateTriggerRequest{
		Trigger: ghDefinition(env, func(d *reliantv1.TriggerDefinition) { d.ConnectionId = &theirs.ID }),
	}))
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
}

// A permanent refresh failure (GitHub not connected, or a token that cannot
// list installations) refuses the write with the reason; nothing is stored.
// A transient one is Unavailable.
func TestAccessGatedTriggerRefusesWhenAccessCannotBeRead(t *testing.T) {
	t.Parallel()

	env, access := setupAccessTriggerTest(t)
	access.err, access.permanent = fmt.Errorf("GitHub is not connected: connect GitHub in Settings"), true
	_, err := env.svc.CreateTrigger(env.ctx, connect.NewRequest(&reliantv1.CreateTriggerRequest{Trigger: ghDefinition(env, nil)}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	assert.Contains(t, err.Error(), "connect GitHub")

	access.err, access.permanent = errors.New("control-plane unreachable"), false
	_, err = env.svc.CreateTrigger(env.ctx, connect.NewRequest(&reliantv1.CreateTriggerRequest{Trigger: ghDefinition(env, nil)}))
	assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err))

	list, err := env.svc.ListTriggers(env.ctx, connect.NewRequest(&reliantv1.ListTriggersRequest{}))
	require.NoError(t, err)
	assert.Empty(t, list.Msg.GetTriggers(), "a refused write stores nothing")
}

// Re-enabling and editing refresh too: either can be the first activation
// after access changed.
func TestAccessGatedTriggerRefreshesOnUpdateAndEnable(t *testing.T) {
	t.Parallel()

	env, access := setupAccessTriggerTest(t)
	created := env.create(t, ghDefinition(env, nil))
	_, err := env.svc.SetTriggerEnabled(env.ctx, connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: created.GetId(), Enabled: false}))
	require.NoError(t, err)
	_, err = env.svc.SetTriggerEnabled(env.ctx, connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: created.GetId(), Enabled: true}))
	require.NoError(t, err)
	_, err = env.svc.UpdateTrigger(env.ctx, connect.NewRequest(&reliantv1.UpdateTriggerRequest{
		Id: created.GetId(), Trigger: ghDefinition(env, nil),
	}))
	require.NoError(t, err)
	assert.Equal(t, []string{env.userID, env.userID, env.userID}, access.users(),
		"create, enable and update refresh; disabling does not")

	access.err, access.permanent = errors.New("not connected"), true
	_, err = env.svc.SetTriggerEnabled(env.ctx, connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: created.GetId(), Enabled: true}))
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
}

type staticToken struct{}

func (staticToken) Token(context.Context, string) (string, error) { return "token", nil }

type snapshotTxProbe struct{ inTx []bool }

func (p *snapshotTxProbe) ReplaceIntegrationAccess(ctx context.Context, _, _, _ string, _ time.Time, _ []core.IntegrationAccessGrant) error {
	p.inTx = append(p.inTx, orm.InTx(ctx))
	return nil
}

func (*snapshotTxProbe) PruneIntegrationAccess(context.Context, time.Time) (int64, error) {
	return 0, nil
}

// The access snapshot never joins a caller's transaction: concurrent
// refreshes of one owner would abort each other on its rows.
func TestAccessSnapshotCommitsOnItsOwn(t *testing.T) {
	t.Parallel()
	repo := db.NewTestRepo(t)
	server := netguardtest.NewServer(t, http.HandlerFunc(answerGitHub))
	grants := &snapshotTxProbe{}
	refresher := ghaccess.New(grants, nil, staticToken{}, ghaccess.Options{APIBaseURL: server.URL, HTTPClient: server.Client()})
	require.NoError(t, repo.ORM().RunTx(context.Background(), orm.Serializable, func(ctx context.Context) error {
		return refresher.Refresh(ctx, "owner")
	}))
	assert.Equal(t, []bool{false}, grants.inTx)
}

type refresherAccess struct{ *ghaccess.Refresher }

func (refresherAccess) IsPermanent(err error) bool { return ghaccess.IsPermanent(err) }

// Integrations that are not access-gated keep requiring a connection.
func TestNonAccessGatedIntegrationStillRequiresAConnection(t *testing.T) {
	t.Parallel()

	env, access := setupAccessTriggerTest(t)
	_, err := env.svc.CreateTrigger(env.ctx, connect.NewRequest(&reliantv1.CreateTriggerRequest{
		Trigger: env.definition(func(d *reliantv1.TriggerDefinition) {
			d.Source = &reliantv1.TriggerDefinition_Integration{Integration: &reliantv1.IntegrationSource{
				Integration: "test", Events: []string{"thing.created"},
			}}
		}),
	}))
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	assert.Empty(t, access.users())
}

// scopedCatalog is a catalog whose "lin" integration routes access-gated
// events only through the trigger's own connection (Linear's rule).
type scopedCatalog struct{ fakeCatalog }

func (scopedCatalog) TriggerConnectionRequired(integration string) bool { return integration == "lin" }

// nounAccess is an access refresher that names what its access covers.
type nounAccess struct {
	*fakeAccess
	noun string
}

func (n nounAccess) AccessNoun() string { return n.noun }

func setupScopedAccessTriggerTest(t *testing.T) (*triggerTestEnv, *fakeAccess, *fakeAccess) {
	t.Helper()
	env, _ := setupInboundTriggerTest(t)
	gh, lin := &fakeAccess{}, &fakeAccess{}
	env.configure(t, func(d *Deps) {
		d.Integrations = &configv1.IntegrationsConfig{PublicUrl: "https://api.example.com/"}
		d.Sealer = fakeSealer{}
		d.Catalog = scopedCatalog{fakeCatalog{"gh": true, "lin": true}}
		d.Intake = &fakeIntake{}
		d.Access = map[string]IntegrationAccess{"gh": nounAccess{gh, "repositories"}, "lin": nounAccess{lin, "teams"}}
	})
	return env, gh, lin
}

func linDefinition(env *triggerTestEnv, mutate func(*reliantv1.TriggerDefinition)) *reliantv1.TriggerDefinition {
	return env.definition(func(d *reliantv1.TriggerDefinition) {
		d.Name = "on linear issue " + uuid.NewString()[:6]
		d.Source = &reliantv1.TriggerDefinition_Integration{Integration: &reliantv1.IntegrationSource{
			Integration: "lin", Events: []string{"issue.created"},
		}}
		if mutate != nil {
			mutate(d)
		}
	})
}

// An integration whose access-gated events also need the trigger's own
// connection (Linear) cannot be activated without one: it would never fire.
// GitHub, in the same deployment, still needs none.
func TestConnectionScopedTriggerNeedsAConnection(t *testing.T) {
	t.Parallel()

	env, gh, lin := setupScopedAccessTriggerTest(t)
	_, err := env.svc.CreateTrigger(env.ctx, connect.NewRequest(&reliantv1.CreateTriggerRequest{Trigger: linDefinition(env, nil)}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	assert.Contains(t, err.Error(), "connect lin first")
	assert.Empty(t, lin.users(), "refused before any access is read")

	created := env.create(t, ghDefinition(env, nil))
	assert.Empty(t, created.GetConnectionId(), "GitHub: no connection row, as before")
	assert.Equal(t, []string{env.userID}, gh.users())

	list, err := env.svc.ListTriggers(env.ctx, connect.NewRequest(&reliantv1.ListTriggersRequest{}))
	require.NoError(t, err)
	assert.Len(t, list.Msg.GetTriggers(), 1, "only the GitHub trigger was stored")
}

// With a connection it binds it and refreshes the owner's access; a
// permanent refresh failure names the integration's own resources, never
// "repositories".
func TestConnectionScopedTriggerBindsItsConnection(t *testing.T) {
	t.Parallel()

	env, _, lin := setupScopedAccessTriggerTest(t)
	mine := env.createConnection(t, env.userID, "lin", "workspace-a", core.ConnectionStatusActive)
	created := env.create(t, linDefinition(env, nil))
	assert.Equal(t, mine.ID, created.GetConnectionId())
	assert.Equal(t, []string{env.userID}, lin.users())

	lin.err, lin.permanent = errors.New("Linear needs to be reconnected"), true
	_, err := env.svc.CreateTrigger(env.ctx, connect.NewRequest(&reliantv1.CreateTriggerRequest{Trigger: linDefinition(env, nil)}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	assert.Contains(t, err.Error(), "access to your lin teams")
	assert.NotContains(t, err.Error(), "repositories")
}
