package auth

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"syscall"
	"testing"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// pgTimeout is the shape of pgconn's timeout error: a driver error that
// wraps the context error which cut the query short.
type pgTimeout struct{ err error }

func (e *pgTimeout) Error() string { return "timeout: " + e.err.Error() }
func (e *pgTimeout) Unwrap() error { return e.err }

// A key validator whose STORE failed has said nothing about the key: a
// slow or unreachable database must not tell the caller its key is invalid
// (CodeUnauthenticated), which makes a correct client discard it, sign its
// user out, or declare a healthy peer dead. The measured case: a heartbeat
// whose key lookup hit "store: validate API key: timeout: context deadline
// exceeded" under a CPU-starved Postgres was answered "invalid API key",
// 482 times in one run.
func TestAuthenticator_KeyCheckFailureIsRetryable(t *testing.T) {
	t.Parallel()
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	for name, storeErr := range map[string]error{
		"query timeout":                  fmt.Errorf("store: validate API key: %w", &pgTimeout{context.DeadlineExceeded}),
		"connection refused":             fmt.Errorf("store: validate API key: %w", refused),
		"bad connection":                 fmt.Errorf("store: validate API key: %w", driver.ErrBadConn),
		"connection done":                sql.ErrConnDone,
		"validator says unavailable":     fmt.Errorf("%w: %w", ErrAPIKeyUnavailable, errors.New("pool exhausted")),
		"validator says svcerr kind":     svcerr.Unavailable("key cache warming up"),
		"validator's own canceled query": fmt.Errorf("lookup: %w", context.Canceled),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			key, store := newKey(t)
			store.err = storeErr
			a := NewAuthenticator((&jwtOnly{}).validate)
			a.UseKeyValidator(store)

			_, err := a.Authenticate(context.Background(), key)
			if !errors.Is(err, ErrAPIKeyUnavailable) || errors.Is(err, ErrInvalidAPIKey) {
				t.Fatalf("a store failure must fail with ErrAPIKeyUnavailable, not ErrInvalidAPIKey: %v", err)
			}
			if code := svcerr.Code(err); code != connect.CodeUnavailable {
				t.Fatalf("code %v, want Unavailable: the request's context is alive, so the store is what failed", code)
			}
			if got := svcerr.ToConnect(err).Message(); got != ErrAPIKeyUnavailable.Error() {
				t.Errorf("the caller reads %q, want only %q", got, ErrAPIKeyUnavailable.Error())
			}
			// (svcerr.Cause strips the stack svcerr.Unavailable records, so
			// compare by text as well.)
			if cause := svcerr.Cause(err); cause == nil || !errors.Is(cause, storeErr) && cause.Error() != storeErr.Error() {
				t.Errorf("the store error must stay reachable for the operator's log via svcerr.Cause, got %v", cause)
			}
		})
	}
}

// When the REQUEST's own context has ended, the failure is told as that —
// DeadlineExceeded or Canceled — not as an outage.
func TestAuthenticator_KeyCheckCutShortByTheRequest(t *testing.T) {
	t.Parallel()
	expired, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	canceled, cancel2 := context.WithCancel(context.Background())
	cancel2()
	for name, tc := range map[string]struct {
		ctx  context.Context
		want connect.Code
	}{
		"deadline": {expired, connect.CodeDeadlineExceeded},
		"canceled": {canceled, connect.CodeCanceled},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			key, _ := newKey(t)
			a := NewAuthenticator(nil)
			a.UseKeyValidator(KeyValidatorFunc(func(ctx context.Context, _ string) (*Claims, error) {
				return nil, fmt.Errorf("store: validate API key: %w", &pgTimeout{ctx.Err()})
			}))
			_, err := a.Authenticate(tc.ctx, key)
			if !errors.Is(err, ErrAPIKeyUnavailable) {
				t.Fatalf("want ErrAPIKeyUnavailable, got %v", err)
			}
			if code := svcerr.Code(err); code != tc.want {
				t.Fatalf("code %v, want %v", code, tc.want)
			}
			if got := svcerr.ToConnect(err).Message(); got != ErrAPIKeyUnavailable.Error() {
				t.Errorf("the caller reads %q, want %q", got, ErrAPIKeyUnavailable.Error())
			}
			if cause := svcerr.Cause(err); cause == nil || !strings.Contains(cause.Error(), "store: validate API key") {
				t.Errorf("the store error must stay the logged cause, got %v", cause)
			}
		})
	}
}

// A verdict stays a verdict. Validators were told to "return errors freely",
// so an unknown key arrives as sql.ErrNoRows or a plain error; none of those
// may become a retry, and an explicit ErrInvalidAPIKey wins over a context
// error further down the chain.
func TestAuthenticator_KeyRejectionsStayUnauthenticated(t *testing.T) {
	t.Parallel()
	for name, storeErr := range map[string]error{
		"no rows":                   sql.ErrNoRows,
		"plain mismatch":            errors.New("key does not match"),
		"store text naming a host":  errors.New("dial tcp 10.0.0.7:5432: connect: connection refused"),
		"explicit verdict":          fmt.Errorf("%w: revoked", ErrInvalidAPIKey),
		"verdict over a ctx error":  fmt.Errorf("%w: %w", ErrInvalidAPIKey, context.DeadlineExceeded),
		"svcerr unauthenticated":    svcerr.Unauthenticated("expired"),
		"nothing the store matched": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			key, store := newKey(t)
			store.err = storeErr
			a := NewAuthenticator(nil)
			a.UseKeyValidator(store)

			presented := key
			if storeErr == nil {
				presented = key[:len(key)-1] + "!" // the fake store's own "no such key"
			}
			_, err := a.Authenticate(context.Background(), presented)
			if !errors.Is(err, ErrInvalidAPIKey) || errors.Is(err, ErrAPIKeyUnavailable) {
				t.Fatalf("a rejection must stay ErrInvalidAPIKey: %v", err)
			}
			if retryable(err) {
				t.Fatalf("a rejection classified as retryable (%v): %v", svcerr.Code(err), err)
			}
		})
	}
}

// The older Validator interceptor puts the same distinction on the wire.
func TestValidator_APIKeyCheckFailureIsRetryable(t *testing.T) {
	t.Parallel()
	key, store := newKey(t)
	v, err := NewValidator(Config{Provider: ProviderAPIKey})
	if err != nil {
		t.Fatal(err)
	}
	v.SetKeyValidator(store)
	h := http.Header{}
	h.Set("X-API-Key", key)

	store.err = fmt.Errorf("store: %w", &pgTimeout{context.DeadlineExceeded})
	_, err = v.AuthenticateHeaders(context.Background(), h, InterceptorOptions{})
	if code := connect.CodeOf(err); code != connect.CodeUnavailable {
		t.Fatalf("store timeout: code %v, want Unavailable (%v)", code, err)
	}

	store.err = sql.ErrNoRows
	_, err = v.AuthenticateHeaders(context.Background(), h, InterceptorOptions{})
	if code := connect.CodeOf(err); code != connect.CodeUnauthenticated {
		t.Fatalf("unknown key: code %v, want Unauthenticated (%v)", code, err)
	}
}
