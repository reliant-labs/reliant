package cli

// The exit-code table every hosted deploy verb shares.
//
// It extends the convention `forge release verify` and `forge env status`
// already follow, where the distinction that matters is not pass/fail but
// WHETHER WE LOOKED: 1 means "looked, and it is wrong", and 2 means "could
// not determine". That difference is what lets CI tell a bad release from a
// broken control plane, and collapsing the two into a generic failure is the
// thing this table exists to prevent.
//
// CI branches on these codes directly, which is why they are named here
// rather than written as literals at each `exitCodeError{code: …}`. A verb
// that invented its own numbering would silently change the meaning of a
// pipeline's `if [ $? -eq 3 ]`, and a reader of that pipeline has no way to
// discover the drift.
//
// 3–8 are the codes the hosted primitives add. Each names ONE outcome a
// pipeline reacts to differently:
//
//   - 3 (conflict) means someone else moved the environment. The pipeline
//     must stop and page a human: retrying would stomp whatever landed.
//   - 4 (refused) means the write was declined, not lost — a rollout is in
//     flight, or the environment is pinned. A pipeline may wait and retry.
//   - 5 (plan unconfirmed) means nobody approved the plan. Nothing was
//     written; the pipeline must add --yes (or approve interactively).
//   - 6 (superseded) means a newer promotion replaced the one being waited
//     on. The wait's subject is gone, so neither retry nor failure is right
//     — the pipeline's release was overtaken.
//   - 7 (queued) means the deploy was ACCEPTED and RECORDED and is waiting on
//     a HUMAN — today, billing for what it runs. Nothing failed and nothing
//     is to be retried: the control plane applies it on its own the moment
//     the hold clears. The pipeline (or agent) hands the printed action URL
//     to a person and stops; `--wait` blocks until it is live instead.
//   - 8 (timed out) means the rollout was still progressing when the budget
//     ran out. Retrying the WAIT is correct; re-promoting is not.
//
// 6, 7 and 8 are deliberately NOT 1. A timeout, an overtaken wait and a queued
// deploy are all "we never saw this finish", and reporting any of them as "the
// release is bad" would fail builds for releases that were fine.
//
// WHY 5 MOVED, AND WHY THAT IS THE RIGHT TRADE. 5 meant "the wait's budget
// expired" until O-13 gave `forge env deploy` a confirmation gate, which
// needed a code of its own for the one outcome a pipeline must never
// misread: nothing was deployed because nobody approved it. The two
// candidates were a NEW code for the gate, or a new code for the timeout.
//
// The gate took 5 because it is the one that must be impossible to confuse
// with success. A pipeline that upgrades without adding --yes now exits 5,
// and the worst available reading of 5 is "a wait timed out" — which also
// means "not deployed", so a stale handler still fails the job rather than
// passing it. Had the gate taken 8 instead, an old handler's `[ $? -eq 5 ]`
// → "retry the wait" branch would retry a deploy that had never been
// approved. Pre-1.0, so the renumber is a clean break rather than an alias:
// `forge env deploy --help`'s table is the contract, and
// internal/cli/exitcodes.go is the only place either number is written.
// Known consumer: reliant's internal/toolexec/daemonruntime/cmd_forge_deploy.go
// carries forge's exit code as DATA and branches on no specific value.
import "github.com/reliant-labs/forge/pkg/release"

const (
	// exitOK is success, or an idempotent no-op. A re-run of a promote
	// that already landed exits 0: reaching the requested end state is
	// what was asked for.
	exitOK = 0

	// exitWrong: we looked, and it is wrong — degraded, drifted, a check
	// failed, or the input was invalid. Raised by wait, verify and record.
	exitWrong = 1

	// exitUndetermined: we could not look. The control plane was
	// unreachable, auth was refused, or the thing is unobservable. Never
	// folded into success or failure: "we cannot see it" is not
	// permission. Also a deploy or a wait that left a stopped app behind
	// (deploy_stopped.go): the release does not run there, and did not fail.
	exitUndetermined = 2

	// exitConflict: the environment's current promotion is not the one the
	// caller expected (a compare-and-set mismatch). Promote only.
	exitConflict = 3

	// exitRefused: the write was declined — a rollout is in flight and
	// --supersede was not given, or the environment is pinned. Promote
	// only.
	exitRefused = 4

	// exitPlanUnconfirmed: the deploy plan was computed and printed, and
	// nobody approved it — no TTY to prompt on and no --yes. NOTHING was
	// promoted. Deploy only (O-13, §13 F-18).
	//
	// It is not exitRefused (4), which means a write was attempted and
	// declined by the server. Here forge declined to attempt one, which a
	// pipeline fixes by adding a flag rather than by waiting and retrying.
	exitPlanUnconfirmed = 5

	// exitSuperseded: the environment was promoted past the promotion
	// being waited on. Wait only.
	exitSuperseded = 6

	// exitQueued: the deploy was accepted and recorded, and the control
	// plane is HOLDING it on a human action (billing). It proceeds on its
	// own when the hold clears — nothing is to be re-run. Deploy, wait and
	// status. Not exitRefused (4): nothing was declined. Not exitTimedOut
	// (8): nothing is moving, and no amount of waiting by a pipeline will
	// move it — a person has to act.
	exitQueued = 7

	// exitTimedOut: the budget expired while the rollout was still
	// progressing. Wait, and a deploy whose hosted bundle the platform had
	// not yet reported applied (deploy_applying.go). (Was 5 before O-13 —
	// see the header.)
	exitTimedOut = 8

	// exitNeedsHuman: nothing more happens until a PERSON acts, and re-running
	// changes nothing until they have.
	//
	// `forge env deploy` of an `applier = "flux"` env: the release needs
	// permissions its Flux's apply identities were not granted, and the
	// caller's credential cannot grant them (flux_delivery_grants.go).
	// NOTHING was recorded, pushed or pointed; a cluster admin re-runs the
	// bootstrap, then the deploy is re-run. Not exitRefused (4): waiting and
	// retrying cannot help. Not exitWrong (1): the release is not bad.
	//
	// `forge project upgrade`: it applied every mechanical fix it
	// knows and the project still needs a person — a lint error, a playbook
	// whose old shape remains, a codemod that listed what it could not
	// decide. Nothing failed: the tree is as far along as automation can take
	// it, and the report (--json: needs_human) names each item and its fix.
	// A pin bot opens its PR as a draft on 9 and as a merge candidate on 0;
	// it never retries a 9, because re-running changes nothing.
	//
	// `forge cloud token create|list|revoke`: the control plane refuses
	// token administration to a CLI login (reason person_session_required);
	// a person does it in the web app (cloud_token.go, tokenAdminRefusal).
	//
	// `forge app delete` (and --cancel) with no terminal: the control plane
	// wants the app's step-up and has emailed its one-time code to the
	// caller. Nothing was scheduled or cancelled; the person who reads the
	// email re-runs with --code (app_lifecycle.go, appStepUpPending).
	exitNeedsHuman = 9
)

// The domain reasons a control plane sends on a refused promote, under
// cloud.ReasonHeader. The Connect code for all three is FailedPrecondition —
// the CATEGORY — and the reason is what says which refusal happened.
const (
	// reasonPromotionConflict: the environment's current promotion is not
	// the one the caller's compare-and-set expected.
	reasonPromotionConflict = "promotion_conflict"
	// reasonRolloutInFlight: the current promotion has not finished
	// rolling out, and --supersede was not given.
	reasonRolloutInFlight = "rollout_in_flight"
	// reasonEnvironmentPinned: the environment's reconcile policy is
	// pinned, which refuses every change.
	reasonEnvironmentPinned = "environment_pinned"
	// reasonSourceMoved: `promote --from` named a source promotion that is
	// no longer the source environment's current one. A conflict — someone
	// else moved the source — so it shares exitConflict.
	reasonSourceMoved = "source_moved"

	// reasonPlanStale (O-13, F-19): the server recomputed the deploy plan
	// under the environment's row lock and it no longer matches the digest
	// the approval named. Live moved between plan and approve — someone
	// else promoted, a new bundle was applied, drift appeared.
	//
	// It shares exitConflict with promotion_conflict DELIBERATELY. To the
	// operator, "someone promoted under me" and "the world changed under
	// me" are one situation with one response: re-plan, look at what
	// changed, decide again. A separate code would ask every pipeline to
	// re-derive a distinction it does not act on.
	reasonPlanStale = "plan_stale"
	// reasonPlanUnacknowledged (O-13): the recomputed plan holds a
	// stop-class finding — a stateful deletion, a load balancer losing its
	// address — that the request did not name in acknowledgedFindings.
	//
	// exitRefused, not exitConflict: nothing moved and nothing was lost.
	// The write was declined pending a decision, and re-running it with the
	// finding acknowledged is the legitimate next step. A blanket --yes
	// does not satisfy it, which is the whole point.
	reasonPlanUnacknowledged = "plan_unacknowledged"
	// reasonBundleMissing (F-4): the bundle's blob is no longer in the
	// registry, so an apply would be applying bytes it cannot prove it has.
	//
	// exitWrong: we looked, and the thing named is not there. Not
	// undetermined — the registry answered — and not a retryable refusal,
	// since nothing about waiting makes a deleted blob reappear. The remedy
	// is to re-build and re-record.
	reasonBundleMissing = "bundle_missing"

	// The promotion health gate's refusals (the env's
	// delivery_policy.health_gate): an env it follows has not proved the
	// release good. They split the way `forge obs check`'s exit codes do.
	//
	// reasonHealthGateRegressed: the release's verdict there is FAIL.
	// exitWrong, like obs check's 1: we looked and the release is bad.
	// Waiting changes nothing; the fix goes forward in a new release.
	reasonHealthGateRegressed = "health_gate_regressed"
	// reasonHealthGateUnproven: INCONCLUSIVE, or the release never ran there.
	// exitRefused: declined, nothing lost; the release must run there and be
	// judged (or the promote overridden, recorded) before it is admitted.
	reasonHealthGateUnproven = "health_gate_unproven"
	// reasonHealthGatePending: it runs there, and its verdict is not in yet.
	// exitRefused: the one health-gate refusal waiting fixes.
	reasonHealthGatePending = "health_gate_pending"
	// reasonBelowRollbackFloor: the target fails one of the env's active
	// rollback floors — cut before an order floor's release, or missing a
	// declaration a declared floor requires. exitWrong: we looked, and this
	// release must not run here. Waiting fixes nothing and nobody moved
	// anything (so neither 3 nor 4); the remedy is to roll forward, or to
	// lower or lift the floor on purpose. A forge that predates the reason
	// maps it to 1 through the default branch, so old and new CLIs agree.
	reasonBelowRollbackFloor = "below_rollback_floor"
	// reasonDeployFrozen: the promotion falls inside one of the env's
	// deploy freezes (a declared window or an ad-hoc freeze) and no
	// override applies. exitRefused: nothing is wrong with the release;
	// waiting for the freeze to clear (refusal.eligible_at) fixes it.
	reasonDeployFrozen = release.RefusalDeployFrozen
	// reasonPromotionSoakPending: the release runs in an env this one
	// follows and has not been live there for the health gate's min_soak
	// yet. exitRefused: waiting until refusal.eligible_at fixes it.
	reasonPromotionSoakPending = release.RefusalPromotionSoakPending

	// The env's promotion checks (delivery_policy.required_gates and
	// .approval_hook), refused by the env's ledger: the control plane, or
	// forge for an env without one.
	//
	// reasonRequiredGateFailed: a required gate is on the promotion, not
	// passed. exitWrong: we looked, and the release failed a check.
	reasonRequiredGateFailed = release.RefusalRequiredGateFailed
	// reasonRequiredGateMissing: a required gate is not on the promotion.
	// exitRefused: nothing is wrong with the release yet; run the check and
	// pass its result with --gate.
	reasonRequiredGateMissing = release.RefusalRequiredGateMissing
	// reasonApprovalDenied: the approval hook denied (or could not be asked,
	// which denies). exitRefused: declined, nothing lost.
	reasonApprovalDenied = release.RefusalApprovalDenied
	// reasonApprovalPending: the approval hook has not decided. exitRefused:
	// the one of these that waiting (and a retry) fixes.
	reasonApprovalPending = release.RefusalApprovalPending

	// The image signature check (delivery_policy.signing with a customer
	// key or keyless Sigstore), judged by forge for an env with no control
	// plane (image_signing.go), and by a control plane that advertises
	// release.CapabilityEnforcesImageSigning.
	//
	// reasonSignatureMissing: an image the release ships carries no
	// signature. exitRefused, as sbom_missing: nothing is wrong with the
	// bytes yet; sign them (a re-cut where signing can run) and retry.
	reasonSignatureMissing = release.RefusalSignatureMissing
	// reasonSignatureInvalid: an image's signatures do not verify under the
	// env's key or identity. exitWrong: we looked, and the image is not
	// the one the env trusts.
	reasonSignatureInvalid = release.RefusalSignatureInvalid
	// reasonProvenanceMissing: an image's signature verifies, but no SLSA
	// provenance attestation does. exitRefused, as signature_missing:
	// re-cut where signing (and attesting) can run.
	reasonProvenanceMissing = release.RefusalProvenanceMissing
	// reasonProvenanceInvalid: an image's verified provenance names another
	// release, project, commit or builder. exitWrong: we looked, and the
	// image is not what this release says it ships.
	reasonProvenanceInvalid = release.RefusalProvenanceInvalid
	// reasonSignatureUnverified: the env's control plane has no verdict on
	// an image's signature yet, or could not reach the registry to reach
	// one. exitRefused: the one signing refusal waiting (and a retry)
	// fixes.
	reasonSignatureUnverified = release.RefusalSignatureUnverified
	// reasonSloBudgetExhausted / reasonSloBurning: the env's
	// delivery_policy.error_budget refused, a selected SLO's budget being
	// spent or burning fast. exitRefused: nothing is wrong with the
	// release, and the answer is a rollback, a declared fix (--slo-fix),
	// an override (--override-error-budget) or the budget recovering.
	reasonSloBudgetExhausted = release.RefusalSloBudgetExhausted
	reasonSloBurning         = release.RefusalSloBurning
	// reasonSloThin: a selected SLO is too quiet to judge under on_thin =
	// "fail". exitRefused: more traffic (or a fix, override or rollback)
	// admits it.
	reasonSloThin = release.RefusalSloThin
	// reasonSloStatusStale: the control plane holds no fresh budget for a
	// selected SLO, so an enforcing error budget fails closed. exitRefused:
	// the one error-budget refusal waiting (for its recorder) fixes.
	reasonSloStatusStale = release.RefusalSloStatusStale
)

// exitCodeForRefusal maps a refusal REASON to its exit code — the one table
// every verb reads, so a pipeline's `if [ $? -eq 3 ]` means the same thing
// whichever verb produced it.
//
// Conflict and refused are separated because a pipeline reacts to them
// oppositely. A conflict (3) means someone else moved the environment, so
// retrying would stomp whatever landed and the run must stop. A refusal (4)
// means the write was declined but nothing was lost — a rollout is in
// flight, or the env is pinned — so waiting and retrying is legitimate.
// Collapsing both into one code would force every pipeline to re-derive the
// difference from message text, which is the thing §3.A exists to stop.
//
// An unrecognised reason is exitWrong, NOT exitUndetermined: the server
// refused, which means it looked. A reason forge does not know about is a
// forge gap, not an unobservable environment, and reporting it as 2 would
// tell CI to retry a write that will be refused identically.
func exitCodeForRefusal(reason string) int {
	switch reason {
	case reasonPromotionConflict, reasonSourceMoved, reasonPlanStale:
		return exitConflict
	case reasonRolloutInFlight, reasonEnvironmentPinned, reasonPlanUnacknowledged,
		reasonHealthGateUnproven, reasonHealthGatePending,
		reasonRequiredGateMissing, reasonApprovalDenied, reasonApprovalPending,
		reasonVulnGateBlocked, reasonVulnGateUnscanned, reasonSBOMMissing, reasonSignatureMissing,
		reasonLicenseGateBlocked, reasonLicenseGateUnscanned, reasonProvenanceMissing, reasonSignatureUnverified,
		reasonDeployFrozen, reasonPromotionSoakPending, reasonSloBudgetExhausted, reasonSloBurning,
		reasonSloThin, reasonSloStatusStale:
		return exitRefused
	case reasonBundleMissing, reasonHealthGateRegressed, reasonBelowRollbackFloor, reasonRequiredGateFailed, reasonSignatureInvalid, reasonProvenanceInvalid:
		return exitWrong
	default:
		return exitWrong
	}
}
