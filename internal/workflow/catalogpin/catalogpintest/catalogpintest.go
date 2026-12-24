// Copyright (c) 2025 Reliant Labs

// Package catalogpintest builds catalogpin services for tests over a test
// database. Imported by _test.go files only.
//
//forge:exclude-contract: test helpers over the catalogpin contract; nothing to fake behind them
package catalogpintest

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin"
)

// New is a catalogpin.Service over a test's database with its own cache, as
// each test's database is its own.
func New(tb testing.TB, db catalogpin.DB) catalogpin.Service {
	tb.Helper()
	svc, err := catalogpin.NewInstrumented(catalogpin.Deps{DB: db})
	if err != nil {
		tb.Fatalf("catalogpin.NewInstrumented: %v", err)
	}
	return svc
}

// Repo is catalogpin.WithRepo(repo, New(tb, repo)).
func Repo(tb testing.TB, repo *db.TestDB) catalogpin.Repo {
	tb.Helper()
	return catalogpin.WithRepo(repo, New(tb, repo))
}
