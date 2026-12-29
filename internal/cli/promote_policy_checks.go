package cli

// The env's promotion checks — delivery_policy.required_gates and
// delivery_policy.approval_hook — enforced where the env's ledger lives.
//
// WHO ENFORCES. An env with a control plane is judged BY THE CONTROL PLANE, at
// promote, in the promotion's transaction: every client and every token
// reaches that one write, so a check there cannot be skipped by using another
// client or omitting a flag. forge does nothing for such an env here. An env
// with NO control plane keeps its ledger on this machine (or in the offline
// bindings forge writes), so forge's own promote is the one write, and the
// checks run here, before it — the same place, in the only sense that
// matters.
//
// WHAT IS RECORDED. Each check that ran leaves a gate on the promotion, under
// the reserved names release.RequiredGatesGateName and
// release.ApprovalHookGateName: what was required or asked, what it answered,
// and how the check decided. A caller-supplied gate of either name is
// refused while the policy declares the check, because it would forge the
// check's own verdict.
//
// WHEN. Before the deploy's approval, so a refusal writes nothing, except
// where the deploy makes a verdict itself after the approval: a signing flux
// env's flux_verify, made where the bundle is published (promotionCheckInput.
// DeployGates). There every other required gate is still judged before the
// approval, and required_gates and the approval hook are judged once that
// verdict exists, still before the record, with it among the gates the hook
// is sent (pendingPolicyJudgement).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/release"
)

// promotionCheckInput is the promotion the checks judge.
type promotionCheckInput struct {
	Project, Env, Version, FromEnv, Commit, Promoter, Note string
	// Gates are the gates the promotion carries (--gate).
	Gates []release.Gate
	// Targets is the requested component scope; nil moves the whole env.
	Targets []string
	// Ask is false for a run that writes nothing (--plan, --plan-only): the
	// hook is not asked, because asking can open an approval request.
	Ask bool
	// Dir is where an argv hook runs: the project root.
	Dir string
	// OverrideVulnGate is --override-vuln-gate's reason: promote past the
	// env's vuln_gate and provenance_sbom refusals, recorded
	// (vuln_gate_promote.go).
	OverrideVulnGate string
	// DeployGates name the gates this deploy records ITSELF after the
	// approval and before the record: a signing flux env's flux_verify
	// (fluxDeployGates). required_gates judges them, and the approval hook
	// is asked, only once they exist (promotionPolicy.Pending).
	DeployGates []string
	// MigrationGates are the gate names this env's own migration_steps
	// record (deploy_migrations.go). They are filed AFTER the promotion is
	// written, so one of them missing from required_gates is explained,
	// not just named.
	MigrationGates []string
	// OverrideFreeze is --override-freeze's reason: promote through the
	// env's deploy freeze, a person only (deploy_controls.go).
	OverrideFreeze string
	// OverrideHealthGate is --override-health-gate's reason, which also
	// admits a promotion the health gate's soak refuses.
	OverrideHealthGate string
	// Actor is --actor: an automation identity, which never overrides a
	// freeze.
	Actor string
	// getenv reads the environment the person check reads; nil is
	// os.Getenv.
	getenv func(string) string
}

// approvalAsker asks one hook and returns its answer. An error is a hook that
// timed out, failed or answered something unreadable.
type approvalAsker func(ctx context.Context, hook release.ShapeApprovalHook, req release.ApprovalRequest, dir string) (release.ApprovalDecision, error)

// askApprovalHook is the production asker: argv or url.
var askApprovalHook approvalAsker = func(ctx context.Context, hook release.ShapeApprovalHook, req release.ApprovalRequest, dir string) (release.ApprovalDecision, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return release.ApprovalDecision{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(hook.TimeoutSeconds)*time.Second)
	defer cancel()
	if len(hook.Argv) > 0 {
		return askArgvHook(ctx, hook, body, dir)
	}
	return askURLHook(ctx, hook, body)
}

// askArgvHook runs the command with no shell, the request on stdin. Exit 0
// with no output approves; exit 0 with output is read as a decision; any
// other exit denies, with its stderr as the reason.
func askArgvHook(ctx context.Context, hook release.ShapeApprovalHook, body []byte, dir string) (release.ApprovalDecision, error) {
	cmd := exec.CommandContext(ctx, hook.Argv[0], hook.Argv[1:]...) //nolint:gosec // the env's own declared command, run with no shell
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(body)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return release.ApprovalDecision{}, fmt.Errorf("%s did not answer within %ds", hook.Argv[0], hook.TimeoutSeconds)
	}
	var exit *exec.ExitError
	switch {
	case errors.As(runErr, &exit):
		return release.ApprovalDecision{Decision: release.ApprovalDeny, Reason: lastLine(stderr.String(), fmt.Sprintf("%s exited %d", hook.Argv[0], exit.ExitCode()))}, nil
	case runErr != nil:
		return release.ApprovalDecision{}, fmt.Errorf("running %s: %w", hook.Argv[0], runErr)
	case strings.TrimSpace(stdout.String()) == "":
		return release.ApprovalDecision{Decision: release.ApprovalApprove}, nil
	}
	return release.ParseApprovalDecision(stdout.Bytes())
}

// askURLHook POSTs the request. A 2xx answer is read as a decision; anything
// else is an error, which an enforcing check reads as deny.
func askURLHook(ctx context.Context, hook release.ShapeApprovalHook, body []byte) (release.ApprovalDecision, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hook.URL, bytes.NewReader(body))
	if err != nil {
		return release.ApprovalDecision{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "forge-approval-hook/1")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return release.ApprovalDecision{}, fmt.Errorf("the hook did not answer within %ds", hook.TimeoutSeconds)
		}
		return release.ApprovalDecision{}, fmt.Errorf("asking the hook: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return release.ApprovalDecision{}, fmt.Errorf("reading the hook's answer: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return release.ApprovalDecision{}, fmt.Errorf("the hook answered HTTP %d", resp.StatusCode)
	}
	return release.ParseApprovalDecision(answer)
}

func lastLine(s, fallback string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
		return l
	}
	return fallback
}

// promotionPolicy is what the env's promotion checks decided before the
// approval: the gates they record, the plan's eval section, and the judgement
// still waiting for the deploy's own gates.
type promotionPolicy struct {
	FreezeCheck func([]release.Promotion, []release.DeployFreeze, *release.Promotion) error
	Gates       []release.Gate
	Evals       []promotePlanEval
	// Pending is required_gates and the approval hook, deferred until the
	// gates the deploy records itself (promotionCheckInput.DeployGates)
	// exist; nil when nothing waits.
	Pending *pendingPolicyJudgement
}

// checkPromotionPolicy renders the env's delivery policy and, for an env
// whose ledger is not a control plane, judges the promotion against it; for a
// ledger-only env (a control plane that converges nothing forge applies), it
// judges vuln_gate and provenance_sbom from the control plane's findings. It
// returns the gates the checks record on the promotion.
//
// It also returns the env's declared eval suites as the plan shows them
// (planEvalGates): display-first, each blocking only where the env opts in.
// An env whose control plane judges its promotions is not rendered here, so
// its plan carries no eval section.
func checkPromotionPolicy(ctx context.Context, out io.Writer, projectDir string, ledger envLedger, in promotionCheckInput) (promotionPolicy, error) {
	if ledger.Hosted && strings.TrimSpace(in.OverrideFreeze) != "" {
		// The control plane judges a hosted env's freezes; an override
		// travels to it (appendGuard.FreezeOverrideReason) only once it
		// advertises the capability. It refuses a machine credential's
		// override itself; forge refuses the other signs of automation
		// first, as for an env it judges.
		judges, err := controlPlaneJudgesFreezes(ctx, in.Env, ledger)
		if err != nil {
			return promotionPolicy{}, err
		}
		if !judges {
			return promotionPolicy{}, freezesOnControlPlane(in.Env, ledgerLocation(ledger), "--override-freeze")
		}
		if err := personOnlyRefusal("--override-freeze", in.Actor, in.getenv); err != nil {
			return promotionPolicy{}, err
		}
	}
	if ledger.Hosted && !ledger.ledgerOnly() {
		// The control plane judges it, in the promotion's transaction.
		return promotionPolicy{}, nil
	}
	entities, err := RenderKCL(ctx, projectDir, in.Env)
	if err != nil || entities == nil {
		// The deploy renders the env again and reports its own error; a
		// policy that cannot be read here is one the plan cannot show either.
		return promotionPolicy{}, nil //nolint:nilerr // the plan reports a render failure on its own terms
	}
	return judgeRenderedPromotionPolicy(ctx, out, projectDir, ledger, entities, in)
}

// judgeRenderedPromotionPolicy is checkPromotionPolicy over the env's render.
func judgeRenderedPromotionPolicy(ctx context.Context, out io.Writer, projectDir string, ledger envLedger, entities *KCLEntities, in promotionCheckInput) (promotionPolicy, error) {
	evals := planEvalGates(entities.Evals, entities.DeliveryPolicy, in.Gates)
	if ledger.Hosted {
		// A ledger-only env (forge applies, the control plane converges
		// nothing): vuln_gate and provenance_sbom from the control plane's
		// findings (vuln_gate_promote.go's header). Its required gates and
		// approval hook stay the control plane's, as for every hosted env.
		gates, err := checkPromotionVulnGates(ctx, out, projectDir, ledger, entities.DeliveryPolicy, in)
		return promotionPolicy{Gates: gates, Evals: evals}, err
	}
	// The freeze and the soak first, the control plane's order: a frozen
	// promotion is refused before anything is verified or anyone asked
	// (deploy_controls.go).
	ev, _ := ledger.Bindings.(deliveryControlEvidence)
	controls, err := judgeDeliveryControls(ctx, out, entities.DeliveryPolicy, ev, in, time.Now())
	if err != nil {
		return promotionPolicy{}, err
	}
	finalFreeze, err := promotionFreezeCheck(ctx, out, entities.DeliveryPolicy, ev, in, time.Now)
	if err != nil {
		return promotionPolicy{}, err
	}
	// The image signatures next, then the vulnerability checks: a release
	// they refuse is refused before the approval hook asks anyone about it,
	// and the hook sees their verdicts among the gates it is sent.
	evidence := controls
	signing, err := checkPromotionSignatures(ctx, out, ledger, entities, in)
	if err != nil {
		return promotionPolicy{}, err
	}
	if signing != nil {
		evidence = append(evidence, *signing)
	}
	vulnGates, err := checkPromotionVulnGates(ctx, out, projectDir, ledger, entities.DeliveryPolicy, in)
	if err != nil {
		return promotionPolicy{}, err
	}
	evidence = append(evidence, vulnGates...)
	// The license gate next, on the same terms: refused before anyone is
	// asked (license_gate_promote.go).
	licenseGates, err := checkPromotionLicenseGate(ctx, out, ledger, entities.DeliveryPolicy, in)
	if err != nil {
		return promotionPolicy{}, err
	}
	evidence = append(evidence, licenseGates...)
	withEvidence := in
	withEvidence.Gates = append(append([]release.Gate{}, in.Gates...), evidence...)
	for _, st := range entities.MigrationSteps {
		withEvidence.MigrationGates = append(withEvidence.MigrationGates, st.gateName())
	}
	if len(in.DeployGates) > 0 {
		pending, err := deferPromotionPolicy(ctx, entities.DeliveryPolicy, withEvidence)
		return promotionPolicy{Gates: evidence, Evals: evals, Pending: pending, FreezeCheck: finalFreeze}, err
	}
	gates, err := judgePromotionPolicy(ctx, out, entities.DeliveryPolicy, withEvidence, askApprovalHook)
	if err != nil {
		return promotionPolicy{}, err
	}
	return promotionPolicy{Gates: append(evidence, gates...), Evals: evals, FreezeCheck: finalFreeze}, nil
}

// pendingPolicyJudgement is the env's required_gates and approval hook,
// waiting for the gates the deploy records itself (in.DeployGates).
type pendingPolicyJudgement struct {
	pol *release.ShapeDeliveryPolicy
	in  promotionCheckInput
}

// deferPromotionPolicy is the half of the env's promotion checks that can be
// judged before the deploy's own gates exist: every required gate but those,
// now, so a missing one refuses before anything is approved or written. The
// approval hook is not asked yet: it is sent the deploy's own verdicts too.
// The rest is returned to judge once they exist; nil when the policy declares
// neither check.
func deferPromotionPolicy(ctx context.Context, pol *release.ShapeDeliveryPolicy, in promotionCheckInput) (*pendingPolicyJudgement, error) {
	if pol == nil || (pol.RequiredGates == nil && pol.ApprovalHook == nil) {
		return nil, nil
	}
	early := *pol
	if r := pol.RequiredGates; r != nil {
		rest := *r
		rest.Names = slices.DeleteFunc(slices.Clone(r.Names), func(n string) bool { return slices.Contains(in.DeployGates, n) })
		early.RequiredGates = &rest
	}
	now := in
	now.Ask = false
	// Discarded: its audit note is printed once, by the full judgement.
	if _, err := judgePromotionPolicy(ctx, io.Discard, &early, now, askApprovalHook); err != nil {
		return nil, err
	}
	return &pendingPolicyJudgement{pol: pol, in: in}, nil
}

// judge is the deferred judgement over deployGates, the gates the deploy
// recorded itself: every required gate, then the hook, asked with them
// among the gates it is sent. It returns the gates the checks record.
func (p *pendingPolicyJudgement) judge(ctx context.Context, out io.Writer, deployGates []release.Gate) ([]release.Gate, error) {
	if p == nil {
		return nil, nil
	}
	in := p.in
	in.Gates = append(append([]release.Gate{}, in.Gates...), deployGates...)
	in.DeployGates = nil
	return judgePromotionPolicy(ctx, out, p.pol, in, askApprovalHook)
}

// promotePlanEval is one declared eval suite on the promotion plan
// (decision 9: offline eval gates are displayed first and block per env only
// on opt-in).
type promotePlanEval struct {
	Suite string `json:"suite"`
	Gate  string `json:"gate"`
	// Mode is how the gate weighs on this promotion: "display" (the env
	// does not name it in delivery_policy.required_gates: shown, never
	// blocks), "audit" (required, recorded, admits) or "enforce" (required:
	// a missing or failing verdict refuses the promotion).
	Mode string `json:"mode"`
	// Status is the verdict this promotion carries for the gate (--gate):
	// passed, failed or error, or "missing" when it carries none.
	Status  string `json:"status"`
	Summary string `json:"summary,omitempty"`
}

// The eval gate modes on the plan.
const (
	evalGateDisplay = "display"
	evalGateMissing = "missing"
)

// planEvalGates is the plan's eval section: every declared suite, how the
// env weighs its gate, and the verdict the promotion carries for it.
func planEvalGates(suites []EvalSuiteEntity, pol *release.ShapeDeliveryPolicy, gates []release.Gate) []promotePlanEval {
	if len(suites) == 0 {
		return nil
	}
	required := map[string]string{}
	if pol != nil && pol.RequiredGates != nil && pol.RequiredGates.Mode != release.DeliveryOff {
		for _, n := range pol.RequiredGates.Names {
			required[n] = string(pol.RequiredGates.Mode)
		}
	}
	out := make([]promotePlanEval, 0, len(suites))
	for _, s := range suites {
		gate := s.Gate
		if gate == "" {
			gate = evalGatePrefix + s.Name
		}
		e := promotePlanEval{Suite: s.Name, Gate: gate, Mode: evalGateDisplay, Status: evalGateMissing}
		if m, ok := required[gate]; ok {
			e.Mode = m
		}
		for _, g := range gates {
			if g.Name == gate {
				e.Status, e.Summary = string(g.Status), g.Summary
				break
			}
		}
		out = append(out, e)
	}
	return out
}

// renderPlanEvals prints the plan's eval lines.
func renderPlanEvals(out io.Writer, evals []promotePlanEval) {
	for _, e := range evals {
		weight := "display only (not in delivery_policy.required_gates)"
		if e.Mode != evalGateDisplay {
			weight = "required, " + e.Mode
		}
		status := e.Status
		if e.Summary != "" {
			status += ": " + e.Summary
		} else if e.Status == evalGateMissing {
			status = "no verdict (pass --gate <" + Name() + " evals check --json output>)"
		}
		fmt.Fprintf(out, "  evals     %s %s — %s\n", e.Gate, weight, status)
	}
}

// judgePromotionPolicy is the checks themselves: required gates first (they
// cost nothing and refuse without asking anyone), then the hook.
func judgePromotionPolicy(ctx context.Context, out io.Writer, pol *release.ShapeDeliveryPolicy, in promotionCheckInput, ask approvalAsker) ([]release.Gate, error) {
	if pol == nil {
		return nil, nil
	}
	required, hook := pol.RequiredGates, pol.ApprovalHook
	if required != nil && (required.Mode == release.DeliveryOff || len(required.Names) == 0) {
		required = nil
	}
	if hook != nil && hook.Mode == release.DeliveryOff {
		hook = nil
	}
	if required == nil && hook == nil {
		return nil, nil
	}
	for _, g := range in.Gates {
		if g.Name == release.RequiredGatesGateName || g.Name == release.ApprovalHookGateName {
			return nil, exitCodeError{code: exitWrong, msg: fmt.Sprintf(
				"--gate %s: %q is the name env %s's delivery policy records its own verdict under; name your check something else",
				g.Name, g.Name, in.Env)}
		}
	}

	var recorded []release.Gate
	if required != nil {
		v := release.JudgeRequiredGates(required.Names, in.Gates)
		gate := release.Gate{
			Name: release.RequiredGatesGateName, Status: release.GateStatusPassed, Summary: v.Summary(),
			Details: map[string]any{"mode": string(required.Mode), "required": required.Names, "outcome": "passed"},
		}
		if !v.OK() {
			if required.Mode == release.DeliveryEnforce {
				return nil, &promoteRefusedError{Reason: v.Reason(), Detail: fmt.Sprintf(
					"%s's delivery_policy.required_gates requires %s passed on the promotion; %s%s",
					in.Env, strings.Join(required.Names, ", "), v.Summary(), ownMigrationGateHint(in, v.Missing))}
			}
			gate.Status, gate.Summary = release.GateStatusFailed, "AUDIT (would refuse): "+v.Summary()
			gate.Details["outcome"] = "audit"
			fmt.Fprintf(out, "[deploy] Note: %s's required_gates would refuse this promotion (%s); mode audit records it and admits\n", in.Env, v.Summary())
		}
		recorded = append(recorded, gate)
	}

	if hook != nil && in.Ask {
		gate, err := judgeApprovalHook(ctx, out, *hook, in, recorded, ask)
		if err != nil {
			return nil, err
		}
		recorded = append(recorded, gate)
	}
	return recorded, nil
}

// ownMigrationGateHint explains a required gate that is missing because the
// env's own migration step is what records it. That gate is filed after the
// promotion is written (the step runs in the apply, before any workload), so
// it can never be on the promotion its own required_gates judges. A failed
// step already refuses the deploy before any workload moves; what
// required_gates can demand is the gate the PREVIOUS env's step recorded for
// this release, carried with --gate.
func ownMigrationGateHint(in promotionCheckInput, missing []string) string {
	for _, name := range missing {
		if !slices.Contains(in.MigrationGates, name) {
			continue
		}
		from := in.FromEnv
		if from == "" {
			from = "<previous env>"
		}
		return fmt.Sprintf(".\n  %q is the gate %s's own migration step records, after this promotion is written, so it cannot satisfy this env's required_gates: "+
			"a failing step already refuses the deploy before any workload moves. Require the step's verdict from the env this release came from instead, carried onto the promotion:\n"+
			"    %s gate list %s --json | jq '[.gates[] | select(.name == %q)] | last' > %s.json\n"+
			"    %s env deploy %s %s --gate %s.json\n"+
			"  or drop %q from %s's required_gates (skill db/own-migration-tool)",
			name, in.Env, Name(), from, name, name, Name(), in.Env, emptyAs(in.Version, "<version>"), name, name, in.Env)
	}
	return ""
}

// judgeApprovalHook asks the hook and decides. In enforce, anything but
// approve refuses — a hook that failed is a deny (fail closed).
func judgeApprovalHook(ctx context.Context, out io.Writer, hook release.ShapeApprovalHook, in promotionCheckInput, prior []release.Gate, ask approvalAsker) (release.Gate, error) {
	req := release.ApprovalRequest{
		Schema: release.ApprovalRequestSchema, Project: in.Project, Env: in.Env, Release: in.Version,
		FromEnv: in.FromEnv, Commit: in.Commit, Promoter: in.Promoter, Note: in.Note,
		Gates: append(append([]release.Gate{}, in.Gates...), prior...),
	}
	asked := hook.URL
	if len(hook.Argv) > 0 {
		asked = strings.Join(hook.Argv, " ")
	}
	decision, err := ask(ctx, hook, req, in.Dir)
	outcome := "answered"
	if err != nil {
		decision = release.ApprovalDecision{Decision: release.ApprovalDeny, Reason: err.Error()}
		outcome = "failed"
	}
	gate := release.Gate{
		Name: release.ApprovalHookGateName, URL: decision.URL,
		Summary: decision.Decision + summarySuffix(decision.Reason),
		Details: map[string]any{"mode": string(hook.Mode), "hook": asked, "decision": decision.Decision, "outcome": outcome},
	}
	switch decision.Decision {
	case release.ApprovalApprove:
		gate.Status = release.GateStatusPassed
		return gate, nil
	case release.ApprovalPending:
		gate.Status = release.GateStatusError
	default:
		gate.Status = release.GateStatusFailed
	}
	if hook.Mode == release.DeliveryAudit {
		gate.Summary = "AUDIT (would refuse): " + gate.Summary
		gate.Details["outcome"] = "audit"
		fmt.Fprintf(out, "[deploy] Note: %s's approval hook answered %s; mode audit records it and admits\n", in.Env, gate.Summary)
		return gate, nil
	}
	reason, detail := release.RefusalApprovalDenied, fmt.Sprintf("%s's approval hook (%s) denied %s%s", in.Env, asked, in.Version, summarySuffix(decision.Reason))
	if outcome == "failed" {
		detail = fmt.Sprintf("%s's approval hook (%s) could not be asked, which denies (fail closed): %s", in.Env, asked, decision.Reason)
	}
	if decision.Decision == release.ApprovalPending {
		reason = release.RefusalApprovalPending
		detail = fmt.Sprintf("%s's approval hook (%s) has not decided on %s yet%s", in.Env, asked, in.Version, summarySuffix(decision.Reason))
		if decision.URL != "" {
			detail += "; approve it at " + decision.URL
		}
	}
	return gate, &promoteRefusedError{Reason: reason, Detail: detail}
}

func summarySuffix(reason string) string {
	if reason == "" {
		return ""
	}
	return ": " + reason
}
