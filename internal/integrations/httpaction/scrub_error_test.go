package httpaction

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/netguard"
)

const errSecret = "k-secret-err"

// errManifest has one go: action that returns whatever fails; conn is its
// connection spec.
func errManifest(t *testing.T, conn *reliantv1.ConnectionSpec, fails func(cred Credential) error) (*Runner, *reliantv1.IntegrationManifest) {
	t.Helper()
	params, err := structpb.NewStruct(map[string]any{"type": "object"})
	if err != nil {
		t.Fatal(err)
	}
	m := &reliantv1.IntegrationManifest{
		Id: "acme", Version: 1, DisplayName: "Acme", Connection: conn,
		Actions: []*reliantv1.ActionSpec{{Id: "fail", Placement: "server", Executor: "go:acme.test_fail", Params: params}},
	}
	reg := NewExecutorRegistry()
	if err := reg.Register("acme.test_fail", func(_ context.Context, call ExecutorCall) (*Result, error) {
		if err := fails(call.Credential); err != nil {
			return nil, err
		}
		return &Result{Content: "ok"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	return NewRunner(netguard.New()).WithExecutors(reg), m
}

var apiKeyConn = &reliantv1.ConnectionSpec{
	BaseUrl: "https://api.acme.example.com",
	Auth:    []*reliantv1.AuthMethod{{Method: &reliantv1.AuthMethod_ApiKey{ApiKey: &reliantv1.ApiKeyAuth{In: "header", Name: "X-Key"}}}},
}

// An executor's typed credential error survives the runner's scrubbing, bare
// or wrapped, and no token text survives anywhere in it.
func TestRunKeepsCredentialErrorTypeScrubbed(t *testing.T) {
	leak := "token " + errSecret
	cases := map[string]func(Credential) error{
		"bare": func(Credential) error {
			return &CredentialError{Code: CodeFailedPrecondition, Reason: "missing_scopes", Message: "reconnect: " + leak,
				Err: errors.New("cause: " + leak)}
		},
		"wrapped": func(Credential) error {
			return fmt.Errorf("outer %s: %w", leak, &CredentialError{Code: CodeFailedPrecondition, Reason: "missing_scopes", Message: leak})
		},
	}
	for name, fails := range cases {
		t.Run(name, func(t *testing.T) {
			r, m := errManifest(t, apiKeyConn, fails)
			src := &fixedSource{cred: fakeCred{id: "conn_1", secret: errSecret}}
			_, err := r.RunAuthenticated(context.Background(), m, m.GetActions()[0], nil, src, CallSite{RunID: "r"})
			var ce *CredentialError
			if !errors.As(err, &ce) {
				t.Fatalf("want a *CredentialError through run, got %T: %v", err, err)
			}
			if ce.Code != CodeFailedPrecondition || ce.Reason != "missing_scopes" {
				t.Errorf("code/reason not kept: %+v", ce)
			}
			texts := []string{err.Error(), ce.Error(), ce.Message}
			for u := errors.Unwrap(err); u != nil; u = errors.Unwrap(u) {
				texts = append(texts, u.Error())
			}
			for _, s := range texts {
				if strings.Contains(s, errSecret) {
					t.Errorf("token survived: %q", s)
				}
				if !strings.Contains(s, "[redacted]") && !strings.Contains(s, "cause") {
					t.Errorf("message lost: %q", s)
				}
			}
		})
	}
}

// A plain executor error is still flattened to its scrubbed text.
func TestRunScrubsPlainExecutorError(t *testing.T) {
	r, m := errManifest(t, apiKeyConn, func(Credential) error { return errors.New("boom " + errSecret) })
	src := &fixedSource{cred: fakeCred{id: "conn_1", secret: errSecret}}
	_, err := r.RunAuthenticated(context.Background(), m, m.GetActions()[0], nil, src, CallSite{RunID: "r"})
	if err == nil || err.Error() != "boom [redacted]" {
		t.Errorf("got %v", err)
	}
}

// A `use` consumer declares no auth of its own, yet its calls need the
// owning integration's connection: the source is asked, and a call with no
// connection available is refused rather than sent unauthenticated.
func TestUseConsumerNeedsACredential(t *testing.T) {
	useConn := &reliantv1.ConnectionSpec{
		BaseUrl: "https://docsmcp.googleapis.com",
		Use:     &reliantv1.ConnectionUse{Integration: "google", Scopes: []string{"https://www.googleapis.com/auth/documents"}},
	}
	var got Credential
	r, m := errManifest(t, useConn, func(cred Credential) error { got = cred; return nil })

	src := &fixedSource{cred: fakeCred{id: "conn_google", secret: errSecret}}
	if _, err := r.RunAuthenticated(context.Background(), m, m.GetActions()[0], nil, src, CallSite{RunID: "r"}); err != nil {
		t.Fatal(err)
	}
	if len(src.got) != 1 || got == nil || got.ConnectionID() != "conn_google" {
		t.Errorf("the source was not asked or its credential not used: asked=%d cred=%v", len(src.got), got)
	}

	got = nil
	_, err := r.RunAuthenticated(context.Background(), m, m.GetActions()[0], nil, &fixedSource{}, CallSite{RunID: "r"})
	var ce *CredentialError
	if !errors.As(err, &ce) || got != nil {
		t.Errorf("a use consumer with no connection must be refused before the executor: err=%v ran=%v", err, got != nil)
	}
}
