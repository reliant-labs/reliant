// Copyright (c) 2027 Reliant Labs
package trigger

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/credentials/connectionvault"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/ghaccess"
	"github.com/reliant-labs/reliant/internal/integrations/linearaccess"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/vault"
)

// singleUseProvider is a token endpoint whose refresh tokens work once.
type singleUseProvider struct {
	rejectStatus int
	rejectCode   string

	mu        sync.Mutex
	current   string
	presented []string
	answers   []string
}

func (p *singleUseProvider) Do(req *http.Request) (*http.Response, error) {
	raw, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	form, err := url.ParseQuery(string(raw))
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	got := form.Get("refresh_token")
	p.presented = append(p.presented, got)
	status, body := p.rejectStatus, map[string]any{"error": p.rejectCode}
	if got == p.current {
		n := strconv.Itoa(len(p.presented))
		p.current = "refresh-" + n
		status, body = http.StatusOK, map[string]any{"access_token": "access-" + n, "refresh_token": p.current, "expires_in": 28800, "token_type": "bearer"}
	}
	out, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	p.answers = append(p.answers, string(out))
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(out))), Request: req}, nil
}

// hookedWrites runs beforeLock before each attempt of an activation's
// transaction reads anything and, with retryFirst, fails the first write of
// each kind with a serialization failure of the database's own.
type hookedWrites struct {
	TriggerWrites
	repo       *db.TestDB
	beforeLock func(attempt int)
	retryFirst bool
	attempts   int
	written    map[string]int
}

func (w *hookedWrites) LockActivationDependencies(ctx context.Context, user, project string) error {
	w.attempts++
	if w.beforeLock != nil {
		w.beforeLock(w.attempts)
	}
	return w.TriggerWrites.LockActivationDependencies(ctx, user, project)
}

func (w *hookedWrites) conflict(ctx context.Context, kind string) error {
	if w.written == nil {
		w.written = map[string]int{}
	}
	w.written[kind]++
	if !w.retryFirst || w.written[kind] > 1 {
		return nil
	}
	_, err := w.repo.ORM().Bun().NewRaw(`DO $$ BEGIN RAISE EXCEPTION 'conflict' USING ERRCODE = '40001'; END $$`).Exec(ctx)
	return err
}

func (w *hookedWrites) CreateTriggerInOrg(ctx context.Context, t *core.Trigger, reads ...db.OrgRead) error {
	if err := w.conflict(ctx, "create"); err != nil {
		return err
	}
	return w.TriggerWrites.CreateTriggerInOrg(ctx, t, reads...)
}

func (w *hookedWrites) UpdateTriggerInOrg(ctx context.Context, t *core.Trigger, reads ...db.OrgRead) error {
	if err := w.conflict(ctx, "update"); err != nil {
		return err
	}
	return w.TriggerWrites.UpdateTriggerInOrg(ctx, t, reads...)
}

func (w *hookedWrites) EnableTrigger(ctx context.Context, id string, enabled bool) error {
	if err := w.conflict(ctx, "enable"); err != nil {
		return err
	}
	return w.TriggerWrites.EnableTrigger(ctx, id, enabled)
}

func answerGitHub(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/user" {
		_, _ = w.Write([]byte(`{"id":11}`))
		return
	}
	_, _ = w.Write([]byte(`{"installations":[]}`))
}

func answerLinear(w http.ResponseWriter, _ *http.Request) {
	_, _ = w.Write([]byte(`{"data":{"organization":{"id":"org-a"},"teams":{"nodes":[{"id":"t1","key":"ENG","name":"Eng"}],"pageInfo":{"hasNextPage":false}}}}`))
}

type linearRefresherAccess struct{ *linearaccess.Refresher }

func (linearRefresherAccess) IsPermanent(err error) bool { return linearaccess.IsPermanent(err) }

const linearWorkflowYAML = `name: lin
triggers:
  - name: issues
    integration: {integration: linear, events: [issue.created]}
    prompt: "Triage."
entry: [a]
nodes:
  - id: a
    type: approval
    args: {title: ok}
`

// renewableEnv is a person with one signed-in connection whose token the real
// token source and access refresher renew at a singleUseProvider.
type renewableEnv struct {
	*triggerTestEnv
	conn     *core.Connection
	provider *singleUseProvider
	writes   *hookedWrites
	params   tools.ActivationParams
	source   func() *connections.TokenSource
	tokens   *connections.TokenSource
}

func setupRenewable(t *testing.T, integration string) *renewableEnv {
	t.Helper()
	env := setupTriggerTest(t)
	sealer, conns := db.NewTestVault(t, env.repo), db.TestConnections(t, env.repo)
	account := "org-a"
	conn := &core.Connection{
		ID: uuid.NewString(), OwnerKind: core.ConnectionOwnerUser, UserID: env.userID, IntegrationID: integration,
		AuthKind: core.ConnectionAuthOAuth2, Name: "mine", ExternalAccountID: &account, Status: core.ConnectionStatusActive, IsDefault: true,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	var secrets []core.ConnectionSecret
	for field, value := range map[string]string{core.SecretFieldAccessToken: "access-0", core.SecretFieldRefreshToken: "refresh-0"} {
		blob, err := sealer.Seal(env.ctx, vault.UserTenant(env.userID), []byte(value), connections.SecretAAD(conn.ID, field))
		require.NoError(t, err)
		key, err := vault.KeyIDOf(blob)
		require.NoError(t, err)
		secrets = append(secrets, core.ConnectionSecret{ConnectionID: conn.ID, Field: field, VaultKeyID: key, Ciphertext: blob})
	}
	require.NoError(t, conns.CreateConnection(env.ctx, conn, secrets, core.ConnectionEvent{ConnectionID: conn.ID, UserID: env.userID, Kind: core.ConnectionEventCreated, Actor: "user:" + env.userID}))

	prefix := "RELIANT_OAUTH_" + strings.ToUpper(integration)
	providers, err := connections.ProvidersFromCatalog(catalog.MustBuiltin().Manifests(), connections.OAuthClientsFromEnv(func(k string) string {
		return map[string]string{prefix + "_CLIENT_ID": "id", prefix + "_CLIENT_SECRET": "secret"}[k]
	}))
	require.NoError(t, err)
	owner := "owner"
	e := &renewableEnv{
		triggerTestEnv: env, conn: conn, writes: &hookedWrites{TriggerWrites: env.deps.TriggerWrites, repo: env.repo},
		params: tools.ActivationParams{ActingIdentity: &owner, Name: "issues", Workflow: "wf", WorkflowTrigger: "issues", ProjectID: env.projectID, MachineID: &env.daemonID},
	}
	e.source = func() *connections.TokenSource {
		return connections.NewTokenSource(conns, sealer, providers, e.provider)
	}
	grants := store.NewIntegrationEventAccessExtStore(env.repo.ORM())
	var access IntegrationAccess
	switch integration {
	case "github":
		// GitHub's refusal comes as a 200.
		e.provider = &singleUseProvider{current: "refresh-0", rejectStatus: http.StatusOK, rejectCode: "bad_refresh_token"}
		e.tokens = e.source()
		api := netguardtest.NewServer(t, http.HandlerFunc(answerGitHub))
		access = refresherAccess{ghaccess.New(grants, nil, ghaccess.NewSavedTokens(conns, e.tokens), ghaccess.Options{APIBaseURL: api.URL, HTTPClient: api.Client()})}
		env.saveWorkflow(t, "wf", orgGitHubWorkflowYAML)
	case "linear":
		e.provider = &singleUseProvider{current: "refresh-0", rejectStatus: http.StatusBadRequest, rejectCode: "invalid_grant"}
		e.tokens = e.source()
		api := netguardtest.NewServer(t, http.HandlerFunc(answerLinear))
		access = linearRefresherAccess{linearaccess.New(grants, nil, conns, e.tokens, linearaccess.Options{APIBaseURL: api.URL, HTTPClient: api.Client()})}
		env.saveWorkflow(t, "wf", linearWorkflowYAML)
	}
	env.configure(t, func(d *Deps) {
		d.Integrations = &configv1.IntegrationsConfig{PublicUrl: "https://api.example.com/"}
		d.Sealer, d.Catalog, d.Intake = fakeSealer{}, fakeCatalog{integration: true}, &fakeIntake{}
		d.Access = map[string]IntegrationAccess{integration: access}
		d.TriggerWrites = e.writes
	})
	return e
}

// due makes the connection's token expire in that time; one within a minute
// of its expiry is renewed when used.
func (e *renewableEnv) due(t *testing.T, in time.Duration) {
	t.Helper()
	_, err := e.repo.ORM().Bun().NewRaw(`UPDATE connections SET access_expires_at = ? WHERE id = ?`, time.Now().Add(in), e.conn.ID).Exec(context.Background())
	require.NoError(t, err)
}

func (e *renewableEnv) status(t *testing.T) string {
	t.Helper()
	conn, err := store.GetUserConnection(context.Background(), e.repo.ORM(), e.userID, e.conn.ID)
	require.NoError(t, err)
	return conn.Status
}

// A token renewed for an activation is kept whether the activation applies, is
// refused, or applies on a later attempt: the provider accepts the token
// before it no more, so losing the new one would end the sign-in.
func TestManageActivation_KeepsARenewedToken(t *testing.T) {
	testkit.Slow(t, "DB-backed activation with a real token source")
	for _, integration := range []string{"github", "linear"} {
		for _, tc := range []string{"applied", "refused", "applied on the second attempt"} {
			t.Run(integration+" "+tc, func(t *testing.T) {
				t.Parallel()
				e := setupRenewable(t, integration)
				hash := ""
				if tc == "refused" {
					// Keep the token valid during preview, then force renewal at application.
					e.due(t, 24*time.Hour)
					preview, err := e.svc.PrepareActivation(e.ctx, e.userID, tools.ToolCreateTriggerActivation, e.params)
					require.NoError(t, err)
					require.True(t, preview.CardRequired)
					require.Empty(t, e.provider.presented, "no renewal at the preview")
					hash = preview.Hash
					e.due(t, -time.Minute)
					// The preview cached the old expiry in its token source.
					e.tokens.Forget(e.conn.ID)
				} else {
					e.setApprovalMode(t, nil, automationpolicy.ApprovalNever)
					e.due(t, -time.Minute)
				}
				e.writes.retryFirst = tc == "applied on the second attempt"
				_, err := e.svc.ManageActivation(e.ctx, e.userID, tools.ToolCreateTriggerActivation, e.params, hash)
				if tc == "refused" {
					require.ErrorContains(t, err, "changed after approval")
				} else {
					require.NoError(t, err)
				}
				if tc == "applied on the second attempt" {
					require.Equal(t, 2, e.writes.written["create"])
				}
				require.Equal(t, []string{"refresh-0"}, e.provider.presented, "one renewal")

				// The next use of the connection, as another process makes it.
				e.due(t, -time.Minute)
				_, err = e.source().Token(context.Background(), e.userID, e.conn.ID)
				t.Logf("next use: error %v, presented %v, provider answered %.24s, status %s", err, e.provider.presented, e.provider.answers[len(e.provider.answers)-1], e.status(t))
				require.NoError(t, err)
				require.Equal(t, []string{"refresh-0", "refresh-1"}, e.provider.presented)
				require.Equal(t, core.ConnectionStatusActive, e.status(t))
			})
		}
	}
}

// A connection the provider no longer accepts is recorded as such, though the
// activation that found out is refused before its transaction opens.
func TestManageActivation_RecordsALostSignIn(t *testing.T) {
	testkit.Slow(t, "DB-backed activation with a real token source")
	t.Parallel()
	e := setupRenewable(t, "linear")
	e.setApprovalMode(t, nil, automationpolicy.ApprovalNever)
	e.provider.current = "another"
	e.due(t, -time.Minute)
	_, err := e.svc.ManageActivation(e.ctx, e.userID, tools.ToolCreateTriggerActivation, e.params, "")
	require.Equal(t, "integration access could not be refreshed (failed_precondition)", tools.ActivationRefusalReason(err))
	require.Equal(t, core.ConnectionStatusNeedsReauth, e.status(t))
	require.Zero(t, e.writes.attempts, "no transaction")
}

// askedProbe counts what an activation asks integrations and AI accounts, and
// how often it did while a transaction was open.
type askedProbe struct {
	access, values, accounts, inTx int
}

func (p *askedProbe) note(ctx context.Context, n *int) {
	*n++
	if orm.InTx(ctx) {
		p.inTx++
	}
}

func (p *askedProbe) Refresh(ctx context.Context, _ string) error {
	p.note(ctx, &p.access)
	return nil
}
func (p *askedProbe) IsPermanent(error) bool { return false }

func (p *askedProbe) CheckValues(ctx context.Context, _ ValueCheck) (ValueCheckResult, error) {
	p.note(ctx, &p.values)
	return ValueCheckResult{}, nil
}

func (p *askedProbe) lookup(ctx context.Context, _ drivers.Scope) (models.AvailableDrivers, error) {
	p.note(ctx, &p.accounts)
	return models.AvailableDrivers{Drivers: map[models.DriverID]models.DriverConfig{}}, nil
}

// hookedAccess runs after behind each refresh.
type hookedAccess struct {
	*askedProbe
	after func()
}

func (h hookedAccess) Refresh(ctx context.Context, userID string) error {
	defer h.after()
	return h.askedProbe.Refresh(ctx, userID)
}

const providersWorkflowYAML = `name: asking
inputs:
  model: {type: model}
  repos: {type: github.repository, multi: true}
triggers:
  - name: issues
    integration: {integration: test, events: [issues.opened]}
    prompt: "Triage."
entry: [a]
nodes:
  - id: a
    type: approval
    args: {title: ok}
`

// askingEnv is an org's activation that uses an integration's access, a value
// the integration is asked about, and a model that only the org's AI accounts
// may serve.
type askingEnv struct {
	*adoptEnv
	onRefresh func()
	probe     *askedProbe
	writes    *hookedWrites
	params    tools.ActivationParams
	members   adoptMembers
	conns     connectionvault.Service
	conn      *core.Connection
}

func setupAsking(t *testing.T) *askingEnv {
	t.Helper()
	a := setupAdoption(t)
	e := &askingEnv{adoptEnv: a, probe: &askedProbe{}, writes: &hookedWrites{TriggerWrites: a.deps.TriggerWrites, repo: a.repo},
		members: adoptMembers{left: map[string]bool{}}, conns: db.TestConnections(t, a.repo)}
	e.creatorCtx = authz.WithMembership(e.ctx, e.members)
	e.conn = e.createConnection(t, e.userID, "test", "acct-1", core.ConnectionStatusActive)
	e.saveWorkflow(t, "asking", providersWorkflowYAML)
	e.setApprovalMode(t, nil, automationpolicy.ApprovalNever)
	e.configure(t, func(d *Deps) {
		d.Orgs = &countedOrgs{members: 2, known: true}
		d.Access, d.Options, d.TriggerWrites = map[string]IntegrationAccess{"test": hookedAccess{e.probe, func() {
			if e.onRefresh != nil {
				e.onRefresh()
			}
		}}}, e.probe, e.writes
	})
	e.svc.sources = e.probe.lookup
	e.params = tools.ActivationParams{Name: "asking", Workflow: "asking", WorkflowTrigger: "issues", ProjectID: e.acmeProject, MachineID: &e.daemonID,
		Params: map[string]any{"model": map[string]any{"id": "mock"}, "repos": []any{"acme/web"}}}
	return e
}

func (e *askingEnv) manage(operation string, p tools.ActivationParams) (tools.TriggerSummary, error) {
	return e.svc.ManageActivation(e.creatorCtx, e.userID, operation, p, "")
}

func (e *askingEnv) requireNothingStored(t *testing.T) {
	t.Helper()
	stored, err := store.NewTriggerExtStore(e.repo.ORM()).ListTriggersForUser(context.Background(), core.TriggerFilters{UserID: e.userID})
	require.NoError(t, err)
	require.Empty(t, stored)
}

// Creating, updating and enabling ask each integration once, before the
// transaction, and the AI accounts not at all, also when the transaction runs
// twice. Outside an activation the funding warning still asks them.
func TestManageActivation_AsksNothingInItsTransaction(t *testing.T) {
	testkit.Slow(t, "DB-backed activation, every write retried")
	t.Parallel()
	e := setupAsking(t)
	e.writes.retryFirst = true
	created, err := e.manage(tools.ToolCreateTriggerActivation, e.params)
	require.NoError(t, err)
	require.Equal(t, core.UnattendedFundingOrgOnly, e.row(t, created.ID).UnattendedFunding, "an automation the funding warning is about")
	require.Equal(t, askedProbe{access: 1, values: 1}, *e.probe)

	_, err = e.manage(tools.ToolUpdateTriggerActivation, tools.ActivationParams{TriggerID: created.ID, Name: "renamed"})
	require.NoError(t, err)
	require.Equal(t, askedProbe{access: 2, values: 2}, *e.probe)

	_, err = e.manage(tools.ToolPauseTrigger, tools.ActivationParams{TriggerID: created.ID})
	require.NoError(t, err)
	require.Equal(t, askedProbe{access: 2, values: 2}, *e.probe, "pausing asks nothing")
	e.writes.written = nil
	_, err = e.manage(tools.ToolEnableTrigger, tools.ActivationParams{TriggerID: created.ID})
	require.NoError(t, err)
	require.Equal(t, 2, e.writes.written["enable"])
	require.Equal(t, askedProbe{access: 3, values: 3}, *e.probe)

	resp, err := e.svc.SetTriggerEnabled(e.creatorCtx, connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: created.ID, Enabled: true}))
	require.NoError(t, err)
	require.NotNil(t, resp.Msg.GetFundingWarning())
	require.Equal(t, askedProbe{access: 4, values: 3, accounts: 1}, *e.probe)
}

// Connections that change whenever an integration is asked end the activation
// after a fixed number of preparations, and the agent is told to stop.
func TestManageActivation_StopsWhenConnectionsKeepChanging(t *testing.T) {
	testkit.Slow(t, "DB-backed activation")
	t.Parallel()
	e := setupAsking(t)
	e.onRefresh = func() {
		require.NoError(t, store.ReplaceConnectionSecrets(context.Background(), e.repo.ORM(), e.conn.ID, nil, nil))
	}
	_, err := e.manage(tools.ToolCreateTriggerActivation, e.params)
	require.Equal(t, tools.ActivationOutdatedMessage, tools.ActivationRefusalReason(err))
	require.Equal(t, maxActivationPreparations, e.probe.access)
	require.Zero(t, e.writes.attempts, "no transaction")
}

// In the transaction, a question nobody asked before it is refused, not asked.
func TestProviderAnswers_MissingWhileApplying(t *testing.T) {
	t.Parallel()
	probe := &askedProbe{}
	s := &Service{deps: Deps{Access: map[string]IntegrationAccess{"gh": probe}, Options: probe, Repo: &MockRepository{
		ConnectionsVersionFunc: func(context.Context, string, string) (string, error) { return "v1", nil },
	}}}
	known := map[accessRefreshKey]string{{integration: "gh", userID: "alice"}: "v1"}
	for name, answers := range map[string]*providerAnswers{
		"nothing was asked":             {applying: true},
		"another question was asked":    {applying: true, versions: known},
		"it was asked and not answered": {applying: true, versions: known, access: map[accessRefreshKey]bool{{integration: "gh", userID: "alice"}: false}},
	} {
		ctx := withProviderAnswers(context.Background(), answers)
		require.Equal(t, tools.ActivationOutdatedMessage, tools.ActivationRefusalReason(s.refreshTriggerAccess(ctx, memoTestTrigger(t, "alice"))), name)
		_, err := s.checkValues(ctx, "gh", ValueCheck{UserID: "alice", Values: []string{"acme/web"}})
		require.Equal(t, tools.ActivationOutdatedMessage, tools.ActivationRefusalReason(err), name)
	}
	require.Equal(t, askedProbe{}, *probe)
}

// What the integrations answered counts only while the connections have not
// changed since. Who may make the change is decided again under the locks.
func TestManageActivation_ChangedSinceItWasPrepared(t *testing.T) {
	testkit.Slow(t, "DB-backed activation with changes between its steps")
	ctx := context.Background()
	event := func(c *core.Connection) core.ConnectionEvent {
		return core.ConnectionEvent{ConnectionID: c.ID, UserID: c.UserID, Kind: core.ConnectionEventRenamed, Actor: "user:" + c.UserID}
	}
	rename := func(t *testing.T, e *askingEnv, c *core.Connection) {
		require.NoError(t, store.RenameConnection(ctx, e.repo.ORM(), c.UserID, c.ID, "renamed", event(c)))
	}
	for name, tc := range map[string]struct {
		prepare func(t *testing.T, e *askingEnv)
		attempt int // the attempt before which change runs
		change  func(t *testing.T, e *askingEnv)
		refused string // "" when the change does not matter
	}{
		"the person's connection": {
			attempt: 1, change: func(t *testing.T, e *askingEnv) { rename(t, e, e.conn) }, refused: tools.ActivationOutdatedMessage,
		},
		"the person's connection, before the second attempt": {
			prepare: func(_ *testing.T, e *askingEnv) { e.writes.retryFirst = true },
			attempt: 2, change: func(t *testing.T, e *askingEnv) { rename(t, e, e.conn) }, refused: tools.ActivationOutdatedMessage,
		},
		"a first connection where there was none": {
			// The value's integration, whose token the control plane may hold.
			attempt: 1, change: func(t *testing.T, e *askingEnv) {
				e.createConnection(t, e.userID, "github", "11", core.ConnectionStatusActive)
			}, refused: tools.ActivationOutdatedMessage,
		},
		"another member's connection": {
			attempt: 1, change: func(t *testing.T, e *askingEnv) {
				rename(t, e, e.createConnection(t, e.bobID, "test", "acct-2", core.ConnectionStatusActive))
			},
		},
		"the organization's connection": {
			attempt: 1, change: func(t *testing.T, e *askingEnv) {
				org := "acme"
				c := &core.Connection{ID: uuid.NewString(), OwnerKind: core.ConnectionOwnerOrg, UserID: e.userID, OrgID: &org, IntegrationID: "test",
					AuthKind: core.ConnectionAuthAPIKey, Name: "shared", Status: core.ConnectionStatusActive, CreatedAt: time.Now(), UpdatedAt: time.Now()}
				require.NoError(t, e.conns.CreateConnection(ctx, c, nil, core.ConnectionEvent{ConnectionID: c.ID, UserID: e.userID, Kind: core.ConnectionEventCreated, Actor: "user:" + e.userID}))
			},
		},
		"the person's membership": {
			attempt: 1, change: func(_ *testing.T, e *askingEnv) { e.members.left[e.userID] = true }, refused: "project",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := setupAsking(t)
			if tc.prepare != nil {
				tc.prepare(t, e)
			}
			e.writes.beforeLock = func(attempt int) {
				if attempt == tc.attempt {
					tc.change(t, e)
				}
			}
			_, err := e.manage(tools.ToolCreateTriggerActivation, e.params)
			require.Equal(t, tc.attempt, e.writes.attempts)
			require.Equal(t, askedProbe{access: 1, values: 1}, *e.probe, "nothing is asked again")
			if tc.refused == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.refused)
			t.Logf("refusal: %v", err)
			e.requireNothingStored(t)
		})
	}
}
