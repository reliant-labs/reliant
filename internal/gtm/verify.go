// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reliant-labs/reliant/internal/store"
)

// An agent verifies a fact only on evidence the server checks itself: the
// EvidenceChecker dependency reads the source and finds the excerpt there, and
// every number the fact states is in the excerpt. The verification records
// who (verified_by_kind AGENT, verified_by the person the agent acted for)
// and how (verification_method), so a person tells it apart from their own
// and can demote or retire it. An agent still never edits a fact a person
// added, verified or retired, and never retires one.

const (
	// MinVerifyExcerptLen is the fewest characters (spacing collapsed) of
	// the excerpt an agent's verification rests on: a word or two proves
	// nothing about a sentence.
	MinVerifyExcerptLen = 12
	// AgentVerificationRecheck is when an agent's verification is due for
	// a recheck, unless it names its own date: the check saw the source
	// once, and a page changes. Past it, claim checks treat the fact as
	// stale until it is verified again.
	AgentVerificationRecheck = 90 * 24 * time.Hour
	// EvidenceCheckTimeout bounds one Evidence.CheckQuote.
	EvidenceCheckTimeout = 30 * time.Second
)

// verification is what the server checked for an agent's verification:
// the evidence as checked, how, and when.
type verification struct {
	sourceURL string
	excerpt   string
	method    VerificationMethod
	at        time.Time
}

// agentMayEdit is the rule for an agent's change to an existing claim: only
// a claim an agent added, and only while it is UNVERIFIED, SOURCED, or
// VERIFIED by an agent. A person's claim, a claim a person verified and a
// retired claim are refused.
func agentMayEdit(actor Actor, row *store.GtmClaim) error {
	if actor.Person() {
		return nil
	}
	if WrittenBy(row.CreatedByKind) != WrittenByAgent {
		return personOnly("edit a fact a person added (propose the change to them instead)")
	}
	st := ClaimStatus(row.Status)
	if slices.Contains(agentStatuses, st) || (st == ClaimVerified && WrittenBy(row.VerifiedByKind) == WrittenByAgent) {
		return nil
	}
	return personOnly("change a claim that is " + strings.ToLower(strings.TrimPrefix(row.Status, "GTM_CLAIM_STATUS_")))
}

// vouches reports whether the update in makes row (as updated) a new
// verification: it explicitly requests VERIFIED, became VERIFIED, or a
// VERIFIED row's evidence changed.
// For an agent the excerpt is evidence too: it is what the server checks.
func vouches(actor Actor, wasVerified bool, row *store.GtmClaim, in UpsertClaimInput) bool {
	if ClaimStatus(row.Status) != ClaimVerified {
		return false
	}
	evidence := in.SourceURL != nil || in.SourceKind != nil || in.ExpiresOrRecheckAt != nil || in.ClearExpiresOrRecheckAt
	return in.Status != nil || !wasVerified || evidence || (!actor.Person() && in.Excerpt != nil)
}

// preverify is an agent's verification of an existing claim, checked
// before the write's transaction (it reads the source over the network).
// It returns nil, and checks nothing, when the update is not an agent's
// new verification, or when the transaction will refuse it anyway (a stale
// revision, a claim the agent may not edit): those are reported there.
func (s *service) preverify(ctx context.Context, actor Actor, in UpsertClaimInput) (*verification, error) {
	if actor.Person() || in.Status == nil && in.SourceURL == nil && in.SourceKind == nil && in.Excerpt == nil &&
		in.ExpiresOrRecheckAt == nil && !in.ClearExpiresOrRecheckAt {
		return nil, nil
	}
	row, err := s.store.GetClaim(ctx, actor.OrgID, in.ID)
	if err != nil || row.Revision != in.ExpectedRevision || agentMayEdit(actor, row) != nil {
		return nil, nil
	}
	wasVerified := ClaimStatus(row.Status) == ClaimVerified
	applyClaimUpdate(row, in)
	if !vouches(actor, wasVerified, row, in) {
		return nil, nil
	}
	return s.verifyEvidence(ctx, row)
}

// verifyEvidence checks an agent's evidence for row: an excerpt of at
// least MinVerifyExcerptLen characters holding every number of the text,
// which the EvidenceChecker finds at the source URL.
func (s *service) verifyEvidence(ctx context.Context, row *store.GtmClaim) (*verification, error) {
	excerpt := strings.TrimSpace(row.Excerpt)
	switch {
	case row.SourceURL == "":
		return nil, invalid("source_url", "an agent's verification needs the URL of the evidence, for the server to check")
	case utf8.RuneCountInString(strings.Join(strings.Fields(excerpt), " ")) < MinVerifyExcerptLen:
		return nil, invalid("excerpt", fmt.Sprintf("an agent's verification needs the words quoted from the source that state the fact, at least %d characters, for the server to find there", MinVerifyExcerptLen))
	}
	if missing := missingNumbers(row.Text, excerpt); len(missing) > 0 {
		return nil, invalid("excerpt", "the excerpt must state every number the fact does; it lacks "+strings.Join(missing, ", "))
	}
	if s.evidence == nil {
		return nil, ErrEvidenceUnavailable
	}
	cctx, cancel := context.WithTimeout(ctx, EvidenceCheckTimeout)
	defer cancel()
	method, err := s.evidence.CheckQuote(cctx, row.SourceURL, excerpt)
	if err != nil {
		var ee *EvidenceError
		if errors.As(err, &ee) {
			return nil, ee
		}
		s.log.WarnContext(ctx, "gtm: checking an agent's evidence failed", "error", err)
		return nil, &EvidenceError{Reason: "the source could not be read; try again later, or save the fact as UNVERIFIED for a person to verify"}
	}
	if method != VerifiedQuoteFound && method != VerifiedCodePermalink {
		s.log.ErrorContext(ctx, "gtm: the evidence checker reported an unknown method", "method", string(method))
		return nil, &EvidenceError{Reason: "the source could not be checked"}
	}
	return &verification{sourceURL: row.SourceURL, excerpt: row.Excerpt, method: method, at: s.now()}, nil
}

// stampVerification records row's new verification as actor's: a person's
// on their word, an agent's on checked, the server's check of exactly this
// evidence. Each agent verification renews the automatic recheck date unless
// this write explicitly supplies an expiry (clearing it restores the default).
func (s *service) stampVerification(actor Actor, row *store.GtmClaim, checked *verification, in UpsertClaimInput) error {
	if actor.Person() {
		now := s.now()
		row.VerifiedBy, row.VerifiedAt = actor.UserID, &now
		row.VerifiedByKind, row.VerificationMethod = string(WrittenByPerson), string(VerifiedByPerson)
		return nil
	}
	// The transaction read the revision preverify checked, so the evidence
	// is the same; anything else is a write that moved under it.
	if checked == nil || checked.sourceURL != row.SourceURL || checked.excerpt != row.Excerpt {
		return conflict(row.ID, row.Revision, row.Revision)
	}
	at := checked.at
	row.VerifiedBy, row.VerifiedAt = actor.UserID, &at
	row.VerifiedByKind, row.VerificationMethod = string(WrittenByAgent), string(checked.method)
	if in.ExpiresOrRecheckAt == nil || in.ClearExpiresOrRecheckAt {
		recheck := at.Add(AgentVerificationRecheck)
		row.ExpiresOrRecheckAt = &recheck
	}
	return nil
}

// verifierOf is who verified a VERIFIED row: as recorded, or a person when
// it was verified before who was recorded.
func verifierOf(row *store.GtmClaim) WrittenBy {
	if k := WrittenBy(row.VerifiedByKind); k != "" {
		return k
	}
	return WrittenByPerson
}

// clearVerificationUnlessVerified drops who and how a claim was verified
// once it is not VERIFIED (the verifier and time stay, as before).
func clearVerificationUnlessVerified(row *store.GtmClaim) {
	if ClaimStatus(row.Status) != ClaimVerified {
		row.VerifiedByKind, row.VerificationMethod = "", ""
	}
}

// reNumber is a number as a fact states it: digits, with thousands
// separators and a decimal part ("10,000", "1.5").
var reNumber = regexp.MustCompile(`\d+(?:[.,]\d+)*`)

// numbers is the numbers in s, thousands separators dropped ("10,000" is
// "10000"; "1.5" stays).
func numbers(s string) []string {
	var out []string
	for _, n := range reNumber.FindAllString(s, -1) {
		n = strings.ReplaceAll(n, ",", "")
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// missingNumbers is the numbers text states that excerpt does not.
func missingNumbers(text, excerpt string) []string {
	have := numbers(excerpt)
	var missing []string
	for _, n := range numbers(text) {
		if !slices.Contains(have, n) {
			missing = append(missing, n)
		}
	}
	return missing
}
