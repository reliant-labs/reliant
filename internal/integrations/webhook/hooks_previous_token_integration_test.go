package webhook

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/vault"
)

// memberAnswer is the control plane's answer about every user in every org.
type memberAnswer struct{ member bool }

func (a *memberAnswer) ResolveOrgMembership(_ context.Context, _, orgID string) (accesstokenclient.OrgMembership, error) {
	return accesstokenclient.OrgMembership{OrgID: orgID, Member: a.member}, nil
}

// The owner of an alerting automation leaves the org just after its token was
// renewed. An alert sent with the old token starts no run once their membership
// is asked about again, and the automation is paused, which ends that token.
// Until then a cached answer (orgs.CacheTTL) still starts runs, as it does for
// the current token.
func TestThePreviousAlertTokenOfAnOwnerWhoLeft(t *testing.T) {
	f := newReceiptFixture(t)
	require.NoError(t, triggertest.Create(t.Context(), f.Repo, &core.Trigger{ID: "oncall", Name: "oncall", UserID: "alice", OrgID: ptr.Of("acme"),
		ProjectID: "receipt-project", Kind: core.TriggerKindWebhook, Enabled: true, Workflow: "builtin://agent",
		Config: json.RawMessage(`{"source":"alerting"}`), NoMachine: true, CreatedAt: f.now, UpdatedAt: f.now}))
	orm := f.Repo.ORM()
	require.NoError(t, store.SetTriggerWebhookTokenHash(t.Context(), orm, "oncall", triggers.HashWebhookToken("whk_old")))
	renewed := triggers.HashWebhookToken("whk_new")
	staged, err := store.StageTriggerWebhookPendingToken(t.Context(), orm, "oncall", renewed, []byte("sealed"), true)
	require.NoError(t, err)
	require.True(t, staged)
	require.NoError(t, store.PromoteTriggerWebhookPendingToken(t.Context(), orm, "oncall", renewed))

	post := func(token, key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/hooks/oncall", strings.NewReader(`{"status":"firing"}`))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, r)
		return w
	}
	launcher := &messageLauncher{}
	firer := triggers.NewEventFirer(triggers.NewStores(f.Repo), launcher).WithAutoPause(triggers.NewAutoPause(triggers.NewPauser(orm, nil), nil))
	// alert sends one with the old token and fires the event it recorded.
	alert := func(key string, members *orgs.Resolver) (launched bool, outcome string, err error) {
		t.Helper()
		w := post("whk_old", key)
		require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
		var reply struct {
			EventID string `json:"event_id"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &reply))
		var kind, dedupe string
		require.NoError(t, f.SQL.QueryRowContext(t.Context(), "SELECT kind, dedupe_key FROM trigger_events WHERE id = $1", reply.EventID).Scan(&kind, &dedupe))
		launcher.spec = nil
		_, err = firer.Fire(authz.WithMembership(t.Context(), members), triggers.EventFireInput{TriggerID: "oncall", Kind: core.TriggerEventKind(kind), DedupeKey: dedupe})
		require.NoError(t, f.SQL.QueryRowContext(t.Context(), "SELECT outcome FROM trigger_events WHERE id = $1", reply.EventID).Scan(&outcome))
		return launcher.spec != nil, outcome, err
	}

	answer := &memberAnswer{member: true}
	cached := orgs.New(answer)
	launched, _, err := alert("member", cached)
	require.NoError(t, err)
	require.True(t, launched, "the owner is a member")

	answer.member = false
	launched, _, err = alert("left-cached", cached)
	require.NoError(t, err)
	assert.True(t, launched, "the answer from before they left still counts for up to orgs.CacheTTL")

	// A new resolver has no answer kept, as this one once CacheTTL is over.
	launched, outcome, err := alert("left", orgs.New(answer))
	require.Error(t, err)
	assert.False(t, launched, "no run starts for an owner who left")
	assert.Equal(t, string(core.TriggerEventFailed), outcome)
	paused, err := store.GetTrigger(t.Context(), orm, "oncall")
	require.NoError(t, err)
	assert.False(t, paused.Enabled)
	assert.Equal(t, core.TriggerPausedCreatorLeftOrg, paused.PausedReason)

	assert.Equal(t, http.StatusNotFound, post("whk_old", "after").Code, "the old token has ended")
	assert.Equal(t, http.StatusConflict, post("whk_new", "after").Code, "the current one is told the automation is off")
	require.NoError(t, store.SetTriggerEnabled(t.Context(), orm, "oncall", true))
	assert.Equal(t, http.StatusNotFound, post("whk_old", "again").Code, "switching it on again does not bring it back")
}

// alertSender is the control plane holding one receiver, and what an Alerting
// needs beside it: a sealer that keeps the text and a lock that is free.
type alertSender struct {
	held controlplane.AutopilotReceiver
}

func (s *alertSender) UpsertAutopilotReceiver(_ context.Context, r controlplane.AutopilotReceiver) error {
	s.held = r
	return nil
}

func (s *alertSender) DeleteAutopilotReceiver(context.Context, string) error { return nil }

func (s *alertSender) ListAutopilotReceivers(context.Context) ([]controlplane.ListedAutopilotReceiver, error) {
	return []controlplane.ListedAutopilotReceiver{{ActivationID: s.held.ActivationID, Severities: s.held.Severities, Projects: s.held.Projects}}, nil
}

func (s *alertSender) Seal(_ context.Context, _ vault.Tenant, plaintext, _ []byte) ([]byte, error) {
	return append([]byte(nil), plaintext...), nil
}

func (s *alertSender) Open(_ context.Context, _ vault.Tenant, ciphertext, _ []byte) ([]byte, error) {
	return append([]byte(nil), ciphertext...), nil
}

func (s *alertSender) TryLock(context.Context, dblock.Key) (func(), bool, error) {
	return func() {}, true, nil
}

// An alerting automation that is on before and after its project moves to
// another organization: the move ends the old token, and the sweep's first
// renewal after it does not keep the one it replaces.
func TestThePreviousAlertTokenOfAMovedProject(t *testing.T) {
	f := newReceiptFixture(t)
	ctx, orm := t.Context(), f.Repo.ORM()
	exec := func(query string) {
		t.Helper()
		_, err := f.SQL.ExecContext(ctx, query)
		require.NoError(t, err)
	}
	// A forge name, so the project has environments to receive alerts for.
	exec(`UPDATE projects SET org_id = 'acme', forge_project_name = 'shop' WHERE id = 'receipt-project'`)
	oncall := &core.Trigger{ID: "oncall", Name: "oncall", UserID: "alice", OrgID: ptr.Of("acme"), WorkflowTrigger: ptr.Of("alerts"),
		ProjectID: "receipt-project", Kind: core.TriggerKindWebhook, Enabled: true, Workflow: "builtin://agent",
		Config: json.RawMessage(`{"source":"alerting"}`), NoMachine: true, CreatedAt: f.now, UpdatedAt: f.now}
	require.NoError(t, triggertest.Create(ctx, f.Repo, oncall))
	sender := &alertSender{}
	alerting := triggers.NewAlerting(triggers.AlertingDeps{Receivers: sender, Store: triggers.NewStores(f.Repo), Sealer: sender, Locker: sender, PublicURL: "https://reliant.example.com"})
	post := func(token, key string) int {
		r := httptest.NewRequest(http.MethodPost, "/hooks/oncall", strings.NewReader(`{"status":"firing"}`))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, r)
		return w.Code
	}
	require.NoError(t, alerting.Provision(ctx, oncall, false))
	first := sender.held.Token
	require.NoError(t, alerting.Provision(ctx, oncall, true))
	second := sender.held.Token
	require.Equal(t, http.StatusAccepted, post(first, "renewed"))

	move, _, err := store.InsertProjectOrgMove(ctx, orm, &core.ProjectOrgMove{ID: "move", ProjectID: "receipt-project",
		OwnerUserID: "alice", ActorUserID: "alice", FromOrgID: "acme", ToOrgID: "globex", RequestKey: "move"})
	require.NoError(t, err)
	_, err = store.TransitionProjectOrgMove(ctx, orm, move.ID, []core.ProjectOrgMoveState{core.ProjectOrgMoveStatePreparing}, core.ProjectOrgMoveStatePrepared, "", nil)
	require.NoError(t, err)
	_, err = store.CommitProjectOrgMove(ctx, orm, core.ProjectOrgMoveCommit{MoveID: move.ID}, nil)
	require.NoError(t, err)
	moved, err := store.GetTrigger(ctx, orm, "oncall")
	require.NoError(t, err)
	resumed, err := store.ResumePausedTrigger(ctx, orm, "oncall", core.TriggerPausedOrgMove, moved.UpdatedAt)
	require.NoError(t, err)
	require.True(t, resumed, "the move turns it back on")
	assert.Equal(t, http.StatusNotFound, post(first, "moved"), "the old token has ended")

	// The sweep renews a connection whose severities changed.
	exec(`UPDATE triggers SET config = '{"source":"alerting","severities":["warning"]}', updated_at = now() - interval '1 hour' WHERE id = 'oncall'`)
	report, err := alerting.Sweep(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, report.Refiltered)
	assert.Equal(t, http.StatusNotFound, post(second, "swept"), "the token from before the move ends with the renewal")
	assert.Equal(t, http.StatusAccepted, post(sender.held.Token, "current"))

	// Later renewals keep their predecessor again.
	third := sender.held.Token
	require.NoError(t, alerting.Provision(ctx, oncall, true))
	assert.Equal(t, http.StatusAccepted, post(third, "renewed-again"))
}

// previousRelease makes the writes of the release before the previous token
// existed, which a rolling deploy runs beside this one. They name none of its
// columns.
type previousRelease struct {
	id   string
	exec func(query string, args ...any)
}

func (p previousRelease) replace(token string) {
	p.exec(`UPDATE triggers SET webhook_token_hash = $2, webhook_token_pending_hash = NULL, webhook_token_pending_sealed = NULL, updated_at = NOW() WHERE id = $1`,
		p.id, triggers.HashWebhookToken(token))
}

func (p previousRelease) stage(token string) {
	p.exec(`UPDATE triggers SET webhook_token_pending_hash = $2, webhook_token_pending_sealed = 'sealed', updated_at = NOW() WHERE id = $1 AND webhook_token_pending_hash IS NULL`,
		p.id, triggers.HashWebhookToken(token))
}

func (p previousRelease) promote(token string) {
	p.exec(`UPDATE triggers SET webhook_token_hash = webhook_token_pending_hash, webhook_token_pending_hash = NULL, webhook_token_pending_sealed = NULL, updated_at = NOW()
		WHERE id = $1 AND webhook_token_pending_hash = $2`, p.id, triggers.HashWebhookToken(token))
}

func (p previousRelease) enable(on bool) {
	p.exec(`UPDATE triggers SET enabled = $2, paused_reason = NULL, updated_at = NOW() WHERE id = $1`, p.id, on)
}

func (p previousRelease) adopt() {
	p.exec(`UPDATE triggers SET user_id = 'bob', enabled = false, paused_reason = NULL, webhook_token_hash = NULL, webhook_token_pending_hash = NULL,
		webhook_token_pending_sealed = NULL, webhook_secret_sealed = NULL, updated_at = NOW() WHERE id = $1`, p.id)
}

func (p previousRelease) move(staysOn bool) {
	p.exec(`UPDATE triggers SET org_id = 'globex', enabled = $2, paused_reason = NULL, connection_id = NULL, updated_at = NOW() WHERE id = $1`, p.id, staysOn)
}

// What ends the previous alert token ends it also when a server of the previous
// release does it, which knows of no previous token: the database clears it.
func TestThePreviousAlertTokenEndsWithThePreviousReleasesWrites(t *testing.T) {
	f := newReceiptFixture(t)
	orm := f.Repo.ORM()

	// Each case starts after this release renewed "one" to "two".
	for name, c := range map[string]struct {
		write func(t *testing.T, old previousRelease, renew func(token string))
		// ended and works are tokens the receiver refuses and accepts after it.
		ended, works []string
	}{
		"nothing": {func(*testing.T, previousRelease, func(string)) {}, nil, []string{"one", "two"}},
		"an edit that leaves it on": {func(_ *testing.T, old previousRelease, _ func(string)) {
			old.exec(`UPDATE triggers SET name = name || '-edited', enabled = true, updated_at = NOW() WHERE id = $1`, old.id)
		}, nil, []string{"one", "two"}},
		"renewed again by this release, not yet handed over": {func(t *testing.T, old previousRelease, _ func(string)) {
			_, err := store.StageTriggerWebhookPendingToken(t.Context(), orm, old.id, triggers.HashWebhookToken("three"), []byte("sealed"), true)
			require.NoError(t, err)
		}, nil, []string{"one", "two", "three"}},
		"only its token replaced": {func(_ *testing.T, old previousRelease, _ func(string)) {
			old.exec(`UPDATE triggers SET webhook_token_hash = $2 WHERE id = $1`, old.id, triggers.HashWebhookToken("three"))
		}, []string{"one", "two"}, []string{"three"}},
		"replaced": {func(_ *testing.T, old previousRelease, _ func(string)) {
			old.replace("three")
		}, []string{"one", "two"}, []string{"three"}},
		"rotated, not yet handed over": {func(_ *testing.T, old previousRelease, _ func(string)) {
			old.stage("three")
		}, []string{"one"}, []string{"two", "three"}},
		"rotated": {func(_ *testing.T, old previousRelease, _ func(string)) {
			old.stage("three")
			old.promote("three")
		}, []string{"one", "two"}, []string{"three"}},
		"rotated, this release hands it over": {func(t *testing.T, old previousRelease, _ func(string)) {
			old.stage("three")
			require.NoError(t, store.PromoteTriggerWebhookPendingToken(t.Context(), orm, old.id, triggers.HashWebhookToken("three")))
		}, []string{"one", "two"}, []string{"three"}},
		"a renewal it hands over": {func(t *testing.T, old previousRelease, _ func(string)) {
			_, err := store.StageTriggerWebhookPendingToken(t.Context(), orm, old.id, triggers.HashWebhookToken("three"), []byte("sealed"), true)
			require.NoError(t, err)
			old.promote("three")
		}, []string{"one", "two"}, []string{"three"}},
		"a renewal it hands over, then a rotation and a renewal": {func(t *testing.T, old previousRelease, renew func(string)) {
			_, err := store.StageTriggerWebhookPendingToken(t.Context(), orm, old.id, triggers.HashWebhookToken("three"), []byte("sealed"), true)
			require.NoError(t, err)
			old.promote("three")
			old.stage("four")
			require.NoError(t, store.PromoteTriggerWebhookPendingToken(t.Context(), orm, old.id, triggers.HashWebhookToken("four")))
			assertPreviousToken(t, f, old.id, "")
			renew("five")
		}, []string{"one", "two", "three"}, []string{"four", "five"}},
		"switched off and on": {func(_ *testing.T, old previousRelease, _ func(string)) {
			old.enable(false)
			old.enable(true)
		}, []string{"one"}, []string{"two"}},
		"switched off and on with a renewal pending": {func(t *testing.T, old previousRelease, _ func(string)) {
			_, err := store.StageTriggerWebhookPendingToken(t.Context(), orm, old.id, triggers.HashWebhookToken("three"), []byte("sealed"), true)
			require.NoError(t, err)
			old.enable(false)
			old.enable(true)
			require.NoError(t, store.PromoteTriggerWebhookPendingToken(t.Context(), orm, old.id, triggers.HashWebhookToken("three")))
		}, []string{"one", "two"}, []string{"three"}},
		"adopted and switched on": {func(_ *testing.T, old previousRelease, _ func(string)) {
			old.adopt()
			old.enable(true)
		}, []string{"one", "two"}, nil},
		"another person's, still on": {func(_ *testing.T, old previousRelease, _ func(string)) {
			old.exec(`UPDATE triggers SET user_id = 'bob' WHERE id = $1`, old.id)
		}, []string{"one"}, []string{"two"}},
		"another organization's, still on": {func(_ *testing.T, old previousRelease, _ func(string)) {
			old.exec(`UPDATE triggers SET org_id = 'globex' WHERE id = $1`, old.id)
		}, []string{"one"}, []string{"two"}},
		"moved, still on": {func(_ *testing.T, old previousRelease, _ func(string)) {
			old.move(true)
		}, []string{"one"}, []string{"two"}},
		"moved, then renewed": {func(_ *testing.T, old previousRelease, renew func(string)) {
			old.move(true)
			renew("three")
		}, []string{"one", "two"}, []string{"three"}},
		"moved and paused, then renewed twice": {func(t *testing.T, old previousRelease, renew func(string)) {
			old.move(false)
			old.enable(true)
			renew("three")
			assertPreviousToken(t, f, old.id, "")
			renew("four")
		}, []string{"one", "two"}, []string{"three", "four"}},
	} {
		t.Run(name, func(t *testing.T) {
			id := strings.NewReplacer(" ", "-", ",", "", "'", "").Replace(name)
			require.NoError(t, triggertest.Create(t.Context(), f.Repo, &core.Trigger{ID: id, Name: id, UserID: "alice", OrgID: ptr.Of("acme"),
				ProjectID: "receipt-project", Kind: core.TriggerKindWebhook, Enabled: true, Workflow: "builtin://agent",
				Config: json.RawMessage(`{"source":"alerting"}`), NoMachine: true, CreatedAt: f.now, UpdatedAt: f.now}))
			renew := func(token string) {
				t.Helper()
				hash := triggers.HashWebhookToken(token)
				staged, err := store.StageTriggerWebhookPendingToken(t.Context(), orm, id, hash, []byte("sealed"), true)
				require.NoError(t, err)
				require.True(t, staged)
				require.NoError(t, store.PromoteTriggerWebhookPendingToken(t.Context(), orm, id, hash))
			}
			require.NoError(t, store.SetTriggerWebhookTokenHash(t.Context(), orm, id, triggers.HashWebhookToken("one")))
			renew("two")
			assertPreviousToken(t, f, id, "one")

			c.write(t, previousRelease{id: id, exec: func(query string, args ...any) {
				t.Helper()
				res, err := f.SQL.ExecContext(t.Context(), query, args...)
				require.NoError(t, err)
				n, err := res.RowsAffected()
				require.NoError(t, err)
				require.EqualValues(t, 1, n, "the previous release's write found its row")
			}}, renew)

			post := func(token string) int {
				r := httptest.NewRequest(http.MethodPost, "/hooks/"+id, strings.NewReader(`{"status":"firing"}`))
				r.Header.Set("Authorization", "Bearer "+token)
				r.Header.Set("Idempotency-Key", id+token)
				w := httptest.NewRecorder()
				f.mux.ServeHTTP(w, r)
				return w.Code
			}
			for _, token := range c.ended {
				assert.Equal(t, http.StatusNotFound, post(token), "token %s has ended", token)
			}
			for _, token := range c.works {
				assert.Equal(t, http.StatusAccepted, post(token), "token %s works", token)
			}
		})
	}
}

// assertPreviousToken checks the previous token stored for a trigger; "" is none.
func assertPreviousToken(t *testing.T, f *receiptFixture, id, token string) {
	t.Helper()
	creds, err := store.GetTriggerWebhookCredentials(t.Context(), f.Repo.ORM(), id)
	require.NoError(t, err)
	if token == "" {
		assert.Empty(t, creds.PreviousTokenHash)
		assert.Nil(t, creds.PreviousTokenUntil)
		return
	}
	assert.Equal(t, triggers.HashWebhookToken(token), creds.PreviousTokenHash)
	assert.NotNil(t, creds.PreviousTokenUntil)
}
