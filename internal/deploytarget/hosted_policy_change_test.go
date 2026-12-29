package deploytarget

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// The reason a loosening needs rides the declaration: sent beside a shape
// when the context carries one, and never on an ensure that declares nothing
// (it cannot loosen anything) or without a reason (an older control plane and
// a strengthening both need none).
func TestEnsureHostedEnvironment_SendsThePolicyChangeReasonWithTheDeclaration(t *testing.T) {
	t.Parallel()
	shape := &release.Shape{Kind: release.EnvSelfManaged}
	for name, tc := range map[string]struct {
		ctx   context.Context
		shape *release.Shape
		want  any
	}{
		"a declaration with a reason":     {WithPolicyChangeReason(context.Background(), "drop staging from the gate: retired"), shape, "drop staging from the gate: retired"},
		"a declaration with no reason":    {context.Background(), shape, nil},
		"an empty reason":                 {WithPolicyChangeReason(context.Background(), ""), shape, nil},
		"an ensure that declares nothing": {WithPolicyChangeReason(context.Background(), "why"), nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := &capsCaller{}
			ref := HostedEnvRef{Project: "p", Name: "prod", Kind: HostedEnvSelfManaged, Shape: tc.shape}
			if _, _, err := EnsureHostedEnvironment(tc.ctx, c, ref); err != nil {
				t.Fatal(err)
			}
			got, sent := c.ensured["policyChangeReason"]
			if tc.want == nil {
				if sent {
					t.Errorf("sent policyChangeReason %v, want none", got)
				}
				return
			}
			if got != tc.want {
				t.Errorf("policyChangeReason = %v, want %v", got, tc.want)
			}
			if _, ok := c.ensured["spec"].(map[string]any)["policyChangeReason"]; ok {
				t.Error("the reason is a request field beside spec, not a spec field")
			}
		})
	}
}
