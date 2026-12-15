// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

// Share links in an email (design-repo-free-gtm.md §2.3, the second door):
// an approved email's body may name share links, <share origin>/s/<token>,
// and the person's press that sends it is the press that activates them.
// That is how an investor update stays one press per email: the agent
// drafts the email with a per-investor DRAFT link in it, and approving the
// email's card publishes that link with it.
//
// The body is content-hashed already (ApprovalHash), so the links an
// approval covers are exactly the ones in the approved text. At the send's
// hold, in its transaction, every link the body names is checked: it must
// be one of the org's, neither revoked nor expired. Each DRAFT is
// activated there, under the approving person's id, before anything goes
// out. Only a person's card does that: an auto-send rule never publishes a
// link, so an email naming a DRAFT link is not covered by any rule, and
// its send asks for the card.

// sharePathPattern is what follows <origin> in a link: /s/ and a token, or
// something that names no link (which a send refuses).
const sharePathPattern = `/s/([A-Za-z0-9_-]*)`

// shareLinkRE is the pattern of origin's links, or nil with no origin.
func shareLinkRE(origin string) *regexp.Regexp {
	if origin == "" {
		return nil
	}
	// Case-insensitive on the origin only: a host is, a token is not.
	return regexp.MustCompile(`(?i:` + regexp.QuoteMeta(origin) + `)` + sharePathPattern)
}

// ShareTokensIn returns what follows origin's /s/ in each of text's share
// links, distinct, in order of first appearance: a token, or a string that
// is not one (ValidShareToken).
func ShareTokensIn(origin, text string) []string {
	re := shareLinkRE(origin)
	if re == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(text, -1) {
		if tok := m[1]; !seen[tok] {
			seen[tok] = true
			out = append(out, tok)
		}
	}
	return out
}

// shareLinksIn reads the links body names, every one orgID's own and
// sendable (not revoked, not expired at now); any other is
// ErrShareLinkNotSendable. No share origin is none.
func (s *service) shareLinksIn(ctx context.Context, orgID, body string, now time.Time) ([]*store.GtmShareLink, error) {
	tokens := ShareTokensIn(s.shareOrigin, body)
	links := make([]*store.GtmShareLink, 0, len(tokens))
	for _, tok := range tokens {
		if !ValidShareToken(tok) {
			// A link to the share site that is no token of ours: it
			// would show its reader the not-found page.
			return nil, ErrShareLinkNotSendable
		}
		row, err := s.store.ShareLinkByTokenHash(ctx, ShareTokenHash(tok))
		switch {
		case errors.Is(err, ErrNotFound):
			return nil, ErrShareLinkNotSendable
		case err != nil:
			return nil, err
		case row.OrgID != orgID:
			// Another org's link reads as no link at all.
			return nil, ErrShareLinkNotSendable
		case ShareLinkStatus(row.Status) == ShareLinkRevoked,
			row.ExpiresAt != nil && !now.Before(*row.ExpiresAt):
			return nil, ErrShareLinkNotSendable
		}
		links = append(links, row)
	}
	return links, nil
}

// draftShareLinks is how many of links are DRAFT.
func draftShareLinks(links []*store.GtmShareLink) int {
	n := 0
	for _, l := range links {
		if ShareLinkStatus(l.Status) == ShareLinkDraft {
			n++
		}
	}
	return n
}

// activateEmailShareLinks activates every DRAFT in links for actor, the
// person whose card sends the email, at now: the send's hold calls it in
// its transaction, so a hold that fails activates nothing.
func (s *service) activateEmailShareLinks(ctx context.Context, actor Actor, links []*store.GtmShareLink, now time.Time) error {
	for _, row := range links {
		if ShareLinkStatus(row.Status) != ShareLinkDraft {
			continue
		}
		expected := row.Revision
		if err := s.activateShare(ctx, actor, row, now); err != nil {
			if errors.Is(err, ErrShareLinkExpired) {
				return ErrShareLinkNotSendable
			}
			return err
		}
		row.UpdatedAt = now
		if err := s.store.UpdateShareLink(ctx, row, expected); err != nil {
			return err
		}
		row.Revision = expected + 1
		s.log.InfoContext(ctx, "gtm: a share link was activated by the email that names it", "link_id", row.ID)
	}
	return nil
}

// shareLinkNote is the auto-send refusal's reason for an email naming a
// DRAFT link.
const shareLinkNote = "it names share links that are not active yet, and only a person's approval card activates a share link"

// emailShareLinksBlockAuto is why no auto-send rule may send body for
// orgID ("" when nothing in it stops one): it names a DRAFT share link, which
// only a person's card activates, or a link that cannot be sent. The send
// itself checks again under its hold.
func (s *service) emailShareLinksBlockAuto(ctx context.Context, orgID, body string) (string, error) {
	if s.shareOrigin == "" || !strings.Contains(strings.ToLower(body), strings.ToLower(s.shareOrigin)+"/s/") {
		return "", nil
	}
	links, err := s.shareLinksIn(ctx, orgID, body, s.now())
	if err != nil {
		if errors.Is(err, ErrShareLinkNotSendable) {
			return "it names a share link that is revoked, expired or not this org's", nil
		}
		return "", err
	}
	if draftShareLinks(links) > 0 {
		return shareLinkNote, nil
	}
	return "", nil
}
