// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/oklog/ulid/v2"

	"github.com/reliant-labs/reliant/internal/store"
)

// The CRM sync (gtm_crm.proto). GTM is the system of action and the org's
// CRM the record: what happens here is written to gtm_crm_outbox in the
// transaction that makes it happen, and a "CRM sync" linked workflow drains
// the outbox with the org's own CRM tools, each row rendered to a tool call
// by the org's enabled connector (crm_render.go). GTM never reads the CRM
// but on demand, and never writes it itself.
//
// The outbox writes (every one in the caller's transaction, so a rolled-back
// write leaves no row):
//   - crmContactChanged, crmAccountChanged: a contact or account created or
//     changed (UpsertContact, UpsertAccount, SaveProspects / the CSV import).
//   - crmEmailSent: an email-type item recorded SENT (markSent) to the
//     contact it is linked to. An email to no contact is not a CRM activity.
//   - crmStageChanged: a contact moved to SENT, REPLIED, MEETING or
//     NOT_A_FIT in a campaign (crmStageKeys): by a person or agent
//     (SetCampaignContactStatus), or by the campaign's own items
//     (advanceProspect: SENT on a send, markSent; REPLIED on a reply,
//     crmReplyRecorded). Only an actual move queues one.
//   - crmReplyRecorded: a reply recorded on a sent email (its metadata),
//     and the contact's move to REPLIED: storeThread (N7's reply ingest),
//     in the transaction that stores the reply.
//
// An activity or stage row for a contact the CRM does not know yet (no
// crm_id, and no upsert of it pending) first queues the contact's upsert,
// so its render, which names contact.crm_id, can wait for the upsert's
// acknowledgement instead of waiting forever.
//
// Privacy: the payload carries ids, addresses, names, subject, timestamps
// and status; an outbound email's body only when a person opted the org in
// (Settings.CRMIncludeBodies); a reply's body never (CRMReplyEvent has
// none). Deleting a contact, account or item deletes
// its rows (the foreign keys cascade).

// crmEvents are the payload's event names, by kind.
var crmEvents = map[CRMOutboxKind]string{
	CRMContactUpsert: "contact_upsert", CRMAccountUpsert: "account_upsert",
	CRMEmailSent: "email_sent", CRMReply: "reply", CRMStageChange: "stage_change",
}

// crmEnqueue writes one outbox row, in the caller's transaction.
func (s *service) crmEnqueue(ctx context.Context, orgID string, kind CRMOutboxKind, p CRMPayload, links crmLinks) error {
	p.Event = crmEvents[kind]
	if p.At.IsZero() {
		p.At = s.now()
	}
	body, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("crm outbox payload: %w", err)
	}
	now := s.now()
	return s.store.CreateCRMOutbox(ctx, &store.GtmCrmOutbox{
		ID: ulid.Make().String(), OrgID: orgID, Kind: string(kind),
		ContactID: strPtrOrNil(links.contact), AccountID: strPtrOrNil(links.account),
		ItemID: strPtrOrNil(links.item), CampaignID: strPtrOrNil(links.campaign),
		Payload: body, Status: string(CRMPending), CreatedAt: now, UpdatedAt: now,
	})
}

// crmLinks are a row's links.
type crmLinks struct{ contact, account, item, campaign string }

func crmContact(c *store.GtmContact) *CRMContactPayload {
	return &CRMContactPayload{
		ID: c.ID, Name: c.Name, Email: c.Email, Title: c.Title, LinkedInURL: c.LinkedinURL,
		Segment: c.Segment, AccountID: deref(c.AccountID),
	}
}

func crmAccount(a *store.GtmAccount) *CRMAccountPayload {
	return &CRMAccountPayload{ID: a.ID, Name: a.Name, Domain: a.Domain, Website: a.Website}
}

// crmContactChanged queues a contact's upsert, with its account's name and
// domain so the CRM can link the company.
func (s *service) crmContactChanged(ctx context.Context, c *store.GtmContact) error {
	p := CRMPayload{Contact: crmContact(c)}
	if c.AccountID != nil {
		a, err := s.store.GetAccount(ctx, c.OrgID, *c.AccountID)
		switch {
		case err == nil:
			p.Account = crmAccount(a)
		case !errors.Is(err, ErrNotFound):
			return err
		}
	}
	return s.crmEnqueue(ctx, c.OrgID, CRMContactUpsert, p, crmLinks{contact: c.ID})
}

// crmContactFields and crmAccountFields are what an upsert carries to the
// CRM: an edit that changes none of them (notes, research, a source)
// queues no upsert.
type crmContactFields struct{ name, email, title, linkedin, segment, account string }

type crmAccountFields struct{ name, domain, website string }

func crmContactFieldsOf(c *store.GtmContact) crmContactFields {
	return crmContactFields{c.Name, c.Email, c.Title, c.LinkedinURL, c.Segment, deref(c.AccountID)}
}

func crmAccountFieldsOf(a *store.GtmAccount) crmAccountFields {
	return crmAccountFields{a.Name, a.Domain, a.Website}
}

// crmAccountChanged queues an account's upsert.
func (s *service) crmAccountChanged(ctx context.Context, a *store.GtmAccount) error {
	return s.crmEnqueue(ctx, a.OrgID, CRMAccountUpsert, CRMPayload{Account: crmAccount(a)}, crmLinks{account: a.ID})
}

// crmContactKnown queues the contact's upsert first when the CRM does not
// know it: no crm_id, and none pending.
func (s *service) crmContactKnown(ctx context.Context, c *store.GtmContact) error {
	if c.CrmID != "" {
		return nil
	}
	pending, err := s.store.HasPendingCRMOutbox(ctx, c.OrgID, CRMContactUpsert, c.ID)
	if err != nil || pending {
		return err
	}
	return s.crmContactChanged(ctx, c)
}

// crmCampaign is the payload's campaign; nil for none (or one gone).
func (s *service) crmCampaign(ctx context.Context, orgID string, id *string) (*CRMCampaignPayload, error) {
	if id == nil || *id == "" {
		return nil, nil
	}
	c, err := s.store.GetCampaign(ctx, orgID, *id)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, err
	}
	return &CRMCampaignPayload{ID: c.ID, Name: c.Name}, nil
}

// crmBodies reports whether the org opted email bodies into the payload.
func (s *service) crmBodies(ctx context.Context, orgID string) (bool, error) {
	set, err := s.store.GetOrgSettings(ctx, orgID)
	switch {
	case errors.Is(err, ErrNotFound):
		return false, nil
	case err != nil:
		return false, err
	}
	return set.CrmIncludeBodies, nil
}

// crmEmailSent queues the activity of row, an email recorded SENT, when it
// is for a contact and went to them (contactIsRecipient, as the contact's
// campaign status does).
func (s *service) crmEmailSent(ctx context.Context, row *store.GtmItem) error {
	if row.ContactID == nil || !ItemFormat(row.Format).EmailType() {
		return nil
	}
	if to, err := s.contactIsRecipient(ctx, row.OrgID, row); err != nil || !to {
		return err
	}
	c, err := s.store.GetContact(ctx, row.OrgID, *row.ContactID)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil
	case err != nil:
		return err
	}
	if err := s.crmContactKnown(ctx, c); err != nil {
		return err
	}
	campaign, err := s.crmCampaign(ctx, row.OrgID, row.CampaignID)
	if err != nil {
		return err
	}
	at := s.now()
	if row.SentAt != nil {
		at = *row.SentAt
	}
	item := &CRMItemPayload{ID: row.ID, Subject: row.EmailSubject, To: slices.Clone(row.EmailTo), From: row.SentFrom, At: at, Direction: "OUTBOUND"}
	bodies, err := s.crmBodies(ctx, row.OrgID)
	if err != nil {
		return err
	}
	if bodies {
		item.Body = crmBodyCap(row.BodyMd)
	}
	p := CRMPayload{At: at, Contact: crmContact(c), Campaign: campaign, Item: item}
	return s.crmEnqueue(ctx, row.OrgID, CRMEmailSent, p, crmLinks{contact: c.ID, item: row.ID, campaign: deref(row.CampaignID)})
}

// crmBodyCap is an opted-in email body as queued: valid UTF-8, at most
// maxCRMBodyLen bytes, cut at a rune boundary. The row is written in the
// send record's transaction, after Gmail has sent, so a body that pushed
// the payload past the outbox's size check would fail the record and hold
// an email that went out.
func crmBodyCap(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if len(s) <= maxCRMBodyLen {
		return s
	}
	cut := maxCRMBodyLen
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// CRMReplyEvent is a reply recorded on a sent email, for crmReplyRecorded:
// its metadata only. It has no body field, on purpose: what a recipient
// wrote back never goes to the CRM, whatever the org opted in to (the
// opt-in is for the org's own outbound emails).
type CRMReplyEvent struct {
	From, Subject string
	At            time.Time
}

// crmReplyRecorded queues the activity of a reply to item (an email sent
// to a contact), and moves the contact to REPLIED in item's campaign
// (advanceProspect), which queues the deal's REPLIED stage row when it
// moves them. advanceProspect never moves a contact back, so a reply from
// a contact at MEETING queues no stage row, and N7 calling advanceProspect
// with ProspectReplied itself as well queues none twice.
//
// The reply ingest (N7: storeThread, under RecordReply and a thread's
// refresh) calls this in the transaction that stores the reply, once per
// reply newly stored, with the replied-to item's row.
func (s *service) crmReplyRecorded(ctx context.Context, actor Actor, item *store.GtmItem, ev CRMReplyEvent) error {
	if item.ContactID == nil {
		return nil
	}
	if item.CampaignID != nil {
		if err := s.advanceProspect(ctx, actor, *item.CampaignID, *item.ContactID, item.ID, ProspectReplied); err != nil {
			return err
		}
	}
	c, err := s.store.GetContact(ctx, item.OrgID, *item.ContactID)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil
	case err != nil:
		return err
	}
	if err := s.crmContactKnown(ctx, c); err != nil {
		return err
	}
	campaign, err := s.crmCampaign(ctx, item.OrgID, item.CampaignID)
	if err != nil {
		return err
	}
	at := ev.At
	if at.IsZero() {
		at = s.now()
	}
	reply := &CRMItemPayload{ID: item.ID, Subject: ev.Subject, From: strings.ToLower(ev.From), At: at, Direction: "INBOUND"}
	p := CRMPayload{At: at, Contact: crmContact(c), Campaign: campaign, Item: reply}
	return s.crmEnqueue(ctx, item.OrgID, CRMReply, p, crmLinks{contact: c.ID, item: item.ID, campaign: deref(item.CampaignID)})
}

// crmAddress is a From header's address ("Ann <ann@x>" is ann@x), or the
// header as it is when it does not parse.
func crmAddress(header string) string {
	if a, err := mail.ParseAddress(header); err == nil {
		return a.Address
	}
	return strings.TrimSpace(header)
}

// crmStageChanged queues a contact's move to a CRM stage's status in a
// campaign (crmStageKeys: SENT, REPLIED, MEETING, NOT_A_FIT); any other
// move is not a CRM stage. from "" is a contact added to the campaign at
// cc's status.
func (s *service) crmStageChanged(ctx context.Context, cc *store.GtmCampaignContact, from ProspectStatus) error {
	to := ProspectStatus(cc.Status)
	if to == from || !slices.Contains(crmStageKeys, prospectWordUpper(to)) {
		return nil
	}
	c, err := s.store.GetContact(ctx, cc.OrgID, cc.ContactID)
	if err != nil {
		return err
	}
	if err := s.crmContactKnown(ctx, c); err != nil {
		return err
	}
	campaign, err := s.crmCampaign(ctx, cc.OrgID, &cc.CampaignID)
	if err != nil {
		return err
	}
	p := CRMPayload{
		At: cc.StatusChangedAt, Contact: crmContact(c), Campaign: campaign,
		Stage: &CRMStagePayload{Status: prospectWordUpper(to), From: prospectWordUpper(from)},
	}
	return s.crmEnqueue(ctx, cc.OrgID, CRMStageChange, p, crmLinks{contact: c.ID, campaign: cc.CampaignID})
}

// prospectWordUpper is a status's short name, e.g. MEETING.
func prospectWordUpper(st ProspectStatus) string {
	return strings.TrimPrefix(string(st), "GTM_PROSPECT_STATUS_")
}

// --- reading the outbox ---

// ListCrmOutbox lists rows of a status (PENDING by default), oldest first,
// each PENDING one rendered with the org's enabled connector. ReadyOnly
// lists only the PENDING rows the sync can act on now (see
// ListCrmOutboxInput).
func (s *service) ListCrmOutbox(ctx context.Context, actor Actor, in ListCrmOutboxInput) (ListCrmOutboxResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ListCrmOutboxResult{}, err
	}
	status := in.Status
	if status == "" {
		status = CRMPending
	}
	if !slices.Contains([]CRMOutboxStatus{CRMPending, CRMDone, CRMFailed, CRMSkipped}, status) {
		return ListCrmOutboxResult{}, invalid("status", "unknown status")
	}
	if in.ReadyOnly && (status != CRMPending || in.PageToken != "") {
		return ListCrmOutboxResult{}, invalid("ready_only", "lists the first PENDING rows only")
	}
	limit, offset, err := page(in.PageSize, in.PageToken, DefaultCRMOutboxPage, MaxCRMOutboxPage)
	if err != nil {
		return ListCrmOutboxResult{}, err
	}
	rc, err := s.crmRenderContextOf(ctx, actor.OrgID)
	if err != nil {
		return ListCrmOutboxResult{}, err
	}
	out := ListCrmOutboxResult{}
	if rc != nil {
		c := crmConnectorFromRow(rc.conn)
		out.Connector = &c
	}
	if in.ReadyOnly && rc != nil {
		// page asked for one row more than the page, to tell a next one.
		return s.listReadyCRMOutbox(ctx, actor.OrgID, rc, limit-1, out)
	}
	rows, err := s.store.ListCRMOutbox(ctx, actor.OrgID, status, limit, offset)
	if err != nil {
		return ListCrmOutboxResult{}, err
	}
	rows, out.NextPageToken = nextToken(rows, limit, offset)
	out.Rows = make([]CRMOutboxRow, 0, len(rows))
	var rendered []CRMRendered
	if rc != nil && status == CRMPending {
		if rendered, err = s.renderCRMRows(ctx, actor.OrgID, rc, rows); err != nil {
			return ListCrmOutboxResult{}, err
		}
	}
	for i, r := range rows {
		row := crmOutboxFromRow(r)
		if rendered != nil {
			row.Rendered = &rendered[i]
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

// listReadyCRMOutbox is ListCrmOutbox's ReadyOnly: the oldest PENDING rows
// that do not wait on a CRM record id, scanning past those that do (at
// most maxCRMOutboxScan rows), so a page full of waiting rows can never
// hide the upsert they wait on.
//
// The scan cap's edge: with more than maxCRMOutboxScan waiting rows ahead
// of every ready one, a read lists none (More false, Waiting the count it
// passed). It cannot last: a row waits only on an upsert that is PENDING
// (an upsert settled without an id settles its waiting rows,
// crmSkipDependents), and an upsert is queued before the rows that name
// its id, so it is older than them and among the first rows scanned.
func (s *service) listReadyCRMOutbox(ctx context.Context, orgID string, rc *crmRenderContext, limit int, out ListCrmOutboxResult) (ListCrmOutboxResult, error) {
	out.Rows = make([]CRMOutboxRow, 0, limit)
	// One deal stage row per contact per read: the sync makes a read's rows
	// side by side, and two moves of one contact (SENT, then REPLIED) must
	// not both find no deal and each create one. The later waits for the
	// next read.
	staged := map[string]bool{}
	// One upsert per contact or account per read, the oldest: two
	// snapshots of one record made side by side could land in either
	// order, and the older one landing last would leave the CRM with it.
	// The newer waits for the next read, after the older settles. The
	// record is claimed before a wait, so a newer snapshot never passes
	// an older one that waits.
	upserted := map[string]bool{}
	for offset := 0; offset < maxCRMOutboxScan; {
		batch, err := s.store.ListCRMOutbox(ctx, orgID, CRMPending, MaxCRMOutboxPage, offset)
		if err != nil {
			return ListCrmOutboxResult{}, err
		}
		rendered, err := s.renderCRMRows(ctx, orgID, rc, batch)
		if err != nil {
			return ListCrmOutboxResult{}, err
		}
		for i, r := range batch {
			if key := crmUpsertRecord(r); key != "" {
				if upserted[key] {
					out.More = true
					continue
				}
				upserted[key] = true
			}
			if rendered[i].WaitingOn != "" {
				out.Waiting++
				continue
			}
			if CRMOutboxKind(r.Kind) == CRMStageChange && r.ContactID != nil {
				if staged[*r.ContactID] {
					out.More = true
					continue
				}
				staged[*r.ContactID] = true
			}
			if len(out.Rows) == limit {
				out.More = true
				return out, nil
			}
			row := crmOutboxFromRow(r)
			row.Rendered = &rendered[i]
			out.Rows = append(out.Rows, row)
		}
		if len(batch) < MaxCRMOutboxPage {
			return out, nil
		}
		offset += len(batch)
	}
	// Scanned as far as one call does: a later call, after the rows
	// listed are settled, reaches the rest.
	out.More = len(out.Rows) > 0
	return out, nil
}

// crmUpsertRecord is the record an upsert row writes ("contact:<id>",
// "account:<id>"), or "" for a row that is not an upsert.
func crmUpsertRecord(r *store.GtmCrmOutbox) string {
	switch CRMOutboxKind(r.Kind) {
	case CRMContactUpsert:
		if r.ContactID != nil {
			return "contact:" + *r.ContactID
		}
	case CRMAccountUpsert:
		if r.AccountID != nil {
			return "account:" + *r.AccountID
		}
	}
	return ""
}

// crmRenderContext is what a row renders with: the enabled connector, its
// parsed mapping and what its setup found.
type crmRenderContext struct {
	conn       *store.GtmCrmConnector
	mapping    CRMMapping
	mappingErr error
	setup      CRMSetupState
}

// crmRenderContextOf is orgID's render context; nil when no connector is
// enabled (nothing renders).
func (s *service) crmRenderContextOf(ctx context.Context, orgID string) (*crmRenderContext, error) {
	conn, err := s.store.GetEnabledCRMConnector(ctx, orgID)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, err
	}
	rc := &crmRenderContext{conn: conn, setup: crmSetupStateOf(conn.SetupState)}
	rc.mapping, rc.mappingErr = ParseCRMMapping(string(conn.Mapping))
	if rc.mappingErr != nil {
		// A stored mapping that no longer parses (it is checked on save):
		// the instructions stand in for every verb.
		rc.mapping = CRMMapping{}
	}
	return rc, nil
}

// renderCRMRows renders rows with rc, reading the CRM ids GTM holds now for
// their contacts and accounts in one read of each per call.
func (s *service) renderCRMRows(ctx context.Context, orgID string, rc *crmRenderContext, rows []*store.GtmCrmOutbox) ([]CRMRendered, error) {
	vars, err := s.crmRowsVars(ctx, orgID, rc, rows)
	if err != nil {
		return nil, err
	}
	out := make([]CRMRendered, len(rows))
	for i, r := range rows {
		kind := CRMOutboxKind(r.Kind)
		if vars[i] == nil {
			out[i] = CRMRendered{Verb: crmVerbOf(kind), SkipReason: "the row's payload does not read"}
			continue
		}
		out[i] = renderCRM(rc.mapping, rc.conn.InstructionsMd, kind, vars[i])
	}
	return out, nil
}

// crmRowsVars are rows' template values (nil for a payload that does not
// read), with the CRM ids GTM holds now for their contacts and accounts,
// read once each per call, and the setup's owner.
func (s *service) crmRowsVars(ctx context.Context, orgID string, rc *crmRenderContext, rows []*store.GtmCrmOutbox) ([]crmVars, error) {
	payloads := make([]*CRMPayload, len(rows))
	var contactIDs []string
	for i, r := range rows {
		var p CRMPayload
		if json.Unmarshal(r.Payload, &p) != nil {
			continue
		}
		payloads[i] = &p
		if p.Contact != nil {
			contactIDs = append(contactIDs, p.Contact.ID)
		}
	}
	contacts := map[string]*store.GtmContact{}
	if len(contactIDs) > 0 {
		found, err := s.store.GetContactsByID(ctx, orgID, uniqueStrings(contactIDs))
		if err != nil {
			return nil, err
		}
		for _, c := range found {
			contacts[c.ID] = c
		}
	}
	var accountIDs []string
	for _, p := range payloads {
		if p == nil {
			continue
		}
		if p.Contact != nil && p.Account == nil {
			if c := contacts[p.Contact.ID]; c != nil && c.AccountID != nil {
				p.Account = &CRMAccountPayload{ID: *c.AccountID}
			}
		}
		if p.Account != nil {
			accountIDs = append(accountIDs, p.Account.ID)
		}
	}
	accounts := map[string]*store.GtmAccount{}
	if len(accountIDs) > 0 {
		found, err := s.store.GetAccountsByID(ctx, orgID, uniqueStrings(accountIDs))
		if err != nil {
			return nil, err
		}
		for _, a := range found {
			accounts[a.ID] = a
		}
	}
	out := make([]crmVars, len(rows))
	for i, r := range rows {
		kind := CRMOutboxKind(r.Kind)
		p := payloads[i]
		if p == nil {
			continue
		}
		var contactCRM, accountCRM string
		if p.Contact != nil {
			if c := contacts[p.Contact.ID]; c != nil {
				contactCRM = c.CrmID
			}
		}
		if p.Account != nil {
			if a := accounts[p.Account.ID]; a != nil {
				accountCRM = a.CrmID
				if p.Account.Name == "" && p.Account.Domain == "" {
					p.Account = crmAccount(a)
				}
			}
		}
		vars := crmVarsOf(r.ID, kind, r.CreatedAt, *p, contactCRM, accountCRM)
		vars["crm.owner_member_id"] = crmClean(rc.setup.OwnerMemberID, maxCRMValueLen, false)
		out[i] = vars
	}
	return out, nil
}

func uniqueStrings(v []string) []string {
	out := slices.Clone(v)
	slices.Sort(out)
	return slices.Compact(out)
}

// crmVarsOf are a row's template values: its payload, cleaned of control
// and invisible characters, the CRM ids GTM holds, and the activity text
// GTM composes.
func crmVarsOf(id string, kind CRMOutboxKind, created time.Time, p CRMPayload, contactCRM, accountCRM string) crmVars {
	line := func(s string) string { return crmClean(s, maxCRMValueLen, false) }
	v := crmVars{
		"outbox.id": id, "outbox.ref": crmRefPrefix + id, "outbox.kind": strings.TrimPrefix(string(kind), "GTM_CRM_OUTBOX_KIND_"),
		"outbox.at": created.UTC().Format(time.RFC3339),
	}
	if c := p.Contact; c != nil {
		name := line(c.Name)
		first, last := splitCRMName(name)
		v["contact.id"], v["contact.name"], v["contact.first_name"], v["contact.last_name"] = c.ID, name, first, last
		v["contact.name_last_first"] = first
		if last != "" {
			v["contact.name_last_first"] = last + ", " + first
		}
		v["contact.email"], v["contact.title"] = line(c.Email), line(c.Title)
		v["contact.linkedin_url"], v["contact.segment"] = line(c.LinkedInURL), line(c.Segment)
		v["contact.crm_id"] = line(contactCRM)
	}
	if a := p.Account; a != nil {
		v["account.id"], v["account.name"], v["account.domain"], v["account.website"] = a.ID, line(a.Name), line(a.Domain), line(a.Website)
		v["account.crm_id"] = line(accountCRM)
	}
	if c := p.Campaign; c != nil {
		v["campaign.id"], v["campaign.name"] = c.ID, line(c.Name)
	}
	if it := p.Item; it != nil {
		to := make([]string, 0, len(it.To))
		for _, a := range it.To {
			to = append(to, line(a))
		}
		at := it.At.UTC().Format(time.RFC3339)
		v["item.id"], v["item.subject"], v["item.to"], v["item.from"] = it.ID, line(it.Subject), to, line(it.From)
		v["item.at"], v["item.direction"] = at, it.Direction
		v["item.body"] = crmClean(it.Body, maxCRMBodyLen, true)
		title := "Email sent: " + line(it.Subject)
		who := "To: " + strings.Join(to, ", ")
		if kind == CRMReply {
			title, who = "Reply received: "+line(it.Subject), "From: "+line(it.From)
		}
		text := []string{title, who, "Date: " + at}
		if c := p.Campaign; c != nil {
			text = append(text, "Campaign: "+line(c.Name))
		}
		text = append(text, "GTM item: "+it.ID)
		if body := v["item.body"].(string); body != "" {
			text = append(text, "", body, "")
		}
		text = append(text, crmRefPrefix+id)
		v["activity.title"], v["activity.text"] = title, strings.Join(text, "\n")
	}
	if st := p.Stage; st != nil {
		v["stage.status"], v["stage.from"] = st.Status, st.From
		// A new deal is named after the company, else the person (by
		// name, else address).
		for _, k := range []string{"contact.email", "contact.name", "account.name"} {
			if name, _ := v[k].(string); name != "" {
				v["deal.name"] = name
			}
		}
	}
	return v
}

// splitCRMName splits a full name at its last space: "Ada Lovelace" is
// ("Ada", "Lovelace"), "Ada" is ("Ada", "").
func splitCRMName(name string) (first, last string) {
	if i := strings.LastIndex(name, " "); i > 0 {
		return name[:i], name[i+1:]
	}
	return name, ""
}

// --- settling rows ---

// AckCrmSync settles a PENDING row; repeating a settlement changes nothing.
func (s *service) AckCrmSync(ctx context.Context, actor Actor, in AckCrmSyncInput) (AckCrmSyncResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return AckCrmSyncResult{}, err
	}
	if err := firstErr(
		checkID("id", in.ID),
		checkLen("crm_system", in.CRMSystem, 0, maxCRMSystemLen),
		checkLen("crm_ref", in.CRMRef, 0, maxCRMRefLen),
		checkLen("error", in.Error, 0, maxCRMErrorLen),
	); err != nil {
		return AckCrmSyncResult{}, err
	}
	if in.Status != CRMDone && in.Status != CRMFailed && in.Status != CRMSkipped {
		return AckCrmSyncResult{}, invalid("status", "DONE, FAILED or SKIPPED")
	}
	if in.Status == CRMFailed && strings.TrimSpace(in.Error) == "" {
		return AckCrmSyncResult{}, invalid("error", "say what failed")
	}
	var out AckCrmSyncResult
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		out = AckCrmSyncResult{}
		row, err := s.store.GetCRMOutbox(ctx, actor.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "crm outbox row", in.ID)
		}
		if CRMOutboxStatus(row.Status) != CRMPending {
			if CRMOutboxStatus(row.Status) == in.Status && (in.CRMRef == "" || in.CRMRef == row.CrmRef) {
				out = AckCrmSyncResult{Row: crmOutboxFromRow(row), AlreadySettled: true}
				return nil
			}
			return ErrCRMAlreadySettled
		}
		if in.Status == CRMDone && strings.TrimSpace(in.CRMRef) == "" {
			// An HTTP connector's call: the record's id is in the CRM's
			// answer, at the verb's id_path. The answer may be missing (a
			// 2xx with no JSON body arrives as null).
			ref, missing, http, err := s.crmRefFromResponse(ctx, actor.OrgID, row, in.Response)
			if err != nil {
				return err
			}
			if http || len(in.Response) > 0 {
				in.CRMRef = ref
				if ref == "" && crmUpsertKind(CRMOutboxKind(row.Kind)) {
					// An upsert's answer that is missing or holds no record
					// id: a failed attempt, never a refusal that leaves the
					// row PENDING at attempts 0 (and the workflow repeating
					// the call forever).
					in.Status, in.Error = CRMFailed, missing
				}
			}
		}
		upsert := crmUpsertKind(CRMOutboxKind(row.Kind))
		if upsert && in.Status == CRMDone && strings.TrimSpace(in.CRMRef) == "" {
			// Every later row names the record by this id: without it they
			// would wait on it forever.
			return invalid("crm_ref", "a contact's or account's upsert is DONE with the id of the record the CRM returned; without one, acknowledge FAILED or SKIPPED")
		}
		system := strings.TrimSpace(in.CRMSystem)
		if system == "" {
			conn, err := s.store.GetEnabledCRMConnector(ctx, actor.OrgID)
			switch {
			case err == nil:
				system = conn.CrmSystem
			case !errors.Is(err, ErrNotFound):
				return err
			}
		}
		now := s.now()
		prev := row.Attempts
		row.Attempts++
		row.UpdatedAt = now
		switch in.Status {
		case CRMDone:
			row.Status, row.CrmSystem, row.CrmRef, row.LastError, row.DoneAt = string(CRMDone), system, strings.TrimSpace(in.CRMRef), "", &now
		case CRMSkipped:
			row.Status, row.LastError, row.DoneAt = string(CRMSkipped), crmClean(in.Error, maxCRMErrorLen, false), &now
		case CRMFailed:
			row.LastError = crmClean(in.Error, maxCRMErrorLen, false)
			if row.Attempts >= MaxCRMAttempts {
				row.Status, row.DoneAt = string(CRMFailed), &now
			}
		}
		if err := s.store.SettleCRMOutbox(ctx, row, CRMPending, prev); err != nil {
			return err
		}
		if in.Status == CRMDone && row.CrmRef != "" {
			note, err := s.crmWriteBack(ctx, row, system)
			if err != nil {
				return err
			}
			out.Note = note
		}
		if upsert && (CRMOutboxStatus(row.Status) == CRMFailed || CRMOutboxStatus(row.Status) == CRMSkipped) {
			if err := s.crmSkipDependents(ctx, row); err != nil {
				return err
			}
		}
		out.Row = crmOutboxFromRow(row)
		return nil
	})
	if err != nil {
		return AckCrmSyncResult{}, err
	}
	return out, nil
}

// crmWriteBack records a synced upsert's CRM record id on its contact or
// account, so the next upsert and every activity name it. It writes no
// outbox row and no revision: it is the CRM's id, not a person's edit. An
// id the record holds already and that differs is kept, never overwritten
// (the rows already synced name it): the note says so, for the agent to
// tell a person, who changes it on the contact or account if the CRM
// replaced the record.
func (s *service) crmWriteBack(ctx context.Context, row *store.GtmCrmOutbox, system string) (string, error) {
	kept := func(what, id string) string {
		return fmt.Sprintf("the %s already has CRM record %s, which GTM keeps; this acknowledgement's %s was not recorded on it. If the CRM replaced that record, a person changes the %s's CRM id in GTM.",
			what, strconvQuote(id), strconvQuote(row.CrmRef), what)
	}
	switch CRMOutboxKind(row.Kind) {
	case CRMContactUpsert:
		if row.ContactID == nil {
			return "", nil
		}
		c, err := s.store.GetContact(ctx, row.OrgID, *row.ContactID)
		switch {
		case errors.Is(err, ErrNotFound):
			return "", nil
		case err != nil:
			return "", err
		case c.CrmID != "" && c.CrmID != row.CrmRef:
			return kept("contact", c.CrmID), nil
		}
		return "", ignoreNotFound(s.store.SetContactCRMID(ctx, row.OrgID, c.ID, system, row.CrmRef))
	case CRMAccountUpsert:
		if row.AccountID == nil {
			return "", nil
		}
		a, err := s.store.GetAccount(ctx, row.OrgID, *row.AccountID)
		switch {
		case errors.Is(err, ErrNotFound):
			return "", nil
		case err != nil:
			return "", err
		case a.CrmID != "" && a.CrmID != row.CrmRef:
			return kept("account", a.CrmID), nil
		}
		return "", ignoreNotFound(s.store.SetAccountCRMID(ctx, row.OrgID, a.ID, system, row.CrmRef))
	}
	return "", nil
}

func ignoreNotFound(err error) error {
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// RetryCrmSync puts a FAILED or SKIPPED row back to PENDING. A person's.
func (s *service) RetryCrmSync(ctx context.Context, actor Actor, in RetryCrmSyncInput) (CRMOutboxRow, error) {
	if err := s.admit(ctx, actor); err != nil {
		return CRMOutboxRow{}, err
	}
	if !actor.Person() {
		return CRMOutboxRow{}, personOnly("retry a CRM sync")
	}
	if err := checkID("id", in.ID); err != nil {
		return CRMOutboxRow{}, err
	}
	var out CRMOutboxRow
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		row, err := s.store.GetCRMOutbox(ctx, actor.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "crm outbox row", in.ID)
		}
		from := CRMOutboxStatus(row.Status)
		if from != CRMFailed && from != CRMSkipped {
			return ErrCRMNotRetryable
		}
		prev := row.Attempts
		row.Status, row.Attempts, row.LastError, row.DoneAt, row.UpdatedAt = string(CRMPending), 0, "", nil, s.now()
		row.SkippedBy = ""
		if err := s.store.SettleCRMOutbox(ctx, row, from, prev); err != nil {
			return err
		}
		if crmUpsertKind(CRMOutboxKind(row.Kind)) {
			if err := s.crmRequeueDependents(ctx, row); err != nil {
				return err
			}
		}
		out = crmOutboxFromRow(row)
		return nil
	})
	return out, err
}

// --- rows that wait on an upsert ---

// crmUpsertKind reports whether kind writes a CRM record whose id later
// rows name.
func crmUpsertKind(kind CRMOutboxKind) bool {
	return kind == CRMContactUpsert || kind == CRMAccountUpsert
}

// crmDependents are, per upsert kind, the id its dependents wait on and
// the reason they are settled SKIPPED with when it settles with none.
// RetryCrmSync finds them to put back by skipped_by (the upsert's row id),
// never by the text.
var crmDependents = map[CRMOutboxKind]struct{ path, reason string }{
	CRMContactUpsert: {"contact.crm_id", "skipped with the contact's CRM upsert, which settled without a CRM record id; retrying that upsert puts this row back"},
	CRMAccountUpsert: {"account.crm_id", "skipped with the account's CRM upsert, which settled without a CRM record id; retrying that upsert puts this row back"},
}

// crmDependentsOf lists the record's rows in status (the upsert's contact,
// or its account and the account's contacts), and whether another PENDING
// upsert of the record is among them.
func (s *service) crmDependentsOf(ctx context.Context, upsert *store.GtmCrmOutbox, status CRMOutboxStatus) ([]*store.GtmCrmOutbox, error) {
	contactID, accountID := "", deref(upsert.AccountID)
	if CRMOutboxKind(upsert.Kind) == CRMContactUpsert {
		contactID, accountID = deref(upsert.ContactID), ""
	}
	if contactID == "" && accountID == "" {
		return nil, nil
	}
	return s.store.ListCRMOutboxFor(ctx, upsert.OrgID, status, contactID, accountID, maxCRMDependents)
}

// crmSkipDependents settles SKIPPED the PENDING rows that, rendered now,
// wait on the record of upsert, which settled FAILED or SKIPPED with no
// record id: nothing would ever give them one. None is when another upsert
// of the record is still pending (it may yet), or no connector is enabled
// (nothing renders, so nothing waits). In upsert's transaction.
func (s *service) crmSkipDependents(ctx context.Context, upsert *store.GtmCrmOutbox) error {
	dep := crmDependents[CRMOutboxKind(upsert.Kind)]
	rows, err := s.crmDependentsOf(ctx, upsert, CRMPending)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.Kind == upsert.Kind && r.ID != upsert.ID {
			return nil
		}
	}
	rc, err := s.crmRenderContextOf(ctx, upsert.OrgID)
	if err != nil || rc == nil {
		return err
	}
	rendered, err := s.renderCRMRows(ctx, upsert.OrgID, rc, rows)
	if err != nil {
		return err
	}
	now := s.now()
	for i, r := range rows {
		if r.ID == upsert.ID || rendered[i].WaitingOn != dep.path {
			continue
		}
		r.Status, r.LastError, r.DoneAt, r.UpdatedAt = string(CRMSkipped), dep.reason, &now, now
		r.SkippedBy = upsert.ID
		if err := s.store.SettleCRMOutbox(ctx, r, CRMPending, r.Attempts); err != nil {
			return err
		}
	}
	return nil
}

// crmRequeueDependents puts back to PENDING the rows crmSkipDependents
// settled with upsert, now that a person retries it.
func (s *service) crmRequeueDependents(ctx context.Context, upsert *store.GtmCrmOutbox) error {
	rows, err := s.crmDependentsOf(ctx, upsert, CRMSkipped)
	if err != nil {
		return err
	}
	now := s.now()
	for _, r := range rows {
		if r.SkippedBy != upsert.ID {
			continue
		}
		prev := r.Attempts
		r.Status, r.Attempts, r.LastError, r.DoneAt, r.UpdatedAt = string(CRMPending), 0, "", nil, now
		r.SkippedBy = ""
		if err := s.store.SettleCRMOutbox(ctx, r, CRMSkipped, prev); err != nil {
			return err
		}
	}
	return nil
}

// --- connectors ---

// ensureCRMConnectors seeds the default connectors an org lacks
// (disabled), and refreshes a seeded one nobody edited when its seed rose.
func (s *service) ensureCRMConnectors(ctx context.Context, orgID string) error {
	rows, err := s.store.ListCRMConnectors(ctx, orgID)
	if err != nil {
		return err
	}
	have := make(map[string]*store.GtmCrmConnector, len(rows))
	for _, r := range rows {
		if r.SeedKey != "" {
			have[r.SeedKey] = r
		}
	}
	now := s.now()
	var seed, refresh []*store.GtmCrmConnector
	for _, d := range defaultCRMConnectors {
		r, ok := have[d.Key]
		switch {
		case !ok:
			seed = append(seed, seededCRMConnectorRow(orgID, d, now))
		case CRMConnectorSource(r.Source) == CRMConnectorSeed && r.SeedVersion < d.Version:
			refresh = append(refresh, seededCRMConnectorRow(orgID, d, now))
		}
	}
	if len(seed) == 0 && len(refresh) == 0 {
		return nil
	}
	return s.store.InTx(ctx, func(ctx context.Context) error {
		for _, r := range seed {
			if err := s.store.SeedCRMConnector(ctx, r); err != nil {
				return err
			}
		}
		for _, r := range refresh {
			if err := s.store.RefreshSeededCRMConnector(ctx, r); err != nil {
				return err
			}
		}
		return nil
	})
}

// ListCrmConnectors lists the org's connectors by name, seeding first.
func (s *service) ListCrmConnectors(ctx context.Context, actor Actor) ([]CRMConnector, error) {
	if err := s.admit(ctx, actor); err != nil {
		return nil, err
	}
	if err := s.ensureCRMConnectors(ctx, actor.OrgID); err != nil {
		return nil, err
	}
	rows, err := s.store.ListCRMConnectors(ctx, actor.OrgID)
	if err != nil {
		return nil, err
	}
	out := make([]CRMConnector, 0, len(rows))
	for _, r := range rows {
		out = append(out, crmConnectorFromRow(r))
	}
	return out, nil
}

// UpsertCrmConnector creates or replaces a connector. A person's.
func (s *service) UpsertCrmConnector(ctx context.Context, actor Actor, in UpsertCrmConnectorInput) (CRMConnector, error) {
	if err := s.admit(ctx, actor); err != nil {
		return CRMConnector{}, err
	}
	if !actor.Person() {
		return CRMConnector{}, personOnly("change a CRM connector")
	}
	name := strings.TrimSpace(in.Name)
	if err := firstErr(
		checkLen("name", name, 1, maxCRMConnectorName),
		checkLen("instructions_md", in.InstructionsMD, 0, MaxCRMInstructionsLen),
	); err != nil {
		return CRMConnector{}, err
	}
	if in.Kind != CRMConnectorMCP && in.Kind != CRMConnectorIntegration {
		return CRMConnector{}, invalid("kind", "MCP or INTEGRATION")
	}
	if !reCRMServer.MatchString(in.ServerOrIntegration) {
		return CRMConnector{}, invalid("server_or_integration", "the MCP server's name or the integration's id: letters, digits, _ . -")
	}
	if !reCRMSystem.MatchString(in.CRMSystem) {
		return CRMConnector{}, invalid("crm_system", "a lower-case name, like attio")
	}
	mapping, err := ParseCRMMapping(in.MappingJSON)
	if err != nil {
		return CRMConnector{}, err
	}
	if err := checkCRMTools(in.Kind, in.ServerOrIntegration, mapping); err != nil {
		return CRMConnector{}, err
	}
	canonical, err := json.Marshal(mapping)
	if err != nil {
		return CRMConnector{}, fmt.Errorf("crm mapping: %w", err)
	}
	var out CRMConnector
	err = s.store.InTx(ctx, func(ctx context.Context) error {
		now := s.now()
		var row *store.GtmCrmConnector
		if in.ID == "" {
			if in.ExpectedRevision != 0 {
				return invalid("expected_revision", "0 creates a connector")
			}
			n, err := s.store.ListCRMConnectors(ctx, actor.OrgID)
			if err != nil {
				return err
			}
			if len(n) >= MaxCRMConnectors {
				return ErrTooManyCRMConnectors
			}
			row = &store.GtmCrmConnector{ID: ulid.Make().String(), OrgID: actor.OrgID, Revision: 1, CreatedAt: now}
		} else {
			if err := checkRevision(in.ExpectedRevision); err != nil {
				return err
			}
			cur, err := s.store.GetCRMConnector(ctx, actor.OrgID, in.ID)
			if err != nil {
				return s.notFound(ctx, err, "crm connector", in.ID)
			}
			if cur.Revision != in.ExpectedRevision {
				return conflict(in.ID, in.ExpectedRevision, cur.Revision)
			}
			row = cur
		}
		row.Name, row.Kind, row.ServerOrIntegration, row.CrmSystem = name, string(in.Kind), in.ServerOrIntegration, in.CRMSystem
		row.Mapping, row.InstructionsMd, row.Enabled = canonical, in.InstructionsMD, in.Enabled
		row.Source, row.UpdatedBy, row.UpdatedAt = string(CRMConnectorPerson), actor.UserID, now
		if in.Enabled {
			if err := s.store.DisableOtherCRMConnectors(ctx, actor.OrgID, row.ID); err != nil {
				return err
			}
		}
		if in.ID == "" {
			if err := s.store.CreateCRMConnector(ctx, row); err != nil {
				return err
			}
		} else if err := s.store.UpdateCRMConnector(ctx, row, in.ExpectedRevision); err != nil {
			return err
		}
		stored, err := s.store.GetCRMConnector(ctx, actor.OrgID, row.ID)
		if err != nil {
			return err
		}
		out = crmConnectorFromRow(stored)
		return nil
	})
	return out, err
}

// TestCrmConnector renders a made-up sample row of every kind with a
// mapping. A person's.
func (s *service) TestCrmConnector(ctx context.Context, actor Actor, in TestCrmConnectorInput) (TestCrmConnectorResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return TestCrmConnectorResult{}, err
	}
	if !actor.Person() {
		return TestCrmConnectorResult{}, personOnly("test a CRM connector")
	}
	if err := checkLen("instructions_md", in.InstructionsMD, 0, MaxCRMInstructionsLen); err != nil {
		return TestCrmConnectorResult{}, err
	}
	m, err := ParseCRMMapping(in.MappingJSON)
	if err != nil {
		var v *ValidationError
		if errors.As(err, &v) {
			return TestCrmConnectorResult{MappingError: v.Reason}, nil
		}
		return TestCrmConnectorResult{}, err
	}
	out := TestCrmConnectorResult{Results: make([]CRMTestResult, 0, len(CRMOutboxKinds))}
	for _, kind := range CRMOutboxKinds {
		id, p := crmSample(kind)
		body, err := json.Marshal(p)
		if err != nil {
			return TestCrmConnectorResult{}, fmt.Errorf("crm sample: %w", err)
		}
		vars := crmVarsOf(id, kind, p.At, p, "sample-person-record-id", "sample-company-record-id")
		vars["crm.owner_member_id"] = "sample-owner-member-id"
		out.Results = append(out.Results, CRMTestResult{Kind: kind, Payload: body, Rendered: renderCRM(m, in.InstructionsMD, kind, vars)})
	}
	return out, nil
}

// crmSample is a made-up row of kind (example.com data only).
func crmSample(kind CRMOutboxKind) (string, CRMPayload) {
	at := time.Date(2026, 1, 15, 9, 30, 0, 0, time.UTC)
	contact := &CRMContactPayload{ID: "sample-contact", Name: "Ada Example", Email: "ada@example.com", Title: "Head of Platform", AccountID: "sample-account"}
	account := &CRMAccountPayload{ID: "sample-account", Name: "Example Corp", Domain: "example.com", Website: "https://example.com"}
	campaign := &CRMCampaignPayload{ID: "sample-campaign", Name: "Sample campaign"}
	p := CRMPayload{Event: crmEvents[kind], At: at}
	switch kind {
	case CRMContactUpsert:
		p.Contact, p.Account = contact, account
	case CRMAccountUpsert:
		p.Account = account
	case CRMEmailSent:
		p.Contact, p.Campaign = contact, campaign
		p.Item = &CRMItemPayload{ID: "sample-item", Subject: "Quick question", To: []string{"ada@example.com"}, From: "me@example.org", At: at, Direction: "OUTBOUND"}
	case CRMReply:
		p.Contact, p.Campaign = contact, campaign
		p.Item = &CRMItemPayload{ID: "sample-item", Subject: "Re: Quick question", From: "ada@example.com", At: at, Direction: "INBOUND"}
	case CRMStageChange:
		p.Contact, p.Campaign = contact, campaign
		p.Stage = &CRMStagePayload{Status: "MEETING", From: "REPLIED"}
	}
	return "sample-" + crmEvents[kind], p
}

// --- settings ---

// GetGtmSettings returns the org's settings, the defaults when none is
// saved.
func (s *service) GetGtmSettings(ctx context.Context, actor Actor) (Settings, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Settings{}, err
	}
	row, err := s.store.GetOrgSettings(ctx, actor.OrgID)
	switch {
	case errors.Is(err, ErrNotFound):
		return Settings{OrgID: actor.OrgID, Links: DefaultLinkSettings()}, nil
	case err != nil:
		return Settings{}, err
	}
	return settingsFromRow(row), nil
}

// UpdateGtmSettings writes the org's settings at the revision read. A
// person's.
func (s *service) UpdateGtmSettings(ctx context.Context, actor Actor, in UpdateGtmSettingsInput) (Settings, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Settings{}, err
	}
	if !actor.Person() {
		return Settings{}, personOnly("change the org's GTM settings")
	}
	if in.ExpectedRevision < 0 {
		return Settings{}, invalid("expected_revision", "0 or more")
	}
	var out Settings
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		now := s.now()
		def := DefaultLinkSettings()
		row := &store.GtmOrgSetting{OrgID: actor.OrgID, UtmSkipChannelTypes: def.SkipChannelTypes, UtmEmailContent: string(def.EmailContent)}
		// The link settings a request leaves out are kept: read them first.
		cur, err := s.store.GetOrgSettings(ctx, actor.OrgID)
		switch {
		case err == nil:
			row = cur
		case !errors.Is(err, ErrNotFound):
			return err
		}
		row.CrmIncludeBodies, row.UpdatedBy, row.CreatedAt, row.UpdatedAt = in.CRMIncludeBodies, actor.UserID, now, now
		if err := s.applyLinkSettings(ctx, actor.OrgID, row, in.Links); err != nil {
			return err
		}
		if err := s.store.PutOrgSettings(ctx, row, in.ExpectedRevision); err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				cur, gerr := s.store.GetOrgSettings(ctx, actor.OrgID)
				current := int32(0)
				if gerr == nil {
					current = cur.Revision
				}
				return conflict(actor.OrgID, in.ExpectedRevision, current)
			}
			return err
		}
		stored, err := s.store.GetOrgSettings(ctx, actor.OrgID)
		if err != nil {
			return err
		}
		out = settingsFromRow(stored)
		return nil
	})
	return out, err
}

// --- conversions ---

func crmOutboxFromRow(r *store.GtmCrmOutbox) CRMOutboxRow {
	return CRMOutboxRow{
		ID: r.ID, OrgID: r.OrgID, Kind: CRMOutboxKind(r.Kind), Status: CRMOutboxStatus(r.Status),
		ContactID: deref(r.ContactID), AccountID: deref(r.AccountID), ItemID: deref(r.ItemID), CampaignID: deref(r.CampaignID),
		Payload: slices.Clone(r.Payload), Attempts: r.Attempts, LastError: r.LastError, CRMSystem: r.CrmSystem, CRMRef: r.CrmRef,
		CreatedAt: r.CreatedAt, DoneAt: r.DoneAt,
	}
}

func crmConnectorFromRow(r *store.GtmCrmConnector) CRMConnector {
	return CRMConnector{
		ID: r.ID, OrgID: r.OrgID, Name: r.Name, Kind: CRMConnectorKind(r.Kind), ServerOrIntegration: r.ServerOrIntegration,
		CRMSystem: r.CrmSystem, MappingJSON: string(r.Mapping), InstructionsMD: r.InstructionsMd, Enabled: r.Enabled,
		Source: CRMConnectorSource(r.Source), Revision: r.Revision, UpdatedBy: r.UpdatedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		SetupStateJSON: crmSetupStateJSON(r.SetupState),
	}
}

func settingsFromRow(r *store.GtmOrgSetting) Settings {
	return Settings{OrgID: r.OrgID, CRMIncludeBodies: r.CrmIncludeBodies, Revision: r.Revision, UpdatedBy: r.UpdatedBy, UpdatedAt: r.UpdatedAt,
		Links: linkSettingsFromRow(r), EventPreferences: eventPreferencesFromRow(r)}
}
