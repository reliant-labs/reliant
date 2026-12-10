package cli

// Per-stage timings of one `forge env build`.
//
// runBuild and the release cut already open a span per stage (go, images,
// variants, shell, record and, inside it, the hosted static sites, the cut
// journal, the cut's SBOMs, vuln scan and ledger write, and the bundle). Under
// `forge env up` its recorder collects them; a standalone build had none, so
// a release cut that took 30-70 minutes printed only its total and one
// duration per target, and the record phase (8-29 minutes of it in
// control-plane's prod cuts) printed no time at all.
//
// So `forge env build` arms the same recorder and, when the build ends (green
// or red), prints the same table to stderr: a stage per row, nested stages
// indented, each with its start offset and duration. stderr, so stdout and
// the --json documents are unchanged. FORGE_BUILD_TIMINGS=0 suppresses it.

import (
	"context"
	"fmt"
	"io"
	"os"
)

// withEnvBuildTimings arms ctx with a stage recorder for one `forge env build`
// and returns the function that ends the run and prints its table to errOut.
// A ctx that already records (the build `forge env up` runs) is left to its
// own recorder, and --plan, which builds nothing, records nothing.
func withEnvBuildTimings(ctx context.Context, plan bool, errOut io.Writer) (context.Context, func(error)) {
	if _, recording := upSpanFrom(ctx); recording || plan || os.Getenv("FORGE_BUILD_TIMINGS") == "0" {
		return ctx, func(error) {}
	}
	t := newUpTimings(nil)
	return withUpTimings(ctx, t), func(runErr error) { finishEnvBuildTimings(t, runErr, errOut) }
}

// finishEnvBuildTimings closes the run and prints its table: nothing when no
// stage was recorded (a build refused before it started one).
func finishEnvBuildTimings(t *upTimings, runErr error, errOut io.Writer) {
	total, phases := t.finish()
	if len(phases) == 0 {
		return
	}
	status := upSpanOK
	if runErr != nil {
		status = upSpanFailed
	}
	_, _ = fmt.Fprintf(errOut, "\n[build] timings — %s in %s\n", status, fmtUpDuration(total.Milliseconds()))
	printTimingsRows(errOut, phases)
}

// timedStep runs fn as a span named name under ctx's current span: failed
// when fn returns an error. With no recorder in ctx it only runs fn.
func timedStep(ctx context.Context, name string, fn func(context.Context) error) error {
	stepCtx, s := startUpSpan(ctx, name)
	err := fn(stepCtx)
	s.end(err)
	return err
}
