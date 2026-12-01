// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// Synchronize the first two absent identity reads of key ("account",
// "contact" or "link"), so both transactions attempt insertion; retries must
// re-read the winning row instead of waiting.
type prospectRaceStore struct {
	Store
	key   string
	reads atomic.Int32
	ready chan struct{}
}

func (s *prospectRaceStore) wait(key string, err error) {
	if key != s.key || !errors.Is(err, ErrNotFound) {
		return
	}
	n := s.reads.Add(1)
	if n == 2 {
		close(s.ready)
	}
	if n <= 2 {
		<-s.ready
	}
}

func (s *prospectRaceStore) GetAccountByDomain(ctx context.Context, org, domain string) (*store.GtmAccount, error) {
	row, err := s.Store.GetAccountByDomain(ctx, org, domain)
	s.wait("account", err)
	return row, err
}

func (s *prospectRaceStore) GetContactByEmail(ctx context.Context, org, email string) (*store.GtmContact, error) {
	row, err := s.Store.GetContactByEmail(ctx, org, email)
	s.wait("contact", err)
	return row, err
}

func (s *prospectRaceStore) GetCampaignContact(ctx context.Context, org, campaignID, contactID string) (*store.GtmCampaignContact, error) {
	row, err := s.Store.GetCampaignContact(ctx, org, campaignID, contactID)
	s.wait("link", err)
	return row, err
}

func TestPGStoreConcurrentIdenticalProspects(t *testing.T) {
	env := storetest.New(t)
	plain := New(Deps{Store: NewStore(env.ORM), Gate: allowGate(orgA)})
	strategy, err := plain.CreateStrategy(context.Background(), person, CreateStrategyInput{Name: "Race"})
	require.NoError(t, err)
	for _, key := range []string{"account", "contact", "link"} {
		t.Run(key, func(t *testing.T) {
			st := &prospectRaceStore{Store: NewStore(env.ORM), key: key, ready: make(chan struct{})}
			svc := New(Deps{Store: st, Gate: allowGate(orgA)})
			in := SaveProspectsInput{Rows: []ProspectRow{{Contact: &ProspectContactInput{Name: "Ann", Email: "ann@personal.example"}}}}
			want := []ProspectOutcome{OutcomeCreated, OutcomeUnchanged}
			switch key {
			case "account":
				in.Rows = []ProspectRow{{Account: &ProspectAccountInput{Name: "Acme", Domain: "acme.example"}}}
			case "link":
				// The contact exists; both saves join it to the campaign.
				campaign, err := plain.CreateCampaign(context.Background(), person, CreateCampaignInput{Name: "Race", StrategyID: strategy.ID})
				require.NoError(t, err)
				in.Rows = []ProspectRow{{Contact: &ProspectContactInput{Name: "Lin", Email: "lin@personal.example"}}}
				_, err = plain.SaveProspects(context.Background(), agent, in)
				require.NoError(t, err)
				in.CampaignID = campaign.ID
				want = []ProspectOutcome{OutcomeUpdated, OutcomeUnchanged}
			}
			type result struct {
				out SaveProspectsResult
				err error
			}
			results := make(chan result, 2)
			for range 2 {
				go func() {
					out, err := svc.SaveProspects(context.Background(), agent, in)
					results <- result{out, err}
				}()
			}
			a, b := <-results, <-results
			require.NoError(t, a.err)
			require.NoError(t, b.err)
			require.Len(t, a.out.Rows, 1)
			require.Len(t, b.out.Rows, 1)
			assert.ElementsMatch(t, want, []ProspectOutcome{a.out.Rows[0].Outcome, b.out.Rows[0].Outcome})
			assert.Equal(t, a.out.Rows[0].AccountID, b.out.Rows[0].AccountID)
			assert.Equal(t, a.out.Rows[0].ContactID, b.out.Rows[0].ContactID)
		})
	}
}

// The prospects tables over a migrated Postgres: an account is the org's by
// domain and a contact by email (unique when set), another org's rows are
// absent and cannot be linked, the nullable links SET NULL only their own
// column (never org_id, which is part of the same composite key), a contact
// is in a campaign once, and DeleteContact cascades and suppresses.
func TestPGStoreProspects(t *testing.T) {
	env := storetest.New(t)
	st := NewStore(env.ORM)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	svc := New(Deps{Store: st, Gate: allowGate(orgA, orgB)})
	personB := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson}

	strategy, err := svc.CreateStrategy(ctx, person, CreateStrategyInput{Name: "Grow"})
	require.NoError(t, err)
	campaign, err := svc.CreateCampaign(ctx, person, CreateCampaignInput{Name: "Outbound", StrategyID: strategy.ID})
	require.NoError(t, err)
	strategyB, err := svc.CreateStrategy(ctx, personB, CreateStrategyInput{Name: "B"})
	require.NoError(t, err)
	campaignB, err := svc.CreateCampaign(ctx, personB, CreateCampaignInput{Name: "B", StrategyID: strategyB.ID})
	require.NoError(t, err)

	rows := []ProspectRow{
		{Account: &ProspectAccountInput{Name: "Acme", Domain: "Acme.example"}, Contact: &ProspectContactInput{Name: "Ann", Email: "Ann@Acme.example", ResearchMD: "Leads ML."}, Source: SourceApollo, SourceRef: "ap-1"},
		{Account: &ProspectAccountInput{Domain: "acme.example"}, Contact: &ProspectContactInput{Name: "Bo"}, Source: SourceApollo, SourceRef: "ap-2"},
	}
	first, err := svc.SaveProspects(ctx, agent, SaveProspectsInput{CampaignID: campaign.ID, Rows: rows})
	require.NoError(t, err)
	ann, bo := first.Rows[0], first.Rows[1]

	t.Run("upserts by domain and email: a re-run is unchanged, and the keys are unique when set", func(t *testing.T) {
		assert.Equal(t, []ProspectOutcome{OutcomeCreated, OutcomeCreated}, []ProspectOutcome{ann.Outcome, bo.Outcome})
		assert.Equal(t, ann.AccountID, bo.AccountID)
		again, err := svc.SaveProspects(ctx, agent, SaveProspectsInput{CampaignID: campaign.ID, Rows: rows})
		require.NoError(t, err)
		for i, r := range again.Rows {
			assert.Equal(t, OutcomeUnchanged, r.Outcome, i)
			assert.Equal(t, first.Rows[i].ContactID, r.ContactID, i)
		}
		acct, err := st.GetAccount(ctx, orgA, ann.AccountID)
		require.NoError(t, err)
		assert.Equal(t, []any{"acme.example", int32(1)}, []any{acct.Domain, acct.Revision}, "lower-cased, and an unchanged row is not written")

		err = st.CreateAccount(ctx, &store.GtmAccount{ID: "dup-acct", OrgID: orgA, Name: "Copy", Domain: "acme.example", Source: string(SourceWeb),
			Revision: 1, CreatedBy: "u", UpdatedBy: "u", CreatedAt: now, UpdatedAt: now})
		require.ErrorIs(t, err, ErrAccountExists)
		err = st.CreateContact(ctx, &store.GtmContact{ID: "dup-contact", OrgID: orgA, Name: "Copy", Email: "ann@acme.example", Source: string(SourceWeb),
			Revision: 1, CreatedBy: "u", UpdatedBy: "u", CreatedAt: now, UpdatedAt: now})
		require.ErrorIs(t, err, ErrContactExists)
		// Empty keys repeat freely.
		for _, id := range []string{"no-domain-1", "no-domain-2"} {
			require.NoError(t, st.CreateAccount(ctx, &store.GtmAccount{ID: id, OrgID: orgA, Name: "Nameless", Source: string(SourceWeb),
				Revision: 1, CreatedBy: "u", UpdatedBy: "u", CreatedAt: now, UpdatedAt: now}))
		}
		// The same domain and address are another org's own.
		b, err := svc.SaveProspects(ctx, personB, SaveProspectsInput{Rows: rows[:1]})
		require.NoError(t, err)
		assert.Equal(t, OutcomeCreated, b.Rows[0].Outcome)
		assert.NotEqual(t, ann.ContactID, b.Rows[0].ContactID)
	})

	t.Run("another org's rows are absent and cannot be linked", func(t *testing.T) {
		_, err := st.GetContact(ctx, orgB, ann.ContactID)
		require.ErrorIs(t, err, ErrNotFound)
		_, err = st.GetAccountByDomain(ctx, orgB, "nope.example")
		require.ErrorIs(t, err, ErrNotFound)
		err = st.CreateContact(ctx, &store.GtmContact{ID: "cross", OrgID: orgB, AccountID: &ann.AccountID, Name: "X", Source: string(SourceWeb),
			Revision: 1, CreatedBy: "u", UpdatedBy: "u", CreatedAt: now, UpdatedAt: now})
		var link *LinkError
		require.ErrorAs(t, err, &link)
		assert.Equal(t, "account_id", link.Field)
		err = st.CreateCampaignContact(ctx, newCampaignContact(person, campaignB.ID, ann.ContactID, ProspectNew, now))
		require.ErrorAs(t, err, &link)
		assert.Equal(t, "campaign_id", link.Field)
		_, err = svc.CreateItem(ctx, personB, CreateItemInput{Format: FormatEmail, Title: "Hi", ContactID: ann.ContactID})
		require.ErrorAs(t, err, &link)
		assert.Equal(t, "contact_id", link.Field)
		list, err := svc.ListContacts(ctx, personB, ListContactsInput{CampaignID: campaignB.ID})
		require.NoError(t, err)
		assert.Empty(t, list.Contacts)
	})

	t.Run("a contact is in a campaign once; lists filter by campaign status, search and source_ref", func(t *testing.T) {
		err := st.CreateCampaignContact(ctx, newCampaignContact(person, campaign.ID, ann.ContactID, ProspectNew, now))
		require.ErrorIs(t, err, ErrRevisionConflict)
		researched, err := svc.ListContacts(ctx, person, ListContactsInput{CampaignID: campaign.ID, Status: ProspectResearched})
		require.NoError(t, err)
		require.Len(t, researched.Contacts, 1)
		assert.Equal(t, ann.ContactID, researched.Contacts[0].ID)
		assert.Equal(t, ProspectResearched, researched.Contacts[0].Campaign.Status)
		assert.Equal(t, []string{"Acme", "acme.example"}, []string{researched.Contacts[0].AccountName, researched.Contacts[0].AccountDomain})
		found, err := svc.ListContacts(ctx, person, ListContactsInput{Query: "ANN@acme"})
		require.NoError(t, err)
		require.Len(t, found.Contacts, 1)
		byRef, err := svc.ListContacts(ctx, agent, ListContactsInput{SourceRef: "ap-2"})
		require.NoError(t, err)
		require.Len(t, byRef.Contacts, 1)
		assert.Equal(t, bo.ContactID, byRef.Contacts[0].ID)
		counts, err := st.CampaignContactCounts(ctx, orgA, campaign.ID)
		require.NoError(t, err)
		assert.ElementsMatch(t, []ContactCount{{Status: ProspectNew, Count: 1}, {Status: ProspectResearched, Count: 1}}, counts)
	})

	t.Run("an email for a contact moves it to DRAFTED and records the item, once it goes to the contact", func(t *testing.T) {
		it, err := svc.CreateItem(ctx, agent, CreateItemInput{Format: FormatColdOutreach, Title: "Hi Bo", CampaignID: campaign.ID, ContactID: bo.ContactID})
		require.NoError(t, err)
		assert.Equal(t, contactNotRecipientNote, it.ContactNote, "Bo has no address yet")
		link, err := st.GetCampaignContact(ctx, orgA, campaign.ID, bo.ContactID)
		require.NoError(t, err)
		assert.Equal(t, string(ProspectNew), link.Status)

		_, err = svc.UpsertContact(ctx, person, UpsertContactInput{ID: bo.ContactID, ExpectedRevision: 1, AccountID: bo.AccountID, Name: "Bo", Email: "bo@acme.example"})
		require.NoError(t, err)
		it, err = svc.UpdateItem(ctx, agent, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Title: ptr("Hi Bo!")})
		require.NoError(t, err)
		assert.Equal(t, []string{"bo@acme.example"}, it.EmailTo)
		link, err = st.GetCampaignContact(ctx, orgA, campaign.ID, bo.ContactID)
		require.NoError(t, err)
		assert.Equal(t, []string{string(ProspectDrafted), it.ID, string(ActorKindNameAgent)}, []string{link.Status, deref(link.LastItemID), link.StatusChangedByKind})
		assert.Equal(t, int32(2), link.Revision)
	})

	t.Run("SET NULL nulls the link and never org_id", func(t *testing.T) {
		// An item linked to the contact, then the item deleted: the campaign
		// row's last_item_id goes, the row stays in its org.
		it, err := svc.CreateItem(ctx, person, CreateItemInput{Format: FormatEmail, Title: "Hi Ann", CampaignID: campaign.ID, ContactID: ann.ContactID})
		require.NoError(t, err)
		_, err = env.ORM.Exec(ctx, `DELETE FROM gtm_items WHERE org_id = $1 AND id = $2`, orgA, it.ID)
		require.NoError(t, err)
		link, err := st.GetCampaignContact(ctx, orgA, campaign.ID, ann.ContactID)
		require.NoError(t, err)
		assert.Nil(t, link.LastItemID)
		assert.Equal(t, orgA, link.OrgID)

		// The account deleted: its contacts are unlinked and keep their org.
		_, err = env.ORM.Exec(ctx, `DELETE FROM gtm_accounts WHERE org_id = $1 AND id = $2`, orgA, ann.AccountID)
		require.NoError(t, err)
		c, err := st.GetContact(ctx, orgA, ann.ContactID)
		require.NoError(t, err)
		assert.Nil(t, c.AccountID)
		assert.Equal(t, orgA, c.OrgID)
	})

	t.Run("DeleteContact deletes its campaign rows, unlinks its items, scrubs its address from them and suppresses it", func(t *testing.T) {
		it, err := svc.CreateItem(ctx, person, CreateItemInput{
			Format: FormatEmail, Title: "Again", BodyMD: "Hello", EmailTo: []string{"ann@acme.example", "cc@other.example"}, CampaignID: campaign.ID, ContactID: ann.ContactID,
		})
		require.NoError(t, err)
		_, err = svc.DeleteContact(ctx, agent, DeleteContactInput{ID: ann.ContactID, Suppress: true})
		require.ErrorIs(t, err, ErrPersonOnly)
		res, err := svc.DeleteContact(ctx, person, DeleteContactInput{ID: ann.ContactID, Suppress: true})
		require.NoError(t, err)
		assert.Equal(t, "ann@acme.example", res.SuppressedEntry)

		_, err = st.GetContact(ctx, orgA, ann.ContactID)
		require.ErrorIs(t, err, ErrNotFound)
		_, err = st.GetCampaignContact(ctx, orgA, campaign.ID, ann.ContactID)
		require.ErrorIs(t, err, ErrNotFound, "CASCADE")
		row, err := st.GetItem(ctx, orgA, it.ID)
		require.NoError(t, err)
		assert.Nil(t, row.ContactID, "SET NULL (contact_id)")
		assert.Equal(t, orgA, row.OrgID)
		assert.Equal(t, []string{"cc@other.example"}, row.EmailTo, "only the contact's address is removed")
		assert.Equal(t, "Hello", row.BodyMd, "the body is left alone")
		assert.Equal(t, it.Revision+1, row.Revision)
		sup, err := st.ListSuppressions(ctx, orgA, 10)
		require.NoError(t, err)
		require.Len(t, sup, 1)
		assert.Equal(t, "ann@acme.example", sup[0].Entry)
		_, err = svc.DeleteContact(ctx, personB, DeleteContactInput{ID: bo.ContactID})
		require.ErrorIs(t, err, ErrNotFound, "another org's contact")
	})

	t.Run("DeleteContact scrubs a PAUSED item, leaves a held one and suppresses for it", func(t *testing.T) {
		mk := func(title string) Item {
			it, err := svc.CreateItem(ctx, person, CreateItemInput{
				Format: FormatEmail, Title: title, BodyMD: "Hello", EmailSubject: "Hi", EmailTo: []string{"bo@acme.example", "cc@other.example"}, ContactID: bo.ContactID,
			})
			require.NoError(t, err)
			return it
		}
		p := mk("Paused")
		p, err := svc.UpdateItem(ctx, person, UpdateItemInput{ID: p.ID, ExpectedRevision: p.Revision, Status: ptr(ItemPaused)})
		require.NoError(t, err)
		h := mk("Held")
		h, err = svc.UpdateItem(ctx, person, UpdateItemInput{ID: h.ID, ExpectedRevision: h.Revision, Status: ptr(ItemApproved)})
		require.NoError(t, err)
		require.NoError(t, st.HoldItemSend(ctx, orgA, h.ID, h.Revision, ApprovalHash(h), now))

		res, err := svc.DeleteContact(ctx, person, DeleteContactInput{ID: bo.ContactID})
		require.NoError(t, err)
		assert.Equal(t, []string{h.ID}, res.HeldItemIDs)
		assert.Equal(t, "bo@acme.example", res.SuppressedEntry)

		row, err := st.GetItem(ctx, orgA, p.ID)
		require.NoError(t, err)
		assert.Equal(t, []string{"cc@other.example"}, row.EmailTo)
		assert.Equal(t, string(ItemPaused), row.Status)
		assert.Equal(t, p.Revision+1, row.Revision)
		row, err = st.GetItem(ctx, orgA, h.ID)
		require.NoError(t, err)
		assert.Equal(t, []string{"bo@acme.example", "cc@other.example"}, row.EmailTo, "held: frozen")
		assert.Equal(t, h.Revision, row.Revision)
		assert.Nil(t, row.ContactID)
		sup, err := st.ListSuppressions(ctx, orgA, 10)
		require.NoError(t, err)
		var entries []string
		for _, s := range sup {
			entries = append(entries, s.Entry)
		}
		assert.Contains(t, entries, "bo@acme.example")
	})

	t.Run("the CHECKs back the service's rules", func(t *testing.T) {
		base := func() *store.GtmContact {
			return &store.GtmContact{ID: "chk", OrgID: orgA, Name: "X", Source: string(SourceWeb), Revision: 1, CreatedBy: "u", UpdatedBy: "u", CreatedAt: now, UpdatedAt: now}
		}
		for name, mut := range map[string]func(*store.GtmContact){
			"upper-case email":   func(c *store.GtmContact) { c.Email = "X@acme.example" },
			"no name, no email":  func(c *store.GtmContact) { c.Name = "" },
			"unknown source":     func(c *store.GtmContact) { c.Source = "GTM_PROSPECT_SOURCE_NOPE" },
			"segment not a slug": func(c *store.GtmContact) { c.Segment = "Not A Slug" },
		} {
			c := base()
			mut(c)
			err := st.CreateContact(ctx, c)
			require.ErrorIs(t, err, ErrInvalidArgument, name)
		}
	})
}
