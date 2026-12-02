// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// prospectCampaign makes a campaign of orgA for the prospects tests.
func (f *fixture) prospectCampaign(t *testing.T) Campaign {
	t.Helper()
	c, err := f.svc.CreateCampaign(ctx(), person, CreateCampaignInput{Name: "Outbound", StrategyID: f.strategy(t, person)})
	require.NoError(t, err)
	return c
}

// prospect saves one contact (at an account) through SaveProspects and
// returns its result.
func (f *fixture) prospect(t *testing.T, a Actor, campaignID, name, email, domain string) ProspectRowResult {
	t.Helper()
	row := ProspectRow{Contact: &ProspectContactInput{Name: name, Email: email}, Source: SourceWeb}
	if domain != "" {
		row.Account = &ProspectAccountInput{Domain: domain}
	}
	res, err := f.svc.SaveProspects(ctx(), a, SaveProspectsInput{CampaignID: campaignID, Rows: []ProspectRow{row}})
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	require.Empty(t, res.Rows[0].Error)
	return res.Rows[0]
}

// An account's domain suppressed after an email to its contact was approved
// stops every send of it, card and auto, even when the recipient's own
// domain is another; a contact at an unrelated account still sends.
func TestSuppression_AccountDomainAtSend(t *testing.T) {
	f := newFixture(t)
	f.emailRule(t, nil) // allows example.com recipients
	// approvedFor is an approved email to to, linked to contact.
	approvedFor := func(contact, to string) Item {
		t.Helper()
		it, err := f.svc.CreateItem(ctx(), person, CreateItemInput{Format: FormatEmail, Title: "Mail", BodyMD: "Hello",
			EmailTo: []string{to}, EmailSubject: "News", ContactID: contact})
		require.NoError(t, err)
		it, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
		require.NoError(t, err)
		return it
	}
	// Ann's address is at example.com; her account is eu.acme.example, and
	// the entry is its parent.
	ann := f.prospect(t, agent, "", "Ann", "ann@example.com", "eu.acme.example")
	bo := f.prospect(t, agent, "", "Bo", "bo@example.com", "other.example")
	annCard := approvedFor(ann.ContactID, "ann@example.com")
	annAuto := approvedFor(ann.ContactID, "ann@example.com")
	boAuto := approvedFor(bo.ContactID, "bo@example.com")
	// The auto-sends' grants are taken before the entry is added.
	_, err := f.evaluate(annAuto, "c-ann")
	require.NoError(t, err)
	_, err = f.evaluate(boAuto, "c-bo")
	require.NoError(t, err)

	_, err = f.svc.AddSuppression(ctx(), person, "acme.example")
	require.NoError(t, err)

	t.Run("the card is refused before it is raised and at its send", func(t *testing.T) {
		require.ErrorIs(t, f.svc.CheckSuppression(ctx(), agent, annCard.ID), ErrContactSuppressed)
		_, err := f.svc.SendItemEmail(ctx(), agent, f.send(annCard))
		require.ErrorIs(t, err, ErrContactSuppressed)
		got, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: annCard.ID})
		require.NoError(t, err)
		assert.Equal(t, ItemApproved, got.Status)
		assert.Empty(t, got.ApprovalHash, "refused before the hold")
		assert.Equal(t, []string{"ann@example.com"}, got.EmailTo, "recipients are never changed")
	})
	t.Run("the auto-send is refused at its claim, and a new evaluation refuses it", func(t *testing.T) {
		_, err := f.autoSend(annAuto, "c-ann")
		require.ErrorIs(t, err, ErrContactSuppressed, "the hold checks the contact as the list stands")
		_, err = f.evaluate(annAuto, "c-ann-2")
		assert.Contains(t, refusal(t, err).Reason, "contact is on the suppression list")
	})
	assert.Zero(t, f.email.CallCount("Send"), "nothing went to Ann")

	t.Run("a contact at an unrelated account still sends", func(t *testing.T) {
		require.NoError(t, f.svc.CheckSuppression(ctx(), agent, boAuto.ID))
		sent, err := f.autoSend(boAuto, "c-bo")
		require.NoError(t, err)
		assert.Equal(t, ItemSent, sent.Status)
		assert.Equal(t, 1, f.email.CallCount("Send"))
	})
}

func (f *fixture) campaignContact(t *testing.T, campaignID, contactID string) CampaignContact {
	t.Helper()
	c, err := f.svc.GetContact(ctx(), person, GetContactInput{ID: contactID, CampaignID: campaignID})
	require.NoError(t, err)
	require.NotNil(t, c.Campaign, "the contact is in the campaign")
	return *c.Campaign
}

func TestProspectsMethodsAreNotFoundWhenTheGateRefuses(t *testing.T) {
	methods := map[string]func(Service, Actor) error{
		"ListAccounts": func(s Service, a Actor) error { _, err := s.ListAccounts(ctx(), a, ListAccountsInput{}); return err },
		"UpsertAccount": func(s Service, a Actor) error {
			_, err := s.UpsertAccount(ctx(), a, UpsertAccountInput{Name: "Acme"})
			return err
		},
		"ListContacts": func(s Service, a Actor) error { _, err := s.ListContacts(ctx(), a, ListContactsInput{}); return err },
		"GetContact":   func(s Service, a Actor) error { _, err := s.GetContact(ctx(), a, GetContactInput{ID: "x"}); return err },
		"UpsertContact": func(s Service, a Actor) error {
			_, err := s.UpsertContact(ctx(), a, UpsertContactInput{Name: "Ann"})
			return err
		},
		"DeleteContact": func(s Service, a Actor) error {
			_, err := s.DeleteContact(ctx(), a, DeleteContactInput{ID: "x"})
			return err
		},
		"AddContactsToCampaign": func(s Service, a Actor) error {
			_, err := s.AddContactsToCampaign(ctx(), a, AddContactsToCampaignInput{CampaignID: "c", ContactIDs: []string{"x"}})
			return err
		},
		"SetCampaignContactStatus": func(s Service, a Actor) error {
			_, err := s.SetCampaignContactStatus(ctx(), a, SetCampaignContactStatusInput{CampaignID: "c", ContactID: "x", ExpectedRevision: 1, Status: ProspectMeeting})
			return err
		},
		"SaveProspects": func(s Service, a Actor) error {
			_, err := s.SaveProspects(ctx(), a, SaveProspectsInput{Rows: []ProspectRow{{Contact: &ProspectContactInput{Name: "Ann"}}}})
			return err
		},
		"ImportContactsCSV": func(s Service, a Actor) error {
			_, err := s.ImportContactsCSV(ctx(), a, ImportContactsCSVInput{CSV: "email\nann@example.com"})
			return err
		},
	}
	for name, call := range methods {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			svc := New(Deps{Store: f.store, Gate: allowGate("another-org")})
			for _, a := range []Actor{person, agent} {
				err := call(svc, a)
				require.ErrorIs(t, err, ErrNotFound)
				assert.Equal(t, "not found", err.Error())
			}
			assert.Empty(t, f.store.pr().contacts, "nothing written behind the gate")
		})
	}
}

func TestProspectIdentityAndOrgs(t *testing.T) {
	f := newFixture(t)
	first := f.prospect(t, agent, "", "Ann Lee", "Ann@Example.com", "Example.com")
	assert.Equal(t, OutcomeCreated, first.Outcome)

	t.Run("an account is the org's by domain, a contact by email", func(t *testing.T) {
		again := f.prospect(t, agent, "", "Ann Lee", "ann@example.com", "www.example.com")
		assert.Equal(t, ProspectRowResult{AccountID: first.AccountID, ContactID: first.ContactID, Outcome: OutcomeUnchanged}, again)
		_, err := f.svc.UpsertAccount(ctx(), person, UpsertAccountInput{Name: "Copy", Domain: "example.com"})
		require.ErrorIs(t, err, ErrAccountExists)
		_, err = f.svc.UpsertContact(ctx(), person, UpsertContactInput{Name: "Copy", Email: "ANN@example.com"})
		require.ErrorIs(t, err, ErrContactExists)
	})
	t.Run("another org neither sees nor links them", func(t *testing.T) {
		b := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson}
		_, err := f.svc.GetContact(ctx(), b, GetContactInput{ID: first.ContactID})
		require.ErrorIs(t, err, ErrNotFound)
		list, err := f.svc.ListContacts(ctx(), b, ListContactsInput{})
		require.NoError(t, err)
		assert.Empty(t, list.Contacts)
		_, err = f.svc.UpsertContact(ctx(), b, UpsertContactInput{Name: "Bo", AccountID: first.AccountID})
		var link *LinkError
		require.ErrorAs(t, err, &link)
		assert.Equal(t, "account_id", link.Field)
		// The same address is another org's own contact.
		own := f.prospect(t, b, "", "Ann Lee", "ann@example.com", "example.com")
		assert.Equal(t, OutcomeCreated, own.Outcome)
		assert.NotEqual(t, first.ContactID, own.ContactID)
	})
}

func TestSaveProspects(t *testing.T) {
	t.Run("batches of 1 to 25 rows", func(t *testing.T) {
		f := newFixture(t)
		rows := make([]ProspectRow, MaxProspectBatch+1)
		for i := range rows {
			rows[i] = ProspectRow{Contact: &ProspectContactInput{Name: fmt.Sprintf("P%d", i)}}
		}
		_, err := f.svc.SaveProspects(ctx(), agent, SaveProspectsInput{Rows: rows})
		require.ErrorIs(t, err, ErrInvalidArgument)
		_, err = f.svc.SaveProspects(ctx(), agent, SaveProspectsInput{})
		require.ErrorIs(t, err, ErrInvalidArgument)
		res, err := f.svc.SaveProspects(ctx(), agent, SaveProspectsInput{Rows: rows[:MaxProspectBatch]})
		require.NoError(t, err)
		assert.Len(t, res.Rows, MaxProspectBatch)
	})
	t.Run("a re-run is unchanged, research joins as RESEARCHED, and a row's error fails it alone", func(t *testing.T) {
		f := newFixture(t)
		c := f.prospectCampaign(t)
		in := SaveProspectsInput{CampaignID: c.ID, Rows: []ProspectRow{
			{Account: &ProspectAccountInput{Name: "Acme", Domain: "acme.example"}, Contact: &ProspectContactInput{Name: "Ann", Email: "ann@acme.example", ResearchMD: "Leads ML."}, Source: SourceApollo, SourceRef: "apollo-p-1"},
			{Account: &ProspectAccountInput{Name: "Acme", Domain: "acme.example"}, Contact: &ProspectContactInput{Name: "Bo"}, Source: SourceApollo, SourceRef: "apollo-p-2"},
			{Contact: &ProspectContactInput{Name: "Cy", Email: "not an address"}},
			{Account: &ProspectAccountInput{Domain: "acme.example"}},
		}}
		res, err := f.svc.SaveProspects(ctx(), agent, in)
		require.NoError(t, err)
		outcomes := func(rows []ProspectRowResult) []ProspectOutcome {
			var out []ProspectOutcome
			for _, r := range rows {
				out = append(out, r.Outcome)
			}
			return out
		}
		assert.Equal(t, []ProspectOutcome{OutcomeCreated, OutcomeCreated, OutcomeFailed, OutcomeUnchanged}, outcomes(res.Rows))
		assert.Equal(t, res.Rows[0].AccountID, res.Rows[1].AccountID, "one account by domain")
		assert.Equal(t, []ProspectStatus{ProspectResearched, ProspectNew}, []ProspectStatus{res.Rows[0].Status, res.Rows[1].Status})
		assert.Contains(t, res.Rows[2].Error, "email")
		stored, err := f.svc.GetContact(ctx(), person, GetContactInput{ID: res.Rows[0].ContactID})
		require.NoError(t, err)
		assert.Equal(t, []string{string(SourceApollo), "apollo-p-1"}, []string{string(stored.Source), stored.SourceRef})

		again, err := f.svc.SaveProspects(ctx(), agent, in)
		require.NoError(t, err)
		assert.Equal(t, []ProspectOutcome{OutcomeUnchanged, OutcomeUnchanged, OutcomeFailed, OutcomeUnchanged}, outcomes(again.Rows))
		assert.Equal(t, res.Rows[1].ContactID, again.Rows[1].ContactID, "matched by account and name")

		// Enriched later: the Apollo id finds the contact, which takes its
		// email, and research moves it from NEW to RESEARCHED.
		enriched, err := f.svc.SaveProspects(ctx(), agent, SaveProspectsInput{CampaignID: c.ID, Rows: []ProspectRow{
			{Contact: &ProspectContactInput{Name: "Bo B.", Email: "bo@acme.example", ResearchMD: "Runs infra."}, Source: SourceApollo, SourceRef: "apollo-p-2"},
		}})
		require.NoError(t, err)
		assert.Equal(t, ProspectRowResult{AccountID: res.Rows[1].AccountID, ContactID: res.Rows[1].ContactID, Outcome: OutcomeUpdated, Status: ProspectResearched}, enriched.Rows[0])
		refs, err := f.svc.ListContacts(ctx(), agent, ListContactsInput{SourceRef: "apollo-p-2"})
		require.NoError(t, err)
		require.Len(t, refs.Contacts, 1)
		assert.Equal(t, "bo@acme.example", refs.Contacts[0].Email)
	})
	t.Run("the suppressed flag is computed from the list: address, +tag, domain and parent domain", func(t *testing.T) {
		f := newFixture(t)
		for _, e := range []string{"ann@acme.example", "blocked.example"} {
			_, err := f.svc.AddSuppression(ctx(), person, e)
			require.NoError(t, err)
		}
		res, err := f.svc.SaveProspects(ctx(), agent, SaveProspectsInput{Rows: []ProspectRow{
			{Contact: &ProspectContactInput{Email: "Ann+news@acme.example"}},
			{Contact: &ProspectContactInput{Email: "bo@mail.blocked.example"}},
			{Account: &ProspectAccountInput{Domain: "blocked.example"}, Contact: &ProspectContactInput{Name: "No Address"}},
			{Account: &ProspectAccountInput{Domain: "sub.blocked.example"}},
			{Contact: &ProspectContactInput{Email: "cy@acme.example"}},
		}})
		require.NoError(t, err)
		var flags []bool
		for _, r := range res.Rows {
			flags = append(flags, r.Suppressed)
		}
		assert.Equal(t, []bool{true, true, true, true, false}, flags)
		list, err := f.svc.ListAccounts(ctx(), person, ListAccountsInput{})
		require.NoError(t, err)
		for _, a := range list.Accounts {
			assert.True(t, a.Suppressed, a.Domain)
		}
	})
	t.Run("an agent never records an import", func(t *testing.T) {
		f := newFixture(t)
		res, err := f.svc.SaveProspects(ctx(), agent, SaveProspectsInput{Rows: []ProspectRow{{Contact: &ProspectContactInput{Name: "Ann"}, Source: SourceImport}}})
		require.NoError(t, err)
		assert.Equal(t, OutcomeFailed, res.Rows[0].Outcome)
		assert.Contains(t, res.Rows[0].Error, "source")
	})
	t.Run("a campaign of another org is a link error, and nothing is saved", func(t *testing.T) {
		f := newFixture(t)
		_, err := f.svc.SaveProspects(ctx(), agent, SaveProspectsInput{CampaignID: "nope", Rows: []ProspectRow{{Contact: &ProspectContactInput{Name: "Ann"}}}})
		var link *LinkError
		require.ErrorAs(t, err, &link)
		assert.Empty(t, f.store.pr().contacts)
	})
}

func TestCampaignContactStatusRules(t *testing.T) {
	set := func(f *fixture, a Actor, cc CampaignContact, to ProspectStatus, reason string) (CampaignContact, error) {
		return f.svc.SetCampaignContactStatus(ctx(), a, SetCampaignContactStatusInput{
			CampaignID: cc.CampaignID, ContactID: cc.ContactID, ExpectedRevision: cc.Revision, Status: to, Reason: reason,
		})
	}
	// at puts a fresh contact in a campaign at status from (a person's move).
	at := func(t *testing.T, from ProspectStatus) (*fixture, CampaignContact) {
		f := newFixture(t)
		c := f.prospectCampaign(t)
		p := f.prospect(t, agent, c.ID, "Ann", "ann@acme.example", "")
		cc := f.campaignContact(t, c.ID, p.ContactID)
		if from != ProspectNew {
			var err error
			cc, err = set(f, person, cc, from, "")
			require.NoError(t, err)
		}
		return f, cc
	}
	agentMay := []struct{ from, to ProspectStatus }{
		{ProspectNew, ProspectResearched}, {ProspectResearched, ProspectResearched},
		{ProspectNew, ProspectNotAFit}, {ProspectResearched, ProspectNotAFit}, {ProspectDrafted, ProspectNotAFit},
	}
	for _, m := range agentMay {
		t.Run("an agent moves "+prospectWord(m.from)+" to "+prospectWord(m.to), func(t *testing.T) {
			f, cc := at(t, m.from)
			got, err := set(f, agent, cc, m.to, "Not in the segment.")
			require.NoError(t, err)
			assert.Equal(t, m.to, got.Status)
			assert.Equal(t, ActorKindNameAgent, got.StatusChangedByKind)
			assert.Equal(t, cc.Revision+1, got.Revision)
		})
	}
	agentMayNot := []struct{ from, to ProspectStatus }{
		{ProspectNew, ProspectMeeting}, {ProspectNew, ProspectDrafted}, {ProspectNew, ProspectSent}, {ProspectNew, ProspectReplied},
		{ProspectResearched, ProspectNew}, {ProspectDrafted, ProspectResearched}, {ProspectNotAFit, ProspectResearched},
		{ProspectSent, ProspectNotAFit}, {ProspectReplied, ProspectNotAFit}, {ProspectMeeting, ProspectResearched}, {ProspectSent, ProspectSent},
	}
	for _, m := range agentMayNot {
		t.Run("an agent may not move "+prospectWord(m.from)+" to "+prospectWord(m.to), func(t *testing.T) {
			f, cc := at(t, m.from)
			_, err := set(f, agent, cc, m.to, "because")
			require.ErrorIs(t, err, ErrPersonOnly)
			got, err := set(f, person, cc, m.to, "")
			require.NoError(t, err, "a person may")
			assert.Equal(t, ActorKindNamePerson, got.StatusChangedByKind)
		})
	}
	t.Run("an agent's NOT_A_FIT needs a reason; a stale revision is a conflict", func(t *testing.T) {
		f, cc := at(t, ProspectNew)
		_, err := set(f, agent, cc, ProspectNotAFit, "  ")
		require.ErrorIs(t, err, ErrInvalidArgument)
		_, err = set(f, agent, cc, ProspectNotAFit, "Agency, not a buyer.")
		require.NoError(t, err)
		_, err = set(f, person, cc, ProspectMeeting, "")
		var conflict *RevisionConflictError
		require.ErrorAs(t, err, &conflict)
	})
}

func TestSendContactAccountSuppressedAfterApproval(t *testing.T) {
	for _, auto := range []bool{false, true} {
		t.Run(fmt.Sprintf("auto=%t", auto), func(t *testing.T) {
			f := newFixture(t)
			f.emailRule(t, func(set *AutoRuleSettings) { set.AllowedDomains = []string{"personal.example"} })
			p := f.prospect(t, agent, "", "Ann", "ann@personal.example", "acme.example")
			it, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{
				Format: FormatEmail, Title: "Hi Ann", BodyMD: "Hello", EmailSubject: "Hi", ContactID: p.ContactID,
			})
			require.NoError(t, err)
			it, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
			require.NoError(t, err)
			if auto {
				_, err = f.evaluate(it, "c1")
				require.NoError(t, err)
			}
			_, err = f.svc.AddSuppression(ctx(), person, "acme.example")
			require.NoError(t, err)
			if auto {
				_, err = f.autoSend(it, "c1")
			} else {
				_, err = f.svc.SendItemEmail(ctx(), agent, f.send(it))
			}
			require.ErrorIs(t, err, ErrContactSuppressed)
			assert.Zero(t, f.email.CallCount("Send"))
			got, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
			require.NoError(t, err)
			assert.Equal(t, it.EmailTo, got.EmailTo)
			assert.Equal(t, ItemApproved, got.Status)
		})
	}
}

func TestItemsForContacts(t *testing.T) {
	t.Run("an email for a contact gets its address and moves it to DRAFTED, then SENT; never back", func(t *testing.T) {
		f := newFixture(t)
		c := f.prospectCampaign(t)
		p := f.prospect(t, agent, c.ID, "Ann", "ann@acme.example", "acme.example")
		it, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{
			Format: FormatColdOutreach, Title: "Hi Ann", BodyMD: "Hello", EmailSubject: "Hi", CampaignID: c.ID, ContactID: p.ContactID,
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"ann@acme.example"}, it.EmailTo)
		assert.Equal(t, p.ContactID, it.ContactID)
		cc := f.campaignContact(t, c.ID, p.ContactID)
		assert.Equal(t, []string{string(ProspectDrafted), it.ID}, []string{string(cc.Status), cc.LastItemID})

		// Given recipients are kept.
		other, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatEmail, Title: "Cc", EmailTo: []string{"team@acme.example"}, ContactID: p.ContactID})
		require.NoError(t, err)
		assert.Equal(t, []string{"team@acme.example"}, other.EmailTo)

		approved, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
		require.NoError(t, err)
		_, err = f.svc.SendItemEmail(ctx(), agent, f.send(approved))
		require.NoError(t, err)
		assert.Equal(t, ProspectSent, f.campaignContact(t, c.ID, p.ContactID).Status)

		// A later draft for the same contact does not move it back.
		_, err = f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatColdOutreach, Title: "Follow up", CampaignID: c.ID, ContactID: p.ContactID})
		require.NoError(t, err)
		assert.Equal(t, ProspectSent, f.campaignContact(t, c.ID, p.ContactID).Status)
	})
	t.Run("a draft leaves NOT_A_FIT where it is; a contact not in the campaign joins at DRAFTED", func(t *testing.T) {
		f := newFixture(t)
		c := f.prospectCampaign(t)
		p := f.prospect(t, agent, c.ID, "Ann", "ann@acme.example", "")
		cc := f.campaignContact(t, c.ID, p.ContactID)
		_, err := f.svc.SetCampaignContactStatus(ctx(), agent, SetCampaignContactStatusInput{CampaignID: c.ID, ContactID: p.ContactID, ExpectedRevision: cc.Revision, Status: ProspectNotAFit, Reason: "Competitor."})
		require.NoError(t, err)
		_, err = f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatEmail, Title: "Hi", CampaignID: c.ID, ContactID: p.ContactID})
		require.NoError(t, err)
		assert.Equal(t, ProspectNotAFit, f.campaignContact(t, c.ID, p.ContactID).Status)

		loose := f.prospect(t, agent, "", "Bo", "bo@acme.example", "")
		_, err = f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatEmail, Title: "Hi Bo", CampaignID: c.ID, ContactID: loose.ContactID})
		require.NoError(t, err)
		assert.Equal(t, ProspectDrafted, f.campaignContact(t, c.ID, loose.ContactID).Status)
	})
	t.Run("an email for a suppressed contact is refused; pausing one and a non-email item are not", func(t *testing.T) {
		f := newFixture(t)
		c := f.prospectCampaign(t)
		p := f.prospect(t, agent, c.ID, "Ann", "ann@acme.example", "acme.example")
		draft, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatEmail, Title: "Hi", CampaignID: c.ID, ContactID: p.ContactID})
		require.NoError(t, err)
		_, err = f.svc.AddSuppression(ctx(), person, "acme.example")
		require.NoError(t, err)

		_, err = f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatColdOutreach, Title: "Hi again", CampaignID: c.ID, ContactID: p.ContactID})
		require.ErrorIs(t, err, ErrContactSuppressed)
		_, err = f.svc.CreateItem(ctx(), person, CreateItemInput{Format: FormatEmail, Title: "Hi", EmailTo: []string{"x@other.example"}, ContactID: p.ContactID})
		require.ErrorIs(t, err, ErrContactSuppressed, "a person too, whatever the recipients")
		_, err = f.svc.UpdateItem(ctx(), agent, UpdateItemInput{ID: draft.ID, ExpectedRevision: draft.Revision, Title: ptr("Edited")})
		require.ErrorIs(t, err, ErrContactSuppressed)
		_, err = f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatShortPost, Title: "A post about them", ContactID: p.ContactID})
		require.NoError(t, err, "only an email is drafted to a contact")
		paused, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: draft.ID, ExpectedRevision: draft.Revision, Status: ptr(ItemPaused)})
		require.NoError(t, err)
		assert.Equal(t, ItemPaused, paused.Status)

		list, err := f.svc.ListContacts(ctx(), agent, ListContactsInput{CampaignID: c.ID})
		require.NoError(t, err)
		require.Len(t, list.Contacts, 1)
		assert.True(t, list.Contacts[0].Suppressed)
	})
	t.Run("a contact of another org is a link error", func(t *testing.T) {
		f := newFixture(t)
		b := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson}
		p := f.prospect(t, b, "", "Ann", "ann@acme.example", "")
		_, err := f.svc.CreateItem(ctx(), person, CreateItemInput{Format: FormatEmail, Title: "Hi", ContactID: p.ContactID})
		var link *LinkError
		require.ErrorAs(t, err, &link)
		assert.Equal(t, "contact_id", link.Field)
	})
}

func TestImportContactsCSV(t *testing.T) {
	t.Run("a person's act", func(t *testing.T) {
		f := newFixture(t)
		_, err := f.svc.ImportContactsCSV(ctx(), agent, ImportContactsCSVInput{CSV: "email\nann@example.com"})
		require.ErrorIs(t, err, ErrPersonOnly)
	})
	t.Run("a malformed file is refused whole", func(t *testing.T) {
		f := newFixture(t)
		big := "email\n" + strings.Repeat("a@example.com\n", MaxImportRows+1)
		for name, csv := range map[string]string{
			"empty":            "  ",
			"unknown column":   "email,phone\na@example.com,1",
			"repeated column":  "email,Email\na@example.com,b@example.com",
			"no email or name": "title,company\nCEO,Acme",
			"short row":        "email,name\na@example.com",
			"stray quote":      "email,name\na@example.com,Ann \"the\" Lee",
			"no rows":          "email,name\n",
			"too many rows":    big,
		} {
			_, err := f.svc.ImportContactsCSV(ctx(), person, ImportContactsCSVInput{CSV: csv})
			require.ErrorIs(t, err, ErrInvalidArgument, name)
		}
		assert.Empty(t, f.store.pr().contacts)
	})
	t.Run("each row is reported, a bad one fails alone, and a re-run is unchanged", func(t *testing.T) {
		f := newFixture(t)
		c := f.prospectCampaign(t)
		_, err := f.svc.AddSuppression(ctx(), person, "zed@acme.example")
		require.NoError(t, err)
		csv := "\uFEFFEmail,Name,Company,Domain,Segment\n" +
			"Ann@Acme.example,Ann Lee,Acme,acme.example,ml-leads\n" +
			"nope,Bad Row,,,\n" +
			"zed@acme.example,Zed,Acme,acme.example,\n" +
			",Cy Only,,,Not A Slug\n" +
			"\"bo@acme.example\",\"Bo, Jr.\",Acme,acme.example,\n"
		res, err := f.svc.ImportContactsCSV(ctx(), person, ImportContactsCSVInput{CSV: csv, CampaignID: c.ID, Segment: "imported"})
		require.NoError(t, err)
		require.Len(t, res.Rows, 5)
		var lines []int
		var outcomes []ProspectOutcome
		for _, r := range res.Rows {
			lines = append(lines, r.Line)
			outcomes = append(outcomes, r.Outcome)
		}
		assert.Equal(t, []int{2, 3, 4, 5, 6}, lines)
		assert.Equal(t, []ProspectOutcome{OutcomeCreated, OutcomeFailed, OutcomeCreated, OutcomeFailed, OutcomeCreated}, outcomes)
		assert.Equal(t, []int{3, 0, 0, 2}, []int{res.Created, res.Updated, res.Unchanged, res.Failed})
		assert.True(t, res.Rows[2].Suppressed)
		assert.Equal(t, res.Rows[0].AccountID, res.Rows[4].AccountID)
		ann, err := f.svc.GetContact(ctx(), person, GetContactInput{ID: res.Rows[0].ContactID, CampaignID: c.ID})
		require.NoError(t, err)
		assert.Equal(t, []string{"ann@acme.example", "ml-leads", string(SourceImport), string(ProspectNew)}, []string{ann.Email, ann.Segment, string(ann.Source), string(ann.Campaign.Status)})
		bo, err := f.svc.GetContact(ctx(), person, GetContactInput{ID: res.Rows[4].ContactID})
		require.NoError(t, err)
		assert.Equal(t, []string{"Bo, Jr.", "imported"}, []string{bo.Name, bo.Segment})

		again, err := f.svc.ImportContactsCSV(ctx(), person, ImportContactsCSVInput{CSV: csv, CampaignID: c.ID, Segment: "imported"})
		require.NoError(t, err)
		assert.Equal(t, []int{0, 0, 3, 2}, []int{again.Created, again.Updated, again.Unchanged, again.Failed})
	})
}

func TestDeleteContact(t *testing.T) {
	f := newFixture(t)
	c := f.prospectCampaign(t)
	p := f.prospect(t, agent, c.ID, "Ann", "Ann+Promo@Acme.example", "")
	it, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatEmail, Title: "Hi", CampaignID: c.ID, ContactID: p.ContactID})
	require.NoError(t, err)
	// Unsent items for the contact: a draft to Ann and a colleague, and an
	// approved one to Ann (in another spelling). A sent one is a record.
	shared, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{
		Format: FormatEmail, Title: "Both", BodyMD: "Hello both", EmailSubject: "Hi", EmailTo: []string{"ANN@acme.example", "bo@acme.example"}, ContactID: p.ContactID,
	})
	require.NoError(t, err)
	approved, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatEmail, Title: "Approved", BodyMD: "Hello", EmailSubject: "Hi", CampaignID: c.ID, ContactID: p.ContactID})
	require.NoError(t, err)
	approved, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: approved.ID, ExpectedRevision: approved.Revision, Status: ptr(ItemApproved)})
	require.NoError(t, err)
	sentItem, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatEmail, Title: "Sent", BodyMD: "Hello", EmailSubject: "Hi", CampaignID: c.ID, ContactID: p.ContactID})
	require.NoError(t, err)
	sentItem, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: sentItem.ID, ExpectedRevision: sentItem.Revision, Status: ptr(ItemApproved)})
	require.NoError(t, err)
	_, err = f.svc.SendItemEmail(ctx(), person, f.send(sentItem))
	require.NoError(t, err)

	_, err = f.svc.DeleteContact(ctx(), agent, DeleteContactInput{ID: p.ContactID})
	require.ErrorIs(t, err, ErrPersonOnly)
	res, err := f.svc.DeleteContact(ctx(), person, DeleteContactInput{ID: p.ContactID, Suppress: true})
	require.NoError(t, err)
	assert.Equal(t, "ann@acme.example", res.SuppressedEntry, "the +tag is dropped, as the list stores it")

	_, err = f.svc.GetContact(ctx(), person, GetContactInput{ID: p.ContactID})
	require.ErrorIs(t, err, ErrNotFound)
	list, err := f.svc.ListContacts(ctx(), person, ListContactsInput{CampaignID: c.ID})
	require.NoError(t, err)
	assert.Empty(t, list.Contacts, "its campaign rows went with it")
	got, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
	require.NoError(t, err)
	assert.Empty(t, got.ContactID, "its items are unlinked")
	assert.Empty(t, got.EmailTo, "its address is gone from its unsent items")

	got, err = f.svc.GetItem(ctx(), person, GetItemInput{ID: shared.ID})
	require.NoError(t, err)
	assert.Equal(t, []string{"bo@acme.example"}, got.EmailTo, "only that address goes, in any spelling")
	assert.Equal(t, "Hello both", got.BodyMD, "the body is left alone")
	got, err = f.svc.GetItem(ctx(), person, GetItemInput{ID: approved.ID})
	require.NoError(t, err)
	assert.Empty(t, got.EmailTo)
	assert.Equal(t, ItemReview, got.Status, "an approved item whose recipients changed needs a new approval")
	got, err = f.svc.GetItem(ctx(), person, GetItemInput{ID: sentItem.ID})
	require.NoError(t, err)
	assert.Equal(t, []string{"ann+promo@acme.example"}, got.EmailTo, "a sent item is a record")

	// The suppression entry still stops a send that names the address again.
	again, err := f.svc.CreateItem(ctx(), person, CreateItemInput{Format: FormatEmail, Title: "Again", EmailTo: []string{"ann@acme.example"}})
	require.NoError(t, err)
	err = f.svc.CheckSuppression(ctx(), person, again.ID)
	require.ErrorIs(t, err, ErrRecipientSuppressed, "and nothing is sent to the address again")
	_, err = f.svc.DeleteContact(ctx(), person, DeleteContactInput{ID: p.ContactID})
	require.ErrorIs(t, err, ErrNotFound)
}

func TestDeleteContactScrubsPausedAndReportsHeld(t *testing.T) {
	t.Run("a PAUSED item is scrubbed and stays PAUSED; nothing is suppressed unasked", func(t *testing.T) {
		f := newFixture(t)
		p := f.prospect(t, agent, "", "Ann", "ann@acme.example", "")
		it, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{
			Format: FormatEmail, Title: "Hi", BodyMD: "Hello", EmailSubject: "Hi", EmailTo: []string{"ann@acme.example", "bo@acme.example"}, ContactID: p.ContactID,
		})
		require.NoError(t, err)
		paused, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemPaused)})
		require.NoError(t, err)

		res, err := f.svc.DeleteContact(ctx(), person, DeleteContactInput{ID: p.ContactID})
		require.NoError(t, err)
		assert.Equal(t, DeleteContactResult{}, res)
		got, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
		require.NoError(t, err)
		assert.Equal(t, []string{"bo@acme.example"}, got.EmailTo)
		assert.Equal(t, ItemPaused, got.Status)
		assert.Equal(t, paused.Revision+1, got.Revision)
		assert.Equal(t, "Hello", got.BodyMD)
		sup, err := f.svc.ListSuppressions(ctx(), person)
		require.NoError(t, err)
		assert.Empty(t, sup)
	})
	t.Run("a held item is left as it is and reported, and the address is suppressed so a released hold cannot send to it", func(t *testing.T) {
		f := newFixture(t)
		p := f.prospect(t, agent, "", "Ann", "Ann+x@acme.example", "")
		it, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatEmail, Title: "Hi", BodyMD: "Hello", EmailSubject: "Hi", ContactID: p.ContactID})
		require.NoError(t, err)
		approved, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
		require.NoError(t, err)
		f.email.SendFunc = func(context.Context, Actor, EmailRun, EmailMessage) (SendResult, error) {
			return SendResult{}, errors.New("timeout")
		}
		_, err = f.svc.SendItemEmail(ctx(), agent, f.send(approved))
		require.ErrorIs(t, err, ErrSendInDoubt)
		// Another of her items, not held, is scrubbed as before.
		draft, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatEmail, Title: "Later", ContactID: p.ContactID})
		require.NoError(t, err)

		res, err := f.svc.DeleteContact(ctx(), person, DeleteContactInput{ID: p.ContactID})
		require.NoError(t, err)
		assert.Equal(t, []string{it.ID}, res.HeldItemIDs)
		assert.Equal(t, "ann@acme.example", res.SuppressedEntry, "suppressed though not asked: a held item still names her")
		held, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
		require.NoError(t, err)
		assert.Equal(t, []string{"ann+x@acme.example"}, held.EmailTo, "a held item is frozen")
		assert.Equal(t, approved.Revision, held.Revision)
		got, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: draft.ID})
		require.NoError(t, err)
		assert.Empty(t, got.EmailTo)

		// The send did not go out: the hold is released, and a new approval
		// still cannot reach her.
		f.pastInFlight()
		released, err := f.svc.ResolveInDoubtSend(ctx(), person, ResolveInDoubtSendInput{ItemID: it.ID, ApprovalHash: held.ApprovalHash})
		require.NoError(t, err)
		f.email.SendFunc = sendsAs("gmail-2")
		_, err = f.svc.SendItemEmail(ctx(), person, f.send(released))
		require.ErrorIs(t, err, ErrRecipientSuppressed)
	})
}

func TestContactStatusMovesOnlyForTheRecipient(t *testing.T) {
	f := newFixture(t)
	c := f.prospectCampaign(t)
	ann := f.prospect(t, agent, c.ID, "Ann", "ann@acme.example", "")
	bo := f.prospect(t, agent, c.ID, "Bo", "bo@acme.example", "")
	noAddr := f.prospect(t, agent, c.ID, "Cy", "", "")

	// An email to Bo, linked to Ann: kept, Ann not moved, and the save says why.
	wrong, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{
		Format: FormatColdOutreach, Title: "Hi", BodyMD: "Hello", EmailSubject: "Hi", EmailTo: []string{"bo@acme.example"}, CampaignID: c.ID, ContactID: ann.ContactID,
	})
	require.NoError(t, err)
	assert.Equal(t, contactNotRecipientNote, wrong.ContactNote)
	assert.Equal(t, ProspectNew, f.campaignContact(t, c.ID, ann.ContactID).Status)
	assert.Equal(t, ProspectNew, f.campaignContact(t, c.ID, bo.ContactID).Status, "nor the person it does go to")

	// Sent as it is: still not Ann's.
	approved, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: wrong.ID, ExpectedRevision: wrong.Revision, Status: ptr(ItemApproved)})
	require.NoError(t, err)
	_, err = f.svc.SendItemEmail(ctx(), agent, f.send(approved))
	require.NoError(t, err)
	assert.Equal(t, ProspectNew, f.campaignContact(t, c.ID, ann.ContactID).Status)

	// A contact with no address never moves.
	none, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatEmail, Title: "Hi Cy", EmailTo: []string{"cy@acme.example"}, CampaignID: c.ID, ContactID: noAddr.ContactID})
	require.NoError(t, err)
	assert.NotEmpty(t, none.ContactNote)
	assert.Equal(t, ProspectNew, f.campaignContact(t, c.ID, noAddr.ContactID).Status)

	// Ann among the recipients, spelled with a +tag and capitals: DRAFTED, then SENT.
	right, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{
		Format: FormatEmail, Title: "Hi Ann", BodyMD: "Hello", EmailSubject: "Hi", EmailTo: []string{"bo@acme.example", "Ann+news@Acme.example"}, CampaignID: c.ID, ContactID: ann.ContactID,
	})
	require.NoError(t, err)
	assert.Empty(t, right.ContactNote)
	assert.Equal(t, ProspectDrafted, f.campaignContact(t, c.ID, ann.ContactID).Status)
	// Edited to drop her: the item is kept, she stays DRAFTED (never back), and the save says so.
	edited, err := f.svc.UpdateItem(ctx(), agent, UpdateItemInput{ID: right.ID, ExpectedRevision: right.Revision, EmailTo: &[]string{"bo@acme.example"}})
	require.NoError(t, err)
	assert.Equal(t, contactNotRecipientNote, edited.ContactNote)
	edited, err = f.svc.UpdateItem(ctx(), agent, UpdateItemInput{ID: right.ID, ExpectedRevision: edited.Revision, EmailTo: &[]string{"ann@acme.example"}})
	require.NoError(t, err)
	approved, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: right.ID, ExpectedRevision: edited.Revision, Status: ptr(ItemApproved)})
	require.NoError(t, err)
	_, err = f.svc.SendItemEmail(ctx(), agent, f.send(approved))
	require.NoError(t, err)
	assert.Equal(t, ProspectSent, f.campaignContact(t, c.ID, ann.ContactID).Status)
}

func TestStepCountersCountProspects(t *testing.T) {
	f := newFixture(t)
	c, steps := f.stepsCampaign(t, person, TemplateOutreach)
	assert.Nil(t, stepByKind(t, steps, StepKindResearch).Progress, "no counter before any contact")
	for i, name := range []string{"Ann", "Bo", "Cy", "Di"} {
		row := ProspectRow{Contact: &ProspectContactInput{Name: name}}
		if i < 2 {
			row.Contact.ResearchMD = "Researched."
		}
		_, err := f.svc.SaveProspects(ctx(), agent, SaveProspectsInput{CampaignID: c.ID, Rows: []ProspectRow{row}})
		require.NoError(t, err)
	}
	list, err := f.svc.ListContacts(ctx(), person, ListContactsInput{CampaignID: c.ID, Status: ProspectNew})
	require.NoError(t, err)
	require.Len(t, list.Contacts, 2)
	cc := list.Contacts[0].Campaign
	_, err = f.svc.SetCampaignContactStatus(ctx(), agent, SetCampaignContactStatusInput{CampaignID: c.ID, ContactID: cc.ContactID, ExpectedRevision: cc.Revision, Status: ProspectNotAFit, Reason: "No budget."})
	require.NoError(t, err)

	steps, err = f.svc.ListCampaignSteps(ctx(), person, ListCampaignStepsInput{CampaignID: c.ID})
	require.NoError(t, err)
	assert.Equal(t, &StepProgress{Done: 4, Unit: "found"}, stepByKind(t, steps, StepKindFind).Progress)
	assert.Equal(t, &StepProgress{Done: 2, Total: 3, Unit: "researched"}, stepByKind(t, steps, StepKindResearch).Progress)
}
