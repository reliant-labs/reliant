// Copyright (c) 2025 Reliant Labs
package daemon

import (
	"context"
	"errors"
	"testing"

	"github.com/reliant-labs/reliant/internal/secretexec"
)

// The in-process client has no exec.prepare key table and no masker, so it
// refuses a command with secrets rather than running it without them.
func TestLocalClientRefusesSecretEnv(t *testing.T) {
	req := &RunCommandRequest{Argv: []string{"true"}, SecretEnv: &secretexec.SealedSecretEnv{ExecID: "x"}}
	if _, err := NewLocalClient().RunCommand(context.Background(), req); !errors.Is(err, errLocalSecretEnv) {
		t.Fatalf("RunCommand: %v, want the in-process refusal", err)
	}
	if _, err := NewLocalClient().StartBackground(context.Background(), req); !errors.Is(err, errLocalSecretEnv) {
		t.Fatalf("StartBackground: %v, want the in-process refusal", err)
	}
}
