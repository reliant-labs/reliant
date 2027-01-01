package deploytarget

import (
	"bytes"
	"context"
	"encoding/json"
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

// answeringCaller answers EnsureEnvironment with a fixed JSON body.
type answeringCaller struct{ answer string }

func (c answeringCaller) Call(_ context.Context, _ string, _, out any) error {
	return json.Unmarshal([]byte(c.answer), out)
}

// What the control plane says about a looser declaration it did not refuse is
// printed as it is, a warning only where the policy stays, and the ensure
// succeeds. A control plane that says nothing prints nothing.
func TestEnsureHostedEnvironment_PrintsWhatBecameOfALooserPolicy(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ policy, want string }{
		"kept":                {`,"deliveryPolicy":{"result":"DELIVERY_POLICY_RESULT_KEPT","message":"it keeps its policy","changes":[{"control":"approvals"}]}`, "warning: it keeps its policy\n"},
		"approved":            {`,"deliveryPolicy":{"result":"DELIVERY_POLICY_RESULT_APPROVED","message":"nothing is looser yet","approvalExpiresAt":"2027-01-02T00:00:00Z"}`, "note: nothing is looser yet\n"},
		"loosened":            {`,"deliveryPolicy":{"result":"DELIVERY_POLICY_RESULT_LOOSENED","message":"it is loosened"}`, "note: it is loosened\n"},
		"a later result":      {`,"deliveryPolicy":{"result":"DELIVERY_POLICY_RESULT_NEW","message":"something else"}`, "note: something else\n"},
		"no message":          {`,"deliveryPolicy":{"result":"DELIVERY_POLICY_RESULT_KEPT"}`, ""},
		"nothing was looser":  {``, ""},
		"an explicit nothing": {`,"deliveryPolicy":null`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var warn bytes.Buffer
			ref := HostedEnvRef{Project: "p", Name: "prod", Kind: HostedEnvSelfManaged, Warn: &warn}
			id, _, err := EnsureHostedEnvironment(context.Background(), answeringCaller{`{"environment":{"id":"env_1","name":"prod"}` + tc.policy + `}`}, ref)
			if err != nil || id != "env_1" {
				t.Fatalf("ensure = %q, %v", id, err)
			}
			if got := warn.String(); got != tc.want {
				t.Errorf("printed %q, want %q", got, tc.want)
			}
		})
	}
}

// One command prints an identical answer once, and another answer still; the
// next command in the same process (`forge mcp`) prints it again.
func TestEnsureHostedEnvironment_PrintsTheSameAnswerOncePerCommand(t *testing.T) {
	t.Parallel()
	const kept, loosened = "warning: it keeps its policy\n", "note: it is loosened\n"
	answer := func(result, message string) answeringCaller {
		return answeringCaller{`{"environment":{"id":"env_1","name":"prod"},"deliveryPolicy":{"result":"DELIVERY_POLICY_RESULT_` + result + `","message":"` + message + `"}}`}
	}
	var warn bytes.Buffer
	ref := HostedEnvRef{Project: "p", Name: "prod", Kind: HostedEnvSelfManaged, Warn: &warn}
	for range 2 {
		ctx := WithPolicyOutcomesOnce(context.Background())
		for _, c := range []answeringCaller{answer("KEPT", "it keeps its policy"), answer("KEPT", "it keeps its policy"), answer("LOOSENED", "it is loosened")} {
			if _, _, err := EnsureHostedEnvironment(ctx, c, ref); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got, want := warn.String(), kept+loosened+kept+loosened; got != want {
		t.Errorf("printed %q, want %q", got, want)
	}
}
