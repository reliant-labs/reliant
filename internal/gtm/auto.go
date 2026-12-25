// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/gtm/claimcheck"
	"github.com/reliant-labs/reliant/internal/store"
)

// Auto-approve rules: an org's own, person-set rules that let an email go
// out without an approval card (EMAIL_SEND) or a non-email item move from
// REVIEW to APPROVED (ITEM_APPROVE). Every rule is off by default, and the
// org's kill switch (gtm_auto_settings.paused) stops them all at once. Whoever
// set a rule's current revision is the approver of record of what it does,
// and every action is written to gtm_auto_actions with the rule, its
// revision, that person, the rule's creator and the content hash. There is
// no rule kind for claims or strategies.
//
// Where each guardrail is enforced:
//
//   - The settings RPCs: every one is a person's (requirePerson).
//   - EMAIL_SEND: EvaluateAutoSend (what the send_gtm_email tool asks before
//     raising a card) and again in SendItemEmail's hold transaction
//     (autoSendClaim): the kill switch, the rule on and at the revision
//     evaluated, scope, status, suppression, unsubscribe line, claims, the
//     bound account and the org's caps.
//   - The suppression list applies to every send, card or auto: the card
//     refuses (CheckSuppression) and so does the hold transaction.
//   - ITEM_APPROVE: autoApprove, in the same transaction as the write that
//     leaves an item in REVIEW.
//
// Cap atomicity rests on two things together: the claim's transaction is
// SERIALIZABLE (pgStore.InTx, retried on a serialization failure), and it
// locks the org's settings row (LockAutoSettings, SELECT … FOR UPDATE)
// before it counts the org's sends and writes its own PENDING row. The lock
// serializes the org's claims; SERIALIZABLE guarantees a claim's count sees
// every claim committed before it. The isolation level must NOT be lowered.

// requirePerson is every approvals-settings method's first check after the
// gate.
func (s *service) requirePerson(ctx context.Context, actor Actor, action string) error {
	if err := s.admit(ctx, actor); err != nil {
		return err
	}
	if !actor.Person() {
		return personOnly(action)
	}
	return nil
}

// --- settings ---

// GetApprovalSettings returns the kill switch and every rule.
func (s *service) GetApprovalSettings(ctx context.Context, actor Actor) (ApprovalSettings, error) {
	if err := s.requirePerson(ctx, actor, "see the approvals settings"); err != nil {
		return ApprovalSettings{}, err
	}
	return s.approvalSettings(ctx, actor.OrgID)
}

func (s *service) approvalSettings(ctx context.Context, orgID string) (ApprovalSettings, error) {
	set, err := s.store.GetAutoSettings(ctx, orgID)
	if err != nil {
		return ApprovalSettings{}, err
	}
	rows, err := s.store.ListAutoRules(ctx, orgID, "")
	if err != nil {
		return ApprovalSettings{}, err
	}
	out := ApprovalSettings{
		Paused: set.Paused, HourlyCap: set.HourlyCap, DailyCap: set.DailyCap,
		UpdatedBy: set.UpdatedBy, UpdatedAt: set.UpdatedAt, Rules: make([]AutoRule, 0, len(rows)),
	}
	for _, r := range rows {
		out.Rules = append(out.Rules, autoRuleFromRow(r))
	}
	return out, nil
}

// SetAutoRulesPaused flips the org's kill switch. Every auto action reads it
// at the moment it acts, so it stops them from the next one on.
func (s *service) SetAutoRulesPaused(ctx context.Context, actor Actor, paused bool) (ApprovalSettings, error) {
	if err := s.requirePerson(ctx, actor, "pause or resume the auto-approve rules"); err != nil {
		return ApprovalSettings{}, err
	}
	return s.putAutoSettings(ctx, actor, func(row *store.GtmAutoSetting) { row.Paused = paused })
}

// SetAutoSendCaps sets the org's auto-send caps. They count every rule's
// sends together; a rule may only set lower limits of its own.
func (s *service) SetAutoSendCaps(ctx context.Context, actor Actor, hourly, daily int32) (ApprovalSettings, error) {
	if err := s.requirePerson(ctx, actor, "change the auto-send caps"); err != nil {
		return ApprovalSettings{}, err
	}
	switch {
	case hourly < 1 || hourly > maxAutoHourlyCap:
		return ApprovalSettings{}, invalid("hourly_cap", fmt.Sprintf("between 1 and %d", maxAutoHourlyCap))
	case daily < 1 || daily > maxAutoDailyCap:
		return ApprovalSettings{}, invalid("daily_cap", fmt.Sprintf("between 1 and %d", maxAutoDailyCap))
	case hourly > daily:
		return ApprovalSettings{}, invalid("hourly_cap", "at most the daily cap")
	}
	return s.putAutoSettings(ctx, actor, func(row *store.GtmAutoSetting) { row.HourlyCap, row.DailyCap = hourly, daily })
}

// putAutoSettings changes the org's settings row under its lock, which waits
// out any auto-send claiming right now: once this commits, no send that read
// the row before it can claim.
func (s *service) putAutoSettings(ctx context.Context, actor Actor, change func(*store.GtmAutoSetting)) (ApprovalSettings, error) {
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		cur, err := s.store.LockAutoSettings(ctx, actor.OrgID)
		if err != nil {
			return err
		}
		row := *cur
		change(&row)
		row.UpdatedBy, row.UpdatedAt = actor.UserID, s.now()
		return s.store.PutAutoSettings(ctx, &row)
	})
	if err != nil {
		return ApprovalSettings{}, err
	}
	return s.approvalSettings(ctx, actor.OrgID)
}

// --- rules ---

// CreateAutoRule adds a rule. Its creator is its approver of record until
// someone changes it.
func (s *service) CreateAutoRule(ctx context.Context, actor Actor, in CreateAutoRuleInput) (AutoRule, error) {
	if err := s.requirePerson(ctx, actor, "create an auto-approve rule"); err != nil {
		return AutoRule{}, err
	}
	if !slices.Contains(autoRuleKinds, in.Kind) {
		// No other kind exists: not for claims (facts), not for strategies.
		return AutoRule{}, invalid("kind", "a rule sends emails (EMAIL_SEND) or approves items (ITEM_APPROVE); nothing else")
	}
	set, err := normalizeAutoSettings(in.Kind, in.Settings)
	if err != nil {
		return AutoRule{}, err
	}
	if set.FromAddress != "" && !s.aliases {
		return AutoRule{}, ErrSendAsAliasesOff
	}
	now := s.now()
	row := autoRuleRow(set)
	row.OrgID, row.Kind = actor.OrgID, string(in.Kind)
	row.CreatedBy, row.UpdatedBy = actor.UserID, actor.UserID
	row.Revision, row.CreatedAt, row.UpdatedAt = 1, now, now
	err = s.store.InTx(ctx, func(ctx context.Context) error {
		if err := s.checkRuleCampaigns(ctx, actor.OrgID, set.CampaignIDs); err != nil {
			return err
		}
		return s.store.CreateAutoRule(ctx, row)
	})
	if err != nil {
		return AutoRule{}, err
	}
	return autoRuleFromRow(row), nil
}

// UpdateAutoRule replaces a rule's settings. Its revision moves, so a send
// evaluated under the old settings is refused at the moment it would go, and
// the person who made the change becomes its approver of record.
func (s *service) UpdateAutoRule(ctx context.Context, actor Actor, in UpdateAutoRuleInput) (AutoRule, error) {
	if err := s.requirePerson(ctx, actor, "change an auto-approve rule"); err != nil {
		return AutoRule{}, err
	}
	if err := firstErr(checkID("id", in.ID), checkRevision(in.ExpectedRevision)); err != nil {
		return AutoRule{}, err
	}
	var out AutoRule
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		cur, err := s.store.GetAutoRule(ctx, actor.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "auto rule", in.ID)
		}
		if cur.Revision != in.ExpectedRevision {
			return conflict(in.ID, in.ExpectedRevision, cur.Revision)
		}
		set, err := normalizeAutoSettings(AutoRuleKind(cur.Kind), in.Settings)
		if err != nil {
			return err
		}
		// Off, no new alias: clearing it, or keeping the one it has, is
		// fine.
		if set.FromAddress != "" && set.FromAddress != cur.FromAddress && !s.aliases {
			return ErrSendAsAliasesOff
		}
		if err := s.checkRuleCampaigns(ctx, actor.OrgID, set.CampaignIDs); err != nil {
			return err
		}
		row := autoRuleRow(set)
		row.ID, row.OrgID, row.Kind = cur.ID, cur.OrgID, cur.Kind
		row.CreatedBy, row.CreatedAt = cur.CreatedBy, cur.CreatedAt
		// Why the system paused it stays on the rule until a person turns
		// it back on.
		if !set.Enabled {
			row.PausedReason, row.PausedItemID, row.PausedAt = cur.PausedReason, cur.PausedItemID, cur.PausedAt
		}
		row.UpdatedBy, row.UpdatedAt = actor.UserID, s.now()
		if err := s.store.UpdateAutoRule(ctx, row, in.ExpectedRevision); err != nil {
			return s.writeErr(err, in.ID, in.ExpectedRevision, func() (int32, error) {
				r, err := s.store.GetAutoRule(ctx, actor.OrgID, in.ID)
				if err != nil {
					return 0, err
				}
				return r.Revision, nil
			})
		}
		row.Revision = in.ExpectedRevision + 1
		out = autoRuleFromRow(row)
		return nil
	})
	return out, err
}

// DeleteAutoRule removes a rule; its audit rows stay.
func (s *service) DeleteAutoRule(ctx context.Context, actor Actor, in DeleteAutoRuleInput) error {
	if err := s.requirePerson(ctx, actor, "delete an auto-approve rule"); err != nil {
		return err
	}
	if err := checkID("id", in.ID); err != nil {
		return err
	}
	return s.notFound(ctx, s.store.DeleteAutoRule(ctx, actor.OrgID, in.ID), "auto rule", in.ID)
}

func (s *service) checkRuleCampaigns(ctx context.Context, orgID string, ids []string) error {
	for _, id := range ids {
		if err := s.checkCampaignLink(ctx, orgID, id); err != nil {
			return err
		}
	}
	return nil
}

// normalizeAutoSettings validates in for a rule of kind and returns it
// normalized: trimmed and lower-cased lists, deduplicated.
func normalizeAutoSettings(kind AutoRuleKind, in AutoRuleSettings) (AutoRuleSettings, error) {
	out := in
	out.Name = strings.TrimSpace(in.Name)
	if err := checkLen("name", out.Name, 1, maxAutoRuleNameLen); err != nil {
		return out, err
	}
	out.CampaignIDs = dedupe(trimAll(in.CampaignIDs))
	if len(out.CampaignIDs) > maxAutoRuleCampaigns {
		return out, invalid("campaign_ids", fmt.Sprintf("at most %d", maxAutoRuleCampaigns))
	}
	if out.AllCampaigns {
		out.CampaignIDs = nil
	} else if len(out.CampaignIDs) == 0 {
		return out, invalid("campaign_ids", "name the campaigns, or cover all of them")
	}
	if len(in.Formats) == 0 {
		return out, invalid("formats", "required")
	}
	out.Formats = nil
	for _, f := range in.Formats {
		if !slices.Contains(itemFormats, f) {
			return out, invalid("formats", "unknown format")
		}
		// A deck is investor and sales material: a person approves each one.
		if f == FormatDeck {
			return out, invalid("formats", "a deck is approved by a person; no rule covers it")
		}
		if (kind == AutoRuleEmailSend) != f.EmailType() {
			if kind == AutoRuleEmailSend {
				return out, invalid("formats", "an email-send rule covers EMAIL and COLD_OUTREACH only")
			}
			return out, invalid("formats", "an approve rule covers non-email formats; an email is covered by an email-send rule")
		}
		if !slices.Contains(out.Formats, f) {
			out.Formats = append(out.Formats, f)
		}
	}
	if kind == AutoRuleItemApprove {
		if in.AllowAnyRecipient || len(in.AllowedDomains)+len(in.AllowedAddresses) > 0 || in.HourlyCap != 0 || in.DailyCap != 0 ||
			in.ConnectionID != "" || in.SenderAddress != "" || in.SendFromReview || strings.TrimSpace(in.FromAddress) != "" {
			return out, invalid("kind", "recipients, caps, the sending account, its send-as alias and sending from review are an email-send rule's")
		}
		return out, nil
	}
	out.AllowedDomains = dedupe(lowerAll(trimAll(in.AllowedDomains)))
	for i, d := range out.AllowedDomains {
		d = strings.TrimPrefix(d, "@")
		if err := checkDomain(d); err != nil {
			return out, invalid("allowed_domains", fmt.Sprintf("%q is not a domain", d))
		}
		out.AllowedDomains[i] = d
	}
	out.AllowedAddresses = dedupe(lowerAll(trimAll(in.AllowedAddresses)))
	if err := checkRecipients(out.AllowedAddresses); err != nil {
		return out, invalid("allowed_addresses", "every entry must be a plain ASCII email address")
	}
	if len(out.AllowedDomains) > maxAutoRuleDomains || len(out.AllowedAddresses) > maxAutoRuleAddresses {
		return out, invalid("allowed_domains", "too many recipients listed")
	}
	if !out.AllowAnyRecipient && len(out.AllowedDomains)+len(out.AllowedAddresses) == 0 {
		return out, invalid("allowed_addresses", "list the domains or addresses it may send to, or allow any recipient")
	}
	// A rule's caps are optional lower limits (0: none, the org's apply).
	switch {
	case out.HourlyCap < 0 || out.HourlyCap > maxAutoHourlyCap:
		return out, invalid("hourly_cap", fmt.Sprintf("0 (none) or up to %d", maxAutoHourlyCap))
	case out.DailyCap < 0 || out.DailyCap > maxAutoDailyCap:
		return out, invalid("daily_cap", fmt.Sprintf("0 (none) or up to %d", maxAutoDailyCap))
	case out.HourlyCap > 0 && out.DailyCap > 0 && out.HourlyCap > out.DailyCap:
		return out, invalid("hourly_cap", "at most the daily cap")
	}
	out.ConnectionID = strings.TrimSpace(in.ConnectionID)
	if out.ConnectionID == "" {
		return out, invalid("connection_id", "choose the Gmail account the rule sends from")
	}
	out.SenderAddress = strings.ToLower(strings.TrimSpace(in.SenderAddress))
	if checkRecipients([]string{out.SenderAddress}) != nil || out.SenderAddress == "" {
		return out, invalid("sender_address", "the sending account's address")
	}
	// The alias a covered send goes out as: "" the primary address only.
	out.FromAddress = strings.ToLower(strings.TrimSpace(in.FromAddress))
	if out.FromAddress != "" && (len(out.FromAddress) > maxFromAddressLen || checkRecipients([]string{out.FromAddress}) != nil) {
		return out, invalid("from_address", "a bare email address the sending account can send as, or empty for its primary address")
	}
	return out, nil
}

func checkDomain(d string) error {
	if d == "" || !strings.Contains(d, ".") || len(d) > 253 {
		return errors.New("not a domain")
	}
	for _, r := range d {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '.' {
			return errors.New("not a domain")
		}
	}
	return nil
}

func trimAll(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func lowerAll(in []string) []string {
	for i := range in {
		in[i] = strings.ToLower(in[i])
	}
	return in
}

func dedupe(in []string) []string {
	out := in[:0:0]
	for _, s := range in {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func autoRuleRow(s AutoRuleSettings) *store.GtmAutoRule {
	formats := make([]string, len(s.Formats))
	for i, f := range s.Formats {
		formats[i] = string(f)
	}
	return &store.GtmAutoRule{
		Name: s.Name, Enabled: s.Enabled, AllCampaigns: s.AllCampaigns, CampaignIds: nonNil(s.CampaignIDs),
		Formats: formats, AllowAnyRecipient: s.AllowAnyRecipient, AllowedDomains: nonNil(s.AllowedDomains),
		AllowedAddresses: nonNil(s.AllowedAddresses), HourlyCap: s.HourlyCap, DailyCap: s.DailyCap,
		ConnectionID: s.ConnectionID, SenderAddress: s.SenderAddress, SendFromReview: s.SendFromReview,
		FromAddress: s.FromAddress,
	}
}

func autoRuleFromRow(r *store.GtmAutoRule) AutoRule {
	formats := make([]ItemFormat, len(r.Formats))
	for i, f := range r.Formats {
		formats[i] = ItemFormat(f)
	}
	return AutoRule{
		ID: r.ID, OrgID: r.OrgID, Kind: AutoRuleKind(r.Kind),
		AutoRuleSettings: AutoRuleSettings{
			Name: r.Name, Enabled: r.Enabled, AllCampaigns: r.AllCampaigns, CampaignIDs: slices.Clone(r.CampaignIds),
			Formats: formats, AllowAnyRecipient: r.AllowAnyRecipient, AllowedDomains: slices.Clone(r.AllowedDomains),
			AllowedAddresses: slices.Clone(r.AllowedAddresses), HourlyCap: r.HourlyCap, DailyCap: r.DailyCap,
			ConnectionID: r.ConnectionID, SenderAddress: r.SenderAddress, SendFromReview: r.SendFromReview,
			FromAddress: r.FromAddress,
		},
		CreatedBy: r.CreatedBy, UpdatedBy: r.UpdatedBy, Revision: r.Revision, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		PausedReason: r.PausedReason, PausedItemID: r.PausedItemID, PausedAt: derefTime(r.PausedAt),
	}
}

// --- suppressions ---

// ListSuppressions lists the org's suppression list.
func (s *service) ListSuppressions(ctx context.Context, actor Actor) ([]Suppression, error) {
	if err := s.requirePerson(ctx, actor, "see the suppression list"); err != nil {
		return nil, err
	}
	rows, err := s.store.ListSuppressions(ctx, actor.OrgID, 0)
	if err != nil {
		return nil, err
	}
	out := make([]Suppression, 0, len(rows))
	for _, r := range rows {
		out = append(out, Suppression{Entry: r.Entry, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt})
	}
	return out, nil
}

// AddSuppression adds an address or a bare domain.
func (s *service) AddSuppression(ctx context.Context, actor Actor, entry string) (Suppression, error) {
	if err := s.requirePerson(ctx, actor, "change the suppression list"); err != nil {
		return Suppression{}, err
	}
	e, err := normalizeSuppression(entry)
	if err != nil {
		return Suppression{}, err
	}
	row := &store.GtmSuppression{OrgID: actor.OrgID, Entry: e, CreatedBy: actor.UserID, CreatedAt: s.now()}
	if err := s.store.AddSuppression(ctx, row); err != nil {
		return Suppression{}, err
	}
	return Suppression{Entry: row.Entry, CreatedBy: row.CreatedBy, CreatedAt: row.CreatedAt}, nil
}

// RemoveSuppression takes an entry off the list.
func (s *service) RemoveSuppression(ctx context.Context, actor Actor, entry string) error {
	if err := s.requirePerson(ctx, actor, "change the suppression list"); err != nil {
		return err
	}
	e, err := normalizeSuppression(entry)
	if err != nil {
		return err
	}
	return s.notFound(ctx, s.store.RemoveSuppression(ctx, actor.OrgID, e), "suppression", e)
}

// normalizeSuppression is entry as the list stores it: an address
// lower-cased with any +tag dropped from its local part (suppressionAddress),
// or a bare domain lower-cased.
func normalizeSuppression(entry string) (string, error) {
	e := strings.ToLower(strings.TrimSpace(entry))
	if e == "" || len(e) > maxSuppressionLen {
		return "", invalid("entry", "an address or a domain")
	}
	if strings.Contains(e, "@") {
		if checkRecipients([]string{e}) != nil {
			return "", invalid("entry", "an address or a domain")
		}
		return suppressionAddress(e), nil
	}
	if checkDomain(e) != nil {
		return "", invalid("entry", "an address or a domain")
	}
	return e, nil
}

// --- audit ---

// ListAutoActions lists what the rules did, newest first.
func (s *service) ListAutoActions(ctx context.Context, actor Actor, in ListAutoActionsInput) (ListAutoActionsResult, error) {
	if err := s.requirePerson(ctx, actor, "see what the auto-approve rules did"); err != nil {
		return ListAutoActionsResult{}, err
	}
	days := in.Days
	switch {
	case days == 0:
		days = DefaultAutoActionDays
	case days < 0 || days > MaxAutoActionDays:
		return ListAutoActionsResult{}, invalid("days", fmt.Sprintf("between 1 and %d", MaxAutoActionDays))
	}
	rows, err := s.store.ListAutoActions(ctx, actor.OrgID, s.now().Add(-time.Duration(days)*24*time.Hour), maxAutoActions+1)
	if err != nil {
		return ListAutoActionsResult{}, err
	}
	out := ListAutoActionsResult{Truncated: len(rows) > maxAutoActions}
	if out.Truncated {
		rows = rows[:maxAutoActions]
	}
	for _, r := range rows {
		out.Actions = append(out.Actions, autoActionFromRow(r))
	}
	return out, nil
}

func autoActionFromRow(r *store.GtmAutoAction) AutoAction {
	return AutoAction{
		ID: r.ID, RuleID: r.RuleID, RuleRevision: r.RuleRevision, RuleName: r.RuleName, Approver: r.ApproverUserID, RuleCreatedBy: r.RuleCreatedBy,
		ItemID: r.ItemID, Action: AutoActionKind(r.Action), ContentHash: r.ContentHash, Outcome: AutoActionOutcome(r.Outcome),
		GmailMessageID: r.GmailMessageID, SendFromReview: r.SendFromReview, FromStatus: ItemStatus(r.FromStatus), FromAddress: r.FromAddress, CreatedAt: r.CreatedAt,
	}
}

// --- evaluation ---

// inCampaignScope reports whether rule covers an item in campaignID (nil:
// none). An item in no campaign, or in a campaign with no strategy, is
// covered by all_campaigns; a listed campaign covers its items whatever its
// strategy.
func inCampaignScope(rule *store.GtmAutoRule, campaignID *string) bool {
	if rule.AllCampaigns {
		return true
	}
	return campaignID != nil && slices.Contains(rule.CampaignIds, *campaignID)
}

func inFormatScope(rule *store.GtmAutoRule, format string) bool {
	return slices.Contains(rule.Formats, format)
}

func addressDomain(addr string) string {
	_, d, _ := strings.Cut(addr, "@")
	return d
}

func recipientAllowed(rule *store.GtmAutoRule, addr string) bool {
	if rule.AllowAnyRecipient {
		return true
	}
	a := strings.ToLower(addr)
	return slices.Contains(rule.AllowedAddresses, a) || slices.Contains(rule.AllowedDomains, addressDomain(a))
}

// suppressionAddress is addr as suppression matches it: lower-cased, with
// any +tag dropped from its local part ("Ann+news@Example.com" is
// "ann@example.com"), and for Gmail's own domains (gmailDomains, where
// dots in the local part are ignored) its dots dropped too
// ("a.nn@gmail.com" is "ann@gmail.com"). Only suppression is this loose; a
// rule's recipient allowlist matches exactly.
func suppressionAddress(addr string) string {
	a := strings.ToLower(strings.TrimSpace(addr))
	local, domain, ok := strings.Cut(a, "@")
	if !ok {
		return a
	}
	if plus := strings.IndexByte(local, '+'); plus > 0 {
		local = local[:plus]
	}
	if slices.Contains(gmailDomains, domain) {
		if folded := strings.ReplaceAll(local, ".", ""); folded != "" {
			local = folded
		}
	}
	return local + "@" + domain
}

// gmailDomains are the domains whose mailboxes ignore dots in the local
// part. Only these: elsewhere a dot is part of the address.
var gmailDomains = []string{"gmail.com", "googlemail.com"}

// suppressedBy reports whether addr is on list: its address
// (suppressionAddress) is an entry, or an entry is its domain or any parent
// domain of it ("example.com" covers "bo@mail.example.com").
func suppressedBy(list []*store.GtmSuppression, addr string) bool {
	a := suppressionAddress(addr)
	d := addressDomain(a)
	for _, e := range list {
		switch {
		case strings.Contains(e.Entry, "@"):
			// An entry stored before a matching rule was added (a dotted
			// Gmail address) is folded as the recipient is.
			if suppressionAddress(e.Entry) == a {
				return true
			}
		case d == e.Entry || strings.HasSuffix(d, "."+e.Entry):
			return true
		}
	}
	return false
}

// unsubscribeStart is how a line that starts with an unsubscribe
// instruction begins ("To unsubscribe, …", "Unsubscribe: …", "Reply
// 'unsubscribe' to …"), once lower-cased and its markdown list or quote
// marker trimmed.
var unsubscribeStart = regexp.MustCompile(`^(to unsubscribe\b|unsubscribe\b|reply\s+["'“‘]?unsubscribe\b|you can unsubscribe\b|click (here )?to unsubscribe\b)`)

// hasUnsubscribeLine reports whether body has a line of its own, at most
// maxUnsubscribeLine long, that offers an unsubscribe: what a COLD_OUTREACH
// auto-send needs. The line starts with an unsubscribe instruction, or names
// "unsubscribe" with a mailto: or https:// link. A passing mention ("Please
// don't unsubscribe!") is not one.
func hasUnsubscribeLine(body string) bool {
	for _, line := range strings.Split(body, "\n") {
		l := strings.ToLower(strings.TrimSpace(line))
		l = strings.TrimSpace(strings.TrimLeft(l, "-*>_ "))
		if l == "" || len(l) > maxUnsubscribeLine || !strings.Contains(l, "unsubscribe") {
			continue
		}
		if unsubscribeStart.MatchString(l) || strings.Contains(l, "mailto:") || strings.Contains(l, "https://") {
			return true
		}
	}
	return false
}

// checkSuppressed refuses a send of row as orgID's suppression list stands
// now, every send, card or auto: a recipient on it is
// ErrRecipientSuppressed, and a linked contact that is suppressed
// (contactIsSuppressed: its address, or its account's domain or a parent of
// it) is ErrContactSuppressed, whatever the recipients' own domains. The
// recipients are never changed.
func (s *service) checkSuppressed(ctx context.Context, orgID string, row *store.GtmItem) error {
	sup, err := s.store.ListSuppressions(ctx, orgID, 0)
	if err != nil {
		return err
	}
	for _, addr := range row.EmailTo {
		if suppressedBy(sup, addr) {
			return ErrRecipientSuppressed
		}
	}
	suppressed, err := s.linkedContactSuppressed(ctx, orgID, row, sup)
	if err != nil {
		return err
	}
	if suppressed {
		return ErrContactSuppressed
	}
	return nil
}

// CheckSuppression refuses an item one of whose recipients is suppressed.
func (s *service) CheckSuppression(ctx context.Context, actor Actor, itemID string) error {
	if err := s.admit(ctx, actor); err != nil {
		return err
	}
	if err := checkID("item_id", itemID); err != nil {
		return err
	}
	row, err := s.store.GetItem(ctx, actor.OrgID, itemID)
	if err != nil {
		return s.notFound(ctx, err, "item", itemID)
	}
	if !ItemFormat(row.Format).EmailType() {
		return nil
	}
	return s.checkSuppressed(ctx, actor.OrgID, row)
}

// claimsBlock reports whether text has a claim finding that blocks approval
// (CheckClaims' rule).
func (s *service) claimsBlock(ctx context.Context, orgID, text string) (bool, error) {
	var ex claimcheck.Rules
	rows, err := s.store.ListClaims(ctx, ClaimFilter{OrgID: orgID, Limit: MaxCheckedClaims})
	if err != nil {
		return false, err
	}
	registry := make([]claimcheck.Claim, 0, len(rows))
	for _, r := range rows {
		registry = append(registry, claimcheck.Claim{ID: r.ID, Text: r.Text, Status: checkStatus(ClaimStatus(r.Status)), RecheckAt: r.ExpiresOrRecheckAt})
	}
	return claimcheck.Blocking(claimcheck.Match(ex, ex.Extract(text), registry, s.now())), nil
}

// autoSendCheck is every per-rule guardrail of an auto-send of row from the
// account (connectionID, address): "" when rule covers it, else why not. The
// kill switch, the rule's state and revision are the callers'.
func (s *service) autoSendCheck(ctx context.Context, row *store.GtmItem, rule *store.GtmAutoRule, connectionID, address, from string) (string, error) {
	switch {
	case !inFormatScope(rule, row.Format):
		return "the rule does not cover this format", nil
	case !inCampaignScope(rule, row.CampaignID):
		return "the rule does not cover this campaign", nil
	case ItemStatus(row.Status) == ItemReview && !rule.SendFromReview:
		return "the email is in review and the rule sends approved emails only (send drafts without item review is off)", nil
	case row.ReviewerEnforced && ItemStatus(row.Status) == ItemReview && rule.UpdatedBy != deref(row.ReviewerUserID):
		// Sending from review, the rule is the approval: its setter's.
		return "the email is in review and the rule was set by someone other than its reviewer", nil
	case ItemStatus(row.Status) != ItemApproved && ItemStatus(row.Status) != ItemReview:
		return "the email is not approved", nil
	case connectionID != rule.ConnectionID || !strings.EqualFold(address, rule.SenderAddress):
		return "it would go out from another Gmail account than the rule's", nil
	case from != rule.FromAddress:
		return "it would go out from another send-as address than the rule's", nil
	}
	// Never into a thread the recipient wrote in (followups.go): what they
	// wrote is outside text, and a reply to it is a person's to approve.
	inbound, err := s.threadHasInbound(ctx, row)
	if err != nil {
		return "", err
	}
	if inbound {
		return "it follows up an email that has a reply in its thread; a reply to inbound mail always needs a person's approval card", nil
	}
	for _, to := range row.EmailTo {
		if !recipientAllowed(rule, to) {
			return "a recipient is outside the rule's allowed recipients", nil
		}
	}
	sup, err := s.store.ListSuppressions(ctx, row.OrgID, 0)
	if err != nil {
		return "", err
	}
	for _, to := range row.EmailTo {
		if suppressedBy(sup, to) {
			return "a recipient is on the suppression list", nil
		}
	}
	contactSup, err := s.linkedContactSuppressed(ctx, row.OrgID, row, sup)
	if err != nil {
		return "", err
	}
	if contactSup {
		return "the email's contact is on the suppression list (their address, or their account's domain)", nil
	}
	if ItemFormat(row.Format) == FormatColdOutreach && !hasUnsubscribeLine(row.BodyMd) {
		return "a cold outreach email needs an unsubscribe line", nil
	}
	if len(UnfinishedMarkers(row.Title, row.EmailSubject, row.BodyMd)) > 0 {
		return unfinishedNote, nil
	}
	block, err := s.claimsBlock(ctx, row.OrgID, row.EmailSubject+"\n\n"+row.BodyMd)
	if err != nil {
		return "", err
	}
	if block {
		return "a claim in it does not match a verified claim (check_gtm_claims)", nil
	}
	return "", nil
}

// effectiveCap is the org's cap, or the rule's own when it set a lower one.
func effectiveCap(org, rule int32) int32 {
	if rule > 0 && rule < org {
		return rule
	}
	return org
}

// capCheck is the org's caps (set) and rule's own lower ones over the org's
// auto-sends, counted org-wide: "" when another fits.
func (s *service) capCheck(ctx context.Context, set *store.GtmAutoSetting, rule *store.GtmAutoRule) (string, error) {
	now := s.now()
	hourly, daily := effectiveCap(set.HourlyCap, rule.HourlyCap), effectiveCap(set.DailyCap, rule.DailyCap)
	hour, err := s.store.CountAutoSends(ctx, set.OrgID, now.Add(-time.Hour))
	if err != nil {
		return "", err
	}
	if hour >= int(hourly) {
		return fmt.Sprintf("the hourly auto-send cap (%d) is reached", hourly), nil
	}
	day, err := s.store.CountAutoSends(ctx, set.OrgID, now.Add(-24*time.Hour))
	if err != nil {
		return "", err
	}
	if day >= int(daily) {
		return fmt.Sprintf("the daily auto-send cap (%d) is reached", daily), nil
	}
	return "", nil
}

// EvaluateAutoSend reports the rule covering a send, and records the grant.
func (s *service) EvaluateAutoSend(ctx context.Context, actor Actor, in EvaluateAutoSendInput) (AutoSendDecision, error) {
	if err := s.admit(ctx, actor); err != nil {
		return AutoSendDecision{}, err
	}
	if err := firstErr(
		checkID("item_id", in.ItemID),
		checkRevision(in.ExpectedRevision),
		checkID("run.run_id", in.Run.RunID),
		checkID("run.tool_call_id", in.Run.ToolCallID),
		checkLen("card_hash", in.CardHash, 1, maxApprovalHashLen),
	); err != nil {
		return AutoSendDecision{}, err
	}
	org := actor.OrgID
	set, err := s.store.GetAutoSettings(ctx, org)
	if err != nil {
		return AutoSendDecision{}, err
	}
	if set.Paused {
		return AutoSendDecision{}, autoRefused("the org's auto-approve rules are paused")
	}
	row, err := s.store.GetItem(ctx, org, in.ItemID)
	if err != nil {
		return AutoSendDecision{}, s.notFound(ctx, err, "item", in.ItemID)
	}
	if held(row) {
		return AutoSendDecision{}, s.inDoubt(row)
	}
	if ItemStatus(row.Status) == ItemSent {
		return AutoSendDecision{}, ErrAlreadySent
	}
	if row.Revision != in.ExpectedRevision {
		return AutoSendDecision{}, conflict(row.ID, in.ExpectedRevision, row.Revision)
	}
	if !ItemFormat(row.Format).EmailType() {
		return AutoSendDecision{}, ErrNotApproved
	}
	if err := onlyReviewer(actor, row, row.Format); err != nil {
		return AutoSendDecision{}, s.explainReviewer(ctx, actor, err)
	}
	// The card hash binds this very content: its item part is this row's.
	if !strings.HasPrefix(in.CardHash, ApprovalHash(itemFromRow(row))+".") {
		return AutoSendDecision{}, ErrApprovalMismatch
	}
	// A share link the email would activate needs a person's card.
	if why, err := s.emailShareLinksBlockAuto(ctx, org, row.BodyMd); err != nil || why != "" {
		if err != nil {
			return AutoSendDecision{}, err
		}
		return AutoSendDecision{}, autoRefused(why)
	}
	rules, err := s.store.ListAutoRules(ctx, org, AutoRuleEmailSend)
	if err != nil {
		return AutoSendDecision{}, err
	}
	reason := "no auto-send rule is on"
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		why, err := s.autoSendCheck(ctx, row, rule, in.ConnectionID, in.SenderAddress, in.FromAddress)
		if err != nil {
			return AutoSendDecision{}, err
		}
		if why == "" {
			if why, err = s.capCheck(ctx, set, rule); err != nil {
				return AutoSendDecision{}, err
			}
		}
		if why != "" {
			if reason == "no auto-send rule is on" {
				reason = why
			}
			continue
		}
		grant := &store.GtmAutoSendGrant{
			OrgID: org, RunID: in.Run.RunID, ToolCallID: in.Run.ToolCallID, ItemID: row.ID, ItemRevision: row.Revision,
			RuleID: rule.ID, RuleRevision: rule.Revision, CardHash: in.CardHash, CreatedAt: s.now(),
		}
		if err := s.store.PutAutoSendGrant(ctx, grant); err != nil {
			return AutoSendDecision{}, err
		}
		// Opportunistic and bounded: the org's grants past their TTL.
		if _, err := s.store.PruneAutoSendGrants(ctx, org, s.now().Add(-AutoSendGrantTTL), maxGrantPrune); err != nil {
			s.log.WarnContext(ctx, "gtm: pruning expired auto-send grants failed", "error", err)
		}
		return AutoSendDecision{RuleID: rule.ID, RuleName: rule.Name, RuleRevision: rule.Revision, Approver: rule.UpdatedBy, SendFromReview: rule.SendFromReview}, nil
	}
	return AutoSendDecision{}, autoRefused(reason)
}

// GetAutoSendGrant is what EvaluateAutoSend bound for run's call.
func (s *service) GetAutoSendGrant(ctx context.Context, actor Actor, run EmailRun) (AutoSendGrant, error) {
	if err := s.admit(ctx, actor); err != nil {
		return AutoSendGrant{}, err
	}
	if run.RunID == "" || run.ToolCallID == "" {
		return AutoSendGrant{}, ErrNotFound
	}
	g, err := s.store.GetAutoSendGrant(ctx, actor.OrgID, run.RunID, run.ToolCallID)
	if err != nil {
		return AutoSendGrant{}, s.notFound(ctx, err, "auto send grant", run.ToolCallID)
	}
	out := AutoSendGrant{ItemID: g.ItemID, ItemRevision: g.ItemRevision, RuleID: g.RuleID, RuleRevision: g.RuleRevision, CardHash: g.CardHash}
	if rule, err := s.store.GetAutoRule(ctx, actor.OrgID, g.RuleID); err == nil {
		out.RuleName, out.Approver = rule.Name, rule.UpdatedBy
	} else if !errors.Is(err, ErrNotFound) {
		return AutoSendGrant{}, err
	}
	return out, nil
}

// autoSendClaim is an auto-send's part of SendItemEmail's hold transaction,
// with the org's settings row locked: the grant for this call, the rule at
// the revision evaluated, on, the kill switch off, every guardrail on the
// row as it is now and the caps, then the PENDING audit row. It returns the
// audit row and whether the hold moves the item from REVIEW.
func (s *service) autoSendClaim(ctx context.Context, actor Actor, row *store.GtmItem, in SendItemEmailInput, run EmailRun) (*store.GtmAutoAction, error) {
	org := actor.OrgID
	set, err := s.store.LockAutoSettings(ctx, org)
	if err != nil {
		return nil, err
	}
	g, err := s.store.GetAutoSendGrant(ctx, org, in.Run.RunID, in.Run.ToolCallID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, autoRefused("no auto-send rule was evaluated for this call")
		}
		return nil, err
	}
	if g.ItemID != row.ID || g.ItemRevision != in.ExpectedRevision {
		return nil, autoRefused("this call's rule evaluation was for another item or revision")
	}
	if s.now().Sub(g.CreatedAt) > AutoSendGrantTTL {
		return nil, autoInFlight("the rule's evaluation for this call expired")
	}
	if !strings.HasPrefix(g.CardHash, in.ApprovalHash+".") {
		return nil, ErrApprovalMismatch
	}
	rule, err := s.store.GetAutoRule(ctx, org, g.RuleID)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil, autoInFlight("the rule was deleted")
	case err != nil:
		return nil, err
	case set.Paused:
		return nil, autoInFlight("the org's auto-approve rules were paused")
	case !rule.Enabled:
		return nil, autoInFlight("the rule was switched off")
	case rule.Revision != g.RuleRevision:
		return nil, autoInFlight("the rule was changed")
	}
	// run.From is the channel's alias as the hold read it (sendRun).
	why, err := s.autoSendCheck(ctx, row, rule, run.ConnectionID, in.Auto.SenderAddress, run.From)
	if err != nil {
		return nil, err
	}
	if why == "" {
		if why, err = s.capCheck(ctx, set, rule); err != nil {
			return nil, err
		}
	}
	if why != "" {
		return nil, autoRefused(why)
	}
	now := s.now()
	a := &store.GtmAutoAction{
		OrgID: org, RuleID: rule.ID, RuleRevision: rule.Revision, RuleName: rule.Name,
		ApproverUserID: rule.UpdatedBy, RuleCreatedBy: rule.CreatedBy, ItemID: row.ID, Action: string(AutoActionSend), ContentHash: in.ApprovalHash, Outcome: string(AutoOutcomePending),
		SendFromReview: rule.SendFromReview, FromStatus: row.Status, FromAddress: run.From, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.store.CreateAutoAction(ctx, a); err != nil {
		return nil, err
	}
	return a, nil
}

// settleAuto records an auto-send's outcome. Best effort: the send's own
// record is the item; a failure here is logged.
func (s *service) settleAuto(ctx context.Context, a *store.GtmAutoAction, outcome AutoActionOutcome, gmailID string) {
	if a == nil {
		return
	}
	if err := s.store.InTx(ctx, func(ctx context.Context) error {
		return s.store.SettleAutoAction(ctx, a.OrgID, a.ID, outcome, gmailID, s.now())
	}); err != nil {
		s.log.WarnContext(ctx, "gtm: settling an auto-send's audit row failed", "action_id", a.ID, "outcome", string(outcome), "error", err)
	}
}

// --- ITEM_APPROVE ---

// contentHash is a non-email item's approved content, hashed: what an
// auto-approval's audit row records.
func contentHash(r *store.GtmItem) string {
	sum := sha256.Sum256([]byte(itemContent(r)))
	return hex.EncodeToString(sum[:])
}

// autoApprove moves row (about to be written in REVIEW) to APPROVED when an
// ITEM_APPROVE rule covers it and the kill switch is off and its claims do
// not block, in the caller's transaction. It returns the audit row to write
// once the item is (its id may be assigned by the write), or nil.
func (s *service) autoApprove(ctx context.Context, row *store.GtmItem) (*store.GtmAutoAction, error) {
	if ItemStatus(row.Status) != ItemReview || ItemFormat(row.Format).EmailType() {
		return nil, nil
	}
	// A draft with review notes or placeholders left stays in REVIEW for a
	// person: no rule approves it.
	if len(UnfinishedMarkers(row.Title, row.EmailSubject, row.BodyMd)) > 0 {
		return nil, nil
	}
	set, err := s.store.GetAutoSettings(ctx, row.OrgID)
	if err != nil || set.Paused {
		return nil, err
	}
	rules, err := s.store.ListAutoRules(ctx, row.OrgID, AutoRuleItemApprove)
	if err != nil {
		return nil, err
	}
	for _, rule := range rules {
		if !rule.Enabled || !inFormatScope(rule, row.Format) || !inCampaignScope(rule, row.CampaignID) {
			continue
		}
		block, err := s.claimsBlock(ctx, row.OrgID, row.Title+"\n\n"+row.BodyMd)
		if err != nil {
			return nil, err
		}
		if block {
			return nil, nil
		}
		row.Status = string(ItemApproved)
		now := s.now()
		return &store.GtmAutoAction{
			OrgID: row.OrgID, RuleID: rule.ID, RuleRevision: rule.Revision, RuleName: rule.Name,
			ApproverUserID: rule.UpdatedBy, RuleCreatedBy: rule.CreatedBy,
			Action: string(AutoActionApprove), ContentHash: contentHash(row), Outcome: string(AutoOutcomeApproved),
			FromStatus: string(ItemReview), CreatedAt: now, UpdatedAt: now,
		}, nil
	}
	return nil, nil
}

// recordAutoApprove writes an auto-approval's audit row for item id.
func (s *service) recordAutoApprove(ctx context.Context, a *store.GtmAutoAction, itemID string) error {
	if a == nil {
		return nil
	}
	a.ItemID = itemID
	return s.store.CreateAutoAction(ctx, a)
}
