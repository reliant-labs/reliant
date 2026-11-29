// Copyright (c) 2026 Reliant Labs
package trigger

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
)

// activationEntitlementTimeout bounds asking the gate whether the activating
// owner is entitled to a feature; a slow answer hides the feature's tools.
const activationEntitlementTimeout = 5 * time.Second

// gatedToolHidden returns whether the approval card for user's activation
// must treat a tool as nonexistent: it is feature-gated and the owner is not
// entitled to its feature in every org the activation may act in. A name that
// is not gated is answered from the gated map alone, so the gate (and orgsOf)
// is asked only for a gated name the caller passes, and each feature at most
// once per org. It fails closed: no gate, no org, a refusal in any org or an
// error hides the tool. The card is disclosure, not the gate: every turn of a
// run re-checks entitlement in the run's org.
func (s *Service) gatedToolHidden(ctx context.Context, user string, orgsOf func() []string) func(name string) bool {
	answers := map[featuregate.Feature]bool{}
	var orgs []string
	orgsResolved := false
	return func(name string) bool {
		f, gated := tools.FeatureGate(name)
		if !gated {
			return false
		}
		if entitled, asked := answers[f]; asked {
			return !entitled
		}
		entitled := false
		if s.deps.Gate != nil {
			if !orgsResolved {
				orgs, orgsResolved = orgsOf(), true
			}
			entitled = len(orgs) > 0
			for _, org := range orgs {
				if !s.entitledIn(ctx, f, user, org) {
					entitled = false
					break
				}
			}
		}
		answers[f] = entitled
		return !entitled
	}
}

// entitledIn asks the gate whether user is entitled to f in org; an error is
// a refusal.
func (s *Service) entitledIn(ctx context.Context, f featuregate.Feature, user, org string) bool {
	if org == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, activationEntitlementTimeout)
	defer cancel()
	allowed, err := s.deps.Gate.Allowed(ctx, f, user, org)
	if err != nil {
		logging.WarnContext(ctx, "[trigger] could not establish whether the activating owner is entitled to a feature; its tools are not named",
			"user_id", user, "feature", string(f), "org_id", org, "error", err)
	}
	return err == nil && allowed
}
