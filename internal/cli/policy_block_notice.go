package cli

import (
	"fmt"
	"io"

	"github.com/reliant-labs/forge/internal/cli/lint"
	"github.com/reliant-labs/forge/pkg/release"
)

// writePolicyBlockNotice warns that the env declares a delivery_policy block
// forge does not record, because every value in it is a default (the lint rule
// forge-delivery-policy-not-recorded says the same). recorded is the policy
// the shape about to be recorded carries: a deploy of a release that sealed
// one is not warned about the checkout's block.
func writePolicyBlockNotice(w io.Writer, env string, e *KCLEntities, recorded *release.ShapeDeliveryPolicy) {
	if e == nil || recorded != nil {
		return
	}
	if msg := lint.PolicyBlockNotRecorded(env, e.ControlPlane != nil, e.DeliveryPolicy); msg != "" {
		fmt.Fprintf(w, "Warning: %s.\n  fix: %s\n", msg, lint.PolicyBlockFix)
	}
}
