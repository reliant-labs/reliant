// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// The CRM tables over a migrated Postgres: an outbox row is written in the
// transaction of the write it mirrors (a rolled-back write leaves none),
// deleting its contact deletes it, an acknowledgement writes the CRM id
// back once, one connector per org is enabled, and the settings are put at
// their revision.
func TestPGStoreCRM(t *testing.T) {
	env := storetest.New(t)
	st := NewStore(env.ORM)
	ctx := context.Background()
	svc := New(Deps{Store: st, Gate: allowGate(orgA, orgB)}).(*service)
	count := func(t *testing.T, org string) int64 {
		t.Helper()
		n, err := store.CountGtmCrmOutbox(ctx, env.ORM, orm.WhereEq(store.GtmCrmOutboxFieldOrgID, org))
		require.NoError(t, err)
		return n
	}

	t.Run("a rolled-back write leaves no outbox row; a committed one leaves one", func(t *testing.T) {
		boom := errors.New("boom")
		now := time.Now().UTC()
		row := &store.GtmAccount{ID: "acct-rollback", OrgID: orgA, Name: "Rollback", Domain: "rollback.example", Source: string(SourceWeb),
			Revision: 1, CreatedBy: "u", UpdatedBy: "u", CreatedAt: now, UpdatedAt: now}
		err := st.InTx(ctx, func(ctx context.Context) error {
			if err := st.CreateAccount(ctx, row); err != nil {
				return err
			}
			if err := svc.crmAccountChanged(ctx, row); err != nil {
				return err
			}
			return boom
		})
		require.ErrorIs(t, err, boom)
		assert.Zero(t, count(t, orgA))
		_, err = st.GetAccount(ctx, orgA, row.ID)
		require.ErrorIs(t, err, ErrNotFound)

		// Through the service: a write refused mid-transaction (the domain
		// the org holds) leaves none either.
		_, err = svc.UpsertAccount(ctx, person, UpsertAccountInput{Name: "Acme", Domain: "acme.example"})
		require.NoError(t, err)
		require.Equal(t, int64(1), count(t, orgA))
		_, err = svc.UpsertAccount(ctx, person, UpsertAccountInput{Name: "Copy", Domain: "acme.example"})
		require.ErrorIs(t, err, ErrAccountExists)
		assert.Equal(t, int64(1), count(t, orgA))
	})

	strategy, err := svc.CreateStrategy(ctx, person, CreateStrategyInput{Name: "Grow"})
	require.NoError(t, err)
	campaign, err := svc.CreateCampaign(ctx, person, CreateCampaignInput{Name: "Outbound", StrategyID: strategy.ID})
	require.NoError(t, err)
	saved, err := svc.SaveProspects(ctx, agent, SaveProspectsInput{CampaignID: campaign.ID, Rows: []ProspectRow{
		{Contact: &ProspectContactInput{Name: "Ann Lee", Email: "ann@acme.example"}, Account: &ProspectAccountInput{Domain: "acme.example"}, Source: SourceApollo},
	}})
	require.NoError(t, err)
	contactID := saved.Rows[0].ContactID

	t.Run("an acknowledged upsert writes the CRM id back, once", func(t *testing.T) {
		_, err := svc.UpsertCrmConnector(ctx, person, UpsertCrmConnectorInput{Name: "CRM", Kind: CRMConnectorMCP, ServerOrIntegration: "crm", CRMSystem: "crm",
			MappingJSON: `{"contact_upsert":{"tool":"mcp__crm__upsert","args":{"email":"{{contact.email}}"}}}`, Enabled: true})
		require.NoError(t, err)
		res, err := svc.ListCrmOutbox(ctx, agent, ListCrmOutboxInput{})
		require.NoError(t, err)
		var upsert *CRMOutboxRow
		for i, r := range res.Rows {
			if r.Kind == CRMContactUpsert {
				upsert = &res.Rows[i]
			}
		}
		require.NotNil(t, upsert)
		require.NotNil(t, upsert.Rendered.Call)
		assert.JSONEq(t, `{"email":"ann@acme.example"}`, string(upsert.Rendered.Call.Arguments))
		done, err := svc.AckCrmSync(ctx, agent, AckCrmSyncInput{ID: upsert.ID, Status: CRMDone, CRMRef: "rec-ann"})
		require.NoError(t, err)
		require.NotNil(t, done.Row.DoneAt)
		c, err := st.GetContact(ctx, orgA, contactID)
		require.NoError(t, err)
		assert.Equal(t, []any{"crm", "rec-ann", int32(1)}, []any{c.CrmSystem, c.CrmID, c.Revision})
		again, err := svc.AckCrmSync(ctx, agent, AckCrmSyncInput{ID: upsert.ID, Status: CRMDone, CRMRef: "rec-ann"})
		require.NoError(t, err)
		assert.True(t, again.AlreadySettled)
		_, err = svc.AckCrmSync(ctx, agent, AckCrmSyncInput{ID: upsert.ID, Status: CRMFailed, Error: "x"})
		require.ErrorIs(t, err, ErrCRMAlreadySettled)
	})

	t.Run("another org's writes reach nothing", func(t *testing.T) {
		rows, err := st.ListCRMOutbox(ctx, orgA, CRMPending, 10, 0)
		require.NoError(t, err)
		require.NotEmpty(t, rows)
		row := *rows[0]
		forged := row
		forged.OrgID, forged.Status, forged.DoneAt = orgB, string(CRMSkipped), ptrTo(time.Now().UTC())
		require.ErrorIs(t, st.SettleCRMOutbox(ctx, &forged, CRMPending, row.Attempts), ErrRevisionConflict, "settled under org B: no row")
		again, err := st.GetCRMOutbox(ctx, orgA, row.ID)
		require.NoError(t, err)
		assert.Equal(t, string(CRMPending), again.Status, "org A's row is untouched")

		require.ErrorIs(t, st.SetContactCRMID(ctx, orgB, contactID, "crm", "rec-forged"), ErrNotFound)
		c, err := st.GetContact(ctx, orgA, contactID)
		require.NoError(t, err)
		assert.Equal(t, "rec-ann", c.CrmID, "org A's contact keeps its id")
		require.ErrorIs(t, st.SetCRMConnectorSetupState(ctx, orgB, "nope", []byte(`{}`)), ErrNotFound)
	})

	t.Run("a settlement records which upsert skipped a row", func(t *testing.T) {
		rows, err := st.ListCRMOutbox(ctx, orgA, CRMPending, 10, 0)
		require.NoError(t, err)
		require.NotEmpty(t, rows)
		r := rows[0]
		now := time.Now().UTC()
		r.Status, r.DoneAt, r.UpdatedAt, r.SkippedBy, r.LastError = string(CRMSkipped), &now, now, "upsert-1", "skipped with its upsert"
		require.NoError(t, st.SettleCRMOutbox(ctx, r, CRMPending, r.Attempts))
		got, err := st.GetCRMOutbox(ctx, orgA, r.ID)
		require.NoError(t, err)
		assert.Equal(t, "upsert-1", got.SkippedBy)
		got.Status, got.DoneAt, got.SkippedBy, got.LastError = string(CRMPending), nil, "", ""
		require.NoError(t, st.SettleCRMOutbox(ctx, got, CRMSkipped, got.Attempts))
		back, err := st.GetCRMOutbox(ctx, orgA, r.ID)
		require.NoError(t, err)
		assert.Equal(t, []string{string(CRMPending), ""}, []string{back.Status, back.SkippedBy})
	})

	t.Run("the setup's state survives a person's edit and a seed refresh", func(t *testing.T) {
		list, err := svc.ListCrmConnectors(ctx, person)
		require.NoError(t, err)
		var seed CRMConnector
		for _, c := range list {
			if c.Source == CRMConnectorSeed {
				seed = c
			}
		}
		require.NotEmpty(t, seed.ID)
		require.NoError(t, st.SetCRMConnectorSetupState(ctx, orgA, seed.ID, []byte(`{"owner_member_id":"wm-1"}`)))
		row, err := st.GetCRMConnector(ctx, orgA, seed.ID)
		require.NoError(t, err)
		assert.Equal(t, seed.Revision, row.Revision, "no revision")
		refresh := *row
		refresh.SeedVersion, refresh.UpdatedAt = row.SeedVersion+1, time.Now().UTC()
		require.NoError(t, st.RefreshSeededCRMConnector(ctx, &refresh))
		row, err = st.GetCRMConnector(ctx, orgA, seed.ID)
		require.NoError(t, err)
		assert.JSONEq(t, `{"owner_member_id":"wm-1"}`, string(row.SetupState), "a seed refresh keeps it")
		row.Name = "Attio (edited)"
		require.NoError(t, st.UpdateCRMConnector(ctx, row, row.Revision))
		row, err = st.GetCRMConnector(ctx, orgA, seed.ID)
		require.NoError(t, err)
		assert.JSONEq(t, `{"owner_member_id":"wm-1"}`, string(row.SetupState), "a person's edit keeps it")
	})

	t.Run("settled rows keep done_at; the CHECK holds it", func(t *testing.T) {
		now := time.Now().UTC()
		err := st.CreateCRMOutbox(ctx, &store.GtmCrmOutbox{ID: "bad-done", OrgID: orgA, Kind: string(CRMAccountUpsert), Payload: []byte(`{}`),
			Status: string(CRMDone), CreatedAt: now, UpdatedAt: now})
		require.ErrorIs(t, err, ErrInvalidArgument)
	})

	t.Run("one connector per org is enabled", func(t *testing.T) {
		now := time.Now().UTC()
		err := st.CreateCRMConnector(ctx, &store.GtmCrmConnector{ID: "second", OrgID: orgA, Name: "Second", Kind: string(CRMConnectorMCP),
			ServerOrIntegration: "x", CrmSystem: "x", Mapping: []byte(`{}`), Enabled: true, Source: string(CRMConnectorPerson), Revision: 1, CreatedAt: now, UpdatedAt: now})
		require.Error(t, err)
		list, err := svc.ListCrmConnectors(ctx, person)
		require.NoError(t, err)
		require.Len(t, list, 2, "the seed beside the person's")
		list, err = svc.ListCrmConnectors(ctx, person)
		require.NoError(t, err)
		assert.Len(t, list, 2, "seeded once")
	})

	t.Run("a record's rows: the contact's, or the account's and its contacts'", func(t *testing.T) {
		c, err := st.GetContact(ctx, orgA, contactID)
		require.NoError(t, err)
		require.NotNil(t, c.AccountID)
		now := time.Now().UTC()
		for i, id := range []string{"for-contact-1", "for-contact-2"} {
			require.NoError(t, st.CreateCRMOutbox(ctx, &store.GtmCrmOutbox{ID: id, OrgID: orgA, Kind: string(CRMEmailSent), ContactID: &contactID,
				Payload: []byte(`{}`), Status: string(CRMPending), CreatedAt: now.Add(time.Duration(i) * time.Second), UpdatedAt: now}))
		}
		ids := func(rows []*store.GtmCrmOutbox) []string {
			out := []string{}
			for _, r := range rows {
				if r.Kind == string(CRMEmailSent) || r.Kind == string(CRMAccountUpsert) {
					out = append(out, r.Kind+"/"+r.ID)
				}
			}
			return out
		}
		byContact, err := st.ListCRMOutboxFor(ctx, orgA, CRMPending, contactID, "", 10)
		require.NoError(t, err)
		assert.Equal(t, []string{string(CRMEmailSent) + "/for-contact-1", string(CRMEmailSent) + "/for-contact-2"}, ids(byContact))
		byAccount, err := st.ListCRMOutboxFor(ctx, orgA, CRMPending, "", *c.AccountID, 10)
		require.NoError(t, err)
		assert.Len(t, ids(byAccount), 3, "the account's own upsert and its contact's rows")
		limited, err := st.ListCRMOutboxFor(ctx, orgA, CRMPending, contactID, "", 1)
		require.NoError(t, err)
		assert.Len(t, limited, 1)
		other, err := st.ListCRMOutboxFor(ctx, orgB, CRMPending, contactID, "", 10)
		require.NoError(t, err)
		assert.Empty(t, other, "another org's read finds none")

		got, err := st.GetContactsByID(ctx, orgA, []string{contactID, "nope"})
		require.NoError(t, err)
		require.Len(t, got, 1)
		got, err = st.GetContactsByID(ctx, orgB, []string{contactID})
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("deleting a contact deletes its outbox rows", func(t *testing.T) {
		before := count(t, orgA)
		_, err := svc.DeleteContact(ctx, person, DeleteContactInput{ID: contactID})
		require.NoError(t, err)
		after := count(t, orgA)
		assert.Less(t, after, before)
		n, err := store.CountGtmCrmOutbox(ctx, env.ORM, orm.WhereEq(store.GtmCrmOutboxFieldOrgID, orgA), orm.WhereEq(store.GtmCrmOutboxFieldContactID, contactID))
		require.NoError(t, err)
		assert.Zero(t, n)
	})

	t.Run("settings are put at their revision, per org", func(t *testing.T) {
		set, err := svc.UpdateGtmSettings(ctx, person, UpdateGtmSettingsInput{CRMIncludeBodies: true})
		require.NoError(t, err)
		assert.Equal(t, int32(1), set.Revision)
		_, err = svc.UpdateGtmSettings(ctx, person, UpdateGtmSettingsInput{CRMIncludeBodies: true})
		require.ErrorIs(t, err, ErrRevisionConflict)
		set, err = svc.UpdateGtmSettings(ctx, person, UpdateGtmSettingsInput{ExpectedRevision: 1})
		require.NoError(t, err)
		assert.Equal(t, []any{false, int32(2)}, []any{set.CRMIncludeBodies, set.Revision})
		other, err := svc.GetGtmSettings(ctx, Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson})
		require.NoError(t, err)
		assert.Zero(t, other.Revision)
	})
}

func ptrTo[T any](v T) *T { return &v }
