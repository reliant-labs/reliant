// Copyright (c) 2026 Reliant Labs

package featuregate

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/authz"
)

// New returns the deployment's Gate. GTM is on in an org that holds the "gtm"
// org entitlement at control-plane (entitled; Reliant staff grant it with
// DeployAdminService.GrantOrgEntitlement there) OR is listed in the
// deprecated cfg.allowed_org_ids (GTM_ALLOWED_ORG_IDS), for its live members
// only. A nil membership, or neither an entitled source nor a listed org,
// gives a Gate that allows nothing. The list is read once (a change takes a
// restart); the entitled orgs are read through a cache of EntitledCacheTTL.
func New(cfg *configv1.GtmConfig, membership Membership, entitled EntitledOrgs) Gate {
	orgs := ParseOrgIDs(cfg.GetAllowedOrgIds())
	if membership == nil || (len(orgs) == 0 && entitled == nil) {
		return DenyAll()
	}
	g := &gate{features: map[Feature][]string{}, membership: membership}
	if len(orgs) > 0 {
		g.features[GTM] = orgs
	}
	if entitled != nil {
		g.entitled = &entitledCache{src: entitled, ttl: EntitledCacheTTL, now: time.Now, answers: map[Feature]entitledAnswer{}}
	}
	return g
}

// NewStatic returns the Gate of the deployment-time allowlist alone: New with
// no entitled source. A nil cfg, an empty list or a nil membership gives a
// Gate that allows nothing.
func NewStatic(cfg *configv1.GtmConfig, membership Membership) Gate {
	return New(cfg, membership, nil)
}

// ParseOrgIDs trims each id and drops blank and repeated ones, in order. The
// config loader already trims and drops blanks; this keeps a Gate built from
// any other source to the same rule.
func ParseOrgIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || slices.Contains(out, id) {
			continue
		}
		out = append(out, id)
	}
	return out
}

// DenyAll returns a Gate that allows nothing: the Gate of a deployment that
// enables no gated feature, and the fail-closed default wherever a Gate is
// missing.
func DenyAll() Gate { return denyAll{} }

type denyAll struct{}

func (denyAll) Allowed(context.Context, Feature, string, string) (bool, error) { return false, nil }

func (denyAll) AllowedForUser(context.Context, Feature, string) (bool, error) { return false, nil }

// entitlementFeatures are the features an org entitlement can turn on; the
// Feature is control-plane's entitlement key. Any other feature is never
// asked about, so a typo cannot reach control-plane as an invalid argument.
var entitlementFeatures = []Feature{GTM}

type gate struct {
	// features maps each feature to its listed orgs, in config order.
	features   map[Feature][]string
	membership Membership
	// entitled is nil when the deployment reads no entitlements.
	entitled *entitledCache
}

// checkTimeout bounds one membership check and one read of the entitled
// orgs, and allowedForUserTimeout every check AllowedForUser makes. Both are
// control-plane round trips on a hosted deployment; during an outage a slow
// one must cost the caller its gated feature, not its request. A check that
// runs out of time is "no". Variables only so a test can shorten them.
var (
	checkTimeout          = 2 * time.Second
	allowedForUserTimeout = 5 * time.Second
)

// EntitledCacheTTL bounds how long the entitled orgs of a feature are
// trusted: the lag between a grant or revoke at control-plane and its effect
// here. Errors are never cached: an outage must not be remembered as a
// revoke.
const EntitledCacheTTL = 30 * time.Second

// ErrEntitlementsUnavailable is the error of a check that could not read the
// entitled orgs (an outage, or a read that ran out of time). The answer that
// comes with it is "no".
var ErrEntitlementsUnavailable = errors.New("featuregate: org entitlements unavailable")

// member is authz.OrgMembershipDenial over the gate's membership, bounded by
// checkTimeout: so a credential bound to another org is refused here exactly
// as it is at every org resource. err is set only for an outage (or a check
// that ran out of time); any other refusal is (false, nil).
func (g *gate) member(ctx context.Context, userID, orgID string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	switch err := authz.OrgMembershipDenial(authz.WithMembership(ctx, g.membership), userID, orgID); {
	case err == nil:
		return true, nil
	case errors.Is(err, authz.ErrMembershipUnavailable):
		return false, err
	default:
		return false, nil
	}
}

// entitledOrgs is the orgs holding f's entitlement: none when the gate reads
// no entitlements or f is not one an entitlement turns on.
func (g *gate) entitledOrgs(ctx context.Context, f Feature) ([]string, error) {
	if g.entitled == nil || !slices.Contains(entitlementFeatures, f) {
		return nil, nil
	}
	return g.entitled.orgs(ctx, f)
}

// Allowed checks membership BEFORE the list and the entitlements, so a
// refusal looks the same whether or not orgID has the feature: a credential
// bound to another org is refused (and recorded as refused) for an entitled
// and an unentitled org alike, and nothing about a refusal reveals which orgs
// have the feature. A listed org is admitted without asking for the entitled
// orgs, so the deprecated list keeps working through an entitlement outage.
// Callers should bound ctx; each check is bounded by checkTimeout regardless.
func (g *gate) Allowed(ctx context.Context, f Feature, userID, orgID string) (bool, error) {
	if userID == "" || orgID == "" {
		return false, nil
	}
	member, err := g.member(ctx, userID, orgID)
	if err != nil || !member {
		return false, err
	}
	if slices.Contains(g.features[f], orgID) {
		return true, nil
	}
	orgs, err := g.entitledOrgs(ctx, f)
	if err != nil {
		return false, err
	}
	return slices.Contains(orgs, orgID), nil
}

// AllowedForUser asks, one org with the feature at a time (the listed ones,
// then the entitled ones), the same check Allowed asks (so a credential bound
// to an org without the feature gets "no"), and stops at the first yes. The
// checks run on a fork of the credential binding: a refusal of an org the
// caller never named is not recorded on the caller's ctx, where the edge
// would report it, naming that org, on a later refusal of the same request.
// An outage (of one membership check, or of the entitled orgs) does not hide
// a yes from another org; with no yes, the first outage is returned. Every
// check together is bounded by allowedForUserTimeout: once it passes, the
// orgs not yet asked are skipped and the answer is "no". Callers should bound
// ctx as well.
func (g *gate) AllowedForUser(ctx context.Context, f Feature, userID string) (bool, error) {
	if userID == "" {
		return false, nil
	}
	if bound, _, _ := authz.CredentialRefusal(ctx); bound != "" {
		ctx = authz.WithCredentialOrg(ctx, bound)
	}
	ctx, cancel := context.WithTimeout(ctx, allowedForUserTimeout)
	defer cancel()
	var firstErr error
	check := func(orgs []string) bool {
		for _, orgID := range orgs {
			if err := ctx.Err(); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				break
			}
			member, err := g.member(ctx, userID, orgID)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			if member {
				return true
			}
		}
		return false
	}
	// The legacy list is independent of the entitlement source, even when
	// that source would consume the caller's entire remaining budget.
	if check(g.features[f]) {
		return true, nil
	}
	entitled, err := g.entitledOrgs(ctx, f)
	if err != nil && firstErr == nil {
		firstErr = err
	}
	var additional []string
	for _, orgID := range entitled {
		if !slices.Contains(g.features[f], orgID) {
			additional = append(additional, orgID)
		}
	}
	if check(additional) {
		return true, nil
	}
	return false, firstErr
}

// entitledCache keeps each feature's entitled orgs for at most ttl. One list
// per feature, not one answer per org: control-plane answers the whole list in
// one call, and it is small (every grant is a staff decision).
type entitledCache struct {
	src EntitledOrgs
	ttl time.Duration
	now func() time.Time

	mu      sync.Mutex
	answers map[Feature]entitledAnswer
}

type entitledAnswer struct {
	orgs    []string
	expires time.Time
}

// orgs is f's entitled orgs, from the cache or from control-plane, the read
// bounded by checkTimeout. A control plane without entitlements
// (accesstokenclient.ErrUnsupported: one that predates the rpc, or has no
// entitlement store) is an answer, none, and is cached like one. Any other
// error is ErrEntitlementsUnavailable, never cached.
func (c *entitledCache) orgs(ctx context.Context, f Feature) ([]string, error) {
	c.mu.Lock()
	if a, ok := c.answers[f]; ok && c.now().Before(a.expires) {
		c.mu.Unlock()
		return a.orgs, nil
	}
	c.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	orgs, err := c.src.ResolveEntitledOrgs(ctx, string(f))
	switch {
	case errors.Is(err, accesstokenclient.ErrUnsupported):
		orgs = nil
	case err != nil:
		return nil, fmt.Errorf("%w: %w", ErrEntitlementsUnavailable, err)
	}
	orgs = ParseOrgIDs(orgs)
	c.mu.Lock()
	c.answers[f] = entitledAnswer{orgs: orgs, expires: c.now().Add(c.ttl)}
	c.mu.Unlock()
	return orgs, nil
}
