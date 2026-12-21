package authn

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"connectrpc.com/connect"
	connectv2 "connectrpc.com/connect/v2"

	"github.com/reliant-labs/forge/pkg/apikey"
	"github.com/reliant-labs/forge/pkg/auth"
)

// A key store that cannot answer has said nothing about the key. Before,
// every key-validator error reached the wire as CodeUnauthenticated
// "invalid token: invalid API key" — a store timeout under a starved
// database included — and a correct client, told its credential was bad,
// stopped retrying: a heartbeating peer was declared dead 482 times in one
// run. The interceptor now sends a failure to CHECK as a retryable code, in
// both connect majors, and keeps a verdict Unauthenticated.
func TestAuthenticate_KeyStoreFailureIsRetryableNotUnauthenticated(t *testing.T) {
	t.Parallel()
	key, err := apikey.Generate()
	if err != nil {
		t.Fatal(err)
	}
	storeTimeout := fmt.Errorf("store: validate API key: timeout (dsn=postgres://app:s3cr3t@db.internal): %w", context.DeadlineExceeded)

	for name, tc := range map[string]struct {
		storeErr error
		want     connect.Code
		message  string
	}{
		"store timeout": {storeTimeout, connect.CodeUnavailable, "the API key could not be checked; try again"},
		"unknown key":   {sql.ErrNoRows, connect.CodeUnauthenticated, "invalid token: invalid API key"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := auth.NewAuthenticator(nil)
			a.UseKeyValidator(auth.KeyValidatorFunc(func(context.Context, string) (*auth.Claims, error) {
				return nil, tc.storeErr
			}))
			p := Policy{ValidatorConfigured: true, ValidateContext: a.Authenticate}
			headers := map[string]string{"Authorization": "Bearer " + key}

			v1, err := NewInterceptor(p)
			if err != nil {
				t.Fatal(err)
			}
			_, err = callV1(t, whoAmI, v1, headers)
			assertWireError(t, "v1", err, tc.want, tc.message)

			v2, err := NewInterceptorV2(p)
			if err != nil {
				t.Fatal(err)
			}
			_, err = callV2(t, serveV2(t, whoAmI, v2), false, headers)
			var ce2 *connectv2.Error
			if !errors.As(err, &ce2) {
				t.Fatalf("v2: want a connect error, got %v", err)
			}
			if got := connect.Code(ce2.Code()); got != tc.want || ce2.Message() != tc.message {
				t.Fatalf("v2: got %v %q, want %v %q", got, ce2.Message(), tc.want, tc.message)
			}
		})
	}
}

// A custom validator that reports a context error — its own lookup timed
// out, or the caller went away — gets that code too, with svcerr's fixed
// text in place of its own.
func TestAuthenticate_ValidatorContextErrorKeepsItsCode(t *testing.T) {
	t.Parallel()
	ic, err := NewInterceptor(Policy{
		ValidatorConfigured: true,
		ValidateContext: func(context.Context, string) (*auth.Claims, error) {
			return nil, fmt.Errorf("introspect at 10.0.0.9: %w", context.DeadlineExceeded)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = callV1(t, whoAmI, ic, map[string]string{"Authorization": "Bearer t"})
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeDeadlineExceeded {
		t.Fatalf("want DeadlineExceeded, got %v", err)
	}
	if strings.Contains(ce.Message(), "10.0.0.9") {
		t.Fatalf("the validator's own text reached the caller: %q", ce.Message())
	}
}

func assertWireError(t *testing.T, major string, err error, code connect.Code, message string) {
	t.Helper()
	var ce *connect.Error
	if !errors.As(err, &ce) {
		t.Fatalf("%s: want a connect error, got %v", major, err)
	}
	if ce.Code() != code || ce.Message() != message {
		t.Fatalf("%s: got %v %q, want %v %q", major, ce.Code(), ce.Message(), code, message)
	}
	if strings.Contains(ce.Message(), "s3cr3t") {
		t.Fatalf("%s: the store's error text reached the caller: %q", major, ce.Message())
	}
}
