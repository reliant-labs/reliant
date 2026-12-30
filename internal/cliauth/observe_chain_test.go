package cliauth

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/credentials"
)

// Do not parallelize: the regression depends on replacing the process logger
// after the generated wrapper has constructed this package's observe chain.
func TestObserveChain_UsesCallTimeDefaultWithoutCredentials(t *testing.T) {
	original := slog.Default()
	t.Cleanup(func() { slog.SetDefault(original) })
	failed := errors.New("credential store unavailable")
	for _, tc := range []struct {
		name    string
		panics  bool
		message string
	}{
		{name: "error", message: "cliauth.Store"},
		{name: "panic", panics: true, message: "cliauth.Store: panic recovered"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var before, after bytes.Buffer
			slog.SetDefault(slog.New(slog.NewJSONHandler(&before, nil)))
			credential := credentials.Credential{
				Token:        "rlat_observe_test_secret",
				AccountID:    "observe-private-account",
				AccountEmail: "observe-private@example.com",
			}
			const server = "https://private-auth.example.com"
			called := false
			svc := NewServiceWithForgeMiddleware(observeStoreStub{store: func(gotServer string, got credentials.Credential) (string, error) {
				called = true
				if gotServer != server || got.Token != credential.Token || got.AccountID != credential.AccountID || got.AccountEmail != credential.AccountEmail {
					t.Fatal("wrapper changed the supplied credential")
				}
				if tc.panics {
					panic("credential store panic")
				}
				return "", failed
			}})
			slog.SetDefault(slog.New(slog.NewJSONHandler(&after, nil)))

			_, err := svc.Store(server, credential)
			if !called {
				t.Fatal("wrapper did not invoke Store")
			}
			if tc.panics {
				if err == nil || !strings.Contains(err.Error(), "panic in cliauth.Store") {
					t.Fatalf("panic must become an error, got %v", err)
				}
			} else if !errors.Is(err, failed) {
				t.Fatalf("failed call lost its error: %v", err)
			}
			if before.Len() != 0 {
				t.Fatal("call used the default logger captured at construction")
			}
			var record struct {
				Level   string `json:"level"`
				Message string `json:"msg"`
			}
			if err := json.Unmarshal(bytes.TrimSpace(after.Bytes()), &record); err != nil {
				t.Fatalf("want a record on the call-time default logger: %v", err)
			}
			if record.Level != "ERROR" || record.Message != tc.message {
				t.Fatalf("unexpected record identity: %+v", record)
			}
			for _, secret := range []string{credential.Token, credential.AccountID, credential.AccountEmail, server} {
				if strings.Contains(before.String()+after.String(), secret) {
					t.Error("observability leaked a credential argument")
				}
			}
		})
	}
}

// Only Store is used; embedding Service keeps unrelated methods out of this
// focused decorator test without implementing another authentication adapter.
type observeStoreStub struct {
	Service
	store func(string, credentials.Credential) (string, error)
}

func (s observeStoreStub) Store(server string, c credentials.Credential) (string, error) {
	return s.store(server, c)
}
