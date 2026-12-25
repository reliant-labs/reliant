// Package providerbackofftest builds the provider-backoff service over a test
// database.
package providerbackofftest

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/chatactivity"
	"github.com/reliant-labs/reliant/internal/providerbackoff"
	"github.com/reliant-labs/reliant/internal/store"
)

// DB is what the service needs of a test database: *db.TestDB is one.
type DB interface {
	providerbackoff.TxRunner
	ORM() *orm.Client
}

// New is the service over repo's database. Chat activity is announced in
// the database (internal/chatactivity) and published to no hub.
func New(tb testing.TB, repo DB) providerbackoff.Service {
	tb.Helper()
	svc, err := providerbackoff.NewInstrumented(providerbackoff.Deps{
		Markers:  store.NewProviderBackoffExtStore(repo.ORM()),
		Tx:       repo,
		Activity: chatactivity.NewFromORM(repo.ORM(), repo, nil),
	})
	if err != nil {
		tb.Fatalf("providerbackofftest: %v", err)
	}
	return svc
}
