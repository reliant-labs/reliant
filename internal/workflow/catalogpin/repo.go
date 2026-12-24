package catalogpin

import (
	"github.com/reliant-labs/reliant/internal/catalogreads"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// Repo is one database handle with its by-id row reads (rowreads.Repo),
// joined with the catalog pins: for the consumers that take the whole row set
// as their store and resolve workflows through it (launch.Store, the chat,
// trigger and inbox handlers, the runtime activities).
type Repo struct {
	rowreads.Repo
	Service
}

// WithRepo joins repo with pins, its writes publishing through the
// test database's publisher (db.TestDB.Pub): the tests' form. Production passes the app's
// publisher (Publishing).
func WithRepo(repo *db.TestDB, pins Service) Repo {
	if repo == nil || pins == nil {
		panic("catalogpin: WithRepo requires a repository and the catalog pins")
	}
	return Publishing(repo, pins, repo.UpdatePublisher())
}

// Publishing joins the row reads over db with pins, its writes publishing
// what they commit through pub.
func Publishing(db catalogreads.DB, pins Service, pub core.UpdatePublisher) Repo {
	rows := rowreads.Publishing(db, pub)
	if rows.Context == nil || pins == nil {
		panic("catalogpin: Publishing requires a database handle and the catalog pins")
	}
	return Repo{Repo: rows, Service: pins}
}
