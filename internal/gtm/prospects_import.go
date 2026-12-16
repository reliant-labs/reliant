// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/reliant-labs/reliant/internal/store"
)

// Batch upserts of prospects: SaveProspects (save_gtm_prospect, an agent's
// research) and ImportContactsCSV (a person's file). Both match what the
// org already holds (an account by domain, else by name among accounts with
// no domain; a contact by email, then source_ref, then account and name),
// write only what changed, and report each row created, updated, unchanged
// or failed, so a re-run of the same rows is all unchanged and enriches
// nothing twice. A row that breaks a field's rule fails alone; the rest are
// saved, in one transaction.

// ProspectAccountInput is an account in a prospect row. A new account's
// name defaults to its domain; Domain defaults to Website's host.
type ProspectAccountInput struct {
	Name       string
	Domain     string
	Website    string
	NotesMD    string
	ResearchMD string
	// SourceRef is the account's own reference at the source (an Apollo
	// organization id); the row's SourceRef is the contact's.
	SourceRef string
}

// ProspectContactInput is a contact in a prospect row.
type ProspectContactInput struct {
	Name        string
	Title       string
	Email       string
	LinkedInURL string
	Segment     string
	NotesMD     string
	ResearchMD  string
}

// ProspectRow is one row of SaveProspects: an account, a contact (at that
// account), or both, found at Source.
type ProspectRow struct {
	Account *ProspectAccountInput
	Contact *ProspectContactInput
	// Source is where the row was found ("" is WEB for an agent, PERSON for
	// a person); SourceRef the contact's id there (the account's when the
	// row has no contact), SourceURL the page.
	Source    ProspectSource
	SourceRef string
	SourceURL string
	// Status is the contact's status when it joins the campaign: NEW or
	// RESEARCHED ("" is RESEARCHED when the contact has research, NEW
	// otherwise). A contact already in the campaign moves from NEW to
	// RESEARCHED, and never back.
	Status ProspectStatus
}

// SaveProspectsInput is the input to Service.SaveProspects.
type SaveProspectsInput struct {
	// CampaignID, when set, adds every row's contact to the campaign.
	CampaignID string
	Rows       []ProspectRow
}

// ProspectRowResult is what a batch upsert did with one row.
type ProspectRowResult struct {
	AccountID string
	ContactID string
	Outcome   ProspectOutcome
	// Suppressed is computed: the contact (or, with none, the account) is
	// suppressed.
	Suppressed bool
	// Status is the contact's status in the campaign named; "" for none.
	Status ProspectStatus
	// Error says why a FAILED row was refused.
	Error string
}

// SaveProspectsResult is one result per row, in order.
type SaveProspectsResult struct {
	Rows []ProspectRowResult
}

// ImportContactsCSVInput is the input to Service.ImportContactsCSV.
type ImportContactsCSVInput struct {
	CSV string
	// CampaignID, when set, adds every saved contact to the campaign (NEW).
	CampaignID string
	// Segment is the segment of a row with none.
	Segment string
}

// ImportRow is what the import did with one data row.
type ImportRow struct {
	// Line is the row's line in the file (the header is line 1).
	Line int
	ProspectRowResult
}

// ImportContactsCSVResult is one ImportRow per data row, and the counts.
type ImportContactsCSVResult struct {
	Rows                                []ImportRow
	Created, Updated, Unchanged, Failed int
}

// importColumns are the columns a CSV may name, each at most once.
var importColumns = []string{"email", "name", "title", "company", "domain", "website", "linkedin_url", "segment", "notes"}

// SaveProspects upserts up to MaxProspectBatch rows of accounts and
// contacts, adding each contact to the campaign named.
func (s *service) SaveProspects(ctx context.Context, actor Actor, in SaveProspectsInput) (SaveProspectsResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return SaveProspectsResult{}, err
	}
	if len(in.Rows) == 0 || len(in.Rows) > MaxProspectBatch {
		return SaveProspectsResult{}, invalid("rows", fmt.Sprintf("1 to %d", MaxProspectBatch))
	}
	rows := make([]prospectRow, 0, len(in.Rows))
	for _, r := range in.Rows {
		rows = append(rows, normalizeProspectRow(actor, r))
	}
	out, err := s.saveProspectRows(ctx, actor, in.CampaignID, rows)
	if err != nil {
		return SaveProspectsResult{}, err
	}
	return SaveProspectsResult{Rows: out}, nil
}

// ImportContactsCSV upserts the contacts of a CSV file (and their accounts):
// a person's act.
func (s *service) ImportContactsCSV(ctx context.Context, actor Actor, in ImportContactsCSVInput) (ImportContactsCSVResult, error) {
	if err := s.requirePerson(ctx, actor, "import contacts"); err != nil {
		return ImportContactsCSVResult{}, err
	}
	if in.Segment != "" && !segmentSlug.MatchString(in.Segment) {
		return ImportContactsCSVResult{}, invalid("segment", "a slug: lower-case letters, digits and dashes")
	}
	recs, err := parseContactsCSV(in.CSV)
	if err != nil {
		return ImportContactsCSVResult{}, err
	}
	rows := make([]prospectRow, 0, len(recs))
	for _, rec := range recs {
		row := ProspectRow{
			Contact: &ProspectContactInput{
				Name: rec.get("name"), Title: rec.get("title"), Email: rec.get("email"),
				LinkedInURL: rec.get("linkedin_url"), Segment: rec.get("segment"), NotesMD: rec.get("notes"),
			},
			Source: SourceImport,
		}
		if row.Contact.Segment == "" {
			row.Contact.Segment = in.Segment
		}
		if company, domain, website := rec.get("company"), rec.get("domain"), rec.get("website"); company != "" || domain != "" || website != "" {
			row.Account = &ProspectAccountInput{Name: company, Domain: domain, Website: website}
		}
		rows = append(rows, normalizeProspectRow(actor, row))
	}
	saved, err := s.saveProspectRows(ctx, actor, in.CampaignID, rows)
	if err != nil {
		return ImportContactsCSVResult{}, err
	}
	out := ImportContactsCSVResult{Rows: make([]ImportRow, 0, len(saved))}
	for i, r := range saved {
		out.Rows = append(out.Rows, ImportRow{Line: recs[i].line, ProspectRowResult: r})
		switch r.Outcome {
		case OutcomeCreated:
			out.Created++
		case OutcomeUpdated:
			out.Updated++
		case OutcomeUnchanged:
			out.Unchanged++
		default:
			out.Failed++
		}
	}
	return out, nil
}

// csvRecord is one data row of an import: its line and its fields by
// column.
type csvRecord struct {
	line   int
	fields map[string]string
}

func (r csvRecord) get(col string) string { return strings.TrimSpace(r.fields[col]) }

// parseContactsCSV reads an import strictly: a header naming known columns
// (importColumns), each once, with email or name among them; every row as
// many fields as the header; at most MaxImportRows rows; no stray quote. A
// file that breaks any of that is refused whole (*ValidationError on
// "csv", naming the line).
func parseContactsCSV(data string) ([]csvRecord, error) {
	if strings.TrimSpace(data) == "" {
		return nil, invalid("csv", "the file is empty")
	}
	if len(data) > MaxImportBytes {
		return nil, invalid("csv", fmt.Sprintf("at most %d bytes", MaxImportBytes))
	}
	r := csv.NewReader(strings.NewReader(strings.TrimPrefix(data, "\uFEFF")))
	header, err := r.Read()
	if err != nil {
		return nil, csvError(err)
	}
	cols := make([]string, len(header))
	for i, h := range header {
		c := strings.ToLower(strings.TrimSpace(h))
		switch {
		case !slices.Contains(importColumns, c):
			return nil, invalid("csv", fmt.Sprintf("line 1: unknown column %q; the columns are %s", untrustedCell(h), strings.Join(importColumns, ", ")))
		case slices.Contains(cols[:i], c):
			return nil, invalid("csv", fmt.Sprintf("line 1: column %q is named twice", c))
		}
		cols[i] = c
	}
	if !slices.Contains(cols, "email") && !slices.Contains(cols, "name") {
		return nil, invalid("csv", "line 1: the header needs an email or a name column")
	}
	var out []csvRecord
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, csvError(err)
		}
		if len(out) == MaxImportRows {
			return nil, invalid("csv", fmt.Sprintf("at most %d rows", MaxImportRows))
		}
		line, _ := r.FieldPos(0)
		fields := make(map[string]string, len(cols))
		for i, c := range cols {
			fields[c] = rec[i]
		}
		out = append(out, csvRecord{line: line, fields: fields})
	}
	if len(out) == 0 {
		return nil, invalid("csv", "the file has a header and no rows")
	}
	return out, nil
}

// csvError is a parse error in words that name its line and never quote
// the file.
func csvError(err error) error {
	var pe *csv.ParseError
	if errors.As(err, &pe) {
		return invalid("csv", fmt.Sprintf("line %d: %s", pe.Line, pe.Err.Error()))
	}
	return invalid("csv", "not a CSV file")
}

// untrustedCell is a header cell cut short for an error message.
func untrustedCell(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 40 {
		return string(r[:40]) + "…"
	}
	return s
}

// prospectRow is a ProspectRow normalized and checked, or the error that
// fails it.
type prospectRow struct {
	err       error
	account   *ProspectAccountInput
	contact   *ProspectContactInput
	source    ProspectSource
	sourceRef string
	// rawSourceRef is sourceRef as given, when normalizing changed it: a
	// contact stored before keys were normalized holds it in that form.
	rawSourceRef string
	sourceURL    string
	accountRef   string
	status       ProspectStatus
}

// normalizeProspectRow checks and normalizes in: emails and domains
// lower-cased, an account's name defaulting to its domain.
func normalizeProspectRow(actor Actor, in ProspectRow) prospectRow {
	fail := func(err error) prospectRow { return prospectRow{err: err} }
	if in.Account == nil && in.Contact == nil {
		return fail(invalid("row", "an account, a contact or both"))
	}
	src, err := createSource(actor, in.Source, true)
	if err != nil {
		return fail(err)
	}
	out := prospectRow{source: src, sourceRef: NormalizeSourceRef(in.SourceRef), sourceURL: strings.TrimSpace(in.SourceURL)}
	if raw := strings.TrimSpace(in.SourceRef); raw != out.sourceRef {
		out.rawSourceRef = raw
	}
	switch in.Status {
	case "", ProspectNew, ProspectResearched:
		out.status = in.Status
	default:
		return fail(invalid("status", "NEW or RESEARCHED"))
	}
	if err := firstErr(checkLen("source_ref", out.sourceRef, 0, maxSourceRefLen), checkURL("source_url", out.sourceURL)); err != nil {
		return fail(err)
	}
	if a := in.Account; a != nil {
		domain, err := normalizeAccountDomain(a.Domain, a.Website)
		if err != nil {
			return fail(err)
		}
		acct := ProspectAccountInput{
			Name: strings.TrimSpace(a.Name), Domain: domain, Website: strings.TrimSpace(a.Website),
			NotesMD: a.NotesMD, ResearchMD: a.ResearchMD, SourceRef: NormalizeSourceRef(a.SourceRef),
		}
		if acct.Name == "" && domain == "" {
			return fail(invalid("account.name", "an account needs a name or a domain"))
		}
		if err := firstErr(
			checkLen("account.name", acct.Name, 0, maxProspectNameLen),
			checkURL("account.website", acct.Website),
			checkLen("account.notes_md", acct.NotesMD, 0, MaxProspectTextLen),
			checkLen("account.research_md", acct.ResearchMD, 0, MaxProspectTextLen),
			checkLen("account.source_ref", acct.SourceRef, 0, maxSourceRefLen),
		); err != nil {
			return fail(err)
		}
		out.account = &acct
		out.accountRef = acct.SourceRef
		if in.Contact == nil && out.accountRef == "" {
			out.accountRef = out.sourceRef
		}
	}
	if c := in.Contact; c != nil {
		email, err := normalizeEmail(c.Email)
		if err != nil {
			return fail(err)
		}
		contact := ProspectContactInput{
			Name: strings.TrimSpace(c.Name), Title: strings.TrimSpace(c.Title), Email: email,
			LinkedInURL: strings.TrimSpace(c.LinkedInURL), Segment: strings.TrimSpace(c.Segment),
			NotesMD: c.NotesMD, ResearchMD: c.ResearchMD,
		}
		if err := checkContactFields(contact.Name, contact.Title, contact.Email, contact.LinkedInURL, contact.Segment, contact.NotesMD, contact.ResearchMD); err != nil {
			return fail(err)
		}
		out.contact = &contact
	}
	return out
}

// saveProspectRows upserts rows in one transaction; a row that failed its
// checks is reported FAILED and skipped.
//
// Two saves that both read an account, contact or campaign link as absent
// both insert it. Postgres usually fails the loser with a serialization
// failure, which InTx re-runs; it may report a unique violation on the key
// instead, and a batch save's InTx (prospectBatchKey) re-runs that too, so
// the re-run finds the winner's row. A batch save names no revisions and
// finds every row by its key before it inserts, so there that violation is
// only the race. A direct Upsert keeps AlreadyExists.
func (s *service) saveProspectRows(ctx context.Context, actor Actor, campaignID string, rows []prospectRow) ([]ProspectRowResult, error) {
	var out []ProspectRowResult
	// Only batch upserts re-read identity keys and can safely retry an insert
	// race. Direct Upsert calls must still report AlreadyExists.
	ctx = context.WithValue(ctx, prospectBatchKey{}, true)
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		out = make([]ProspectRowResult, len(rows))
		if err := s.checkCampaignLink(ctx, actor.OrgID, campaignID); err != nil {
			return err
		}
		sup, err := s.store.ListSuppressions(ctx, actor.OrgID, 0)
		if err != nil {
			return err
		}
		now := s.now()
		for i, r := range rows {
			if r.err != nil {
				out[i] = ProspectRowResult{Outcome: OutcomeFailed, Error: r.err.Error()}
				continue
			}
			if out[i], err = s.saveProspectRow(ctx, actor, campaignID, r, sup, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// saveProspectRow upserts one checked row: its account, its contact, and
// the contact's row in campaignID.
func (s *service) saveProspectRow(ctx context.Context, actor Actor, campaignID string, r prospectRow, sup []*store.GtmSuppression, now time.Time) (ProspectRowResult, error) {
	var (
		acct                     *store.GtmAccount
		acctCreated, acctChanged bool
		err                      error
	)
	if r.account != nil {
		if acct, acctCreated, acctChanged, err = s.upsertProspectAccount(ctx, actor, r, now); err != nil {
			return ProspectRowResult{}, err
		}
	}
	res := ProspectRowResult{}
	if acct != nil {
		res.AccountID = acct.ID
	}
	if r.contact == nil {
		res.Outcome = outcomeOf(acctCreated, acctChanged)
		res.Suppressed = domainSuppressed(sup, accountDomain(acct))
		return res, nil
	}
	contact, created, changed, err := s.upsertProspectContact(ctx, actor, acct, r, now)
	if err != nil {
		return ProspectRowResult{}, err
	}
	res.ContactID = contact.ID
	if acct == nil && contact.AccountID != nil {
		if acct, err = s.store.GetAccount(ctx, actor.OrgID, *contact.AccountID); err != nil && !errors.Is(err, ErrNotFound) {
			return ProspectRowResult{}, err
		}
		if acct != nil {
			res.AccountID = acct.ID
		}
	}
	res.Suppressed = contactIsSuppressed(sup, contact.Email, accountDomain(acct))
	linkChanged := false
	if campaignID != "" {
		if res.Status, linkChanged, err = s.joinCampaign(ctx, actor, campaignID, contact.ID, r, now); err != nil {
			return ProspectRowResult{}, err
		}
	}
	res.Outcome = outcomeOf(created, acctCreated || acctChanged || changed || linkChanged)
	return res, nil
}

func outcomeOf(created, changed bool) ProspectOutcome {
	switch {
	case created:
		return OutcomeCreated
	case changed:
		return OutcomeUpdated
	}
	return OutcomeUnchanged
}

// upsertProspectAccount finds the row's account (by domain, else by name
// among the org's accounts with no domain) and creates or merges it.
func (s *service) upsertProspectAccount(ctx context.Context, actor Actor, r prospectRow, now time.Time) (row *store.GtmAccount, created, changed bool, err error) {
	a := r.account
	if a.Domain != "" {
		row, err = s.store.GetAccountByDomain(ctx, actor.OrgID, a.Domain)
	} else {
		row, err = s.store.FindAccountByName(ctx, actor.OrgID, a.Name)
	}
	switch {
	case errors.Is(err, ErrNotFound) && a.Domain != "" && a.Name != "":
		// An account found earlier by name, before its domain was known,
		// takes the domain now.
		row, err = s.store.FindAccountByName(ctx, actor.OrgID, a.Name)
		if errors.Is(err, ErrNotFound) {
			row, err = nil, nil
		}
	case errors.Is(err, ErrNotFound):
		row, err = nil, nil
	}
	if err != nil {
		return nil, false, false, err
	}
	if row == nil {
		name := a.Name
		if name == "" {
			name = a.Domain
		}
		row = &store.GtmAccount{
			ID: ulid.Make().String(), OrgID: actor.OrgID, Name: name, Domain: a.Domain, Website: a.Website,
			NotesMd: a.NotesMD, ResearchMd: a.ResearchMD, Source: string(r.source), SourceRef: r.accountRef, SourceURL: r.sourceURL,
			Revision: 1, CreatedBy: actor.UserID, UpdatedBy: actor.UserID, CreatedAt: now, UpdatedAt: now,
		}
		if err := s.store.CreateAccount(ctx, row); err != nil {
			return nil, false, false, err
		}
		return row, true, false, s.crmAccountChanged(ctx, row)
	}
	synced := crmAccountFieldsOf(row)
	set := func(dst *string, v string) {
		if v != "" && *dst != v {
			*dst, changed = v, true
		}
	}
	set(&row.Name, a.Name)
	if row.Domain == "" {
		set(&row.Domain, a.Domain)
	}
	set(&row.Website, a.Website)
	set(&row.NotesMd, a.NotesMD)
	set(&row.ResearchMd, a.ResearchMD)
	if row.SourceRef == "" && r.accountRef != "" {
		row.Source, row.SourceRef, changed = string(r.source), r.accountRef, true
	}
	if row.SourceURL == "" {
		set(&row.SourceURL, r.sourceURL)
	}
	if !changed {
		return row, false, false, nil
	}
	expected := row.Revision
	row.UpdatedBy, row.UpdatedAt = actor.UserID, now
	if err := s.store.UpdateAccount(ctx, row, expected); err != nil {
		return nil, false, false, err
	}
	row.Revision = expected + 1
	if synced == crmAccountFieldsOf(row) {
		return row, false, true, nil
	}
	return row, false, true, s.crmAccountChanged(ctx, row)
}

// upsertProspectContact finds the row's contact (by email, then by
// source_ref, then by account and name; a match by either of the last two
// whose email differs is another person) and creates or merges it.
func (s *service) upsertProspectContact(ctx context.Context, actor Actor, acct *store.GtmAccount, r prospectRow, now time.Time) (row *store.GtmContact, created, changed bool, err error) {
	c := r.contact
	var accountID *string
	if acct != nil {
		accountID = &acct.ID
	}
	if row, err = s.matchContact(ctx, actor.OrgID, accountID, c, r); err != nil {
		return nil, false, false, err
	}
	// The source key is unique: a key another contact holds (one with
	// another address, so not this row's person) is not written again.
	ref, err := s.freeSourceRef(ctx, actor.OrgID, r, row)
	if err != nil {
		return nil, false, false, err
	}
	if row == nil {
		row = &store.GtmContact{
			ID: ulid.Make().String(), OrgID: actor.OrgID, AccountID: accountID, Name: c.Name, Title: c.Title, Email: c.Email,
			LinkedinURL: c.LinkedInURL, Segment: c.Segment, NotesMd: c.NotesMD, ResearchMd: c.ResearchMD,
			Source: string(r.source), SourceRef: ref, SourceURL: r.sourceURL,
			Revision: 1, CreatedBy: actor.UserID, UpdatedBy: actor.UserID, CreatedAt: now, UpdatedAt: now,
		}
		if err := s.store.CreateContact(ctx, row); err != nil {
			return nil, false, false, err
		}
		return row, true, false, s.crmContactChanged(ctx, row)
	}
	synced := crmContactFieldsOf(row)
	set := func(dst *string, v string) {
		if v != "" && *dst != v {
			*dst, changed = v, true
		}
	}
	if accountID != nil && deref(row.AccountID) != *accountID {
		row.AccountID, changed = accountID, true
	}
	set(&row.Name, c.Name)
	set(&row.Title, c.Title)
	if row.Email == "" {
		set(&row.Email, c.Email)
	}
	set(&row.LinkedinURL, c.LinkedInURL)
	set(&row.Segment, c.Segment)
	set(&row.NotesMd, c.NotesMD)
	set(&row.ResearchMd, c.ResearchMD)
	if row.SourceRef == "" && ref != "" {
		row.Source, row.SourceRef, changed = string(r.source), ref, true
	}
	if row.SourceURL == "" {
		set(&row.SourceURL, r.sourceURL)
	}
	if !changed {
		return row, false, false, nil
	}
	expected := row.Revision
	row.UpdatedBy, row.UpdatedAt = actor.UserID, now
	if err := s.store.UpdateContact(ctx, row, expected); err != nil {
		return nil, false, false, err
	}
	row.Revision = expected + 1
	if synced == crmContactFieldsOf(row) {
		return row, false, true, nil
	}
	return row, false, true, s.crmContactChanged(ctx, row)
}

// matchContact is the org's contact the row names, or nil.
func (s *service) matchContact(ctx context.Context, orgID string, accountID *string, c *ProspectContactInput, r prospectRow) (*store.GtmContact, error) {
	sameEmail := func(row *store.GtmContact) bool { return row.Email == "" || c.Email == "" || row.Email == c.Email }
	try := func(row *store.GtmContact, err error, keep func(*store.GtmContact) bool) (*store.GtmContact, error) {
		if errors.Is(err, ErrNotFound) || (err == nil && !keep(row)) {
			return nil, nil
		}
		return row, err
	}
	if c.Email != "" {
		row, err := s.store.GetContactByEmail(ctx, orgID, c.Email)
		if row, err = try(row, err, func(*store.GtmContact) bool { return true }); row != nil || err != nil {
			return row, err
		}
	}
	for _, ref := range []string{r.sourceRef, r.rawSourceRef} {
		if ref == "" {
			continue
		}
		row, err := s.store.FindContactBySourceRef(ctx, orgID, r.source, ref)
		if row, err = try(row, err, sameEmail); row != nil || err != nil {
			return row, err
		}
	}
	if c.Name != "" {
		row, err := s.store.FindContactByName(ctx, orgID, deref(accountID), c.Name)
		return try(row, err, sameEmail)
	}
	return nil, nil
}

// freeSourceRef is r's source key for row (nil for a new contact), or ""
// when another contact of the org holds it.
func (s *service) freeSourceRef(ctx context.Context, orgID string, r prospectRow, row *store.GtmContact) (string, error) {
	if r.sourceRef == "" {
		return "", nil
	}
	held, err := s.store.FindContactBySourceRef(ctx, orgID, r.source, r.sourceRef)
	switch {
	case errors.Is(err, ErrNotFound):
		return r.sourceRef, nil
	case err != nil:
		return "", err
	case row != nil && held.ID == row.ID:
		return r.sourceRef, nil
	}
	return "", nil
}

// joinCampaign puts the contact in the campaign (NEW, or RESEARCHED when
// the row says so or carries research), or moves it from NEW to RESEARCHED
// there; it returns the contact's status there and whether it wrote.
func (s *service) joinCampaign(ctx context.Context, actor Actor, campaignID, contactID string, r prospectRow, now time.Time) (ProspectStatus, bool, error) {
	want := r.status
	if want == "" {
		want = ProspectNew
		if r.contact.ResearchMD != "" {
			want = ProspectResearched
		}
	}
	link, err := s.store.GetCampaignContact(ctx, actor.OrgID, campaignID, contactID)
	switch {
	case errors.Is(err, ErrNotFound):
		row := newCampaignContact(actor, campaignID, contactID, want, now)
		return want, true, s.store.CreateCampaignContact(ctx, row)
	case err != nil:
		return "", false, err
	}
	cur := ProspectStatus(link.Status)
	if want != ProspectResearched || cur != ProspectNew {
		return cur, false, nil
	}
	expected := link.Revision
	link.Status, link.StatusReason = string(ProspectResearched), ""
	link.StatusChangedBy, link.StatusChangedByKind, link.StatusChangedAt = actor.UserID, string(actor.kindName()), now
	link.UpdatedAt = now
	if err := s.store.UpdateCampaignContact(ctx, link, expected); err != nil {
		return "", false, err
	}
	return ProspectResearched, true, nil
}
