package catalogpin

import (
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// Repo is the repository facade, with its by-id row reads
// (rowreads.WithRepo), joined with the catalog pins: for the consumers that
// still take the whole facade as their store and resolve workflows through it
// (launch.Store, the chat, trigger and inbox handlers, the runtime
// activities). The pins are this service's; the facade has none.
type Repo struct {
	rowreads.Repo
	Service
}

// WithRepo joins repo with pins, its writes publishing through the
// repository's update publisher: the tests' form. Production passes the app's
// publisher (Publishing).
func WithRepo(repo *db.Repo, pins Service) Repo {
	if repo == nil || pins == nil {
		panic("catalogpin: WithRepo requires a repository and the catalog pins")
	}
	return Publishing(repo, pins, repo.UpdatePublisher())
}

// Publishing joins repo with pins, its writes publishing what they commit
// through pub.
func Publishing(repo *db.Repo, pins Service, pub core.UpdatePublisher) Repo {
	if repo == nil || pins == nil {
		panic("catalogpin: Publishing requires a repository and the catalog pins")
	}
	return Repo{Repo: rowreads.Publishing(repo, pub), Service: pins}
}
