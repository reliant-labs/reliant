// Copyright (c) 2026 Reliant Labs
package trigger

import (
	"context"
	"slices"
	"time"

	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
)

// activationEntitlementTimeout bounds asking the gate whether the activating
// owner is entitled to a feature; a slow answer hides the feature's tools.
const activationEntitlementTimeout = 5 * time.Second

// entitlementOrgs is the org set an activation's card judges entitlement in
// (activationOrgs: the row's org, and the existing trigger's when it
// differs), sorted and without duplicates or blanks. When the closure reaches
// a gated tool it is part of the snapshot, and so of the approval hash: a
// change in the set invalidates an earlier approval. An error resolving the
// set leaves it empty.
func entitlementOrgs(orgsOf func() ([]string, error)) []string {
	if orgsOf == nil {
		return nil
	}
	orgs, err := orgsOf()
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(orgs))
	for _, org := range orgs {
		if org != "" {
			out = append(out, org)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// gatedToolHidden returns whether the approval card for user's activation
// must treat a tool as nonexistent: it is feature-gated and the owner is not
// entitled to its feature in EVERY org of orgsOf. The card only discloses; it
// is not the gate. Each turn of a run re-checks entitlement as the run's
// owner in the run's org (call_llm's entitledFeatures), and execution
// refuses a call the turn did not entitle as an unknown tool, so the card
// can only under-show, never grant.
//
// A name that is not gated is answered from the gated map alone, so orgsOf
// is called (once) and the gate asked only for a gated name the caller
// passes, each (feature, org) at most once. It fails closed: no gate, no org,
// a refusal or an error in any org hides the tool.
func (s *Service) gatedToolHidden(ctx context.Context, user string, orgsOf func() []string) func(name string) bool {
	answers := map[featuregate.Feature]bool{}
	var orgs []string
	resolved := false
	return func(name string) bool {
		f, gated := tools.FeatureGate(name)
		if !gated {
			return false
		}
		if entitled, asked := answers[f]; asked {
			return !entitled
		}
		if !resolved {
			orgs, resolved = orgsOf(), true
		}
		entitled := false
		if s.deps.Gate != nil && len(orgs) > 0 {
			entitled = true
			for _, org := range orgs {
				ctx, cancel := context.WithTimeout(ctx, activationEntitlementTimeout)
				allowed, err := s.deps.Gate.Allowed(ctx, f, user, org)
				cancel()
				if err != nil {
					logging.WarnContext(ctx, "[trigger] could not establish whether the activating owner is entitled to a feature; its tools are not named",
						"user_id", user, "feature", string(f), "org_id", org, "error", err)
				}
				if err != nil || !allowed {
					entitled = false
					break
				}
			}
		}
		answers[f] = entitled
		return !entitled
	}
}
