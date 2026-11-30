// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/gtm/claimcheck"
	"github.com/reliant-labs/reliant/internal/store"
)

// Auto-approve rules: an org's own, person-set rules that let an email go
// out without an approval card (EMAIL_SEND) or a non-email item move from
// REVIEW to APPROVED (ITEM_APPROVE). Every rule is off by default, and the
// org's kill switch (gtm_auto_settings.paused) stops them all at once. The
// rule's creator is the approver of record of everything it does, and every
// action is written to gtm_auto_actions with the rule, its revision and the
// content hash. There is no rule kind for claims or strategies.
//
// Where each guardrail is enforced:
//
//   - The settings RPCs: every one is a person's (requirePerson).
//   - EMAIL_SEND: EvaluateAutoSend (what the send_gtm_email tool asks before
//     raising a card) and again, under the org's settings row lock, in
//     SendItemEmail's hold transaction (sendAutoHold in send.go): the kill
//     switch, the rule on and at the revision evaluated, scope, status,
//     suppression, unsubscribe line, claims, the bound account and the caps.
//   - ITEM_APPROVE: autoApprove, in the same transaction as the write that
//     leaves an item in REVIEW.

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
	out := ApprovalSettings{Paused: set.Paused, UpdatedBy: set.UpdatedBy, UpdatedAt: set.UpdatedAt, Rules: make([]AutoRule, 0, len(rows))}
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
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		// The lock waits out any auto-send claiming right now: once this
		// commits, no send that read the switch before it can claim.
		if _, err := s.store.LockAutoSettings(ctx, actor.OrgID); err != nil {
			return err
		}
		return s.store.PutAutoSettings(ctx, &store.GtmAutoSetting{OrgID: actor.OrgID, Paused: paused, UpdatedBy: actor.UserID, UpdatedAt: s.now()})
	})
	if err != nil {
		return ApprovalSettings{}, err
	}
	return s.approvalSettings(ctx, actor.OrgID)
}

// --- rules ---

// CreateAutoRule adds a rule. Its creator is its approver of record.
func (s *service) CreateAutoRule(ctx context.Context, actor Actor, in CreateAutoRuleInput) (AutoRule, error) {
	if err := s.requirePerson(ctx, actor, "create an auto-approve rule"); err != nil {
		return AutoRule{}, err
	}
	if !slices.Contains(autoRuleKinds, in.Kind) {
		// No other kind exists: not for claims (facts), not for strategies.
		return AutoRule{}, invalid("kind", "a rule sends emails (EMAIL_SEND) or approves items (ITEM_APPROVE); nothing else")
	}
	set, err := normalizeAutoSettings(in.Kind, in.Settings, true)
	if err != nil {
		return AutoRule{}, err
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
// evaluated under the old settings is refused at the moment it would go.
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
		set, err := normalizeAutoSettings(AutoRuleKind(cur.Kind), in.Settings, false)
		if err != nil {
			return err
		}
		if err := s.checkRuleCampaigns(ctx, actor.OrgID, set.CampaignIDs); err != nil {
			return err
		}
		row := autoRuleRow(set)
		row.ID, row.OrgID, row.Kind = cur.ID, cur.OrgID, cur.Kind
		row.CreatedBy, row.CreatedAt = cur.CreatedBy, cur.CreatedAt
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
// normalized: trimmed and lower-cased lists, deduplicated, and (on create)
// the default caps.
func normalizeAutoSettings(kind AutoRuleKind, in AutoRuleSettings, create bool) (AutoRuleSettings, error) {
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
			in.ConnectionID != "" || in.SenderAddress != "" || in.SendFromReview {
			return out, invalid("kind", "recipients, caps, the sending account and sending from review are an email-send rule's")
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
	if create {
		if out.HourlyCap == 0 {
			out.HourlyCap = DefaultAutoHourlyCap
		}
		if out.DailyCap == 0 {
			out.DailyCap = DefaultAutoDailyCap
		}
	}
	switch {
	case out.HourlyCap < 1 || out.HourlyCap > maxAutoHourlyCap:
		return out, invalid("hourly_cap", fmt.Sprintf("between 1 and %d", maxAutoHourlyCap))
	case out.DailyCap < 1 || out.DailyCap > maxAutoDailyCap:
		return out, invalid("daily_cap", fmt.Sprintf("between 1 and %d", maxAutoDailyCap))
	case out.HourlyCap > out.DailyCap:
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
	return out, nil
}

func checkDomain(d string) error {
	if d == "" || !strings.Contains(d, ".") || len(d) > 253 {
		return errors.New("not a domain")
	}
	for _, r := range d {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.') {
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
		},
		CreatedBy: r.CreatedBy, UpdatedBy: r.UpdatedBy, Revision: r.Revision, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

// --- suppressions ---

// ListSuppressions lists the org's suppression list.
func (s *service) ListSuppressions(ctx context.Context, actor Actor) ([]Suppression, error) {
	if err := s.requirePerson(ctx, actor, "see the suppression list"); err != nil {
		return nil, err
	}
	rows, err := s.store.ListSuppressions(ctx, actor.OrgID, maxSuppressions)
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
	e := strings.ToLower(strings.TrimSpace(entry))
	if e == "" {
		return invalid("entry", "required")
	}
	return s.notFound(ctx, s.store.RemoveSuppression(ctx, actor.OrgID, e), "suppression", e)
}

func normalizeSuppression(entry string) (string, error) {
	e := strings.ToLower(strings.TrimSpace(entry))
	if e == "" || len(e) > maxSuppressionLen {
		return "", invalid("entry", "an address or a domain")
	}
	if strings.Contains(e, "@") {
		if checkRecipients([]string{e}) != nil {
			return "", invalid("entry", "an address or a domain")
		}
		return e, nil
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
		ID: r.ID, RuleID: r.RuleID, RuleRevision: r.RuleRevision, RuleName: r.RuleName, Approver: r.ApproverUserID,
		ItemID: r.ItemID, Action: AutoActionKind(r.Action), ContentHash: r.ContentHash, Outcome: AutoActionOutcome(r.Outcome),
		GmailMessageID: r.GmailMessageID, SendFromReview: r.SendFromReview, FromStatus: ItemStatus(r.FromStatus), CreatedAt: r.CreatedAt,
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

func suppressedBy(list []*store.GtmSuppression, addr string) bool {
	a := strings.ToLower(addr)
	d := addressDomain(a)
	for _, e := range list {
		if e.Entry == a || e.Entry == d {
			return true
		}
	}
	return false
}

// hasUnsubscribeLine reports whether body has a line offering an
// unsubscribe: what a COLD_OUTREACH auto-send needs.
func hasUnsubscribeLine(body string) bool {
	for _, line := range strings.Split(body, "\n") {
		if strings.Contains(strings.ToLower(line), "unsubscribe") {
			return true
		}
	}
	return false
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
func (s *service) autoSendCheck(ctx context.Context, row *store.GtmItem, rule *store.GtmAutoRule, connectionID, address string) (string, error) {
	switch {
	case !inFormatScope(rule, row.Format):
		return "the rule does not cover this format", nil
	case !inCampaignScope(rule, row.CampaignID):
		return "the rule does not cover this campaign", nil
	case ItemStatus(row.Status) == ItemReview && !rule.SendFromReview:
		return "the email is in review and the rule sends approved emails only (send drafts without item review is off)", nil
	case ItemStatus(row.Status) != ItemApproved && ItemStatus(row.Status) != ItemReview:
		return "the email is not approved", nil
	case connectionID != rule.ConnectionID || !strings.EqualFold(address, rule.SenderAddress):
		return "it would go out from another Gmail account than the rule's", nil
	}
	for _, to := range row.EmailTo {
		if !recipientAllowed(rule, to) {
			return "a recipient is outside the rule's allowed recipients", nil
		}
	}
	sup, err := s.store.ListSuppressions(ctx, row.OrgID, maxSuppressions)
	if err != nil {
		return "", err
	}
	for _, to := range row.EmailTo {
		if suppressedBy(sup, to) {
			return "a recipient is on the suppression list", nil
		}
	}
	if ItemFormat(row.Format) == FormatColdOutreach && !hasUnsubscribeLine(row.BodyMd) {
		return "a cold outreach email needs an unsubscribe line", nil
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

// capCheck is the caps of rule over the org's auto-sends: "" when another
// fits.
func (s *service) capCheck(ctx context.Context, orgID string, rule *store.GtmAutoRule) (string, error) {
	now := s.now()
	hour, err := s.store.CountAutoSends(ctx, orgID, now.Add(-time.Hour))
	if err != nil {
		return "", err
	}
	if hour >= int(rule.HourlyCap) {
		return fmt.Sprintf("the hourly auto-send cap (%d) is reached", rule.HourlyCap), nil
	}
	day, err := s.store.CountAutoSends(ctx, orgID, now.Add(-24*time.Hour))
	if err != nil {
		return "", err
	}
	if day >= int(rule.DailyCap) {
		return fmt.Sprintf("the daily auto-send cap (%d) is reached", rule.DailyCap), nil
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
	// The card hash binds this very content: its item part is this row's.
	if !strings.HasPrefix(in.CardHash, ApprovalHash(itemFromRow(row))+".") {
		return AutoSendDecision{}, ErrApprovalMismatch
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
		why, err := s.autoSendCheck(ctx, row, rule, in.ConnectionID, in.SenderAddress)
		if err != nil {
			return AutoSendDecision{}, err
		}
		if why == "" {
			if why, err = s.capCheck(ctx, org, rule); err != nil {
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
		return AutoSendDecision{RuleID: rule.ID, RuleName: rule.Name, RuleRevision: rule.Revision, Approver: rule.CreatedBy, SendFromReview: rule.SendFromReview}, nil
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
		out.RuleName, out.Approver = rule.Name, rule.CreatedBy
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
		return nil, ErrApprovalMismatch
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
	why, err := s.autoSendCheck(ctx, row, rule, run.ConnectionID, in.Auto.SenderAddress)
	if err != nil {
		return nil, err
	}
	if why == "" {
		if why, err = s.capCheck(ctx, org, rule); err != nil {
			return nil, err
		}
	}
	if why != "" {
		return nil, autoRefused(why)
	}
	now := s.now()
	a := &store.GtmAutoAction{
		OrgID: org, RuleID: rule.ID, RuleRevision: rule.Revision, RuleName: rule.Name, ApproverUserID: rule.CreatedBy,
		ItemID: row.ID, Action: string(AutoActionSend), ContentHash: in.ApprovalHash, Outcome: string(AutoOutcomePending),
		SendFromReview: rule.SendFromReview, FromStatus: row.Status, CreatedAt: now, UpdatedAt: now,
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
			OrgID: row.OrgID, RuleID: rule.ID, RuleRevision: rule.Revision, RuleName: rule.Name, ApproverUserID: rule.CreatedBy,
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
