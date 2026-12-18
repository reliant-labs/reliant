// Copyright (c) 2025 Reliant Labs
package chatupdates

import (
	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Repository is one database handle the service runs over: its transactions,
// the ORM the update stores read and write through, and the publisher its
// committed updates go out on. *db.Repo satisfies it.
type Repository interface {
	Tx
	ORM() *orm.Client
	UpdatePublisher() core.UpdatePublisher
}

// Over is the service over repo, publishing through the repository's update
// publisher (db.Repo.SetUpdatePublisher): what the packages built from a
// *db.Repo write and read the streams through.
func Over(repo Repository) Service {
	return NewFromORM(repo.ORM(), repo, repo.UpdatePublisher())
}
