package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
)

// envOf is a getenv over vars alone: a test must not read the CI it runs in.
func envOf(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

// withPersonShell makes the commands under test see no automation signs, and
// restores the real environment after.
func withPersonShell(t *testing.T, vars map[string]string) {
	t.Helper()
	prev := policyChangeGetenv
	policyChangeGetenv = envOf(vars)
	t.Cleanup(func() { policyChangeGetenv = prev })
}

// --policy-change-reason is validated, and refused from automation, before
// anything is built; a person's reason rides the context, trimmed.
func TestWithPolicyChangeReason(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		reason string
		given  bool
		actor  string
		env    map[string]string
		code   int // 0: admitted
		want   string
	}{
		"not given":                {"", false, "", nil, 0, ""},
		"a person's reason":        {"  staging is retired  ", true, "", nil, 0, "staging is retired"},
		"blank":                    {"   ", true, "", nil, exitWrong, ""},
		"over the wire limit":      {strings.Repeat("é", deploytarget.MaxPolicyChangeReasonRunes+1), true, "", nil, exitWrong, ""},
		"not UTF-8":                {"why \xff", true, "", nil, exitWrong, ""},
		"under CI":                 {"why", true, "", map[string]string{"CI": "true"}, exitNeedsHuman, ""},
		"in a GitHub Actions run":  {"why", true, "", map[string]string{"GITHUB_ACTIONS": "true"}, exitNeedsHuman, ""},
		"with --actor":             {"why", true, "ci", nil, exitNeedsHuman, ""},
		"with a machine token set": {"why", true, "", map[string]string{cloud.DefaultTokenEnv: "tok"}, exitNeedsHuman, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, err := withPolicyChangeReason(context.Background(), "forge env deploy", tc.reason, tc.given, tc.actor, envOf(tc.env))
			if got := exitCodeForError(err); got != tc.code {
				t.Fatalf("exit %d (%v), want %d", got, err, tc.code)
			}
			if err != nil {
				if !strings.Contains(err.Error(), "--policy-change-reason") {
					t.Errorf("the refusal must name the flag: %v", err)
				}
				return
			}
			if got := deploytarget.PolicyChangeReasonFrom(ctx); got != tc.want {
				t.Errorf("reason carried = %q, want %q", got, tc.want)
			}
		})
	}
}

// policyRefusal is a control plane's refusal of a loosening, as its client
// returns it.
func policyRefusal(proc, reason, message string) *cloud.Error {
	return &cloud.Error{HTTPStatus: 400, Code: "failed_precondition", Reason: reason, Message: message, Procedure: proc}
}

const looseningProd = `loosening the delivery policy of environment "prod" (health_gate.after: removed staging; approvals.required: 2 → 1)`

// The refusal names each loosening and who must act, exits 9, and its
// --json document carries policy_change beside error_reason, however deep the
// declaration path wrapped it.
func TestPolicyChangeRefusal_RendersTheDiffAndWhoMustAct(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		reason, tail string
		says         []string
	}{
		{deploytarget.ReasonDeliveryPolicyChangeReasonRequired,
			" needs a reason, recorded with the change: re-declare with policy_change_reason set",
			[]string{"org owner or admin", "--policy-change-reason"}},
		{deploytarget.ReasonDeliveryPolicyChangeQuorumRequired,
			" needs 2 of the environment's approvers to sign off, because its delivery policy enforces approvals by 2 people",
			[]string{"only an org owner", "--policy-change-reason"}},
		{deploytarget.ReasonPersonLoginRequired,
			" needs your own sign-in as an org owner or admin; this token is an org automation token",
			[]string{"never an automation token", "signed in as themselves", "--policy-change-reason"}},
		{deploytarget.ReasonAdminRequired,
			" needs an org owner or admin, and you are not one in this organization",
			[]string{"Only an org owner or admin", "--policy-change-reason"}},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			t.Parallel()
			cause := policyRefusal(deploytarget.ProcEnsureEnvironment, tc.reason, looseningProd+tc.tail)
			err := fmt.Errorf("record env %q's declaration on the control plane at %s: %w", "prod", "https://cp",
				asPolicyChangeRefusal(fmt.Errorf("ensure environment %q: %w", "prod", cause)))
			if got := exitCodeForError(err); got != exitNeedsHuman {
				t.Errorf("exit %d, want %d (a person must act; re-running changes nothing)", got, exitNeedsHuman)
			}
			text := err.Error()
			for _, want := range append([]string{"env prod", tc.reason, "  - health_gate.after: removed staging",
				"  - approvals.required: 2 → 1", "to keep the policy, restore it in the env's KCL and deploy a new release)", "control plane: " + looseningProd}, tc.says...) {
				if !strings.Contains(text, want) {
					t.Errorf("refusal does not say %q:\n%s", want, text)
				}
			}
			if fix := fixOf(err); !strings.Contains(fix, "--policy-change-reason") {
				t.Errorf("the RESULT line's next step = %q, want the flag", fix)
			}
			if !errors.Is(err, cause) {
				t.Error("the control plane's error must stay in the chain")
			}
			facts := errorFactsOf(err)
			if facts.ErrorReason != tc.reason || facts.ErrorCode != "failed_precondition" {
				t.Errorf("error facts %+v, want the control plane's reason", facts)
			}
			raw, _ := json.Marshal(facts)
			want := `"policy_change":{"env":"prod","changes":["health_gate.after: removed staging","approvals.required: 2 → 1"]}`
			if !strings.Contains(string(raw), want) {
				t.Errorf("--json facts %s, want %s", raw, want)
			}
		})
	}
}

// Only where vuln_gate or provenance_sbom falls to audit can the KCL state the
// block already, so only there does the way to keep the policy say that a block
// with only default values is not recorded. It is in the RESULT line's step too.
func TestPolicyChangeRefusal_KeepingAPolicyOfDefaults(t *testing.T) {
	t.Parallel()
	for change, says := range map[string]bool{
		"vuln_gate.mode: enforce → audit":       true,
		"provenance_sbom.mode: enforce → audit": true,
		"vuln_gate.mode: enforce → off":         false,
		"license_gate.mode: enforce → audit":    false,
		"approvals.required: 2 → 1":             false,
	} {
		err := asPolicyChangeRefusal(policyRefusal(deploytarget.ProcEnsureEnvironment, deploytarget.ReasonDeliveryPolicyChangeReasonRequired,
			`loosening the delivery policy of environment "prod" (`+change+`) needs a reason`))
		if got := strings.Contains(fixOf(err), "only default values is not recorded"); got != says {
			t.Errorf("%s: says so = %v, want %v:\n%s", change, got, says, fixOf(err))
		}
	}
}

// Classification is by reason on EnsureEnvironment, never by message text:
// the same reasons from another RPC (a database restore's admin_required)
// are not a policy change, and neither is another reason on the ensure.
func TestPolicyChangeRefusal_OnlyTheEnsuresRatchetReasons(t *testing.T) {
	t.Parallel()
	for name, err := range map[string]error{
		"admin_required from a restore": policyRefusal("controlplane.v1.DeployService/RestoreDatabase", deploytarget.ReasonAdminRequired, looseningProd+" needs an org owner or admin"),
		"another reason on the ensure":  policyRefusal(deploytarget.ProcEnsureEnvironment, "scope_missing", looseningProd),
		"not a control-plane error":     errors.New(looseningProd + " needs a reason"),
	} {
		if r := asPolicyChangeRefusal(err); r != err {
			t.Errorf("%s: classified as a policy change: %v", name, r)
		}
		if facts := errorFactsOf(err); facts.PolicyChange != nil {
			t.Errorf("%s: --json policy_change = %+v, want none", name, facts.PolicyChange)
		}
	}
}

// A message in another form still renders the refusal, with the control
// plane's own words, and an empty (not absent) changes list.
func TestPolicyChangeRefusal_AMessageItCannotRead(t *testing.T) {
	t.Parallel()
	err := asPolicyChangeRefusal(policyRefusal(deploytarget.ProcEnsureEnvironment,
		deploytarget.ReasonDeliveryPolicyChangeReasonRequired, "this declaration weakens prod"))
	if got := exitCodeForError(err); got != exitNeedsHuman {
		t.Errorf("exit %d, want %d", got, exitNeedsHuman)
	}
	if !strings.Contains(err.Error(), "control plane: this declaration weakens prod") {
		t.Errorf("the control plane's message must be shown when its diff cannot be read:\n%v", err)
	}
	raw, _ := json.Marshal(errorFactsOf(err))
	if !strings.Contains(string(raw), `"policy_change":{"changes":[]}`) {
		t.Errorf("--json facts %s, want an empty changes list", raw)
	}
}

// The flag reaches the wire through the real command: `forge env build`'s
// first declaration of an env carries it on its EnsureEnvironment.
func TestPolicyChangeReason_RidesTheBuildsDeclaration(t *testing.T) {
	withPersonShell(t, nil)
	plane := newDeclarationPlane()
	withDeclarationPlane(t, plane, releaseShape("api", release.UnitApplierForge), commitOf("c"))
	withDeclaredEntities(t, prodBoundTo(""))

	runReleaseCut(t, "v1.0.0", "--policy-change-reason", "staging is retired")
	if len(plane.ensures) == 0 {
		t.Fatal("the cut declared nothing")
	}
	last := plane.ensures[len(plane.ensures)-1]
	if got := last["policyChangeReason"]; got != "staging is retired" {
		t.Errorf("EnsureEnvironment policyChangeReason = %v, want the flag's reason", got)
	}
	if _, declares := last["spec"].(map[string]any)["shape"]; !declares {
		t.Error("the reason must ride the ensure that declares the shape")
	}
}

// A promotion's declaration the control plane refuses for loosening stops the
// deploy before anything is promoted: exit 9, the diff, nothing recorded.
func TestPolicyChangeRefusal_StopsThePromotionsDeclaration(t *testing.T) {
	plane := newDeclarationPlane()
	plane.ensureErr = policyRefusal(deploytarget.ProcEnsureEnvironment,
		deploytarget.ReasonDeliveryPolicyChangeReasonRequired, looseningProd+" needs a reason, recorded with the change")
	withDeclarationPlane(t, plane, releaseShape("api", release.UnitApplierForge), commitOf("d"))

	_, err := declareForPromotion(context.Background(), "prod", "v1.0.0",
		envLedger{Hosted: true, Rendered: prodBoundTo("")}, nil)
	if got := exitCodeForError(err); got != exitNeedsHuman {
		t.Fatalf("exit %d (%v), want %d", got, err, exitNeedsHuman)
	}
	for _, want := range []string{"approvals.required: 2 → 1", "--policy-change-reason", "NOTHING WAS RECORDED"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal does not say %q:\n%v", want, err)
		}
	}
}

// Under CI the commands refuse the flag before building, declaring or
// contacting anything.
func TestPolicyChangeReason_RefusedFromAPipelineBeforeAnything(t *testing.T) {
	withPersonShell(t, map[string]string{"CI": "true"})
	plane := newDeclarationPlane()
	withDeclarationPlane(t, plane, releaseShape("api", release.UnitApplierForge), commitOf("e"))
	withDeclaredEntities(t, prodBoundTo(""))
	t.Chdir(t.TempDir())

	for name, cmd := range map[string]func() error{
		"forge env deploy": func() error {
			c := newDeployCmd()
			c.SetArgs([]string{"prod", "v1.0.0", "--policy-change-reason", "why"})
			c.SetContext(context.Background())
			c.SetOut(io.Discard)
			c.SetErr(io.Discard)
			return c.Execute()
		},
		"forge env build": func() error {
			c := newEnvBuildCmd()
			c.SetArgs([]string{"prod", "--release", "v1.0.0", "--no-build", "--policy-change-reason", "why"})
			c.SetContext(context.Background())
			c.SetOut(io.Discard)
			c.SetErr(io.Discard)
			return c.Execute()
		},
	} {
		err := cmd()
		if got := exitCodeForError(err); got != exitNeedsHuman || !strings.Contains(fmt.Sprint(err), "CI job") {
			t.Errorf("%s under CI: exit %d (%v), want %d naming the CI job", name, got, err, exitNeedsHuman)
		}
	}
	if len(plane.calls) != 0 {
		t.Errorf("the control plane was called before the refusal: %v", plane.calls)
	}
}

// withWeakenings is refusal carrying details as a Connect JSON error body
// lists them (`"details": [...]`), read through cloud.ErrorDetail's wire form.
func withWeakenings(t *testing.T, refusal *cloud.Error, details string) *cloud.Error {
	t.Helper()
	if err := json.Unmarshal([]byte(details), &refusal.Details); err != nil {
		t.Fatalf("details: %v", err)
	}
	return refusal
}

// weakeningsDetail is controlplane.v1.DeliveryPolicyWeakenings as connect-go
// sends it: the bare type name, the proto bytes, and the protojson `debug`.
const weakeningsDetail = `[{"type":"controlplane.v1.DeliveryPolicyWeakenings","value":"CgVlbnYtMQ","debug":{
	"environmentId":"env-1","environmentName":"production","requiredApprovals":2,
	"weakenings":[
		{"control":"health_gate","field":"after","from":"staging","summary":"health_gate.after: removed staging"},
		{"control":"approvals","field":"required","from":"2","to":"1","summary":"approvals.required: 2 → 1"},
		{"control":"admin_actions","field":"enabled","from":"false","to":"true"}]}}]`

// A control plane's DeliveryPolicyWeakenings detail is read in preference to
// its message: the env and every loosening come from it, --json carries each
// field by field, and the quorum refusal names how many approvers.
func TestPolicyChangeRefusal_ReadsTheStructuredDetail(t *testing.T) {
	t.Parallel()
	for name, details := range map[string]string{
		"bare type name": weakeningsDetail,
		"type URL":       strings.Replace(weakeningsDetail, `"controlplane.v1.`, `"type.googleapis.com/controlplane.v1.`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// The message names another env and other changes: the detail wins.
			cause := withWeakenings(t, policyRefusal(deploytarget.ProcEnsureEnvironment,
				deploytarget.ReasonDeliveryPolicyChangeQuorumRequired, looseningProd+" needs 2 of the environment's approvers"), details)
			err := fmt.Errorf("ensure environment: %w", asPolicyChangeRefusal(cause))
			if got := exitCodeForError(err); got != exitNeedsHuman {
				t.Errorf("exit %d, want %d", got, exitNeedsHuman)
			}
			text := err.Error()
			for _, want := range []string{"env production", "  - health_gate.after: removed staging", "  - approvals.required: 2 → 1",
				"  - admin_actions.enabled: false → true", "approvals by 2 people", "--policy-change-reason"} {
				if !strings.Contains(text, want) {
					t.Errorf("refusal does not say %q:\n%s", want, text)
				}
			}
			raw, _ := json.Marshal(errorFactsOf(err))
			want := `"policy_change":{"env":"production","env_id":"env-1",` +
				`"changes":["health_gate.after: removed staging","approvals.required: 2 → 1","admin_actions.enabled: false → true"],` +
				`"loosenings":[{"control":"health_gate","field":"after","from":"staging","summary":"health_gate.after: removed staging"},` +
				`{"control":"approvals","field":"required","from":"2","to":"1","summary":"approvals.required: 2 → 1"},` +
				`{"control":"admin_actions","field":"enabled","from":"false","to":"true"}],"required_approvals":2}`
			if !strings.Contains(string(raw), want) {
				t.Errorf("--json facts\n%s\nwant\n%s", raw, want)
			}
		})
	}
}

// A detail forge cannot read falls back to the message, as from a control
// plane that sends none: no structured fields in --json, the message's diff.
func TestPolicyChangeRefusal_FallsBackToTheMessage(t *testing.T) {
	t.Parallel()
	for name, details := range map[string]string{
		"no detail":         `[]`,
		"another detail":    `[{"type":"google.rpc.RetryInfo","value":"","debug":{"retryDelay":"1s"}}]`,
		"no debug member":   `[{"type":"controlplane.v1.DeliveryPolicyWeakenings","value":"CgVlbnYtMQ"}]`,
		"a malformed debug": `[{"type":"controlplane.v1.DeliveryPolicyWeakenings","value":"","debug":{"weakenings":"not a list"}}]`,
		"no weakenings":     `[{"type":"controlplane.v1.DeliveryPolicyWeakenings","value":"","debug":{}}]`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := asPolicyChangeRefusal(withWeakenings(t, policyRefusal(deploytarget.ProcEnsureEnvironment,
				deploytarget.ReasonDeliveryPolicyChangeReasonRequired, looseningProd+" needs a reason"), details))
			raw, _ := json.Marshal(errorFactsOf(err))
			want := `"policy_change":{"env":"prod","changes":["health_gate.after: removed staging","approvals.required: 2 → 1"]}`
			if !strings.Contains(string(raw), want) {
				t.Errorf("--json facts %s, want %s", raw, want)
			}
			if !strings.Contains(err.Error(), "  - approvals.required: 2 → 1") {
				t.Errorf("refusal does not list the message's loosenings:\n%v", err)
			}
		})
	}
}

// A loosening the control plane sent without a summary is named from its
// fields.
func TestPolicyLoosening_Summary(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		l    policyLoosening
		want string
	}{
		{policyLoosening{Control: "approvals", Field: "required", From: "2", To: "1", Summary: "approvals.required: 2 → 1 (sent)"}, "approvals.required: 2 → 1 (sent)"},
		{policyLoosening{Control: "approvals", Field: "required", From: "2", To: "1"}, "approvals.required: 2 → 1"},
		{policyLoosening{Control: "health_gate", Field: "after", From: "staging"}, "health_gate.after: removed staging"},
		{policyLoosening{Control: "protection", Field: "/admin.modes", To: "password"}, "protection./admin.modes: added password"},
		{policyLoosening{Control: "approval_hook"}, "approval_hook: loosened"},
	} {
		if got := tc.l.summary(); got != tc.want {
			t.Errorf("summary(%+v) = %q, want %q", tc.l, got, tc.want)
		}
	}
}
