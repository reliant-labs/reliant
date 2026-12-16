// Copyright (c) 2026 Reliant Labs

package featuregate

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/logging"
)

// How long NewEntitled keeps control-plane's answer: the granted orgs for
// entitledAnswerTTL, and a failed ask (as "none") for entitledErrorTTL. A
// grant therefore takes effect, and a revocation holds, within a minute.
// Variables only so a test can shorten them.
var (
	entitledAnswerTTL  = 60 * time.Second
	entitledErrorTTL   = 5 * time.Second
	entitledAskTimeout = 3 * time.Second
)

// NewEntitled returns the Gate of the features Reliant grants by request:
// feature f is on for the orgs control-plane reports holding it
// (source.ResolveEntitledOrgs), for their live members only. A nil source or
// a nil membership gives a Gate that allows nothing.
//
// It fails closed: a control plane that is down, predates the rpc or does not
// know the feature is "no org holds it". Membership is checked before the
// grant, as NewStatic does, so a refusal looks the same either way.
func NewEntitled(source EntitledOrgs, membership Membership) Gate {
	if source == nil || membership == nil {
		return DenyAll()
	}
	return &entitledGate{grants: newGrants(source), membership: membership}
}

// NewOrgEntitlements returns the org-only answer of the same grants
// NewEntitled reads (source.ResolveEntitledOrgs, cached and failing closed
// the same way), for a caller acting for the org itself rather than a person.
// A nil source gives one that entitles no org.
func NewOrgEntitlements(source EntitledOrgs) OrgEntitlements {
	if source == nil {
		return noOrgEntitlements{}
	}
	return newGrants(source)
}

type noOrgEntitlements struct{}

func (noOrgEntitlements) OrgEntitled(context.Context, Feature, string) (bool, error) {
	return false, nil
}

type entitledGate struct {
	*grants
	membership Membership
}

// grants is control-plane's answer to which orgs hold each feature, cached.
type grants struct {
	source EntitledOrgs
	now    func() time.Time

	mu      sync.Mutex
	answers map[Feature]engineEntitledAnswer
}

func newGrants(source EntitledOrgs) *grants {
	return &grants{source: source, now: time.Now, answers: map[Feature]engineEntitledAnswer{}}
}

type engineEntitledAnswer struct {
	orgs    []string
	expires time.Time
}

// entitled is the orgs holding f, from cache or control-plane. Any failure
// is "none", kept briefly so an outage does not cost a round trip per call.
func (g *grants) entitled(ctx context.Context, f Feature) []string {
	g.mu.Lock()
	a, ok := g.answers[f]
	g.mu.Unlock()
	if ok && g.now().Before(a.expires) {
		return a.orgs
	}
	ctx, cancel := context.WithTimeout(ctx, entitledAskTimeout)
	defer cancel()
	orgs, err := g.source.ResolveEntitledOrgs(ctx, string(f))
	ttl := entitledAnswerTTL
	switch {
	case err == nil:
	case errors.Is(err, accesstokenclient.ErrUnsupported), errors.Is(err, accesstokenclient.ErrUnknownFeature):
		// An answer: this control plane grants f to nobody.
		orgs = nil
	default:
		logging.WarnContext(ctx, "featuregate: could not read the orgs granted a feature; refusing it for now",
			"feature", string(f), "error", err)
		orgs, ttl = nil, entitledErrorTTL
	}
	g.mu.Lock()
	g.answers[f] = engineEntitledAnswer{orgs: orgs, expires: g.now().Add(ttl)}
	g.mu.Unlock()
	return orgs
}

// OrgEntitled reports whether orgID holds f, with no membership check.
func (g *grants) OrgEntitled(ctx context.Context, f Feature, orgID string) (bool, error) {
	if orgID == "" {
		return false, nil
	}
	return slices.Contains(g.entitled(ctx, f), orgID), nil
}

// Allowed checks membership BEFORE the grant (staticGate.Allowed has why).
func (g *entitledGate) Allowed(ctx context.Context, f Feature, userID, orgID string) (bool, error) {
	if userID == "" || orgID == "" {
		return false, nil
	}
	member, err := memberOf(ctx, g.membership, userID, orgID)
	if err != nil || !member {
		return false, err
	}
	return slices.Contains(g.entitled(ctx, f), orgID), nil
}

// AllowedForUser reports whether userID is a live member of some org
// granted f, by the same check as Allowed.
func (g *entitledGate) AllowedForUser(ctx context.Context, f Feature, userID string) (bool, error) {
	if userID == "" {
		return false, nil
	}
	return anyMember(ctx, g.membership, userID, g.entitled(ctx, f))
}
