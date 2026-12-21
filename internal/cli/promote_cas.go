package cli

// Anti-stomp: every promote is a compare-and-set against the promotion the
// plan READ (control-plane docs/design/hosted-deploy-primitives.md §3.1).
//
// THE STOMP THIS CLOSES. A row lock orders two writers; it does not stop a
// writer acting on a stale read. CI job A plans "prod is on v5, moving to
// v6", waits for an approval, a human hotfixes prod to v5.1 in the meantime,
// and job A then writes v6 straight over the hotfix. With a compare-and-set
// the write asserts "prod is still on the promotion I planned from", and the
// hotfix turns job A red (exit 3) instead of being overwritten.
//
// A PROMOTION ID, NOT A VERSION. v1 → v2 → v1 makes "current is v1"
// ambiguous; an id names exactly one entry.
//
// THE NO-OP COMES FIRST. A retry of a promote that already landed carries the
// PREVIOUS id as its expectation — it was planned before its own write. If
// the CAS ran first, every retried success would read as a conflict. So the
// order is the server's (C3): reaching the requested end state is a no-op
// whatever the expectation says, and only a real move is compared.

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/pkg/release"
)

// expectUnboundLiteral is the --expect-current value that means
// --expect-unbound. It lets a CI variable captured as "no promotion yet"
// round-trip through ONE flag. Promotion ids are UUIDs (hosted) or
// timestamp-hex (file), so the word cannot collide with one.
const expectUnboundLiteral = "unbound"

// appendGuard is the compare-and-set a promote write asserts, plus the one
// override the in-flight refusal admits.
//
// The zero value asserts nothing — the shape every non-promote caller (a
// fixture seeding a ledger, a conversion) passes. a release deploy never
// sends the zero value: it always expects SOMETHING, because the plan always
// read something.
type appendGuard struct {
	// ExpectedCurrentID: the env's current promotion must be this one.
	ExpectedCurrentID string
	// ExpectUnbound: the env must have no promotion at all. Exclusive with
	// ExpectedCurrentID (the wire is a oneof).
	ExpectUnbound bool
	// SupersedeInFlight: promote even though the current promotion has not
	// finished rolling out. Recorded by the server on the new row; a file
	// ledger has no rollout to supersede and ignores it.
	SupersedeInFlight bool
	// ResolveVersionFromSource: send NO version, and let the control plane
	// resolve the release from the promotion's FromPromotionID under the
	// target environment's lock (§3.4).
	//
	// WHY THIS IS ON THE GUARD and not read off the promotion. The
	// promotion's Release carries the plan's PREVIEW of that release, and
	// release.Promotion.Validate requires it to be non-empty — a
	// promotion with no release is not a valid ledger entry, and blanking
	// it to signal "ask the server" would make the domain type lie about
	// what it records. So the preview stays on the promotion, where the
	// plan and the recorded entry both want it, and the instruction
	// "do not send it" travels here, beside SupersedeInFlight: this
	// struct is already the bag of directives for HOW the write is
	// performed, not only what it compares against.
	ResolveVersionFromSource bool
	// Target is the release being promoted, with its migration manifest:
	// what a backend WITHOUT a server judges the env's rollback floors
	// against (admitPromotion) and raises declared floors from. Nil skips
	// the floor check — the shape every non-promote caller passes. The
	// hosted backend never reads it: its server judges floors under the
	// env row lock.
	Target *release.Release
	// RaiseFloorReason is `forge env deploy --floor "<why>"`: also set a
	// roll-forward-only floor at the promoted release, in the same write
	// (hosted: PromoteReleaseRequest.raise_floor_reason; machine ledger:
	// the same lock hold as the append).
	RaiseFloorReason string
	// VulnGateOverrideReason is `forge env deploy --override-vuln-gate
	// "<why>"`, trimmed: the recorded reason to promote past the env's
	// vuln_gate and provenance_sbom refusals. A control plane judges those
	// in the promotion's transaction, so the hosted backend sends it
	// (PromoteReleaseRequest.vuln_gate_override_reason) and the server
	// records it with who overrode which findings. A backend without a
	// server ignores it: forge judged and recorded the override before the
	// write (vuln_gate_promote.go).
	VulnGateOverrideReason string
	// FreezeOverrideReason is `forge env deploy --override-freeze "<why>"`,
	// trimmed: a person promotes through the env's deploy freezes. The
	// hosted backend sends it (PromoteReleaseRequest.freeze_override_reason)
	// to a control plane that judges freezes, which records it with who
	// overrode. A backend without a server ignores it: FreezeCheck judged
	// and recorded the override.
	FreezeOverrideReason string
	// FreezeCheck rejudges time-sensitive admission under the machine ledger lock.
	FreezeCheck func([]release.Promotion, []release.DeployFreeze, *release.Promotion) error
	// ErrorBudgetOverrideReason is `forge env deploy --override-error-budget
	// "<why>"` and SloFixReason `--slo-fix "<why>"`, trimmed. The env's
	// delivery_policy.error_budget is judged only by a control plane (one
	// that advertises release.CapabilityEnforcesErrorBudget), in the
	// promotion's transaction, so the hosted backend sends both
	// (PromoteReleaseRequest.error_budget_override_reason and
	// .slo_fix_reason) and the server records them on the promotion's
	// release.ErrorBudgetGateName verdict. A backend without a server
	// judges no error budget and ignores them (noteErrorBudgetFlags).
	ErrorBudgetOverrideReason string
	SloFixReason              string
}

// expects reports whether the guard asserts anything about the current
// promotion.
func (g appendGuard) expects() bool { return g.ExpectUnbound || g.ExpectedCurrentID != "" }

// describe renders the expectation for a human: "promotion X" or "no
// promotion".
func (g appendGuard) describe() string {
	if g.ExpectUnbound {
		return "no promotion (unbound)"
	}
	return "promotion " + g.ExpectedCurrentID
}

// guardFor is the expectation a promote sends: the --expect-current
// override when one was given, otherwise exactly what the plan read.
//
// THERE IS NO "NO EXPECTATION" OUTCOME. The plan always reads the current
// promotion (or its absence), so every promote this CLI writes moves from what
// the plan showed. That is the whole point: anti-stomp needs no flag.
func guardFor(plan promotePlan, expectCurrent string, supersede bool) appendGuard {
	g := appendGuard{SupersedeInFlight: supersede}
	switch {
	case expectCurrent == expectUnboundLiteral:
		g.ExpectUnbound = true
	case expectCurrent != "":
		g.ExpectedCurrentID = expectCurrent
	case plan.Current.Bound:
		g.ExpectedCurrentID = plan.Current.PromotionID
	default:
		g.ExpectUnbound = true
	}
	return g
}

// admitPromotion is the write rule a backend WITHOUT a server applies: the
// idempotent no-op first (release.Decide), then the env's rollback floors
// (when the guard names the target release), then the compare-and-set
// against the history it just read — the server's order. It returns the
// existing entry for a no-op, nil for a move the guard admits, or a
// *promoteRefusedError.
//
// The hosted backend does not call this — its server applies the same rule
// inside the transaction holding the env row, and a client-side pre-check
// there would be the read-then-write race the server's lock exists to close.
func admitPromotion(history []release.Promotion, floors []release.Floor, p release.Promotion, guard appendGuard) (*release.Promotion, error) {
	existing, err := release.Decide(history, p)
	if err != nil || existing != nil {
		return existing, err
	}
	if guard.Target != nil {
		if r := release.AdmitOverFloors(floors, *guard.Target); r != nil {
			return nil, floorRefusal(p.Env, guard.Target.Version, r)
		}
	}
	if !guard.expects() {
		return nil, nil
	}
	var current *release.Promotion
	if n := len(history); n > 0 {
		current = &history[n-1]
	}
	switch {
	case guard.ExpectUnbound && current == nil:
		return nil, nil
	case !guard.ExpectUnbound && current != nil && current.ID == guard.ExpectedCurrentID:
		return nil, nil
	}
	refusal := &promoteRefusedError{
		Reason:                     reasonPromotionConflict,
		ExpectedCurrentPromotionID: guard.ExpectedCurrentID,
		ExpectedUnbound:            guard.ExpectUnbound,
	}
	if current != nil {
		cur := *current
		refusal.ActualCurrent = &cur
		refusal.Detail = fmt.Sprintf("%s is on %s (promotion %s), not on the %s this promote expected",
			p.Env, cur.Release, cur.ID, guard.describe())
	} else {
		refusal.Detail = fmt.Sprintf("%s has no promotion, not the %s this promote expected", p.Env, guard.describe())
	}
	return nil, refusal
}

// promoteRefusedError is a promote the ledger DECLINED — not a failure to
// reach it. The two are different facts to a pipeline: a refusal means the
// ledger was read and the write was judged wrong, so retrying the same
// request changes nothing (exit 3) or only time does (exit 4).
//
// One type for both backends, so the renderer, the exit code and the --json
// refusal object have one source whichever ledger refused.
type promoteRefusedError struct {
	// Reason is one of the reason* constants; it alone picks the exit code.
	Reason string
	// The expectation the write carried, echoed so a log line is
	// self-contained.
	ExpectedCurrentPromotionID string
	ExpectedUnbound            bool
	// ActualCurrent is what IS there — the promotion that landed instead.
	// Nil when the env is unbound, or the server sent no detail.
	ActualCurrent *release.Promotion
	// ActualPhase is the rollout phase that made the env in flight, as the
	// wire enum names it. Set for rollout_in_flight.
	ActualPhase string
	// Detail is one human sentence, the server's when it sent one.
	Detail string
	// CurrentPlan is the plan the server recomputed under the env row lock
	// and judged against, sent with plan_stale and plan_unacknowledged
	// (O-13). Nil for every other reason, and nil when the plan the server
	// sent could not be read.
	//
	// It is what lets a refusal print "this is what the deploy looks like
	// NOW" rather than only "your approval is out of date". The operator's
	// next decision is made against this plan, so carrying it here — rather
	// than re-planning after the refusal — is what keeps the thing they
	// look at and the thing that refused them the same plan.
	CurrentPlan *release.Plan
	// Floors are the env's active rollback floors the target fails, for
	// below_rollback_floor.
	Floors []release.Floor
	// Unacknowledged are the stop-class finding codes the recomputed plan
	// holds that the request did not name. Set for plan_unacknowledged, and
	// derived from CurrentPlan so the list and the plan cannot disagree.
	Unacknowledged []string
	// VulnScanPending: a vuln_gate_unscanned refusal whose unjudged
	// artifacts are all still being scanned on the control plane, so a
	// retry can pass (DeployPromoteRefusal.vuln_scan_pending).
	VulnScanPending bool
	// EligibleAt is when waiting fixes the refusal: the end of the freeze
	// (deploy_frozen) or of the soak (promotion_soak_pending). Zero for
	// every other reason.
	EligibleAt time.Time
	// Freezes are the freeze periods in force (deploy_frozen).
	Freezes []release.FreezePeriod
	// cause is the wire error, for errors.As/Unwrap — never for display
	// beyond what Detail already says.
	cause error
}

func (e *promoteRefusedError) Error() string {
	msg := "promote refused (" + e.Reason + ")"
	if e.Detail != "" {
		msg += ": " + e.Detail
	}
	// A control plane's refusal is its own sentence, in UTC; the time it
	// opens and what holds it are said again here from its structured
	// fields, in this machine's zone. forge's own refusals (cause nil)
	// already say both in their detail.
	if e.cause != nil && !e.EligibleAt.IsZero() {
		msg += "\n  eligible at " + formatFreezeTime(e.EligibleAt.Local())
	}
	if e.cause != nil && len(e.Freezes) > 0 {
		msg += "\n  frozen by " + describeFreezes(e.Freezes)
	}
	if hint := refusalHint(e.Reason); hint != "" {
		msg += "\n  " + hint
	}
	// F-19: a stale plan carries the FRESHLY RECOMPUTED one, and showing it
	// here is the difference between an operator knowing what changed and
	// running a second command to find out. The refusal is the moment the
	// question is asked, so it is the moment to answer it.
	//
	// Only the sections and the new digest, not the whole document: the
	// operator's next act is to compare this against what they approved,
	// and a full re-render would bury that under the parts that did not
	// change.
	if e.CurrentPlan != nil {
		msg += "\n" + summarizeRecomputedPlan(*e.CurrentPlan)
	}
	return msg
}

// summarizeRecomputedPlan renders the plan a refusal carried: its digest, so
// an approval can name it, and its findings by class.
func summarizeRecomputedPlan(p release.Plan) string {
	var b strings.Builder
	fmt.Fprintf(&b, "  the plan as it is NOW (digest %s):\n", p.Digest)
	if len(p.Findings) == 0 {
		fmt.Fprintf(&b, "    no changes found\n")
	}
	for _, f := range p.Findings {
		fmt.Fprintf(&b, "    [%s] %s %s", f.Class, f.Code, f.Subject)
		if f.Detail != "" {
			fmt.Fprintf(&b, " — %s", f.Detail)
		}
		fmt.Fprintf(&b, "\n")
	}
	if stops := p.StopCodes(); len(stops) > 0 {
		fmt.Fprintf(&b, "    DESTRUCTIVE: %s\n", strings.Join(stops, ", "))
	}
	return strings.TrimRight(b.String(), "\n")
}

// ExitCode is §3.A's table, through the one mapping every verb reads.
func (e *promoteRefusedError) ExitCode() int { return exitCodeForRefusal(e.Reason) }

func (e *promoteRefusedError) Unwrap() error { return e.cause }

// refusalHint is the next step a human or pipeline takes for each reason.
// The reason, not the message, chooses it.
func refusalHint(reason string) string {
	switch reason {
	case reasonPromotionConflict:
		return "someone else moved this environment since the plan was read. Re-plan (`--plan`) and decide; retrying would overwrite what landed."
	case reasonSourceMoved:
		return "the source environment moved after its promotion was captured. Re-capture the source promotion and re-run."
	case reasonRolloutInFlight:
		return "the current promotion is still rolling out. Wait for it (`forge env status --wait`), or pass --supersede to replace it on purpose (recorded)."
	case reasonEnvironmentPinned:
		return "the environment's reconcile policy is pinned, which refuses every change. Unpin it on the control plane first."
	case reasonPlanStale:
		return "the environment changed after the plan was computed, so the approval no longer describes this deploy. Re-plan and approve the new plan; the refusal above shows what is there now."
	case reasonPlanUnacknowledged:
		return "this deploy destroys something that cannot be recreated by re-running it. Acknowledge each finding by code (--acknowledge-destructive <code>); --yes does not cover a stop-class finding."
	case reasonBundleMissing:
		return "the bundle's blob is no longer in the registry, so there are no bytes to apply. Re-build and re-record the bundle (`forge env build <env>`)."
	case reasonBelowRollbackFloor:
		return "the env's rollback floor refuses this release (`forge env floor show <env>`). Roll forward; or, if the floor no longer applies, lower or lift it with a reason (`forge env floor lower|lift`, recorded)."
	case reasonHealthGateRegressed:
		return "this release regressed in an env this one follows (delivery_policy.health_gate). Fix forward in a new release; to override for an incident, re-run with --override-health-gate \"<why>\" (recorded)."
	case reasonHealthGateUnproven:
		return "this release is not proven good in an env this one follows (delivery_policy.health_gate). Deploy it there and let it be judged, or re-run with --override-health-gate \"<why>\" (recorded)."
	case reasonRequiredGateMissing:
		return "this env's delivery_policy.required_gates names a check the promotion does not carry. Run it, and pass its result: --gate name=<check>,status=passed (or a forge --gate-json file)."
	case reasonRequiredGateFailed:
		return "a check this env's delivery_policy.required_gates requires did not pass. Fix it and re-run the check; only a passed result admits the promotion."
	case reasonApprovalDenied:
		return "this env's delivery_policy.approval_hook did not approve the promotion (a hook that times out or fails denies). --yes does not answer for the hook."
	case reasonApprovalPending:
		return "this env's delivery_policy.approval_hook has not decided yet. Approve it in your approval system, then retry the same command."
	case reasonSignatureMissing:
		return "an image this release ships carries no signature, and this env's delivery_policy.signing is enforce. Cut a new release where signing can run (a customer key needs this machine's KMS credentials; keyless, an OIDC token: `permissions: id-token: write` in GitHub Actions, or SIGSTORE_ID_TOKEN), or set signing to \"audit\"."
	case reasonSignatureInvalid:
		return "an image's signatures do not verify under this env's delivery_policy.signing key or identity: it was signed by someone else, or replaced in its registry. Cut and sign a new release; if key_ref, oidc_issuer or oidc_subject changed on purpose, re-sign under the new one."
	case reasonProvenanceMissing:
		return "an image's signature verifies under this env's delivery_policy.signing, but no SLSA provenance attestation does: it was signed outside a forge cut, or its attestation was removed. Cut and sign a new release (the cut attests provenance beside every signature), or set signing to \"audit\"."
	case reasonProvenanceInvalid:
		return "an image's verified SLSA provenance does not describe this release (another version, project or commit, or a builder other than forge's cut): the image was built for something else. Promote the release that built it, or cut and sign a new one."
	case reasonSignatureUnverified:
		return "the control plane has not verified this release's image signatures under this env's delivery_policy.signing yet (it verifies each release off the promotion path, in about a minute), or could not reach the registry or Sigstore to. Retry the same command shortly; the refusal above says which images, and why."
	case reasonDeployFrozen:
		return "this env is in a deploy freeze (delivery_policy.freeze, or `forge env freeze show <env>`). Retry after it clears (refusal.eligible_at); a rollback to a release this env ran is admitted while allow_rollback holds; for an incident, a person re-runs with --override-freeze \"<why>\" (recorded; never a pipeline)."
	case reasonPromotionSoakPending:
		return "this release has not soaked long enough in an env this one follows (delivery_policy.health_gate.min_soak). Retry after refusal.eligible_at, or override for an incident with --override-health-gate \"<why>\" (recorded)."
	case reasonHealthGatePending:
		return "an env this one follows runs this release but its health verdict is not in yet. Wait with `forge obs check <that env> --release <version> --wait`, then retry."
	case reasonSloBudgetExhausted, reasonSloBurning, reasonSloThin:
		return "this env's delivery_policy.error_budget refuses while an SLO it selects is spent, burning or too quiet to judge (`forge obs slo check <env>`). Roll back to a release this env ran; declare a fix with --slo-fix \"<why>\" (under freeze = \"features\"); a person may override with --override-error-budget \"<why>\" (recorded); or retry once the budget recovers."
	case reasonSloStatusStale:
		return "the control plane holds no fresh error budget for an SLO this env's delivery_policy.error_budget selects (its recorder has not judged it in the last 10 minutes, or never has), so the control fails closed. Retry shortly; `forge obs slo list <env>` shows each SLO's status and when it was computed."
	default:
		return ""
	}
}

// There is no apply-refusal decoder, because there is no apply request to be
// refused. It existed so a refused BeginApply produced the same domain
// refusal a refused Promote does — the same CAS, the same plan-digest
// recompute, the same stop-class check, under the same row lock. The PROMOTE
// is now the only write that carries any of that, so hostedStore's own
// refusalFromWire is the single decoder, and the exit-code mapping and the
// --json refusal object have one source by construction rather than by two
// implementations agreeing.

// adoptCurrentPlan decodes the recomputed plan a refusal carried, and the
// stop codes it holds.
//
// A plan that will not decode — an unknown finding class, a digest that does
// not recompute — is DROPPED and the refusal still stands. The reason already
// decided the exit code; the plan only enriches the message, and turning a
// clear refusal into a decode error would hide why the write was declined
// behind a complaint about the explanation. The dropped plan is not silent
// either: the operator still sees the reason and the hint, which name
// re-planning as the next step.
func (e *promoteRefusedError) adoptCurrentPlan(w *wirePlan) {
	if w == nil {
		return
	}
	p, err := planFromWire(*w)
	if err != nil {
		return
	}
	e.CurrentPlan = &p
	if e.Reason == reasonPlanUnacknowledged {
		// Derived from the plan rather than parsed out of the message, so
		// the codes printed and the plan shown cannot disagree. Nothing
		// was acknowledged from this error's point of view: it is the
		// server's verdict on the request that was sent.
		e.Unacknowledged = p.StopCodes()
	}
}

// refusalFromWire turns a refused Promote call into the domain refusal, or
// returns nil when err is not a refusal at all.
//
// A refusal is recognised by its REASON (the x-forge-error-reason header, or
// the detail's own reason) — never by message text. A refusal carrying no
// decodable detail is still a refusal: the reason alone picks the exit code,
// and the detail only enriches the message.
func (s *hostedStore) refusalFromWire(env string, err error) *promoteRefusedError {
	out := &promoteRefusedError{Reason: hostedErrorReason(err), cause: err}
	if w, ok := promoteRefusalOf(err); ok {
		out.Reason = w.Reason
		out.ExpectedCurrentPromotionID = w.ExpectedCurrentPromotionID
		out.ExpectedUnbound = w.ExpectedUnbound
		out.ActualPhase = w.ActualPhase
		out.Detail = w.Detail
		out.VulnScanPending = w.VulnScanPending
		if w.EligibleAt != nil {
			out.EligibleAt = w.EligibleAt.UTC()
		}
		out.Freezes = freezePeriodsFromWire(w.Freezes)
		out.adoptCurrentPlan(w.CurrentPlan)
		if len(w.Floors) > 0 {
			out.Floors = floorsFromWire(env, w.Floors)
		}
		if w.ActualCurrent != nil {
			// The actual promotion is DISPLAY data on a failure path. One
			// the server sent that forge cannot validate must not turn a
			// clear refusal into a decode error, so a bad one is dropped
			// and the refusal still stands.
			if p, perr := s.promotionFromWire(env, *w.ActualCurrent); perr == nil {
				out.ActualCurrent = &p
			}
		}
	}
	if out.Reason == "" {
		return nil
	}
	if out.Detail == "" {
		// The server's own message is the next-best sentence. Display
		// only — the reason above already decided everything.
		var cerr *cloud.Error
		if errors.As(err, &cerr) {
			out.Detail = strings.TrimSpace(cerr.Message)
		}
	}
	return out
}

// guardWireFields renders the guard as PromoteReleaseRequest's tags 7–9.
//
// The oneof is honoured by construction: exactly one of the two expectation
// members is ever set. Neither set is the zero guard, which no promote sends.
func guardWireFields(guard appendGuard, req map[string]any) {
	switch {
	case guard.ExpectUnbound:
		req["expectUnbound"] = true
	case guard.ExpectedCurrentID != "":
		req["expectedCurrentPromotionId"] = guard.ExpectedCurrentID
	}
	if guard.SupersedeInFlight {
		req["supersedeInFlight"] = true
	}
}

// promoteRefusalJSON is the --json "refusal" object: what was expected, what
// IS there, and why the write was declined.
type promoteRefusalJSON struct {
	Reason                     string `json:"reason"`
	ExpectedCurrentPromotionID string `json:"expected_current_promotion_id,omitempty"`
	ExpectedUnbound            bool   `json:"expected_unbound,omitempty"`
	// ActualCurrent is the promotion that landed instead; nil when the env
	// is unbound or the control plane did not say.
	ActualCurrent *release.Promotion `json:"actual_current,omitempty"`
	// ActualPhase is the rollout phase, lowercased ("progressing"), for
	// rollout_in_flight.
	ActualPhase string `json:"actual_phase,omitempty"`
	Detail      string `json:"detail,omitempty"`
	// CurrentPlan is the plan the server recomputed and refused against
	// (plan_stale, plan_unacknowledged). Emitted so a pipeline that reads
	// --json gets the same evidence a human reading the message does.
	CurrentPlan *release.Plan `json:"current_plan,omitempty"`
	// Unacknowledged are the stop-class codes still needing acknowledgement.
	Unacknowledged []string `json:"unacknowledged,omitempty"`
	// Floors are the rollback floors the target fails
	// (below_rollback_floor).
	Floors []release.Floor `json:"floors,omitempty"`
	// EligibleAt is when waiting fixes the refusal (deploy_frozen,
	// promotion_soak_pending): retry from then.
	EligibleAt *time.Time `json:"eligible_at,omitempty"`
	// Freezes are the freezes in force (deploy_frozen): each declared
	// window's occurrence (window) or ad-hoc freeze (freeze_id).
	Freezes []release.FreezePeriod `json:"freezes,omitempty"`
}

func (e *promoteRefusedError) toJSON() *promoteRefusalJSON {
	out := &promoteRefusalJSON{
		Reason:                     e.Reason,
		ExpectedCurrentPromotionID: e.ExpectedCurrentPromotionID,
		ExpectedUnbound:            e.ExpectedUnbound,
		ActualCurrent:              e.ActualCurrent,
		Detail:                     e.Detail,
		CurrentPlan:                e.CurrentPlan,
		Unacknowledged:             e.Unacknowledged,
		Floors:                     e.Floors,
		Freezes:                    e.Freezes,
	}
	if !e.EligibleAt.IsZero() {
		at := e.EligibleAt.UTC()
		out.EligibleAt = &at
	}
	if e.ActualPhase != "" {
		out.ActualPhase = rolloutPhaseName(e.ActualPhase)
	}
	return out
}

// applyRefusal is what a refused write leaves on the plan: applied stays
// false, and the refusal says why. Returns whether err was a refusal.
func (plan *promotePlan) applyRefusal(err error) bool {
	var refused *promoteRefusedError
	if !errors.As(err, &refused) {
		return false
	}
	plan.Applied = false
	plan.Refusal = refused.toJSON()
	return true
}
