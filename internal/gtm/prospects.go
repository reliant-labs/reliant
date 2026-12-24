// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/store"
)

// Prospects: the companies (accounts) and people (contacts) an org reaches
// out to, and where each contact stands in each campaign (gtm_accounts,
// gtm_contacts, gtm_campaign_contacts).
//
// Identity: an account is the org's by its domain (lower-cased) when it has
// one; a contact by its email (lower-cased) when it has one. Batch upserts
// (SaveProspects, ImportContactsCSV) match a contact by email, then by its
// source_ref, then by its account and name, so a re-run finds what an
// earlier one stored and reports it unchanged.
//
// Who may do what: a person does anything here. An agent creates and edits
// accounts and contacts (never as source IMPORT), adds contacts to
// campaigns, and sets a contact's campaign status to RESEARCHED (from NEW)
// or NOT_A_FIT with a reason (before SENT); checkProspectMove has the rule.
// DRAFTED and SENT are set automatically (advanceProspect) by an email-type
// item's save and send; REPLIED will be by a recorded reply (the reply
// ingest PR calls advanceProspect with ProspectReplied). Deleting a contact
// and importing a CSV are a person's.
//
// Suppression is computed, never stored: a contact is suppressed when its
// address, or its address's or its account's domain (or a parent of it), is
// on gtm_suppressions (suppressedBy, domainSuppressed). An email-type item
// for a suppressed contact is refused at save (ErrContactSuppressed), and
// so is every send of one, card or auto, in the send's hold transaction
// (checkSuppressed, autoSendCheck): an entry added after approval counts.

// ProspectSource is where an account or contact was found.
type ProspectSource string

// ProspectSource values.
const (
	SourceApollo ProspectSource = "GTM_PROSPECT_SOURCE_APOLLO"
	SourceWeb    ProspectSource = "GTM_PROSPECT_SOURCE_WEB"
	SourcePerson ProspectSource = "GTM_PROSPECT_SOURCE_PERSON"
	SourceImport ProspectSource = "GTM_PROSPECT_SOURCE_IMPORT"
	SourceCRM    ProspectSource = "GTM_PROSPECT_SOURCE_CRM"
)

// ProspectStatus is where a contact stands in a campaign.
type ProspectStatus string

// ProspectStatus values.
const (
	ProspectNew        ProspectStatus = "GTM_PROSPECT_STATUS_NEW"
	ProspectResearched ProspectStatus = "GTM_PROSPECT_STATUS_RESEARCHED"
	ProspectDrafted    ProspectStatus = "GTM_PROSPECT_STATUS_DRAFTED"
	ProspectSent       ProspectStatus = "GTM_PROSPECT_STATUS_SENT"
	ProspectReplied    ProspectStatus = "GTM_PROSPECT_STATUS_REPLIED"
	ProspectMeeting    ProspectStatus = "GTM_PROSPECT_STATUS_MEETING"
	ProspectNotAFit    ProspectStatus = "GTM_PROSPECT_STATUS_NOT_A_FIT"
)

// ProspectOutcome is what an upsert of one row did.
type ProspectOutcome string

// ProspectOutcome values.
const (
	OutcomeCreated   ProspectOutcome = "GTM_PROSPECT_OUTCOME_CREATED"
	OutcomeUpdated   ProspectOutcome = "GTM_PROSPECT_OUTCOME_UPDATED"
	OutcomeUnchanged ProspectOutcome = "GTM_PROSPECT_OUTCOME_UNCHANGED"
	OutcomeFailed    ProspectOutcome = "GTM_PROSPECT_OUTCOME_FAILED"
)

var (
	prospectSources  = []ProspectSource{SourceApollo, SourceWeb, SourcePerson, SourceImport, SourceCRM}
	prospectStatuses = []ProspectStatus{ProspectNew, ProspectResearched, ProspectDrafted, ProspectSent, ProspectReplied, ProspectMeeting, ProspectNotAFit}
	// agentSources are the sources an agent records: what it found, or what
	// the person told it (PERSON), never an import.
	agentSources = []ProspectSource{SourceApollo, SourceWeb, SourcePerson, SourceCRM}
	segmentSlug  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
)

const (
	// MaxProspectTextLen caps an account's or contact's notes_md and
	// research_md.
	MaxProspectTextLen = 20000
	// MaxProspectBatch caps SaveProspects' rows.
	MaxProspectBatch = 25
	// MaxImportRows caps ImportContactsCSV's data rows, and MaxImportBytes
	// its file.
	MaxImportRows  = 1000
	MaxImportBytes = 2000000
	// MaxCampaignContactsAdd caps AddContactsToCampaign's contacts.
	MaxCampaignContactsAdd = 500
	// MaxStatusReasonLen caps a campaign contact's status_reason.
	MaxStatusReasonLen = 2000
	// DefaultProspectPageSize and MaxProspectPageSize page ListAccounts and
	// ListContacts.
	DefaultProspectPageSize = 50
	MaxProspectPageSize     = 200

	maxProspectNameLen  = 300
	maxSourceRefLen     = 200
	maxCRMSystemLen     = 64
	maxCRMIDLen         = 200
	maxProspectQueryLen = 200
	maxEmailLen         = 320
	maxDomainLen        = 253
)

var (
	// ErrAccountExists is an account domain the org already holds
	// (AlreadyExists).
	ErrAccountExists = svcerr.AlreadyExists("an account with this domain already exists")
	// ErrContactExists is a contact address the org already holds
	// (AlreadyExists).
	ErrContactExists = svcerr.AlreadyExists("a contact with this email address already exists")
	// ErrContactSourceRefExists is a source key (source and source_ref)
	// another contact of the org holds (AlreadyExists).
	ErrContactSourceRefExists = svcerr.AlreadyExists("a contact with this source and source_ref already exists")
	// ErrContactSuppressed is an email-type item saved or sent for a
	// contact on the org's suppression list, by its address or its
	// account's domain (FailedPrecondition): nothing is drafted or sent to
	// them, an email approved before the entry was added included.
	ErrContactSuppressed = svcerr.FailedPrecondition("this contact is on the org's suppression list (their address, or their account's domain), so no email can be drafted or sent to them; a person must remove the entry in GTM Settings > Approvals first")
)

// Account is a company the org prospects.
type Account struct {
	ID         string
	OrgID      string
	Name       string
	Domain     string
	Website    string
	NotesMD    string
	ResearchMD string
	Source     ProspectSource
	SourceRef  string
	SourceURL  string
	CRMSystem  string
	CRMID      string
	Revision   int32
	CreatedBy  string
	UpdatedBy  string
	CreatedAt  time.Time
	UpdatedAt  time.Time
	// Suppressed is computed: the domain (or a parent) is on the list.
	Suppressed bool
}

// Contact is a person the org prospects.
type Contact struct {
	ID          string
	OrgID       string
	AccountID   string
	Name        string
	Title       string
	Email       string
	LinkedInURL string
	Segment     string
	NotesMD     string
	ResearchMD  string
	Source      ProspectSource
	SourceRef   string
	SourceURL   string
	CRMSystem   string
	CRMID       string
	Revision    int32
	CreatedBy   string
	UpdatedBy   string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	// Suppressed is computed: the address, its domain or the account's
	// domain is on the list.
	Suppressed bool
	// AccountName and AccountDomain are the account's, for display.
	AccountName   string
	AccountDomain string
	// Campaign is the contact in the campaign a list named; nil otherwise.
	Campaign *CampaignContact
	// SourceRefDuplicateOf is the older contact with the same source key,
	// for a duplicate found when the key became unique (a person merges
	// them); "" otherwise.
	SourceRefDuplicateOf string
	// WorkAttempts are the contact's rows in GTM workflows' ledgers
	// (work.go), by workflow key.
	WorkAttempts []WorkAttempt
}

// CampaignContact is a contact in a campaign.
type CampaignContact struct {
	OrgID               string
	CampaignID          string
	ContactID           string
	Status              ProspectStatus
	StatusReason        string
	LastItemID          string
	StatusChangedBy     string
	StatusChangedByKind ActorKindName
	StatusChangedAt     time.Time
	Revision            int32
	CreatedBy           string
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// ContactCount is how many of a campaign's contacts are at a status.
type ContactCount struct {
	Status ProspectStatus
	Count  int
}

// AccountFilter is what Store.ListAccounts matches.
type AccountFilter struct {
	OrgID string
	// Search matches the name or domain, case-insensitively.
	Search        string
	Limit, Offset int
}

// ContactFilter is what Store.ListContacts matches.
type ContactFilter struct {
	OrgID string
	// CampaignID, when set, keeps the campaign's contacts; Status, the ones
	// at that status there.
	CampaignID string
	Status     ProspectStatus
	// Segment, when non-nil, keeps that segment ("" for none).
	Segment *string
	// Search matches the name, email or title, case-insensitively.
	Search        string
	AccountID     string
	SourceRef     string
	Limit, Offset int
}

// ListAccountsInput is the input to Service.ListAccounts.
type ListAccountsInput struct {
	Query     string
	PageSize  int
	PageToken string
}

// ListAccountsResult is a page of accounts.
type ListAccountsResult struct {
	Accounts      []Account
	NextPageToken string
}

// UpsertAccountInput is the input to Service.UpsertAccount: ID "" creates
// (ExpectedRevision 0); otherwise every field is written, CRMSystem and
// CRMID only when non-nil. Source is create-only ("" is PERSON for a
// person, WEB for an agent).
type UpsertAccountInput struct {
	ID               string
	ExpectedRevision int32
	Name             string
	Domain           string
	Website          string
	NotesMD          string
	ResearchMD       string
	Source           ProspectSource
	SourceRef        string
	SourceURL        string
	CRMSystem        *string
	CRMID            *string
}

// UpsertAccountResult is the account as stored.
type UpsertAccountResult struct {
	Account Account
	Created bool
}

// ListContactsInput is the input to Service.ListContacts. Status needs
// CampaignID.
type ListContactsInput struct {
	CampaignID string
	Status     ProspectStatus
	Segment    *string
	Query      string
	AccountID  string
	SourceRef  string
	PageSize   int
	PageToken  string
}

// ListContactsResult is a page of contacts.
type ListContactsResult struct {
	Contacts      []Contact
	NextPageToken string
}

// UpsertContactInput is UpsertAccountInput for a contact.
type UpsertContactInput struct {
	ID               string
	ExpectedRevision int32
	// AccountID "" is none.
	AccountID   string
	Name        string
	Title       string
	Email       string
	LinkedInURL string
	Segment     string
	NotesMD     string
	ResearchMD  string
	Source      ProspectSource
	SourceRef   string
	SourceURL   string
	CRMSystem   *string
	CRMID       *string
}

// UpsertContactResult is the contact as stored.
type UpsertContactResult struct {
	Contact Contact
	Created bool
}

// DeleteContactInput is the input to Service.DeleteContact.
type DeleteContactInput struct {
	ID string
	// Suppress also puts the contact's address on the suppression list.
	Suppress bool
}

// DeleteContactResult says what was suppressed.
type DeleteContactResult struct {
	// SuppressedEntry is the entry added; "" for none. It is set when the
	// delete asked to suppress, and also when HeldItemIDs is not empty.
	SuppressedEntry string
	// HeldItemIDs are the contact's items held by a send in doubt that
	// still name its address: frozen, so not scrubbed. Its address was
	// suppressed so that none of them can send to it once a person
	// resolves the send; they need that person's attention.
	HeldItemIDs []string
}

// AddContactsToCampaignInput is the input to Service.AddContactsToCampaign.
type AddContactsToCampaignInput struct {
	CampaignID string
	ContactIDs []string
}

// AddContactsToCampaignResult is what was added.
type AddContactsToCampaignResult struct {
	Added             []CampaignContact
	AlreadyInCampaign int
}

// SetCampaignContactStatusInput is the input to
// Service.SetCampaignContactStatus.
type SetCampaignContactStatusInput struct {
	CampaignID       string
	ContactID        string
	ExpectedRevision int32
	Status           ProspectStatus
	// Reason replaces the stored reason; an agent's NOT_A_FIT needs one.
	Reason string
}

// --- accounts ---

// ListAccounts lists the org's accounts, newest first.
func (s *service) ListAccounts(ctx context.Context, actor Actor, in ListAccountsInput) (ListAccountsResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ListAccountsResult{}, err
	}
	limit, offset, err := page(in.PageSize, in.PageToken, DefaultProspectPageSize, MaxProspectPageSize)
	if err != nil {
		return ListAccountsResult{}, err
	}
	if err := checkLen("q", in.Query, 0, maxProspectQueryLen); err != nil {
		return ListAccountsResult{}, err
	}
	rows, err := s.store.ListAccounts(ctx, AccountFilter{OrgID: actor.OrgID, Search: strings.TrimSpace(in.Query), Limit: limit, Offset: offset})
	if err != nil {
		return ListAccountsResult{}, err
	}
	rows, next := nextToken(rows, limit, offset)
	sup, err := s.store.ListSuppressions(ctx, actor.OrgID, 0)
	if err != nil {
		return ListAccountsResult{}, err
	}
	out := ListAccountsResult{Accounts: make([]Account, 0, len(rows)), NextPageToken: next}
	for _, r := range rows {
		out.Accounts = append(out.Accounts, accountFromRow(r, sup))
	}
	return out, nil
}

// UpsertAccount creates an account or replaces one at the revision read.
func (s *service) UpsertAccount(ctx context.Context, actor Actor, in UpsertAccountInput) (UpsertAccountResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return UpsertAccountResult{}, err
	}
	domain, err := normalizeAccountDomain(in.Domain, "")
	if err != nil {
		return UpsertAccountResult{}, err
	}
	if err := firstErr(
		checkLen("name", in.Name, 1, maxProspectNameLen),
		checkURL("website", in.Website),
		checkLen("notes_md", in.NotesMD, 0, MaxProspectTextLen),
		checkLen("research_md", in.ResearchMD, 0, MaxProspectTextLen),
		checkLen("source_ref", NormalizeSourceRef(in.SourceRef), 0, maxSourceRefLen),
		checkURL("source_url", in.SourceURL),
		checkCRM(in.CRMSystem, in.CRMID),
	); err != nil {
		return UpsertAccountResult{}, err
	}
	source, err := createSource(actor, in.Source, in.ID == "")
	if err != nil {
		return UpsertAccountResult{}, err
	}
	var out UpsertAccountResult
	err = s.store.InTx(ctx, func(ctx context.Context) error {
		now := s.now()
		// synced is what the CRM has of an existing row, to queue its
		// upsert only when that changes; nil for a new row.
		var synced *crmAccountFields
		var row *store.GtmAccount
		if in.ID == "" {
			if in.ExpectedRevision != 0 {
				return invalid("expected_revision", "0 creates an account")
			}
			row = &store.GtmAccount{
				ID: ulid.Make().String(), OrgID: actor.OrgID, Source: string(source), Revision: 1,
				CreatedBy: actor.UserID, CreatedAt: now,
			}
		} else {
			if err := checkRevision(in.ExpectedRevision); err != nil {
				return err
			}
			cur, err := s.store.GetAccount(ctx, actor.OrgID, in.ID)
			if err != nil {
				return s.notFound(ctx, err, "account", in.ID)
			}
			if cur.Revision != in.ExpectedRevision {
				return conflict(in.ID, in.ExpectedRevision, cur.Revision)
			}
			was := crmAccountFieldsOf(cur)
			synced = &was
			row = cur
		}
		row.Name, row.Domain, row.Website = strings.TrimSpace(in.Name), domain, in.Website
		row.NotesMd, row.ResearchMd = in.NotesMD, in.ResearchMD
		row.SourceRef, row.SourceURL = NormalizeSourceRef(in.SourceRef), in.SourceURL
		if in.CRMSystem != nil {
			row.CrmSystem = *in.CRMSystem
		}
		if in.CRMID != nil {
			row.CrmID = *in.CRMID
		}
		row.UpdatedBy, row.UpdatedAt = actor.UserID, now
		if in.ID == "" {
			if err := s.store.CreateAccount(ctx, row); err != nil {
				return err
			}
		} else if err := s.store.UpdateAccount(ctx, row, in.ExpectedRevision); err != nil {
			return s.writeErr(err, in.ID, in.ExpectedRevision, func() (int32, error) {
				cur, err := s.store.GetAccount(ctx, actor.OrgID, in.ID)
				if err != nil {
					return 0, err
				}
				return cur.Revision, nil
			})
		}
		stored, err := s.store.GetAccount(ctx, actor.OrgID, row.ID)
		if err != nil {
			return s.notFound(ctx, err, "account", row.ID)
		}
		if synced == nil || *synced != crmAccountFieldsOf(stored) {
			if err := s.crmAccountChanged(ctx, stored); err != nil {
				return err
			}
		}
		sup, err := s.store.ListSuppressions(ctx, actor.OrgID, 0)
		if err != nil {
			return err
		}
		out = UpsertAccountResult{Account: accountFromRow(stored, sup), Created: in.ID == ""}
		return nil
	})
	if err != nil {
		return UpsertAccountResult{}, err
	}
	return out, nil
}

// --- contacts ---

// ListContacts lists the org's contacts, newest first; naming a campaign
// lists its contacts, each with its status there.
func (s *service) ListContacts(ctx context.Context, actor Actor, in ListContactsInput) (ListContactsResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ListContactsResult{}, err
	}
	limit, offset, err := page(in.PageSize, in.PageToken, DefaultProspectPageSize, MaxProspectPageSize)
	if err != nil {
		return ListContactsResult{}, err
	}
	if in.Status != "" {
		if !slices.Contains(prospectStatuses, in.Status) {
			return ListContactsResult{}, invalid("status", "unknown status")
		}
		if in.CampaignID == "" {
			return ListContactsResult{}, invalid("status", "a status is a campaign's: name the campaign")
		}
	}
	if err := firstErr(
		checkLen("q", in.Query, 0, maxProspectQueryLen),
		checkLen("source_ref", in.SourceRef, 0, maxSourceRefLen),
	); err != nil {
		return ListContactsResult{}, err
	}
	if in.CampaignID != "" {
		if _, err := s.store.GetCampaign(ctx, actor.OrgID, in.CampaignID); err != nil {
			return ListContactsResult{}, s.notFound(ctx, err, "campaign", in.CampaignID)
		}
	}
	rows, err := s.store.ListContacts(ctx, ContactFilter{
		OrgID: actor.OrgID, CampaignID: in.CampaignID, Status: in.Status, Segment: in.Segment,
		Search: strings.TrimSpace(in.Query), AccountID: in.AccountID, SourceRef: in.SourceRef, Limit: limit, Offset: offset,
	})
	if err != nil {
		return ListContactsResult{}, err
	}
	rows, next := nextToken(rows, limit, offset)
	contacts, err := s.contactsOut(ctx, actor.OrgID, in.CampaignID, rows)
	if err != nil {
		return ListContactsResult{}, err
	}
	return ListContactsResult{Contacts: contacts, NextPageToken: next}, nil
}

// contactsOut is rows as Contacts: each with its account's name and domain,
// whether it is suppressed, and its row in campaignID when set.
func (s *service) contactsOut(ctx context.Context, orgID, campaignID string, rows []*store.GtmContact) ([]Contact, error) {
	out := make([]Contact, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	var accountIDs, contactIDs []string
	for _, r := range rows {
		contactIDs = append(contactIDs, r.ID)
		if r.AccountID != nil && !slices.Contains(accountIDs, *r.AccountID) {
			accountIDs = append(accountIDs, *r.AccountID)
		}
	}
	accounts := map[string]*store.GtmAccount{}
	if len(accountIDs) > 0 {
		rows, err := s.store.GetAccountsByID(ctx, orgID, accountIDs)
		if err != nil {
			return nil, err
		}
		for _, a := range rows {
			accounts[a.ID] = a
		}
	}
	links := map[string]*store.GtmCampaignContact{}
	if campaignID != "" {
		rows, err := s.store.ListCampaignContacts(ctx, orgID, campaignID, contactIDs)
		if err != nil {
			return nil, err
		}
		for _, l := range rows {
			links[l.ContactID] = l
		}
	}
	sup, err := s.store.ListSuppressions(ctx, orgID, 0)
	if err != nil {
		return nil, err
	}
	work := map[string][]WorkAttempt{}
	attempts, err := s.store.ListSubjectWorkAttempts(ctx, orgID, WorkSubjectContact, contactIDs)
	if err != nil {
		return nil, err
	}
	for _, a := range attempts {
		work[a.SubjectID] = append(work[a.SubjectID], workAttemptFromRow(a))
	}
	for _, r := range rows {
		var acct *store.GtmAccount
		if r.AccountID != nil {
			acct = accounts[*r.AccountID]
		}
		c := contactFromRow(r, acct, sup)
		c.WorkAttempts = work[r.ID]
		if l, ok := links[r.ID]; ok {
			cc := campaignContactFromRow(l)
			c.Campaign = &cc
		}
		out = append(out, c)
	}
	return out, nil
}

// contactOut is one contact as contactsOut makes it, with no campaign.
func (s *service) contactOut(ctx context.Context, orgID string, row *store.GtmContact) (Contact, error) {
	out, err := s.contactsOut(ctx, orgID, "", []*store.GtmContact{row})
	if err != nil {
		return Contact{}, err
	}
	return out[0], nil
}

// GetContactInput is the input to Service.GetContact.
type GetContactInput struct {
	ID string
	// CampaignID, when set, attaches the contact's row in that campaign
	// (Contact.Campaign, nil when it is not in it).
	CampaignID string
}

// GetContact returns one of the org's contacts.
func (s *service) GetContact(ctx context.Context, actor Actor, in GetContactInput) (Contact, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Contact{}, err
	}
	if err := checkID("id", in.ID); err != nil {
		return Contact{}, err
	}
	row, err := s.store.GetContact(ctx, actor.OrgID, in.ID)
	if err != nil {
		return Contact{}, s.notFound(ctx, err, "contact", in.ID)
	}
	if in.CampaignID != "" {
		if _, err := s.store.GetCampaign(ctx, actor.OrgID, in.CampaignID); err != nil {
			return Contact{}, s.notFound(ctx, err, "campaign", in.CampaignID)
		}
	}
	out, err := s.contactsOut(ctx, actor.OrgID, in.CampaignID, []*store.GtmContact{row})
	if err != nil {
		return Contact{}, err
	}
	return out[0], nil
}

// UpsertContact creates a contact or replaces one at the revision read.
func (s *service) UpsertContact(ctx context.Context, actor Actor, in UpsertContactInput) (UpsertContactResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return UpsertContactResult{}, err
	}
	email, err := normalizeEmail(in.Email)
	if err != nil {
		return UpsertContactResult{}, err
	}
	if err := firstErr(checkContactFields(in.Name, in.Title, email, in.LinkedInURL, in.Segment, in.NotesMD, in.ResearchMD),
		checkLen("source_ref", NormalizeSourceRef(in.SourceRef), 0, maxSourceRefLen),
		checkURL("source_url", in.SourceURL),
		checkCRM(in.CRMSystem, in.CRMID),
	); err != nil {
		return UpsertContactResult{}, err
	}
	source, err := createSource(actor, in.Source, in.ID == "")
	if err != nil {
		return UpsertContactResult{}, err
	}
	var out UpsertContactResult
	err = s.store.InTx(ctx, func(ctx context.Context) error {
		if err := s.checkAccountLink(ctx, actor.OrgID, in.AccountID); err != nil {
			return err
		}
		now := s.now()
		// synced is what the CRM has of an existing row, to queue its
		// upsert only when that changes; nil for a new row.
		var synced *crmContactFields
		var row *store.GtmContact
		if in.ID == "" {
			if in.ExpectedRevision != 0 {
				return invalid("expected_revision", "0 creates a contact")
			}
			row = &store.GtmContact{
				ID: ulid.Make().String(), OrgID: actor.OrgID, Source: string(source), Revision: 1,
				CreatedBy: actor.UserID, CreatedAt: now,
			}
		} else {
			if err := checkRevision(in.ExpectedRevision); err != nil {
				return err
			}
			cur, err := s.store.GetContact(ctx, actor.OrgID, in.ID)
			if err != nil {
				return s.notFound(ctx, err, "contact", in.ID)
			}
			if cur.Revision != in.ExpectedRevision {
				return conflict(in.ID, in.ExpectedRevision, cur.Revision)
			}
			was := crmContactFieldsOf(cur)
			synced = &was
			row = cur
		}
		row.AccountID = strPtrOrNil(in.AccountID)
		row.Name, row.Title, row.Email = strings.TrimSpace(in.Name), strings.TrimSpace(in.Title), email
		row.LinkedinURL, row.Segment = in.LinkedInURL, in.Segment
		row.NotesMd, row.ResearchMd = in.NotesMD, in.ResearchMD
		// A key stored before normalization keeps its stored form when it
		// is the same key: the unique index holds whichever form is there.
		if ref := NormalizeSourceRef(in.SourceRef); ref != NormalizeSourceRef(row.SourceRef) {
			row.SourceRef = ref
		}
		row.SourceURL = in.SourceURL
		if in.CRMSystem != nil {
			row.CrmSystem = *in.CRMSystem
		}
		if in.CRMID != nil {
			row.CrmID = *in.CRMID
		}
		row.UpdatedBy, row.UpdatedAt = actor.UserID, now
		if in.ID == "" {
			if err := s.store.CreateContact(ctx, row); err != nil {
				return err
			}
		} else if err := s.store.UpdateContact(ctx, row, in.ExpectedRevision); err != nil {
			return s.writeErr(err, in.ID, in.ExpectedRevision, func() (int32, error) {
				cur, err := s.store.GetContact(ctx, actor.OrgID, in.ID)
				if err != nil {
					return 0, err
				}
				return cur.Revision, nil
			})
		}
		stored, err := s.store.GetContact(ctx, actor.OrgID, row.ID)
		if err != nil {
			return s.notFound(ctx, err, "contact", row.ID)
		}
		if synced == nil || *synced != crmContactFieldsOf(stored) {
			if err := s.crmContactChanged(ctx, stored); err != nil {
				return err
			}
		}
		c, err := s.contactOut(ctx, actor.OrgID, stored)
		if err != nil {
			return err
		}
		out = UpsertContactResult{Contact: c, Created: in.ID == ""}
		return nil
	})
	if err != nil {
		return UpsertContactResult{}, err
	}
	return out, nil
}

// DeleteContact hard-deletes a contact and its campaign rows, unlinks its
// items (removing its address from their recipients while they are unsent:
// scrubContactAddress), and with Suppress, or when an item held by a send
// in doubt still names the address, puts the address on the suppression
// list, in one transaction: a person's act.
func (s *service) DeleteContact(ctx context.Context, actor Actor, in DeleteContactInput) (DeleteContactResult, error) {
	if err := s.requirePerson(ctx, actor, "delete a contact"); err != nil {
		return DeleteContactResult{}, err
	}
	if err := checkID("id", in.ID); err != nil {
		return DeleteContactResult{}, err
	}
	var out DeleteContactResult
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		out = DeleteContactResult{}
		row, err := s.store.GetContact(ctx, actor.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "contact", in.ID)
		}
		if row.Email != "" {
			if out.HeldItemIDs, err = s.scrubContactAddress(ctx, actor.OrgID, row); err != nil {
				return err
			}
		}
		// TODO(N1/N7): delete the contact's stored messages too
		// (gtm_email_messages, the thread capture of N1 and the reply ingest
		// of N7), when those tables land: DeleteContact is the hard delete of
		// a person's data (gtm-next-plan §5.6, lawful basis).
		// A held item keeps the address (it is frozen until a person
		// resolves its send, and its contact link is about to go): the
		// suppression list is then the one guard left between a released
		// hold and a send to someone the org deleted, so it is added
		// whether or not the person asked.
		if (in.Suppress || len(out.HeldItemIDs) > 0) && row.Email != "" {
			entry, err := normalizeSuppression(row.Email)
			if err != nil {
				return err
			}
			if err := s.store.AddSuppression(ctx, &store.GtmSuppression{OrgID: actor.OrgID, Entry: entry, CreatedBy: actor.UserID, CreatedAt: s.now()}); err != nil {
				return err
			}
			out.SuppressedEntry = entry
		}
		// The workflows' ledgers name it too: its rows go with it.
		if err := s.store.DeleteSubjectWorkAttempts(ctx, actor.OrgID, WorkSubjectContact, in.ID); err != nil {
			return err
		}
		return s.notFound(ctx, s.store.DeleteContact(ctx, actor.OrgID, in.ID), "contact", in.ID)
	})
	if err != nil {
		return DeleteContactResult{}, err
	}
	return out, nil
}

// scrubContactAddress removes c's address (compared as suppression compares
// it) from email_to of c's unsent items: DRAFT, REVIEW, APPROVED and PAUSED
// ones (a PAUSED one can return to DRAFT and be approved again). Only that
// recipient goes; the body and every other recipient stay; the revision
// moves. An APPROVED item whose recipients change drops to REVIEW, as any
// content change does, so its old approval cannot send it; a PAUSED one
// stays PAUSED. A SENT item is a record and is left alone. An item held by
// a send in doubt is frozen (its hold's hash binds the recipients), so it is
// not changed: the ids of those that name the address are returned for the
// caller to suppress it and report them.
func (s *service) scrubContactAddress(ctx context.Context, orgID string, c *store.GtmContact) ([]string, error) {
	id := c.ID
	items, err := s.store.ListItems(ctx, ItemFilter{OrgID: orgID, ContactID: &id})
	if err != nil {
		return nil, err
	}
	addr := suppressionAddress(c.Email)
	var heldIDs []string
	for _, it := range items {
		st := ItemStatus(it.Status)
		if st != ItemDraft && st != ItemReview && st != ItemApproved && st != ItemPaused {
			continue
		}
		kept := slices.DeleteFunc(slices.Clone(it.EmailTo), func(to string) bool { return suppressionAddress(to) == addr })
		if len(kept) == len(it.EmailTo) {
			continue
		}
		if held(it) {
			heldIDs = append(heldIDs, it.ID)
			continue
		}
		expected := it.Revision
		it.EmailTo = kept
		if st == ItemApproved {
			it.Status = string(ItemReview)
		}
		it.UpdatedAt = s.now()
		if err := s.store.UpdateItem(ctx, it, expected); err != nil {
			return nil, err
		}
	}
	return heldIDs, nil
}

// --- campaign contacts ---

// AddContactsToCampaign adds contacts to a campaign, NEW; one already in it
// is left alone.
func (s *service) AddContactsToCampaign(ctx context.Context, actor Actor, in AddContactsToCampaignInput) (AddContactsToCampaignResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return AddContactsToCampaignResult{}, err
	}
	if err := checkID("campaign_id", in.CampaignID); err != nil {
		return AddContactsToCampaignResult{}, err
	}
	if len(in.ContactIDs) == 0 || len(in.ContactIDs) > MaxCampaignContactsAdd {
		return AddContactsToCampaignResult{}, invalid("contact_ids", fmt.Sprintf("1 to %d", MaxCampaignContactsAdd))
	}
	seen := map[string]bool{}
	for _, id := range in.ContactIDs {
		if err := checkID("contact_ids", id); err != nil {
			return AddContactsToCampaignResult{}, err
		}
		if seen[id] {
			return AddContactsToCampaignResult{}, invalid("contact_ids", "each contact once")
		}
		seen[id] = true
	}
	var out AddContactsToCampaignResult
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		out = AddContactsToCampaignResult{}
		if _, err := s.store.GetCampaign(ctx, actor.OrgID, in.CampaignID); err != nil {
			return s.notFound(ctx, err, "campaign", in.CampaignID)
		}
		have, err := s.store.ListCampaignContacts(ctx, actor.OrgID, in.CampaignID, in.ContactIDs)
		if err != nil {
			return err
		}
		already := map[string]bool{}
		for _, l := range have {
			already[l.ContactID] = true
		}
		now := s.now()
		for _, id := range in.ContactIDs {
			if already[id] {
				out.AlreadyInCampaign++
				continue
			}
			if _, err := s.store.GetContact(ctx, actor.OrgID, id); err != nil {
				if errors.Is(err, ErrNotFound) {
					return &LinkError{Field: "contact_ids", ID: id}
				}
				return err
			}
			row := newCampaignContact(actor, in.CampaignID, id, ProspectNew, now)
			if err := s.store.CreateCampaignContact(ctx, row); err != nil {
				return err
			}
			out.Added = append(out.Added, campaignContactFromRow(row))
		}
		return nil
	})
	if err != nil {
		return AddContactsToCampaignResult{}, err
	}
	return out, nil
}

// SetCampaignContactStatus sets a contact's status in a campaign, under
// checkProspectMove.
func (s *service) SetCampaignContactStatus(ctx context.Context, actor Actor, in SetCampaignContactStatusInput) (CampaignContact, error) {
	if err := s.admit(ctx, actor); err != nil {
		return CampaignContact{}, err
	}
	if err := firstErr(
		checkID("campaign_id", in.CampaignID),
		checkID("contact_id", in.ContactID),
		checkRevision(in.ExpectedRevision),
		checkLen("reason", in.Reason, 0, MaxStatusReasonLen),
	); err != nil {
		return CampaignContact{}, err
	}
	if !slices.Contains(prospectStatuses, in.Status) {
		return CampaignContact{}, invalid("status", "unknown status")
	}
	var out CampaignContact
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		row, err := s.store.GetCampaignContact(ctx, actor.OrgID, in.CampaignID, in.ContactID)
		if err != nil {
			return s.notFound(ctx, err, "campaign contact", in.CampaignID+"/"+in.ContactID)
		}
		if row.Revision != in.ExpectedRevision {
			return conflict(in.ContactID, in.ExpectedRevision, row.Revision)
		}
		if err := checkProspectMove(actor, ProspectStatus(row.Status), in.Status, in.Reason); err != nil {
			return err
		}
		now := s.now()
		from := ProspectStatus(row.Status)
		row.Status, row.StatusReason = string(in.Status), strings.TrimSpace(in.Reason)
		row.StatusChangedBy, row.StatusChangedByKind, row.StatusChangedAt = actor.UserID, string(actor.kindName()), now
		row.UpdatedAt = now
		if err := s.store.UpdateCampaignContact(ctx, row, in.ExpectedRevision); err != nil {
			return s.writeErr(err, in.ContactID, in.ExpectedRevision, func() (int32, error) {
				cur, err := s.store.GetCampaignContact(ctx, actor.OrgID, in.CampaignID, in.ContactID)
				if err != nil {
					return 0, err
				}
				return cur.Revision, nil
			})
		}
		stored, err := s.store.GetCampaignContact(ctx, actor.OrgID, in.CampaignID, in.ContactID)
		if err != nil {
			return err
		}
		if err := s.crmStageChanged(ctx, stored, from); err != nil {
			return err
		}
		out = campaignContactFromRow(stored)
		return nil
	})
	if err != nil {
		return CampaignContact{}, err
	}
	return out, nil
}

// prospectRank orders the statuses a campaign moves a contact through;
// NOT_A_FIT is off the line (0).
func prospectRank(st ProspectStatus) int {
	switch st {
	case ProspectNew:
		return 1
	case ProspectResearched:
		return 2
	case ProspectDrafted:
		return 3
	case ProspectSent:
		return 4
	case ProspectReplied:
		return 5
	case ProspectMeeting:
		return 6
	}
	return 0
}

// checkProspectMove is who may move a contact's campaign status from from
// to to. A person may make any move. An agent sets RESEARCHED from NEW (or
// re-states it), and NOT_A_FIT with a reason from any status before SENT;
// it never moves a contact out of SENT, REPLIED or MEETING, never sets
// MEETING, never reopens a NOT_A_FIT one, and never sets NEW, DRAFTED, SENT
// or REPLIED, which the campaign's own items set (advanceProspect).
func checkProspectMove(actor Actor, from, to ProspectStatus, reason string) error {
	if actor.Person() {
		return nil
	}
	switch {
	case from == ProspectSent || from == ProspectReplied || from == ProspectMeeting:
		return personOnly("change the status of a contact that is " + prospectWord(from))
	case to == ProspectMeeting:
		return personOnly("set a contact's status to meeting")
	case to == ProspectDrafted || to == ProspectSent || to == ProspectReplied:
		return personOnly("set a contact's status to " + prospectWord(to) + " (it is set when an email for the contact is saved, sent or answered)")
	case to == ProspectNew:
		return personOnly("move a contact back to new")
	case from == ProspectNotAFit && to != ProspectNotAFit:
		return personOnly("reopen a contact marked not a fit")
	case to == ProspectResearched && from != ProspectNew && from != ProspectResearched:
		return personOnly("move a contact back to researched")
	case to == ProspectNotAFit && strings.TrimSpace(reason) == "":
		return invalid("reason", "say why the contact is not a fit")
	}
	return nil
}

func prospectWord(st ProspectStatus) string { return statusName(string(st), "GTM_PROSPECT_STATUS_") }

// advanceProspect is the automatic move: contactID's status in campaignID
// goes forward to to (DRAFTED on an email-type item's save, SENT on its
// send, REPLIED on a recorded reply), recording itemID, in the caller's
// transaction. A contact not yet in the campaign is added at to. It never
// moves a contact back (prospectRank), and a draft leaves a NOT_A_FIT
// contact where a person or agent put it; a send or a reply does not. A
// move to a CRM stage's status (SENT, REPLIED) queues the deal's stage row
// (crmStageChanged), in the same transaction; no move queues nothing.
//
// Hook for the reply ingest PR (N7): record_gtm_reply calls it with
// ProspectReplied for the replied-to item's contact and campaign (or
// crmReplyRecorded, which calls it).
func (s *service) advanceProspect(ctx context.Context, actor Actor, campaignID, contactID, itemID string, to ProspectStatus) error {
	if campaignID == "" || contactID == "" {
		return nil
	}
	now := s.now()
	row, err := s.store.GetCampaignContact(ctx, actor.OrgID, campaignID, contactID)
	switch {
	case errors.Is(err, ErrNotFound):
		row = newCampaignContact(actor, campaignID, contactID, to, now)
		row.LastItemID = strPtrOrNil(itemID)
		if err := s.store.CreateCampaignContact(ctx, row); err != nil {
			return err
		}
		return s.crmStageChanged(ctx, row, "")
	case err != nil:
		return err
	}
	from := ProspectStatus(row.Status)
	if from == ProspectNotAFit && to == ProspectDrafted {
		return nil
	}
	if from != ProspectNotAFit && prospectRank(from) >= prospectRank(to) {
		return nil
	}
	expected := row.Revision
	row.Status, row.StatusReason, row.LastItemID = string(to), "", strPtrOrNil(itemID)
	row.StatusChangedBy, row.StatusChangedByKind, row.StatusChangedAt = actor.UserID, string(actor.kindName()), now
	row.UpdatedAt = now
	if err := s.store.UpdateCampaignContact(ctx, row, expected); err != nil {
		return err
	}
	return s.crmStageChanged(ctx, row, from)
}

func newCampaignContact(actor Actor, campaignID, contactID string, status ProspectStatus, now time.Time) *store.GtmCampaignContact {
	return &store.GtmCampaignContact{
		OrgID: actor.OrgID, CampaignID: campaignID, ContactID: contactID, Status: string(status),
		StatusChangedBy: actor.UserID, StatusChangedByKind: string(actor.kindName()), StatusChangedAt: now,
		Revision: 1, CreatedBy: actor.UserID, CreatedAt: now, UpdatedAt: now,
	}
}

// --- items for contacts ---

// itemContact is the item rule for a contact link, in the write's
// transaction: the contact is the org's (*LinkError otherwise); an
// email-type item for a suppressed one is ErrContactSuppressed, unless the
// save pauses it; and an email-type item with no recipients gets the
// contact's address.
func (s *service) itemContact(ctx context.Context, orgID string, row *store.GtmItem, pausing bool) error {
	if row.ContactID == nil {
		return nil
	}
	c, err := s.store.GetContact(ctx, orgID, *row.ContactID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return &LinkError{Field: "contact_id", ID: *row.ContactID}
		}
		return err
	}
	if !ItemFormat(row.Format).EmailType() {
		return nil
	}
	if !pausing {
		suppressed, err := s.contactSuppressed(ctx, orgID, c)
		if err != nil {
			return err
		}
		if suppressed {
			return ErrContactSuppressed
		}
	}
	if len(row.EmailTo) == 0 && c.Email != "" {
		row.EmailTo = []string{c.Email}
	}
	return nil
}

// draftedForContact moves the item's contact to DRAFTED in its campaign
// when an email-type item for it is saved, and the contact's address is one
// of its recipients. When it is not, the item is kept and the contact left
// where it is; the returned note says why (for the save's result).
func (s *service) draftedForContact(ctx context.Context, actor Actor, row *store.GtmItem) (string, error) {
	if row.ContactID == nil || row.CampaignID == nil || !ItemFormat(row.Format).EmailType() {
		return "", nil
	}
	ok, err := s.contactIsRecipient(ctx, actor.OrgID, row)
	if err != nil {
		return "", err
	}
	if !ok {
		return contactNotRecipientNote, nil
	}
	return "", s.advanceProspect(ctx, actor, *row.CampaignID, *row.ContactID, row.ID, ProspectDrafted)
}

// contactNotRecipientNote is the save's note for an email linked to a
// contact it does not go to.
const contactNotRecipientNote = "the item's contact is not one of its recipients, so the contact's status in the campaign was not moved; add the contact's address to email_to, or link the contact the email goes to"

// contactIsRecipient reports whether the item's contact has an address that
// is one of the item's recipients, both compared as suppression compares
// them (suppressionAddress: lower-cased, any +tag dropped). A status moves
// only for the person the email goes to.
func (s *service) contactIsRecipient(ctx context.Context, orgID string, row *store.GtmItem) (bool, error) {
	if row.ContactID == nil {
		return false, nil
	}
	c, err := s.store.GetContact(ctx, orgID, *row.ContactID)
	switch {
	case errors.Is(err, ErrNotFound):
		return false, nil
	case err != nil:
		return false, err
	}
	return c.Email != "" && slices.ContainsFunc(row.EmailTo, func(to string) bool {
		return suppressionAddress(to) == suppressionAddress(c.Email)
	}), nil
}

// contactSuppressed reports whether c is suppressed (contactIsSuppressed),
// reading its account's domain and the org's list.
func (s *service) contactSuppressed(ctx context.Context, orgID string, c *store.GtmContact) (bool, error) {
	sup, err := s.store.ListSuppressions(ctx, orgID, 0)
	if err != nil {
		return false, err
	}
	return s.contactOnList(ctx, orgID, c, sup)
}

// linkedContactSuppressed reports whether row's linked contact is
// suppressed (contactIsSuppressed) under sup: false when it links none, or
// its contact is gone (deleting a contact unlinks its items). Every send's
// check (checkSuppressed, autoSendCheck): an account's domain suppressed
// after an email was approved stops it, whatever its recipients' domains.
func (s *service) linkedContactSuppressed(ctx context.Context, orgID string, row *store.GtmItem, sup []*store.GtmSuppression) (bool, error) {
	if row.ContactID == nil {
		return false, nil
	}
	c, err := s.store.GetContact(ctx, orgID, *row.ContactID)
	switch {
	case errors.Is(err, ErrNotFound):
		return false, nil
	case err != nil:
		return false, err
	}
	return s.contactOnList(ctx, orgID, c, sup)
}

// contactOnList is contactIsSuppressed for c, reading its account's domain.
func (s *service) contactOnList(ctx context.Context, orgID string, c *store.GtmContact, sup []*store.GtmSuppression) (bool, error) {
	var acct *store.GtmAccount
	if c.AccountID != nil {
		var err error
		if acct, err = s.store.GetAccount(ctx, orgID, *c.AccountID); err != nil && !errors.Is(err, ErrNotFound) {
			return false, err
		}
	}
	return contactIsSuppressed(sup, c.Email, accountDomain(acct)), nil
}

// contactIsSuppressed is the computed suppression of a contact with email
// at an account with domain: the address is (suppressedBy), or the
// account's domain or a parent of it is an entry.
func contactIsSuppressed(list []*store.GtmSuppression, email, domain string) bool {
	return (email != "" && suppressedBy(list, email)) || domainSuppressed(list, domain)
}

// domainSuppressed reports whether a domain entry on list is d or a parent
// of it. An address entry never suppresses a domain.
func domainSuppressed(list []*store.GtmSuppression, d string) bool {
	if d == "" {
		return false
	}
	for _, e := range list {
		if !strings.Contains(e.Entry, "@") && (d == e.Entry || strings.HasSuffix(d, "."+e.Entry)) {
			return true
		}
	}
	return false
}

func accountDomain(a *store.GtmAccount) string {
	if a == nil {
		return ""
	}
	return a.Domain
}

// checkAccountLink is checkCampaignLink for an account.
func (s *service) checkAccountLink(ctx context.Context, orgID, id string) error {
	if id == "" {
		return nil
	}
	if _, err := s.store.GetAccount(ctx, orgID, id); err != nil {
		if errors.Is(err, ErrNotFound) {
			return &LinkError{Field: "account_id", ID: id}
		}
		return err
	}
	return nil
}

// --- validation ---

// normalizeAccountDomain is an account's bare domain lower-cased, from
// domain, or else from website's host; a leading "www." is dropped. ""
// stays "". (normalizeDomain, in firstparty.go, is the stricter
// first-party form.)
func normalizeAccountDomain(domain, website string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(domain))
	if d == "" && website != "" {
		if u, err := url.Parse(strings.TrimSpace(website)); err == nil {
			d = strings.ToLower(u.Hostname())
		}
	}
	d = strings.TrimSuffix(strings.TrimPrefix(d, "www."), ".")
	if d == "" {
		return "", nil
	}
	if len(d) > maxDomainLen || checkDomain(d) != nil {
		return "", invalid("domain", "a bare domain, like example.com")
	}
	return d, nil
}

// normalizeEmail is a bare address lower-cased; "" stays "".
func normalizeEmail(email string) (string, error) {
	e := strings.ToLower(strings.TrimSpace(email))
	if e == "" {
		return "", nil
	}
	if len(e) > maxEmailLen || checkRecipients([]string{e}) != nil {
		return "", invalid("email", "a bare email address")
	}
	return e, nil
}

// checkContactFields is a contact's field rules (email already normalized).
func checkContactFields(name, title, email, linkedin, segment, notes, research string) error {
	if strings.TrimSpace(name) == "" && email == "" {
		return invalid("name", "a contact needs a name or an email")
	}
	if segment != "" && !segmentSlug.MatchString(segment) {
		return invalid("segment", "a slug: lower-case letters, digits and dashes")
	}
	return firstErr(
		checkLen("name", name, 0, maxProspectNameLen),
		checkLen("title", title, 0, maxProspectNameLen),
		checkURL("linkedin_url", linkedin),
		checkLen("notes_md", notes, 0, MaxProspectTextLen),
		checkLen("research_md", research, 0, MaxProspectTextLen),
	)
}

func checkCRM(system, id *string) error {
	var checks []error
	if system != nil {
		checks = append(checks, checkLen("crm_system", *system, 0, maxCRMSystemLen))
	}
	if id != nil {
		checks = append(checks, checkLen("crm_id", *id, 0, maxCRMIDLen))
	}
	return firstErr(checks...)
}

// createSource is a new row's source: given, or PERSON for a person and WEB
// for an agent; an agent never records IMPORT. An update keeps the stored
// one (and ignores src).
func createSource(actor Actor, src ProspectSource, create bool) (ProspectSource, error) {
	if !create {
		return "", nil
	}
	if src == "" {
		if actor.Person() {
			return SourcePerson, nil
		}
		return SourceWeb, nil
	}
	if !slices.Contains(prospectSources, src) {
		return "", invalid("source", "unknown source")
	}
	if !actor.Person() && !slices.Contains(agentSources, src) {
		return "", invalid("source", "an agent records APOLLO, WEB, PERSON or CRM")
	}
	return src, nil
}

// --- rows ---

func accountFromRow(r *store.GtmAccount, sup []*store.GtmSuppression) Account {
	return Account{
		ID: r.ID, OrgID: r.OrgID, Name: r.Name, Domain: r.Domain, Website: r.Website, NotesMD: r.NotesMd, ResearchMD: r.ResearchMd,
		Source: ProspectSource(r.Source), SourceRef: r.SourceRef, SourceURL: r.SourceURL, CRMSystem: r.CrmSystem, CRMID: r.CrmID,
		Revision: r.Revision, CreatedBy: r.CreatedBy, UpdatedBy: r.UpdatedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		Suppressed: domainSuppressed(sup, r.Domain),
	}
}

func contactFromRow(r *store.GtmContact, acct *store.GtmAccount, sup []*store.GtmSuppression) Contact {
	c := Contact{
		ID: r.ID, OrgID: r.OrgID, AccountID: deref(r.AccountID), Name: r.Name, Title: r.Title, Email: r.Email,
		LinkedInURL: r.LinkedinURL, Segment: r.Segment, NotesMD: r.NotesMd, ResearchMD: r.ResearchMd,
		Source: ProspectSource(r.Source), SourceRef: r.SourceRef, SourceURL: r.SourceURL, CRMSystem: r.CrmSystem, CRMID: r.CrmID,
		Revision: r.Revision, CreatedBy: r.CreatedBy, UpdatedBy: r.UpdatedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		Suppressed: contactIsSuppressed(sup, r.Email, accountDomain(acct)), SourceRefDuplicateOf: deref(r.SourceRefDuplicateOf),
	}
	if acct != nil {
		c.AccountName, c.AccountDomain = acct.Name, acct.Domain
	}
	return c
}

func campaignContactFromRow(r *store.GtmCampaignContact) CampaignContact {
	return CampaignContact{
		OrgID: r.OrgID, CampaignID: r.CampaignID, ContactID: r.ContactID, Status: ProspectStatus(r.Status),
		StatusReason: r.StatusReason, LastItemID: deref(r.LastItemID), StatusChangedBy: r.StatusChangedBy,
		StatusChangedByKind: ActorKindName(r.StatusChangedByKind), StatusChangedAt: r.StatusChangedAt,
		Revision: r.Revision, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

// --- source keys ---

// maxNormalizedRefURL is the longest URL a source_ref keeps as text; a
// longer one is keyed by its hash.
const maxNormalizedRefURL = maxSourceRefLen

// NormalizeSourceRef is a contact's or account's source_ref as stored: trimmed,
// and a URL (the key of a web prospect or a fundraising opportunity) in one
// form, so two spellings of the same page are one key: scheme and host
// lower-cased, no default port, no fragment, no trailing slash, the query
// kept. A URL over maxSourceRefLen characters is "sha256:" and the hex
// SHA-256 of that form. Any other ref (an Apollo id) is only trimmed.
func NormalizeSourceRef(ref string) string {
	ref = strings.TrimSpace(ref)
	low := strings.ToLower(ref)
	if !strings.HasPrefix(low, "http://") && !strings.HasPrefix(low, "https://") {
		return ref
	}
	u, err := url.Parse(ref)
	if err != nil || u.Host == "" {
		return ref
	}
	u.Scheme = strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	defaultPort := (u.Scheme == "https" && u.Port() == "443") || (u.Scheme == "http" && u.Port() == "80")
	if port := u.Port(); port != "" && !defaultPort {
		host += ":" + port
	}
	u.Host, u.Fragment, u.RawFragment, u.User = host, "", "", nil
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	out := u.String()
	if len(out) > maxNormalizedRefURL {
		sum := sha256.Sum256([]byte(out))
		return "sha256:" + hex.EncodeToString(sum[:])
	}
	return out
}

// FilterNewProspectsInput names a source's candidate refs.
type FilterNewProspectsInput struct {
	Source ProspectSource
	Refs   []string
}

// MaxProspectCandidates caps FilterNewProspects' refs.
const MaxProspectCandidates = 500

// FilterNewProspects returns those of in's refs (in their order, once each,
// as given) that no contact of the org holds from in's source, in their
// normalized or their given form: what a prospect finder may still research
// and spend on. An empty ref is dropped.
func (s *service) FilterNewProspects(ctx context.Context, actor Actor, in FilterNewProspectsInput) ([]string, error) {
	if err := s.admit(ctx, actor); err != nil {
		return nil, err
	}
	if !slices.Contains(prospectSources, in.Source) {
		return nil, invalid("source", "unknown source")
	}
	if len(in.Refs) > MaxProspectCandidates {
		return nil, invalid("refs", fmt.Sprintf("at most %d", MaxProspectCandidates))
	}
	var given, lookup []string
	for _, r := range in.Refs {
		r = strings.TrimSpace(r)
		if r == "" || len(r) > 2000 || slices.Contains(given, r) {
			continue
		}
		given = append(given, r)
		lookup = append(lookup, r)
		if n := NormalizeSourceRef(r); n != r {
			lookup = append(lookup, n)
		}
	}
	if len(given) == 0 {
		return []string{}, nil
	}
	held, err := s.store.StoredContactSourceRefs(ctx, actor.OrgID, in.Source, lookup)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(given))
	for _, r := range given {
		if !slices.Contains(held, r) && !slices.Contains(held, NormalizeSourceRef(r)) {
			out = append(out, r)
		}
	}
	return out, nil
}
