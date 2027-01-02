// Copyright (c) 2025 Reliant Labs

// Package purgetest builds an accountpurge.Purger over a test database, wired to the real
// credential packages the way internal/app wires it.
package purgetest

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/accountpurge"
	"github.com/reliant-labs/reliant/internal/credentials/automationtokens"
	"github.com/reliant-labs/reliant/internal/credentials/connectionvault"
	"github.com/reliant-labs/reliant/internal/credentials/provideraccounts"
	"github.com/reliant-labs/reliant/internal/db"
)

// New returns the Purger for repo's database, its dependencies changed by with.
func New(tb testing.TB, repo *db.TestDB, with ...func(*accountpurge.Deps)) *accountpurge.Purger {
	tb.Helper()
	v := db.NewTestVault(tb, repo)
	tokens, err := automationtokens.NewInstrumented(automationtokens.Deps{DB: repo, Sealer: v})
	if err != nil {
		tb.Fatalf("automationtokens.New: %v", err)
	}
	accounts, err := provideraccounts.NewInstrumented(provideraccounts.Deps{DB: repo, Sealer: v})
	if err != nil {
		tb.Fatalf("provideraccounts.New: %v", err)
	}
	connections, err := connectionvault.NewInstrumented(connectionvault.Deps{DB: repo})
	if err != nil {
		tb.Fatalf("connectionvault.New: %v", err)
	}
	deps := accountpurge.Deps{DB: repo, Automation: tokens, Accounts: accounts, Connections: connections, ConnectionHistory: connections}
	for _, change := range with {
		change(&deps)
	}
	p, err := accountpurge.New(deps)
	if err != nil {
		tb.Fatalf("accountpurge.New: %v", err)
	}
	return p
}
