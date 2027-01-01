package auth

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// A credential check ends one of two ways that a caller must tell apart.
// A VERDICT — no such key, revoked, expired, a hash that does not match, a
// session that has ended — means the credential is bad, and the caller has
// to get a new one: CodeUnauthenticated. A FAILURE TO CHECK — the store
// timed out, its connection dropped, the request was cancelled — says
// nothing about the credential, and the same request may succeed in a
// moment: a retryable code. Reporting the second as the first is what makes
// a client that is doing everything right drop its credentials, sign its
// user out, or (a heartbeat) declare a healthy peer dead, every time the
// database is slow.
//
// So a failure to check is never [ErrInvalidAPIKey] or [ErrInvalidSession].
// It is [ErrAPIKeyUnavailable] or [ErrSessionUnavailable], which classify as
// svcerr's Unavailable — or as DeadlineExceeded / Canceled when the request's
// own context ended — and the auth interceptor
// (github.com/reliant-labs/forge/pkg/authn) puts that code on the wire with
// the sentinel's text. The store's error stays server-side, as the cause the
// logging interceptor writes beside the failure.

// uncheckable reports whether a key validator's error is a failure to check
// the key rather than a verdict on it.
//
// A validator states it outright by wrapping [ErrAPIKeyUnavailable] (or any
// svcerr Unavailable error) in what it returns, and states a verdict by
// wrapping [ErrInvalidAPIKey] (or svcerr Unauthenticated) — a verdict wins
// over anything else in the chain. With neither, only errors that cannot be
// a verdict count as a failure to check: a context deadline or
// cancellation (a query timeout included), a network error, or a dead
// database/sql connection. Every other error is a verdict, as it always
// was: validators written to "return errors freely" answer an unknown key
// with sql.ErrNoRows or errors.New("key does not match"), and a store
// error nothing recognises must not turn every bad key into a retry loop.
func uncheckable(err error) bool {
	switch {
	case errors.Is(err, ErrInvalidAPIKey), svcerr.IsUnauthenticated(err):
		return false
	case svcerr.IsUnavailable(err),
		svcerr.IsDeadlineExceeded(err),
		svcerr.IsCanceled(err),
		errors.Is(err, driver.ErrBadConn),
		errors.Is(err, sql.ErrConnDone):
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

// couldNotCheck is the error a credential check that failed to complete
// returns: sentinel's text and identity ([ErrAPIKeyUnavailable],
// [ErrSessionUnavailable]), with cause kept server-side. When the request's
// own context has ended it classifies as that context's error
// (DeadlineExceeded or Canceled) rather than Unavailable, so the failure is
// told — and logged — as the request running out, not as an outage.
func couldNotCheck(ctx context.Context, sentinel, cause error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return svcerr.WithCause(&checkEnded{sentinel: sentinel, ctxErr: ctxErr}, cause)
	}
	return svcerr.WithCause(sentinel, cause)
}

// checkEnded is a credential check cut short by the request's context. Its
// text is the sentinel's, so the caller reads the same sentence either way;
// it matches both the sentinel and the context error, and svcerr ranks the
// context error's code ahead of the sentinel's Unavailable.
type checkEnded struct {
	sentinel, ctxErr error
}

func (e *checkEnded) Error() string   { return e.sentinel.Error() }
func (e *checkEnded) Unwrap() []error { return []error{e.ctxErr, e.sentinel} }

// retryable reports whether a credential check's error tells the caller to
// retry — it classifies, by svcerr's client view, as Unavailable,
// DeadlineExceeded or Canceled — rather than that the credential is bad.
func retryable(err error) bool {
	switch svcerr.Code(err) {
	case connect.CodeUnavailable, connect.CodeDeadlineExceeded, connect.CodeCanceled:
		return true
	}
	return false
}

// errKeysUnavailable is what a caller reads when no signing key can be
// loaded to check its token with (the issuer is unreachable and no usable
// snapshot stands in).
var errKeysUnavailable = svcerr.WithMessage(svcerr.ErrUnavailable, "the token's signing keys could not be loaded; try again")

// keysUnavailable marks err, a key source's failure, as a failure to check
// the token: it keeps err's text for the server and classifies as
// Unavailable, with [errKeysUnavailable]'s text for the caller.
func keysUnavailable(err error) error {
	return &markedError{err: err, kind: errKeysUnavailable}
}

// markedError is err classified as kind: its text is err's, and it matches
// both.
type markedError struct {
	err, kind error
}

func (e *markedError) Error() string   { return e.err.Error() }
func (e *markedError) Unwrap() []error { return []error{e.err, e.kind} }
