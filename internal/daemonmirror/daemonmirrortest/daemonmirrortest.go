// Package daemonmirrortest builds the daemon mirror over a test database.
package daemonmirrortest

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/daemonmirror"
	"github.com/reliant-labs/reliant/internal/store"
)

// DB is what the mirror needs of a test database: *db.Repo is one. Its user
// updates go through chatupdates over it.
type DB = chatupdates.Repository

// New is the mirror over repo's database.
func New(tb testing.TB, repo DB) daemonmirror.Service {
	tb.Helper()
	svc, err := daemonmirror.NewInstrumented(daemonmirror.Deps{
		Daemons: daemonmirror.NewStores(repo.ORM()), Tx: repo, Lifecycle: store.NewDaemonExtStore(repo.ORM()), Updates: chatupdates.Over(repo),
	})
	if err != nil {
		tb.Fatalf("daemonmirrortest: %v", err)
	}
	return svc
}
