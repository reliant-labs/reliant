// Copyright (c) 2026 Reliant Labs
package runtime

import "go.temporal.io/sdk/workflow"

// parallelLoop is the parallel loop an iteration belongs to, kept in the
// workflow context so that everything the iteration runs, nested loops,
// sub-workflows and routers included, can ask about it.
//
// Deterministic: it changes only where ExecuteParallel returns, and a context
// value is no command.
type parallelLoop struct {
	// over is set when the loop has returned. Under fail_fast the iterations
	// that had not ended by then are still running.
	over bool
	// around is the parallel loop around this one, nil for the outermost.
	around *parallelLoop
}

type parallelLoopKey struct{}

// withParallelLoop makes ctx that of the iterations of a new parallel loop.
func withParallelLoop(ctx workflow.Context) (workflow.Context, *parallelLoop) {
	loop := &parallelLoop{around: parallelLoopFrom(ctx)}
	return workflow.WithValue(ctx, parallelLoopKey{}, loop), loop
}

// outsideParallelLoops makes ctx that of a background agent: one an iteration
// started is not part of it. It can outlive the loop, and reports to its parent.
func outsideParallelLoops(ctx workflow.Context) workflow.Context {
	return workflow.WithValue(ctx, parallelLoopKey{}, (*parallelLoop)(nil))
}

// parallelLoopFrom is the innermost parallel loop ctx runs in, or nil.
func parallelLoopFrom(ctx workflow.Context) *parallelLoop {
	loop, _ := ctx.Value(parallelLoopKey{}).(*parallelLoop)
	return loop
}

// isOver reports whether this loop or one around it has returned, so that
// nobody waits for what its iterations still do.
func (l *parallelLoop) isOver() bool {
	for ; l != nil; l = l.around {
		if l.over {
			return true
		}
	}
	return false
}
