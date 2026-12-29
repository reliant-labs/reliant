// Copyright (c) 2026 Reliant Labs

// Package credsandboxtest is for the tests, outside credsandbox itself, that
// need the credential sandbox to be in force.
package credsandboxtest

import (
	"errors"
	"os"
	"testing"

	"github.com/reliant-labs/reliant/internal/credsandbox"
)

// Require skips t on a host that does not allow the sandbox. In a run that
// requires the sandbox (credsandbox.RequiredEnv) it fails t instead, so that a
// gate is never green with its sandbox tests skipped. The package's TestMain
// calls credsandbox.DispatchForTest or Dispatch.
func Require(t testing.TB) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !credsandbox.Enabled() {
		check(t, errors.New("the sandbox is off in this test binary (DispatchForTest turns it off on a host that refuses it)"))
		return
	}
	RequireOf(t, self)
}

// RequireOf is Require for a sandbox that binary, a reliant, starts.
func RequireOf(t testing.TB, binary string) {
	t.Helper()
	check(t, credsandbox.Available(binary))
}

func check(t testing.TB, refusal error) {
	t.Helper()
	// Read on every call, not only after a refusal: Go's test cache then keeps
	// the results of runs with and without it apart.
	required := os.Getenv(credsandbox.RequiredEnv) == "1" //nolint:forbidigo // the gate's explicit request, not the host's state
	switch {
	case refusal == nil:
	case required:
		t.Fatalf("%s=1 but %s: %v", credsandbox.RequiredEnv, credsandbox.SandboxHostRequirement, refusal)
	default:
		t.Skipf("this host does not allow the sandbox: %v", refusal)
	}
}
