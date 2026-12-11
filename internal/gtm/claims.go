// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"slices"
	"strings"

	"github.com/reliant-labs/reliant/internal/gtm/claimcheck"
	"github.com/reliant-labs/reliant/internal/store"
)

var (
	claimCategories = []ClaimCategory{ClaimPricing, ClaimCapability, ClaimLimit, ClaimLicense, ClaimTiming, ClaimComparison}
	claimStatuses   = []ClaimStatus{ClaimVerified, ClaimUnverified, ClaimRetired, ClaimSourced}
	claimSources    = []ClaimSourceKind{ClaimSourceNone, ClaimSourceDocs, ClaimSourcePricingCatalog, ClaimSourceCode, ClaimSourcePrimaryThirdParty, ClaimSourceProductPage}
	// sourcedKinds are the first-party evidence a SOURCED claim may rest on.
	sourcedKinds = []ClaimSourceKind{ClaimSourceCode, ClaimSourceDocs, ClaimSourcePricingCatalog, ClaimSourceProductPage}
)

// agentStatuses are the statuses an agent may set on its own word: it
// proposes and sources facts. It verifies one only on evidence the server
// checks (verify.go), and never retires one.
var agentStatuses = []ClaimStatus{ClaimUnverified, ClaimSourced}

const maxClaimSearchLen = 200

// ListClaims lists the org's claims, newest first.
func (s *service) ListClaims(ctx context.Context, actor Actor, in ListClaimsInput) (ListClaimsResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ListClaimsResult{}, err
	}
	limit, offset, err := page(in.PageSize, in.PageToken, DefaultClaimPageSize, MaxClaimPageSize)
	if err != nil {
		return ListClaimsResult{}, err
	}
	if in.Status != "" && !slices.Contains(claimStatuses, in.Status) {
		return ListClaimsResult{}, invalid("status", "unknown status")
	}
	if in.Category != "" && !slices.Contains(claimCategories, in.Category) {
		return ListClaimsResult{}, invalid("category", "unknown category")
	}
	if err := checkLen("search", in.Search, 0, maxClaimSearchLen); err != nil {
		return ListClaimsResult{}, err
	}
	rows, err := s.store.ListClaims(ctx, ClaimFilter{
		OrgID: actor.OrgID, Status: in.Status, Category: in.Category, Search: in.Search,
		Limit: limit, Offset: offset,
	})
	if err != nil {
		return ListClaimsResult{}, err
	}
	rows, next := nextToken(rows, limit, offset)
	claims := claimsFromRows(rows)
	if slices.ContainsFunc(claims, func(c Claim) bool { return c.Status == ClaimSourced }) {
		src, err := s.firstPartySources(ctx, actor.OrgID)
		if err != nil {
			return ListClaimsResult{}, err
		}
		for i, r := range rows {
			claims[i].SourceRevoked = claims[i].Status == ClaimSourced && checkSourced(r, src) != nil
		}
	}
	return ListClaimsResult{Claims: claims, NextPageToken: next}, nil
}

// UpsertClaim creates or changes a claim. A person verifies by vouching for
// it, an agent only on evidence the server checks itself (verify.go); a
// verified claim carries its source, its verifier and how it was verified.
// Text and category are fixed at creation.
func (s *service) UpsertClaim(ctx context.Context, actor Actor, in UpsertClaimInput) (UpsertClaimResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return UpsertClaimResult{}, err
	}
	if err := checkClaimInput(in); err != nil {
		return UpsertClaimResult{}, err
	}
	// An agent drafts the registry: it creates and edits UNVERIFIED and
	// SOURCED claims, verifies one only on evidence the server checks, and
	// never retires one or touches one a person verified or retired.
	if in.Status != nil && *in.Status == ClaimRetired && !actor.Person() {
		return UpsertClaimResult{}, personOnly("retire a claim")
	}
	if in.ID == "" {
		return s.createClaim(ctx, actor, in)
	}
	if err := checkRevision(in.ExpectedRevision); err != nil {
		return UpsertClaimResult{}, err
	}
	// An agent's verification is checked before the transaction: it reads
	// the source over the network.
	checked, err := s.preverify(ctx, actor, in)
	if err != nil {
		return UpsertClaimResult{}, err
	}
	var out Claim
	err = s.store.InTx(ctx, func(ctx context.Context) error {
		row, err := s.store.GetClaim(ctx, actor.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "claim", in.ID)
		}
		if row.Revision != in.ExpectedRevision {
			return conflict(in.ID, in.ExpectedRevision, row.Revision)
		}
		if in.Text != nil && *in.Text != row.Text {
			return invalid("text", "a claim's text never changes; create a new claim")
		}
		if in.Category != nil && string(*in.Category) != row.Category {
			return invalid("category", "a claim's category never changes; create a new claim")
		}
		// An agent edits only the facts an agent added: a person's notes
		// and evidence are theirs. It proposes a change to one in the chat.
		if err := agentMayEdit(actor, row); err != nil {
			return err
		}
		wasVerified := ClaimStatus(row.Status) == ClaimVerified
		applyClaimUpdate(row, in)
		// Whoever verifies, or re-sources a verified claim, vouches for it
		// now: a person on their word, an agent on the server's check.
		if vouches(actor, wasVerified, row, in) {
			if err := s.stampVerification(actor, row, checked, in); err != nil {
				return err
			}
		}
		clearVerificationUnlessVerified(row)
		if err := checkVerified(row); err != nil {
			return err
		}
		if err := s.checkSourcedEvidence(ctx, actor.OrgID, row); err != nil {
			return err
		}
		if err := checkAgentSourced(actor, row); err != nil {
			return err
		}
		row.UpdatedAt = s.now()
		if err := s.store.UpdateClaim(ctx, row, in.ExpectedRevision); err != nil {
			return s.writeErr(err, in.ID, in.ExpectedRevision, func() (int32, error) {
				cur, err := s.store.GetClaim(ctx, actor.OrgID, in.ID)
				if err != nil {
					return 0, err
				}
				return cur.Revision, nil
			})
		}
		stored, err := s.store.GetClaim(ctx, actor.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "claim", in.ID)
		}
		out = claimFromRow(stored)
		return nil
	})
	if err != nil {
		return UpsertClaimResult{}, err
	}
	return UpsertClaimResult{Claim: out}, nil
}

func (s *service) createClaim(ctx context.Context, actor Actor, in UpsertClaimInput) (UpsertClaimResult, error) {
	if in.Text == nil {
		return UpsertClaimResult{}, invalid("text", "required")
	}
	if in.Category == nil {
		return UpsertClaimResult{}, invalid("category", "required")
	}
	now := s.now()
	row := &store.GtmClaim{
		OrgID:      actor.OrgID,
		Text:       *in.Text,
		Category:   string(*in.Category),
		Status:     string(ClaimUnverified),
		SourceKind: string(ClaimSourceNone),
		Revision:   1,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	row.CreatedByKind = string(actor.writtenBy())
	applyClaimUpdate(row, in)
	if ClaimStatus(row.Status) == ClaimVerified {
		var checked *verification
		if !actor.Person() {
			var err error
			if checked, err = s.verifyEvidence(ctx, row); err != nil {
				return UpsertClaimResult{}, err
			}
		}
		if err := s.stampVerification(actor, row, checked, in); err != nil {
			return UpsertClaimResult{}, err
		}
	}
	if err := checkVerified(row); err != nil {
		return UpsertClaimResult{}, err
	}
	if err := s.checkSourcedEvidence(ctx, actor.OrgID, row); err != nil {
		return UpsertClaimResult{}, err
	}
	if err := checkAgentSourced(actor, row); err != nil {
		return UpsertClaimResult{}, err
	}
	var out Claim
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		r := *row
		if err := s.store.CreateClaim(ctx, &r); err != nil {
			return err
		}
		stored, err := s.store.GetClaim(ctx, actor.OrgID, r.ID)
		if err != nil {
			return s.notFound(ctx, err, "claim", r.ID)
		}
		out = claimFromRow(stored)
		return nil
	})
	if err != nil {
		return UpsertClaimResult{}, err
	}
	return UpsertClaimResult{Claim: out, Created: true}, nil
}

func checkClaimInput(in UpsertClaimInput) error {
	if in.Text != nil {
		if err := checkLen("text", *in.Text, 1, MaxClaimTextLen); err != nil {
			return err
		}
		if claimcheck.Normalize(*in.Text) == "" {
			return invalid("text", "has no words")
		}
	}
	if in.Category != nil && !slices.Contains(claimCategories, *in.Category) {
		return invalid("category", "unknown category")
	}
	if in.Status != nil && !slices.Contains(claimStatuses, *in.Status) {
		return invalid("status", "unknown status")
	}
	if in.SourceKind != nil && !slices.Contains(claimSources, *in.SourceKind) {
		return invalid("source_kind", "unknown source kind")
	}
	if in.SourceURL != nil {
		if err := checkURL("source_url", *in.SourceURL); err != nil {
			return err
		}
	}
	if in.Notes != nil {
		if err := checkLen("notes", *in.Notes, 0, MaxShortTextLen); err != nil {
			return err
		}
	}
	if in.Excerpt != nil {
		if err := checkLen("excerpt", *in.Excerpt, 0, MaxExcerptLen); err != nil {
			return err
		}
	}
	return nil
}

func applyClaimUpdate(row *store.GtmClaim, in UpsertClaimInput) {
	if in.Status != nil {
		row.Status = string(*in.Status)
	}
	if in.SourceURL != nil {
		row.SourceURL = *in.SourceURL
	}
	if in.SourceKind != nil {
		row.SourceKind = string(*in.SourceKind)
	}
	switch {
	case in.ClearExpiresOrRecheckAt:
		row.ExpiresOrRecheckAt = nil
	case in.ExpiresOrRecheckAt != nil:
		row.ExpiresOrRecheckAt = utcPtr(in.ExpiresOrRecheckAt)
	}
	if in.Notes != nil {
		row.Notes = *in.Notes
	}
	if in.Excerpt != nil {
		row.Excerpt = *in.Excerpt
	}
}

// checkVerified is the table's evidence CHECKs, as named errors: a VERIFIED
// claim has a source and a verifier, and a comparison's source is a primary
// third party.
func checkVerified(row *store.GtmClaim) error {
	if ClaimStatus(row.Status) != ClaimVerified {
		return nil
	}
	switch {
	case row.SourceURL == "":
		return invalid("source_url", "a verified claim needs its source")
	case ClaimSourceKind(row.SourceKind) == ClaimSourceNone:
		return invalid("source_kind", "a verified claim needs its source kind")
	case row.VerifiedBy == "" || row.VerifiedAt == nil:
		return invalid("verified_by", "a verified claim needs its verifier")
	case ClaimCategory(row.Category) == ClaimComparison && ClaimSourceKind(row.SourceKind) != ClaimSourcePrimaryThirdParty:
		return invalid("source_kind", "a verified comparison needs a primary third-party source")
	}
	return nil
}

// checkAgentSourced is the rule for an agent's claims: an agent proposes
// facts, never vouches for them, so every claim it creates or edits carries
// where it came from: a source_url, or for a source with no URL a citation in
// notes. A person's unverified claim may have neither yet.
func checkAgentSourced(actor Actor, row *store.GtmClaim) error {
	if actor.Person() || row.SourceURL != "" || strings.TrimSpace(row.Notes) != "" {
		return nil
	}
	return invalid("source_url", "an agent's claim needs its source: a source_url, or a citation in notes")
}

// CheckClaims runs claimcheck over text against the org's registry.
func (s *service) CheckClaims(ctx context.Context, actor Actor, in CheckClaimsInput) (CheckClaimsResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return CheckClaimsResult{}, err
	}
	if err := checkLen("text", in.Text, 0, MaxCheckTextLen); err != nil {
		return CheckClaimsResult{}, err
	}
	// The org's product names: a quantity in a sentence naming anything else
	// is someone else's (with none, every name fails closed).
	src, err := s.firstPartySources(ctx, actor.OrgID)
	if err != nil {
		return CheckClaimsResult{}, err
	}
	ex := claimcheck.Rules{Products: src.ProductNames}
	mentions := ex.Extract(in.Text)
	rows, err := s.store.ListClaims(ctx, ClaimFilter{OrgID: actor.OrgID, Limit: MaxCheckedClaims})
	if err != nil {
		return CheckClaimsResult{}, err
	}
	registry := make([]claimcheck.Claim, 0, len(rows))
	verifiedBy := make(map[string]WrittenBy, len(rows))
	for _, r := range rows {
		if ClaimStatus(r.Status) == ClaimVerified {
			verifiedBy[r.ID] = verifierOf(r)
		}
		status := checkStatus(ClaimStatus(r.Status))
		registry = append(registry, claimcheck.Claim{
			ID:        r.ID,
			Text:      r.Text,
			Status:    status,
			Class:     checkClass(ClaimCategory(r.Category)),
			RecheckAt: r.ExpiresOrRecheckAt,
			// A SOURCED fact whose source the org no longer lists vouches
			// for nothing, and says why.
			SourceRevoked: status == claimcheck.StatusSourced && checkSourced(r, src) != nil,
		})
	}
	found := claimcheck.Match(ex, mentions, registry, s.now())
	out := CheckClaimsResult{Findings: make([]ClaimFinding, 0, len(found)), Blocking: claimcheck.Blocking(found)}
	for _, f := range found {
		cf := ClaimFinding{
			Kind:        findingKind(f.Kind),
			MentionKind: f.Mention.Kind,
			Mention:     f.Mention.Text,
			Context:     f.Mention.Context,
			Reason:      f.Reason,
			Blocking:    f.Blocking(),
			ClaimClass:  string(f.Class),
		}
		if f.Claim != nil {
			cf.ClaimID, cf.ClaimText = f.Claim.ID, f.Claim.Text
			if cf.Kind == FindingMatchedVerified {
				cf.ClaimVerifiedByKind = verifiedBy[f.Claim.ID]
			}
		}
		out.Findings = append(out.Findings, cf)
	}
	return out, nil
}

// checkStatus maps a stored status to claimcheck's; anything unknown is
// unverified, which never vouches.
func checkStatus(st ClaimStatus) claimcheck.Status {
	switch st {
	case ClaimVerified:
		return claimcheck.StatusVerified
	case ClaimRetired:
		return claimcheck.StatusRetired
	case ClaimSourced:
		return claimcheck.StatusSourced
	}
	return claimcheck.StatusUnverified
}

// checkClass is the claim class a registry claim's category implies: a
// claim recorded as a comparison is one, whatever the text says.
func checkClass(c ClaimCategory) claimcheck.ClaimClass {
	if c == ClaimComparison {
		return claimcheck.ClassComparison
	}
	return ""
}

func findingKind(k claimcheck.FindingKind) ClaimFindingKind {
	switch k {
	case claimcheck.MatchedVerified:
		return FindingMatchedVerified
	case claimcheck.MatchedSourced:
		return FindingMatchedSourced
	case claimcheck.MatchedUnverified:
		return FindingMatchedUnverified
	}
	return FindingUnmatchedRisky
}
