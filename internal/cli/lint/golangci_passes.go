package lint

// The golangci-lint lane runs passes for the build tags beside its default pass
// (golangci_build_tags.go), and the passes are independent: each is its own
// golangci-lint process over its own packages, reporting its own findings.
// They used to run one after another, so the lane cost the SUM of the passes.
//
// In forge's own repo that sum was most of a scoped lint. `forge lint --scope
// internal/cli --scope internal/cloud` runs three passes — the default one, and
// --build-tags=e2e and --build-tags=integration over ./internal/cli, a single
// ~540k-line package whose test variant each tagged pass type-checks again.
// After an edit to internal/cli (the cache misses every pass), measured on a
// 48-CPU host at load 17–45: 301–503s one after another, 130–149s at once
// (agent bug reports 09aec89d and 5bc520d1). A pass over one
// huge package is mostly the serial type-check of that package: run alone it
// averaged under 3 CPUs, and at GOMAXPROCS=5 it finished as fast as at 16.
//
// So the passes run concurrently, and they SPLIT this process's CPU share
// rather than each taking all of it. forge lint holds a heavy slot, whose
// share is this process's GOMAXPROCS (cmdutil.HoldHeavySlotInLane); each pass
// gets GOMAXPROCS = share / workers, so the lane never runs wider than the
// slot it holds. A share too small to split (a loaded host where every slot
// is held, a laptop) runs the passes one at a time, exactly as before.
//
// The findings are merged in pass order — the default pass, then the tags'
// in sorted order — so a run's output does not depend on which pass
// finished first.

import (
	"context"
	"runtime"
	"strconv"
	"sync"
)

// minGolangciPassProcs is the fewest CPUs a pass is given when the share is
// split. Below it, a pass over many packages (the default pass) loses more
// to its own narrowing than the overlap gains, so the passes run in turn.
const minGolangciPassProcs = 4

// golangciShare is the CPU share the lane's passes divide: this process's
// GOMAXPROCS, which a held heavy slot has set to the slot's share. A var so
// a test can fix it.
var golangciShare = func() int { return runtime.GOMAXPROCS(0) }

// golangciPassWorkers is how many of n passes run at once on share CPUs, and
// the GOMAXPROCS each is given (0: leave the environment's alone, which is
// what a pass running alone has always had).
func golangciPassWorkers(n, share int) (workers, procs int) {
	if n <= 1 {
		return 1, 0
	}
	workers = min(n, share/minGolangciPassProcs)
	if workers <= 1 {
		return 1, 0
	}
	return workers, share / workers
}

// golangciPassResult is one pass's findings, and whether it gates.
type golangciPassResult struct {
	findings []lintJSONFinding
	gated    bool
}

// runGolangciPasses runs one golangciPass per argument list, concurrently as
// golangciPassWorkers allows, and returns their results in the order given.
func runGolangciPasses(rc *lintRunCtx, passes [][]string) []golangciPassResult {
	out := make([]golangciPassResult, len(passes))
	workers, procs := golangciPassWorkers(len(passes), golangciShare())
	if workers == 1 {
		for i, args := range passes {
			out[i].findings, out[i].gated = golangciPass(rc, args)
		}
		return out
	}
	// Each pass reads its GOMAXPROCS from its own context; the copy shares
	// the run's golangci-lint memo (a pointer, created here before the copy
	// so no pass creates its own), so every pass lints with the one binary
	// the run resolved.
	// Audited pass inputs: execGolangci uses only the context, module directory
	// and synchronized memo. Do not share the lane's writers, emit callback,
	// config or scope with workers; outcomes are rendered after they join.
	passRC := lintRunCtx{
		ctx:          withGolangciProcs(rc.runContext(), procs),
		cwd:          rc.moduleDir(),
		golangciMemo: rc.memo(),
	}
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for i, args := range passes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Queue every pass without blocking the producer; only workers
			// holding a token may invoke golangci-lint.
			select {
			case sem <- struct{}{}:
			case <-passRC.ctx.Done():
				out[i].findings = []lintJSONFinding{golangciUnresolvedFinding(passRC.ctx.Err(), ruleGolangciUnavailable)}
				out[i].gated = true
				return
			}
			defer func() { <-sem }()
			// golangciPass checks cancellation again: select can choose the
			// token even when Done is already closed.
			out[i].findings, out[i].gated = golangciPass(&passRC, args)
		}()
	}
	wg.Wait()
	return out
}

// golangciProcsKey carries the GOMAXPROCS one golangci-lint pass runs with.
type golangciProcsKey struct{}

func withGolangciProcs(ctx context.Context, procs int) context.Context {
	if procs <= 0 {
		return ctx
	}
	return context.WithValue(ctx, golangciProcsKey{}, procs)
}

// golangciProcsEnv sets GOMAXPROCS in env to the pass's share, when ctx
// carries one. GOMAXPROCS bounds golangci-lint and the go commands it runs
// (`go list -export` compiles at most that many packages at once).
func golangciProcsEnv(ctx context.Context, env []string) []string {
	procs, ok := ctx.Value(golangciProcsKey{}).(int)
	if !ok || procs <= 0 {
		return env
	}
	return append(env, "GOMAXPROCS="+strconv.Itoa(procs))
}
