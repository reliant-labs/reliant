package deploytarget

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
)

// LOOSENING AN ENV'S DELIVERY POLICY NEEDS A PERSON, AN ADMIN AND A REASON.
//
// Every declaration re-sends the env's delivery_policy in its shape, so
// without a ratchet the pipeline a two-person rule or a health gate exists to
// bind could drop that rule in KCL and deploy it in one step. A control plane
// that enforces the ratchet diffs an ensure's shape against the stored one and
// refuses a declaration that LOOSENS it unless the caller is a person who is
// an org owner or admin and the request carries
// EnsureDeployEnvironmentRequest.policy_change_reason. Strengthening needs
// nothing, and neither does an env's first declaration.
//
// The reason rides the context, not HostedEnvRef, because the ensures that
// carry a shape are reached from several commands through paths that never
// see the flag (a release cut's first declaration, a promotion's declaration,
// a hosted publish's own ensure): the command that took the flag sets it once
// and every shape-carrying ensure under it sends it.
//
// ADDITIVE. A control plane that predates the field ignores it (connect's
// JSON codec discards unknown fields) and judges nothing, so sending it is
// always safe.

// ProcEnsureEnvironment is the RPC every declaration is written through; a
// refusal's cloud.Error names it as its Procedure.
const ProcEnsureEnvironment = procEnsureEnvironment

// The reasons a control plane gives an EnsureEnvironment whose shape loosens
// the env's stored delivery_policy (FailedPrecondition). A caller that is not
// a person is refused person_login_required, and a person below owner or admin
// admin_required, the reasons every person-admin act shares.
const (
	// ReasonDeliveryPolicyChangeReasonRequired: a person who may loosen it
	// gave no policy_change_reason.
	ReasonDeliveryPolicyChangeReasonRequired = "delivery_policy_change_reason_required"
	// ReasonDeliveryPolicyChangeQuorumRequired: the stored policy enforces
	// approvals by more than one person, whose sign-off the change needs;
	// until the control plane collects it, only an org owner may make it.
	ReasonDeliveryPolicyChangeQuorumRequired = "delivery_policy_change_quorum_required"
	// ReasonPersonLoginRequired: the caller is an automation (an org token,
	// a bound or MCP-issued token), never a person.
	ReasonPersonLoginRequired = "person_login_required"
	// ReasonAdminRequired: the person is not an org owner or admin.
	ReasonAdminRequired = "admin_required"
)

// MaxPolicyChangeReasonRunes is policy_change_reason's limit on the wire
// (buf.validate string.max_len, in characters).
const MaxPolicyChangeReasonRunes = 1024

type policyChangeReasonKey struct{}

// WithPolicyChangeReason returns ctx carrying reason, sent on every ensure
// under it that declares a shape. An empty reason sends nothing.
func WithPolicyChangeReason(ctx context.Context, reason string) context.Context {
	return context.WithValue(ctx, policyChangeReasonKey{}, reason)
}

// PolicyChangeReasonFrom is the reason ctx carries, or "".
func PolicyChangeReasonFrom(ctx context.Context) string {
	reason, _ := ctx.Value(policyChangeReasonKey{}).(string)
	return reason
}

// ensureRequest is EnsureDeployEnvironmentRequest in proto3 JSON. The reason
// is sent only beside a shape: an ensure without one declares nothing, so it
// cannot loosen anything.
func ensureRequest(ctx context.Context, spec map[string]any, declares bool) map[string]any {
	req := map[string]any{"spec": spec}
	if reason := PolicyChangeReasonFrom(ctx); declares && reason != "" {
		req["policyChangeReason"] = reason
	}
	return req
}

// PolicyOutcome is what the control plane did about a declaration, or a
// promoted release, that is looser than the env's stored delivery policy and
// was not refused (DeliveryPolicyOutcome, in EnsureDeployEnvironmentResponse
// and PromoteReleaseResponse). Nil when nothing was looser, and from a control
// plane that predates the field.
type PolicyOutcome struct {
	Result string `json:"result"`
	// Message says what happened and, where the policy stays, the command that
	// loosens it: the control plane's own text, printed as it is.
	Message string `json:"message"`
}

// policyKept is the result of a policy that stays although a looser one was
// declared.
const policyKept = "DELIVERY_POLICY_RESULT_KEPT"

// policyOutcomesKey carries the outcomes one command has printed.
type policyOutcomesKey struct{}

// WithPolicyOutcomesOnce returns ctx under which Print writes an identical line
// once. A deploy declares the release's shape before the promotion and again
// with the publish, and gets the same answer both times. Per command, not per
// process: `forge mcp` runs several commands in one.
func WithPolicyOutcomesOnce(ctx context.Context) context.Context {
	return context.WithValue(ctx, policyOutcomesKey{}, &sync.Map{})
}

// Print writes o to w (nil is os.Stderr), a warning when the policy stays: the
// command goes on and succeeds, so nothing else says that it was not loosened.
func (o *PolicyOutcome) Print(ctx context.Context, w io.Writer) {
	if o == nil || strings.TrimSpace(o.Message) == "" {
		return
	}
	if w == nil {
		w = os.Stderr
	}
	prefix := "note"
	if o.Result == policyKept {
		prefix = "warning"
	}
	line := prefix + ": " + strings.TrimSpace(o.Message)
	if printed, ok := ctx.Value(policyOutcomesKey{}).(*sync.Map); ok {
		if _, again := printed.LoadOrStore(line, true); again {
			return
		}
	}
	fmt.Fprintln(w, line)
}
