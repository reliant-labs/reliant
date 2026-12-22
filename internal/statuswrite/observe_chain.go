// yours: scaffolded once, never touched again — forge will not overwrite this file
// The OWNED observability extension seam for this package. Canonical pattern
// in `forge skill load observability`.
package statuswrite

import (
	"errors"
	"log/slog"

	"go.opentelemetry.io/otel"

	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
)

// serializationFailure is SQLSTATE 40001. Postgres raises it only inside a
// SERIALIZABLE or REPEATABLE READ transaction, and those are orm.RunTx's,
// which runs the transaction again.
var serializationFailure = orm.RetryOnSQLState("40001")

// retriedConflict reports whether err is one attempt of a transaction losing
// a serialization race. The terminal cascades run inside their caller's
// SERIALIZABLE transaction, so the attempt is rolled back whole and run again:
// nothing is left half written, and nobody has to act. At ERROR each one was
// an issue event (prod 18806749) for a write that then committed.
//
// A transaction that ran out of attempts did not happen. RunTx returns it as
// svcerr.Aborted, with the conflict as its cause, and it stays a failure here
// and at the caller.
func retriedConflict(err error) bool {
	return serializationFailure(err) && !errors.Is(err, svcerr.ErrAborted)
}

// newObserveChain assembles the in-process middleware chain that the GENERATED
// decorator (middleware_gen.go) routes every statuswrite Service method
// through. Spans, metrics, structured logging and panic-recovery are applied
// uniformly — NO arguments or results are captured, only method identity,
// duration, and error status.
//
// THIS IS THE EXTENSION SEAM. The generated decorator is uniform and never
// needs editing; shape this package's observability HERE:
//
//   - add a project middleware (implement observe.ComponentMiddleware and
//     append it — e.g. an in-process timeout or rate-limit layer);
//   - drop a layer you don't want (delete its line — nil is also dropped);
//   - change the success log level (the observe.LogMiddleware argument), or
//     tune success logging with trailing options: one method's level
//     (observe.WithSuccessLevel("statuswrite.Method", slog.LevelInfo)), a
//     success-sampling window for this package (observe.WithSuccessSampling),
//     the slow line (observe.WithSlowThreshold);
//   - declare the errors that are an expected OUTCOME of a call, not a
//     failure — an answer the caller acts on, like "no such object" behind
//     a 404: observe.WithExpectedErrors(ErrNotFound) on LogMiddleware, or
//     observe.WithExpectedErrorFunc for a classification no sentinel
//     expresses. They log like a success, with the error and expected=true.
//     Nothing is expected until declared here.
//
// Middlewares run OUTER→INNER in the order listed: recovery wraps everything
// (a component panic becomes an error, never a crash), then one OTel span per
// call, then call/error/duration metrics, then the log: every failure at
// Error (a declared expected error is not a failure); every success at the
// level below — quiet under a production Info handler. With
// observe.WithSuccessSampling(d) appended to LogMiddleware, successes are
// sampled per method instead: the first, then at most one per window with
// suppressed=<n>. Any call over 1s is always written, with slow=true.
//
// To opt the package OUT, put a forge:no-observe marker on the package clause (or
// on a single Service method — its doc comment — to skip just that one).
//
// This file is OPTIONAL. Without it the decorator builds
// observe.DefaultComponentChain, which is what this body assembles; delete it
// if you never change it. Deleting it does NOT opt out — every contract
// package is instrumented by default.
func newObserveChain() *observe.ComponentChain {
	scope := "github.com/reliant-labs/reliant/internal/statuswrite"
	// nil is the component's own logger: its Deps.Logger, which the
	// generated decorator binds (observe.ComponentChain.WithLogger), else
	// slog.Default(). Set one here to pin this package's log elsewhere.
	var logger *slog.Logger
	return observe.NewComponentChain(
		observe.RecoverMiddleware(logger),
		observe.TraceMiddleware(otel.Tracer(scope)),
		observe.MetricsMiddleware(otel.Meter(scope), "statuswrite"),
		observe.LogMiddleware(logger, slog.LevelDebug, observe.WithExpectedErrorFunc(retriedConflict)),
	)
}
