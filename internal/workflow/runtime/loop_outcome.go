// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// A loop body's declared verdict, as the loop sees it: child_outcome.go's
// rule for a `workflow:` node's body, applied to each iteration of a loop's
// body (owner decision 2026-11-27, "record + opt-in", extended to loops).
//
// A loop runs its body once per iteration, so a verdict is an iteration's:
// the verdict of the last entered node of that iteration's body (a skipped
// node stamps nothing; an undeclared outcome clears any earlier verdict).
// It used to stamp nothing at all: only the
// run's own top-level nodes do, so an iteration that ended on `outcome:
// failure` left every attempt successful, and the run read `succeeded`.
//
// Now, when an iteration's body ends on a declared failure:
//
//   - by default the declaring node is recorded as a failed attempt of that
//     iteration (the tolerated-failure record, scoped to the loop and the
//     iteration), so a run that completes is judged failure_handled, naming
//     it. The loop goes on exactly as before: its while, items and outputs
//     are unchanged.
//   - with `propagate_outcome: true` on the loop node, the iteration FAILS,
//     as on an error nothing in the body handled. A sequential loop stops
//     there and the loop node fails (tolerate_failure on it tolerates it, the
//     parent's on_failure names the declaring node); a parallel loop judges
//     the iteration by its on_failure policy, and under `continue`, which
//     keeps the loop going, the failure is also recorded as a handled one.
//
// Only the body's own nodes count: a nested loop or ref'd `workflow:` node judges
// its own body, and an inline `workflow:` body declares nothing
// (child_outcome.go). A handler's graph is never judged (fail-fast).

// loopDeclaredFailureRecordChangeID gates settlement of an iteration's declared
// failure, including propagation and recording its node's failed attempt. It is
// consulted only when an iteration ends on a declared failure, so a history
// recorded before it replays without new commands or failure state.
const loopDeclaredFailureRecordChangeID = "loop-declared-failure-record"

// loopDeclaredFailureText is the error the declaring node's recorded attempt
// carries.
const loopDeclaredFailureText = "declared the loop iteration's outcome: failure"

// bodyVerdict is the verdict of the last entered node of one iteration's
// body, and that node.
type bodyVerdict struct {
	outcome, node string
}

// note replaces the previous verdict even when node declares no outcome:
// normal completion supersedes an earlier failure. Called at node entry,
// after its condition, so skipped nodes do not affect the verdict.
func (v *bodyVerdict) note(node *reliantv1.Node) {
	v.outcome, v.node = model.NodeOutcome(node), node.GetId()
}

// settleIterationOutcome is what an iteration whose body ended on v does,
// once the body has finished: the error the iteration fails with
// (propagate_outcome), or nil after recording the declaring node's failure.
// nil, with nothing recorded, for an iteration that declared no failure, and
// in a handler's graph. ctx is the iteration's (a parallel iteration's own).
func (e *InlineLoopExecutor) settleIterationOutcome(ctx workflow.Context, v bodyVerdict, iteration int, parallel bool) error {
	if v.outcome != model.OutcomeFailure || v.node == "" || e.pauseCtrl.failsFast() {
		return nil
	}
	// Legacy iterations neither propagated declared failures nor recorded
	// them. Gate the whole settlement, including the handler's failure state.
	if workflow.GetVersion(ctx, loopDeclaredFailureRecordChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return nil
	}
	scope := e.toleratedScope(v.node, iteration)
	la := model.GetLoopArgs(e.loopStep.Node)
	if !la.GetPropagateOutcome() {
		e.recordDeclaredFailure(ctx, scope)
		return nil
	}
	if parallel && parallelContinues(la) {
		// The loop goes on past the failed iteration, so the failure is a
		// handled one: put it on record, as the default does. This adds an
		// activity command even when propagation is opted in, so legacy
		// histories (gated above) keep continuing without a handled-failure
		// record, and their original run outcome. It is not where the run
		// failed, so the failure recorder is left alone.
		e.recordDeclaredFailure(ctx, scope)
		return nil
	} else {
		// The failure propagates (a sequential loop, or a parallel one under
		// fail_fast or fail_all) and takes the ordinary failure path: nothing
		// is put on record as handled. This only notes, in memory, where the
		// run failed, for a handler's failure.node_path: the declaring node,
		// not the loop around it. It adds no command.
		recordFailedNode(ctx, scope.NodePath, iteration+1)
	}
	return &ChildDeclaredFailureError{NodePath: scope.NodePath, Via: model.NodeTypeLoop}
}

// recordDeclaredFailure puts an iteration's declaring node on record as a
// failed attempt. The caller gates settlement with loopDeclaredFailureRecordChangeID.
func (e *InlineLoopExecutor) recordDeclaredFailure(ctx workflow.Context, scope toleratedScope) {
	e.logger.Info("[InlineLoop] An iteration's body declared outcome: failure; recording it",
		"loopID", e.loopID,
		"iteration", scope.LoopIteration,
		"declaringNode", scope.NodePath,
	)
	recordNodeFailure(ctx, scope, loopDeclaredFailureText)
}

// parallelContinues reports whether a parallel loop's on_failure policy keeps
// it going past a failed iteration (continue, the default).
func parallelContinues(la *reliantv1.LoopArgs) bool {
	policy := la.GetOnFailure()
	return policy == "" || policy == "continue"
}
