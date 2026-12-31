// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"testing"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn/cliconntest"
)

// fixtureTime stamps the credentials these tests store.
var fixtureTime = cliconntest.FixtureTime

// isolateCLI is cliconntest.Isolate for the commands here, whose default login
// flow also depends on the session: every test starts as on a desktop. Returns
// the credentials path.
func isolateCLI(t *testing.T) string {
	t.Helper()
	path := cliconntest.Isolate(t)
	presentDesktop(t)
	return path
}

// loginFor stores token as the reliant CLI's login for server, as
// `reliant auth login --server <server>` would.
func loginFor(t *testing.T, server, token string) {
	t.Helper()
	cliconntest.LoginFor(t, server, token)
}
