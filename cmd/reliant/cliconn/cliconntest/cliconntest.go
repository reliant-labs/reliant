// Copyright (c) 2025 Reliant Labs

// Package cliconntest isolates a test from the machine's real Reliant login,
// for the packages whose commands reach a server through cliconn.
//
//forge:exclude-contract: test helpers; there is no collaborator to fake
package cliconntest

import (
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/credentials"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	"github.com/reliant-labs/reliant/internal/cliauth"
	"github.com/reliant-labs/reliant/internal/memtemp"
)

// FixtureTime stamps the credentials these tests store: no assertion reads
// the time, so a fixed one keeps them off the wall clock.
var FixtureTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// Isolate points HOME and the shared credentials file at a temp dir and
// clears the RELIANT_* variables the resolver reads, so no test can read or
// write a developer's real login. A dev shell often exports
// RELIANT_SERVER_URL, which outranks the compiled defaults tests assert on; an
// empty value reads as unset. Returns the credentials path.
func Isolate(t *testing.T) string {
	t.Helper()
	// In memory: every login these tests store is an fsync (internal/memtemp).
	home := memtemp.Dir(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("FORGE_HOME", home)
	// Every CLIConfig variable, and the config file that could set them.
	for _, name := range []string{
		cliconn.EnvServerURL, cliconn.EnvGatewayURL, cliconn.EnvToken, "RELIANT_SKIP_TLS_VERIFY", "RELIANT_WEB_ORIGIN", "FRONTEND_PORT",
		"RELIANT_INSTANCE_ID", "RELIANT_USER_CONFIG_DIR", "RELIANT_APP_DATA_DIR", "RELIANT_CONFIG",
		"DAEMON_DATA_DIR",
	} {
		t.Setenv(name, "")
	}
	path, err := cliauth.CredentialsPath()
	if err != nil || !strings.HasPrefix(path, home) {
		t.Fatalf("credentials path %q escaped temp HOME %q — aborting to protect the real file", path, home)
	}
	return path
}

// LoginFor stores token as the reliant CLI's login for server, as
// `reliant auth login --server <server>` would.
func LoginFor(t *testing.T, server, token string) {
	t.Helper()
	if _, err := cliauth.Store(server, credentials.Credential{Token: token, CreatedAt: FixtureTime}); err != nil {
		t.Fatal(err)
	}
}
