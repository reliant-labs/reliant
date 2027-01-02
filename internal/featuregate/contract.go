// Copyright (c) 2026 Reliant Labs

// Package featuregate answers one question for every surface of a gated
// feature: may this person use feature f in this org? Nav, the feature's
// RPCs and the agent's tools all ask the same Gate, so they cannot disagree.
//
// Every org has the Public features (NewMembers). Any other, an org has when
// control-plane granted it the feature's org
// entitlement (the "gtm" entitlement, granted by Reliant staff with
// DeployAdminService.GrantOrgEntitlement there; owner, 2026-11-29: "Unify on
// entitlements") OR the deployment lists it in the deprecated
// GtmConfig.allowed_org_ids (GTM_ALLOWED_ORG_IDS), which keeps working until
// a future major removes it. Either way only the org's live members get it.
//
// A Gate fails closed: an empty id, a missing membership, a membership
// outage, and an entitlement outage for an org the list does not name are
// "no". A refusal never says why, so a surface can answer it as if the
// feature did not exist.
//
// The package's surface is constructors (New, NewStatic, DenyAll) that take
// their collaborators per call; this contract declares the Gate they return
// and the Membership and EntitledOrgs they ask, and forge generates their
// mocks. internal/app builds the Gate and hands it to the components that ask
// it.
//
//forge:not-a-component: a Gate is built by New from GtmConfig, the org resolver and the token authority's entitled orgs (or DenyAll), not from Deps; the components that ask it take it as a dependency
package featuregate

import "context"

// Feature names a gated feature.
type Feature string

// GTM is the go-to-market workspace: its nav item, GtmService and the agent's
// GTM tools. The value is control-plane's org entitlement key.
const GTM Feature = "gtm"

// Engine is Reliant Engine: every reliant.engine.v1 rpc
// (dev-docs/design/reliant-engine.md, D14). An org holds it only once staff
// grant it (control-plane's org_entitlements, feature "engine"), so Engine
// ships dark.
const Engine Feature = "engine"

// Wait is the agent's wait_for, list_waits and cancel_wait tools: a chat
// parked on a condition outside it and resumed with the result (design:
// wait_for). It ships dark: no Gate built here allows it yet, so the tools
// exist for nobody until it is enabled.
const Wait Feature = "wait"

// Work is tasks and goals: its nav item, every reliant.v1.WorkService rpc and
// the agent's work tools (dev-docs/design/work.md). It is Public: every org has
// it. A deployment that turns WorkConfig.all_orgs off gives it only to the
// orgs holding control-plane's "work" org entitlement.
const Work Feature = "work"

// Gate decides whether a person may use a feature.
type Gate interface {
	// Allowed reports whether userID is a live member of orgID
	// (authz.OrgMemberDenial is nil) AND orgID is entitled to f. Any error
	// comes with false. Callers should set a deadline on ctx; a check that
	// runs out of time is "no".
	Allowed(ctx context.Context, f Feature, userID, orgID string) (bool, error)
	// AllowedForUser reports whether userID is a live member of SOME org
	// entitled to f, by the same check as Allowed. Only for callers with no
	// org (CatalogService.ListTools). Callers should set a deadline on ctx; a
	// check that runs out of time is "no".
	AllowedForUser(ctx context.Context, f Feature, userID string) (bool, error)
}

// OrgEntitlements answers whether an org holds a feature, with no person in
// the question: for a caller acting for the org itself (the worker deciding
// whether an org's runs are metered as Engine runs). It is NOT an access
// check: a surface a person uses asks the Gate, which checks membership too.
type OrgEntitlements interface {
	// OrgEntitled reports whether orgID is entitled to f now. It fails
	// closed: an empty org, or a grant that cannot be read, is false.
	OrgEntitled(ctx context.Context, f Feature, orgID string) (bool, error)
}

// EntitledOrgs lists the orgs granted a feature now: control-plane's
// org_entitlements (accesstokenclient.Service.ResolveEntitledOrgs is one).
// An error is never "no org": the Gate that asks reads it as "no".
type EntitledOrgs interface {
	ResolveEntitledOrgs(ctx context.Context, feature string) ([]string, error)
}

// OptIns answers whether an org's owners or admins turned a self-serve
// feature on for it themselves (internal/orgfeatures over
// org_feature_opt_ins). An error is an outage, never "no": the Gate that asks
// reads it as "no" and returns it.
type OptIns interface {
	OptedIn(ctx context.Context, f Feature, orgID string) (bool, error)
}

// OptedInOrgs lists the orgs whose self-serve switch is currently on.
// NewOptIn intersects these candidates with live, credential-bound membership.
type OptedInOrgs interface {
	OptedInOrgs(ctx context.Context, f Feature) ([]string, error)
}

// DefaultOrgs names the org userID acts in when a request names none ("" for
// none); *orgs.Resolver is one.
type DefaultOrgs interface {
	DefaultOrg(ctx context.Context, userID string) (string, error)
}

// Membership answers whether userID is a live member of orgID: the check
// behind authz.OrgMemberDenial (authz.Membership; *orgs.Resolver is one). ok
// is false when the deployment has no answer (no orgs); err is an outage.
type Membership interface {
	IsMember(ctx context.Context, userID, orgID string) (member, ok bool, err error)
}
