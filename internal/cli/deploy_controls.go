package cli

// DEPLOY FREEZES AND PROMOTION SOAK for an env forge promotes itself: its
// delivery_policy.freeze windows, its ad-hoc freezes (`forge env freeze`), and
// its health_gate's min_soak and require = "ran" (pkg/release
// delivery_controls.go, deploy_freeze.go, promotion_soak.go hold the model).
//
// WHO ENFORCES. As for required_gates (promote_policy_checks.go): an env with
// a control plane is judged by the control plane, at promote, with its own
// clock, once it advertises release.CapabilityEnforcesDeployFreeze /
// CapabilityEnforcesPromotionSoak; forge refuses to declare an enforcing one
// there until it does (release.BundleReader.CheckDeliveryControls). An env
// with NO control plane keeps its ledger on this machine, so forge judges it
// here, before the write, on this machine's clock: a guard rail for the
// people who deploy from it, not a boundary — whoever controls the clock, the
// ledger directory or the KCL controls the freeze, as with required_gates.
//
// THE ORDER is the control plane's: the freeze first (after the no-op: a
// redeploy of what the env runs is never frozen), then the soak, then the
// promotion checks — so a frozen promotion asks no approval hook.
//
// WHAT IS RECORDED. A freeze in force leaves a release.DeployFreezeGateName
// gate on the promotion it admitted (a rollback, an override, or audit), and
// a judged soak a release.PromotionSoakGateName gate, whatever it decided.

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/ledgerfile"
	"github.com/reliant-labs/forge/pkg/release"
)

// releaseHealthGateName is the gate `forge obs check --gate-json` writes and
// `forge gate record` files: a release-health verdict on a promotion.
const releaseHealthGateName = "release-health"

// freezeStore is an env ledger that holds ad-hoc deploy freezes, type-asserted
// off envLedger.Bindings the way floorStore is. The machine ledger keeps them
// itself; the hosted store reaches a control plane's, once it advertises
// release.CapabilityEnforcesDeployFreeze (deploy_controls_hosted.go;
// freezesOnControlPlane before then).
type freezeStore interface {
	// DeployFreezes are env's ad-hoc freezes, oldest first: those still
	// standing (in force, or yet to start), or every one with all.
	DeployFreezes(ctx context.Context, env string, all bool) ([]release.DeployFreeze, error)
	SetDeployFreeze(ctx context.Context, f release.DeployFreeze) (release.DeployFreeze, error)
	LiftDeployFreezes(ctx context.Context, env string, req freezeLiftRequest) ([]release.DeployFreeze, error)
}

// freezeLiftRequest is `forge env freeze lift`: the freezes named, or every
// standing one.
type freezeLiftRequest struct {
	IDs    []string
	All    bool
	Reason string
	By     release.Actor
}

// releaseStintReader reads the periods a release ran in an env: the
// evidence a health gate's soak is judged from.
type releaseStintReader interface {
	ReleaseStints(env, version string) ([]release.Stint, error)
}

// deliveryControlEvidence is what the freeze and the soak are judged from: the
// env's current promotion (the no-op), its ad-hoc freezes, and where each
// release ran. The machine ledger is all three.
type deliveryControlEvidence interface {
	Current(ctx context.Context, env string) (release.Promotion, bool, error)
	freezeStore
	releaseStintReader
}

var _ deliveryControlEvidence = machineBindingStore{}

// ─── the machine ledger ─────────────────────────────────────────────────────

// DeployFreezes reads the machine ledger's freeze log.
func (s machineBindingStore) DeployFreezes(_ context.Context, env string, all bool) ([]release.DeployFreeze, error) {
	fs, err := s.store.Freezes(env)
	if err != nil || all {
		return fs, err
	}
	return release.StandingDeployFreezes(fs, time.Now()), nil
}

// SetDeployFreeze records a freeze in the machine ledger.
func (s machineBindingStore) SetDeployFreeze(_ context.Context, f release.DeployFreeze) (release.DeployFreeze, error) {
	change, err := s.store.ChangeFreezes(f.Env, func([]release.DeployFreeze) (ledgerfile.FreezeChange, error) {
		return ledgerfile.FreezeChange{Freezes: []release.DeployFreeze{f}}, nil
	})
	if err != nil {
		return release.DeployFreeze{}, err
	}
	return change.Freezes[0], nil
}

// LiftDeployFreezes lifts standing freezes in the machine ledger, under its
// lock: by id (each must still be standing), or every standing one.
func (s machineBindingStore) LiftDeployFreezes(_ context.Context, env string, req freezeLiftRequest) ([]release.DeployFreeze, error) {
	var lifted []release.DeployFreeze
	_, err := s.store.ChangeFreezes(env, func(all []release.DeployFreeze) (ledgerfile.FreezeChange, error) {
		lift, err := selectFreezesToLift(env, all, req, time.Now())
		if err != nil {
			return ledgerfile.FreezeChange{}, err
		}
		var change ledgerfile.FreezeChange
		for _, f := range lift {
			l := release.DeployFreezeLift{Reason: strings.TrimSpace(req.Reason), By: req.By}
			change.Lifts = append(change.Lifts, ledgerfile.FreezeLift{FreezeID: f.ID, DeployFreezeLift: l})
			f.Lift = &l
			lifted = append(lifted, f)
		}
		return change, nil
	})
	return lifted, err
}

// selectFreezesToLift picks the freezes a lift names, refusing an id that is
// not a standing freeze of env.
func selectFreezesToLift(env string, all []release.DeployFreeze, req freezeLiftRequest, now time.Time) ([]release.DeployFreeze, error) {
	standing := release.StandingDeployFreezes(all, now)
	if req.All {
		if len(standing) == 0 {
			return nil, exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s has no standing freeze to lift (%s env freeze show %s)", env, Name(), env)}
		}
		return standing, nil
	}
	var out []release.DeployFreeze
	for _, id := range req.IDs {
		i := slices.IndexFunc(standing, func(f release.DeployFreeze) bool { return f.ID == id })
		if i < 0 {
			return nil, exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s has no standing freeze %q (%s env freeze show %s --all lists every one)", env, id, Name(), env)}
		}
		if !slices.ContainsFunc(out, func(f release.DeployFreeze) bool { return f.ID == id }) {
			out = append(out, standing[i])
		}
	}
	return out, nil
}

// ReleaseStints are the periods version ran in env on this machine's ledger,
// oldest first. A run of consecutive promotions of version is one stint. It
// starts when the first succeeded apply of one of them finished (a promotion
// with no apply record — written by a forge that recorded none — stands in
// with its promoted_at; one whose applies all failed shipped nothing) and
// ends when another release successfully applies (or its legacy promotion
// has no apply records). Failed and unfinished replacements do not interrupt
// a running stint. A release-health FAIL gate
// recorded on any of its promotions marks it Failed.
func (s machineBindingStore) ReleaseStints(env, version string) ([]release.Stint, error) {
	history, err := s.store.Promotions(env)
	if err != nil {
		return nil, err
	}
	applies, err := s.store.Applies(env)
	if err != nil {
		return nil, err
	}
	// A binding that never shipped cannot replace the running release or
	// split two promotions of it into separate stints.
	history = slices.DeleteFunc(history, func(p release.Promotion) bool {
		_, live := promotionLiveAt(p, applies)
		return p.Release != version && !live
	})
	var out []release.Stint
	for i := 0; i < len(history); i++ {
		if history[i].Release != version {
			continue
		}
		j := i
		for j+1 < len(history) && history[j+1].Release == version {
			j++
		}
		var st release.Stint
		shipped := false
		for _, p := range history[i : j+1] {
			if at, ok := promotionLiveAt(p, applies); ok && (!shipped || at.Before(st.Start)) {
				st.Start, shipped = at, true
			}
			recorded, err := s.store.Gates(env, p.ID)
			if err != nil {
				return nil, err
			}
			for _, g := range append(p.AllGates(), recorded...) {
				if g.Name == releaseHealthGateName && g.Status == release.GateStatusFailed {
					st.Failed = true
				}
			}
		}
		if j+1 < len(history) {
			st.End, _ = promotionLiveAt(history[j+1], applies)
		}
		if shipped || st.Failed {
			out = append(out, st)
		}
		i = j
	}
	return out, nil
}

// promotionLiveAt is when an apply of p shipped it: the earliest succeeded
// apply's finish; p's promoted_at when the ledger records no apply for it;
// false when every apply recorded for it failed or has not finished.
func promotionLiveAt(p release.Promotion, applies []ledgerfile.ApplyRecord) (time.Time, bool) {
	var live time.Time
	recorded := false
	for _, a := range applies {
		if a.Apply.PromotionID != p.ID {
			continue
		}
		recorded = true
		if a.Outcome != nil && a.Outcome.Status == release.ApplySucceeded && (live.IsZero() || a.Outcome.FinishedAt.Before(live)) {
			live = a.Outcome.FinishedAt
		}
	}
	switch {
	case !live.IsZero():
		return live, true
	case !recorded:
		return p.PromotedAt, !p.PromotedAt.IsZero()
	}
	return time.Time{}, false
}

// ─── a ledger that is a control plane ───────────────────────────────────────

// freezesOnControlPlane is the refusal for an ad-hoc freeze verb, or a freeze
// override, on an env whose ledger is a control plane that does not advertise
// release.CapabilityEnforcesDeployFreeze (or a ledger that cannot ask one, an
// offline copy): such a control plane would discard what forge sent and
// enforce nothing. location is the ledger's (the control plane's endpoint);
// naming the capability says what to upgrade.
func freezesOnControlPlane(env, location, what string) error {
	where := "a control plane"
	if location != "" {
		where = "a control plane (" + location + ")"
	}
	return exitCodeError{code: exitWrong, msg: fmt.Sprintf(
		"%s: %s's ledger is %s that does not hold or judge deploy freezes: "+
			"that needs a control plane that advertises %q (ad-hoc freezes and overrides judged in the promotion's transaction). "+
			"Meanwhile declare a window in the env's delivery_policy.freeze (KCL), or pin the env",
		what, env, where, release.CapabilityEnforcesDeployFreeze)}
}

// freezeStoreFor resolves env's ledger and its freeze seam: the machine
// ledger, or a control plane that advertises it holds freezes.
func freezeStoreFor(ctx context.Context, env, what string) (freezeStore, envLedger, error) {
	ledger, err := ledgerFor(ctx, projectDirForKCL(), env)
	if err != nil {
		return nil, envLedger{}, undeterminedf("choose the ledger of %s: %v", env, err)
	}
	store, err := freezeStoreOf(ctx, env, ledger, what)
	return store, ledger, err
}

// freezeStoreOf is ledger's freeze seam, or the refusal saying why it has
// none.
func freezeStoreOf(ctx context.Context, env string, ledger envLedger, what string) (freezeStore, error) {
	store, ok := ledger.Bindings.(freezeStore)
	switch {
	case ok && !ledger.Hosted:
		return store, nil
	case ledger.Hosted:
		judges, err := controlPlaneJudgesFreezes(ctx, env, ledger)
		if err != nil {
			return nil, err
		}
		if !judges || !ok {
			return nil, freezesOnControlPlane(env, ledgerLocation(ledger), what)
		}
		return store, nil
	}
	return nil, exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s: the ledger at %s holds no deploy freezes", what, ledgerLocation(ledger))}
}

// ─── who may override ───────────────────────────────────────────────────────

// personOnlyRefusal refuses an act only a person may take — overriding a
// freeze, or lifting one — when this invocation is automation, by the signs
// forge reads elsewhere: --actor naming an automation, a CI job (CI, or a
// GitHub, GitLab or Buildkite run identity), or a machine token in the
// environment. Exit 9: nothing happens until a person acts.
func personOnlyRefusal(what, actor string, getenv func(string) string) error {
	if getenv == nil {
		getenv = os.Getenv
	}
	var why string
	switch {
	case strings.TrimSpace(actor) != "":
		why = fmt.Sprintf("--actor %q names an automation", actor)
	case getenv("CI") != "" || getenv("GITHUB_ACTIONS") != "" || runFromEnvironment(getenv) != (release.Run{}):
		why = "this runs in a CI job"
	case getenv(cloud.DefaultTokenEnv) != "":
		why = "a machine token is set (" + cloud.DefaultTokenEnv + ")"
	default:
		return nil
	}
	return exitCodeError{code: exitNeedsHuman, msg: fmt.Sprintf(
		"%s is a person's act, recorded with their reason, and %s: a pipeline or agent never overrides a deploy freeze. A person runs it from their own shell, or the freeze is waited out",
		what, why)}
}

// ─── the judgement ──────────────────────────────────────────────────────────

// judgeDeliveryControls judges a promotion into an env forge promotes itself
// against its freeze and its health gate's soak, at now, and returns the
// gates it records on the promotion. ev may be nil (a ledger that holds none
// of the evidence): then no ad-hoc freeze, no no-op and no rollback is seen,
// and a soak is unproven.
func judgeDeliveryControls(ctx context.Context, out io.Writer, pol *release.ShapeDeliveryPolicy, ev deliveryControlEvidence, in promotionCheckInput, now time.Time) ([]release.Gate, error) {
	for _, g := range in.Gates {
		if g.Name == release.DeployFreezeGateName || g.Name == release.PromotionSoakGateName {
			return nil, exitCodeError{code: exitWrong, msg: fmt.Sprintf(
				"--gate %s: %q is the name env %s's ledger records its own verdict under; name your check something else", g.Name, g.Name, in.Env)}
		}
	}
	if strings.TrimSpace(in.OverrideFreeze) != "" {
		if err := personOnlyRefusal("--override-freeze", in.Actor, in.getenv); err != nil {
			return nil, err
		}
	}
	var recorded []release.Gate
	freeze, err := judgeFreeze(ctx, out, pol, ev, in, now)
	if err != nil {
		return nil, err
	}
	if freeze != nil {
		recorded = append(recorded, *freeze)
	}
	soak, err := judgeSoak(out, pol, ev, in, now)
	if err != nil {
		return nil, err
	}
	if soak != nil {
		recorded = append(recorded, *soak)
	}
	return recorded, nil
}

// judgeFreeze judges the env's freeze: the declared windows and the ad-hoc
// freezes, under the declared rules (an env that declares none takes the
// defaults: enforce, rollbacks allowed, a person's reason overrides).
func judgeFreeze(ctx context.Context, out io.Writer, pol *release.ShapeDeliveryPolicy, ev deliveryControlEvidence, in promotionCheckInput, now time.Time) (*release.Gate, error) {
	rules := release.ShapeFreeze{Mode: release.DeliveryEnforce, AllowRollback: true, Override: release.FreezeOverrideReason}
	var declared *release.ShapeFreeze
	if pol != nil && pol.Freeze != nil {
		declared = pol.Freeze
		rules = *declared
	}
	var adhoc []release.DeployFreeze
	if ev != nil {
		all, err := ev.DeployFreezes(ctx, in.Env, true)
		if err != nil {
			return nil, undeterminedf("read %s's deploy freezes: %v", in.Env, err)
		}
		adhoc = release.StandingDeployFreezes(all, now)
	}
	unused := func() {
		if strings.TrimSpace(in.OverrideFreeze) != "" {
			fmt.Fprintf(out, "[deploy] Note: %s is not frozen now; --override-freeze overrides nothing\n", in.Env)
		}
	}
	if rules.Mode == release.DeliveryOff {
		if len(adhoc) > 0 {
			fmt.Fprintf(out, "[deploy] Note: %s's delivery_policy.freeze is off, so its %d ad-hoc freeze(s) refuse nothing\n", in.Env, len(adhoc))
		}
		unused()
		return nil, nil
	}
	periods := release.FreezesInForce(declared, adhoc, now)
	if len(periods) == 0 {
		unused()
		return nil, nil
	}
	if ev != nil {
		// A redeploy of what the env runs is a no-op, never frozen: CI
		// retries and a re-apply must not fail inside a window.
		if cur, bound, err := ev.Current(ctx, in.Env); err == nil && bound {
			existing, _ := release.Decide([]release.Promotion{cur}, release.Promotion{Release: in.Version, Targets: release.NormalizeTargets(in.Targets)})
			if existing != nil {
				return nil, nil
			}
		}
	}
	clears := release.FreezeClearsAt(declared, adhoc, now)
	what := describeFreezes(periods)
	gate := release.Gate{
		Name: release.DeployFreezeGateName, Status: release.GateStatusPassed,
		Details: map[string]any{"mode": string(rules.Mode), "freezes": periods, "clears_at": clears.UTC().Format(time.RFC3339)},
	}
	if rules.AllowRollback && ev != nil {
		stints, err := ev.ReleaseStints(in.Env, in.Version)
		if err != nil {
			return nil, undeterminedf("read where %s ran in %s: %v", in.Version, in.Env, err)
		}
		if len(stints) > 0 && !slices.ContainsFunc(stints, func(s release.Stint) bool { return s.Failed }) {
			gate.Summary, gate.Details["outcome"] = "rollback admitted during "+what, "rollback"
			fmt.Fprintf(out, "[deploy] Note: %s is frozen by %s; %s ran here before and allow_rollback admits it\n", in.Env, what, in.Version)
			return &gate, nil
		}
	}
	if rules.Mode == release.DeliveryAudit {
		gate.Status, gate.Summary, gate.Details["outcome"] = release.GateStatusFailed, "AUDIT (would refuse): frozen by "+what, "audit"
		fmt.Fprintf(out, "[deploy] Note: %s is frozen by %s; mode audit records it and admits\n", in.Env, what)
		return &gate, nil
	}
	refusal := &promoteRefusedError{
		Reason: reasonDeployFrozen, EligibleAt: clears, Freezes: periods,
		Detail: fmt.Sprintf("%s is frozen until %s by %s", in.Env, formatFreezeTime(clears), what),
	}
	reason := strings.TrimSpace(in.OverrideFreeze)
	switch {
	case reason == "":
		return nil, refusal
	case rules.Override == release.FreezeOverrideNone:
		refusal.Detail += "; its delivery_policy.freeze admits no override (override = \"none\"): lift the freeze or wait it out"
		return nil, refusal
	case rules.Override == release.FreezeOverrideApproval:
		refusal.Detail += "; its delivery_policy.freeze is overridden only with the env's approvals quorum, which only a control plane collects"
		return nil, refusal
	}
	gate.Summary = "frozen by " + what + "; overridden: " + reason
	gate.Details["outcome"], gate.Details["override_reason"], gate.Details["overridden_by"] = "overridden", reason, in.Promoter
	fmt.Fprintf(out, "[deploy] %s is frozen by %s; overridden (recorded on the promotion): %s\n", in.Env, what, reason)
	return &gate, nil
}

// lockedFreezeEvidence uses the append's locked history and freezes. Stints
// are read before taking that lock, avoiding a recursive ledger lock.
type lockedFreezeEvidence struct {
	deliveryControlEvidence
	history []release.Promotion
	freezes []release.DeployFreeze
	stints  []release.Stint
}

func (e lockedFreezeEvidence) Current(context.Context, string) (release.Promotion, bool, error) {
	if len(e.history) == 0 {
		return release.Promotion{}, false, nil
	}
	return e.history[len(e.history)-1], true, nil
}

func (e lockedFreezeEvidence) DeployFreezes(context.Context, string, bool) ([]release.DeployFreeze, error) {
	return e.freezes, nil
}

func (e lockedFreezeEvidence) ReleaseStints(string, string) ([]release.Stint, error) {
	return e.stints, nil
}

// promotionFreezeCheck rechecks the clock and ad-hoc freezes at the write,
// replacing (not appending to) the earlier freeze verdict.
func promotionFreezeCheck(ctx context.Context, out io.Writer, pol *release.ShapeDeliveryPolicy, ev deliveryControlEvidence, in promotionCheckInput, now func() time.Time) (func([]release.Promotion, []release.DeployFreeze, *release.Promotion) error, error) {
	var stints []release.Stint
	if ev != nil {
		var err error
		stints, err = ev.ReleaseStints(in.Env, in.Version)
		if err != nil {
			return nil, err
		}
	}
	return func(history []release.Promotion, freezes []release.DeployFreeze, p *release.Promotion) error {
		evidence := lockedFreezeEvidence{history: history, freezes: freezes, stints: stints}
		gate, err := judgeFreeze(ctx, out, pol, evidence, in, now())
		if err != nil {
			return err
		}
		p.Gates = slices.DeleteFunc(p.Gates, func(g release.Gate) bool { return g.Name == release.DeployFreezeGateName })
		if gate != nil {
			p.Gates = append(p.Gates, *gate)
		}
		return nil
	}, nil
}

// describeFreezes names the freezes in force: each window, each ad-hoc
// freeze by id, with its reason.
func describeFreezes(ps []release.FreezePeriod) string {
	parts := make([]string, 0, len(ps))
	for _, p := range ps {
		name := "window " + p.Window
		if p.FreezeID != "" {
			name = "ad-hoc freeze " + p.FreezeID
		}
		parts = append(parts, fmt.Sprintf("%s (%q)", name, p.Reason))
	}
	return strings.Join(parts, " and ")
}

// formatFreezeTime is an instant in its own zone and in UTC.
func formatFreezeTime(t time.Time) string {
	if t.Location() == time.UTC {
		return t.Format("Mon 2006-01-02 15:04Z")
	}
	return t.Format("Mon 2006-01-02 15:04 MST") + " (" + t.UTC().Format("15:04Z") + ")"
}

// judgeSoak judges the health gate's min_soak and require = "ran" in each env
// of After, from where the release ran on this machine's ledger. A gate that
// declares neither is not judged here: its PASS verdict is a control plane's
// to judge. require = "traffic" is refused here: this ledger holds nothing
// that shows a release passed on real requests.
func judgeSoak(out io.Writer, pol *release.ShapeDeliveryPolicy, ev deliveryControlEvidence, in promotionCheckInput, now time.Time) (*release.Gate, error) {
	if pol == nil || pol.HealthGate == nil {
		return nil, nil
	}
	g := *pol.HealthGate
	if g.Mode == release.DeliveryOff || (g.MinSoak == "" && !g.RequiresRan() && !g.RequiresTraffic()) || len(g.After) == 0 {
		return nil, nil
	}
	verdicts := make([]release.SoakVerdict, 0, len(g.After))
	for _, env := range g.After {
		var stints []release.Stint
		if ev != nil {
			var err error
			if stints, err = ev.ReleaseStints(env, in.Version); err != nil {
				return nil, undeterminedf("read where %s ran in %s: %v", in.Version, env, err)
			}
		}
		verdicts = append(verdicts, g.JudgeSoak(env, stints, now))
	}
	details := map[string]any{"mode": string(g.Mode), "after": g.After, "require": emptyAs(g.Require, release.HealthGateRequireHealthy)}
	if g.MinSoak != "" {
		details["min_soak"] = g.MinSoak
	}
	envs := make([]map[string]any, 0, len(verdicts))
	for _, v := range verdicts {
		e := map[string]any{"env": v.Env, "outcome": v.Outcome, "live": v.Longest.Round(time.Second).String()}
		if !v.EligibleAt.IsZero() {
			e["eligible_at"] = v.EligibleAt.UTC().Format(time.RFC3339)
		}
		envs = append(envs, e)
	}
	details["envs"] = envs
	gate := release.Gate{Name: release.PromotionSoakGateName, Status: release.GateStatusPassed, Details: details}
	refusal := soakRefusal(g, in, verdicts)
	if g.RequiresTraffic() && (refusal == nil || refusal.Reason != reasonHealthGateRegressed) {
		refusal = &promoteRefusedError{Reason: reasonHealthGateUnproven, Detail: fmt.Sprintf(
			"%s's delivery_policy.health_gate asks that %s passed on real requests in %s, and nothing on this machine's ledger shows that: a control plane judges it",
			in.Env, in.Version, strings.Join(g.After, ", "))}
	}
	switch {
	case refusal == nil:
		gate.Summary, details["outcome"] = soakSummary(g, verdicts), "passed"
		return &gate, nil
	case strings.TrimSpace(in.OverrideHealthGate) != "":
		gate.Summary = "overridden: " + strings.TrimSpace(in.OverrideHealthGate)
		details["outcome"], details["override_reason"], details["refusal"] = "overridden", strings.TrimSpace(in.OverrideHealthGate), refusal.Reason
		fmt.Fprintf(out, "[deploy] Note: %s; --override-health-gate admits it (recorded)\n", refusal.Detail)
		return &gate, nil
	case g.Mode == release.DeliveryAudit:
		gate.Status, gate.Summary = release.GateStatusFailed, "AUDIT (would refuse): "+refusal.Detail
		details["outcome"], details["refusal"] = "audit", refusal.Reason
		fmt.Fprintf(out, "[deploy] Note: %s; mode audit records it and admits\n", refusal.Detail)
		return &gate, nil
	}
	return nil, refusal
}

// soakRefusal is the refusal the verdicts add up to, nil when every env of
// After passed: a FAIL anywhere first (health_gate_regressed, exit 1), then a
// release that did not run or soak somewhere (health_gate_unproven, exit 4),
// then one still soaking (promotion_soak_pending, exit 4, eligible at the
// latest env's end of soak).
func soakRefusal(g release.ShapeHealthGate, in promotionCheckInput, verdicts []release.SoakVerdict) *promoteRefusedError {
	var failed, unproven, pending []string
	var eligible time.Time
	for _, v := range verdicts {
		switch v.Outcome {
		case release.SoakFailed:
			failed = append(failed, v.Env)
		case release.SoakNotRan:
			unproven = append(unproven, fmt.Sprintf("%s never ran it on this machine's ledger", v.Env))
		case release.SoakCutShort:
			unproven = append(unproven, fmt.Sprintf("%s ran it for %s at most, and replaced it before min_soak %s", v.Env, v.Longest.Round(time.Second), g.MinSoak))
		case release.SoakPending:
			pending = append(pending, fmt.Sprintf("%s has run it for %s of %s", v.Env, v.Longest.Round(time.Second), g.MinSoak))
			if v.EligibleAt.After(eligible) {
				eligible = v.EligibleAt
			}
		}
	}
	switch {
	case len(failed) > 0:
		return &promoteRefusedError{Reason: reasonHealthGateRegressed, Detail: fmt.Sprintf(
			"%s was judged FAIL in %s, which %s's delivery_policy.health_gate follows", in.Version, strings.Join(failed, ", "), in.Env)}
	case len(unproven) > 0:
		return &promoteRefusedError{Reason: reasonHealthGateUnproven, Detail: fmt.Sprintf(
			"%s's delivery_policy.health_gate asks %s: %s", in.Env, soakAsk(g), strings.Join(unproven, "; "))}
	case len(pending) > 0:
		return &promoteRefusedError{Reason: reasonPromotionSoakPending, EligibleAt: eligible, Detail: fmt.Sprintf(
			"%s's delivery_policy.health_gate asks %s: %s; eligible at %s", in.Env, soakAsk(g), strings.Join(pending, "; "), formatFreezeTime(eligible.UTC()))}
	}
	return nil
}

// soakAsk is what the gate asks, in words.
func soakAsk(g release.ShapeHealthGate) string {
	ask := "that the release ran in " + strings.Join(g.After, ", ")
	if g.MinSoak != "" {
		ask += " for at least " + g.MinSoak
	}
	return ask
}

// soakSummary is the passed gate's summary.
func soakSummary(g release.ShapeHealthGate, verdicts []release.SoakVerdict) string {
	parts := make([]string, 0, len(verdicts))
	for _, v := range verdicts {
		parts = append(parts, fmt.Sprintf("%s ran it %s", v.Env, v.Longest.Round(time.Second)))
	}
	s := strings.Join(parts, ", ")
	if g.MinSoak != "" {
		s += " (min_soak " + g.MinSoak + ")"
	}
	return s
}

// freezeReasonRefusal refuses, before anything is built, a freeze reason the
// ledger would: given but blank, over release.MaxFloorReasonBytes, or not
// UTF-8. command and flag name it in the message.
func freezeReasonRefusal(command, flag, reason string, given bool) error {
	if given && strings.TrimSpace(reason) == "" {
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s: %s needs the reason: it is recorded with who gave it", command, flag)}
	}
	if n := len(strings.TrimSpace(reason)); n > release.MaxFloorReasonBytes {
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s: %s is %d bytes, over the %d-byte limit a freeze's reason has; shorten it", command, flag, n, release.MaxFloorReasonBytes)}
	}
	if !utf8.ValidString(reason) {
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s: %s is not valid UTF-8", command, flag)}
	}
	return nil
}
