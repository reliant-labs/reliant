// Copyright (c) 2025 Reliant Labs
package chatupdates

import (
	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Handle is one database handle a service runs over: its transactions and
// the ORM the update stores read and write through. *db.Repo satisfies it.
type Handle interface {
	Tx
	ORM() *orm.Client
}

// Repository is a Handle that also carries the publisher its committed
// updates go out on (db.Repo.UpdatePublisher). It is what the tests build
// services from; production passes the publisher itself (NewFromORM).
type Repository interface {
	Handle
	UpdatePublisher() core.UpdatePublisher
}

// Over is the service over repo, publishing through the repository's update
// publisher (db.Repo.SetUpdatePublisher): the tests' form. Production builds
// the service with the app's publisher (NewFromORM), never the repository's.
func Over(repo Repository) Service {
	return NewFromORM(repo.ORM(), repo, repo.UpdatePublisher())
}
