// Copyright (c) 2025 Reliant Labs
package chatupdates

import (
	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Handle is one database handle a service runs over: its transactions and
// the ORM the update stores read and write through, forge's orm.Context.
// *orm.Client satisfies it.
type Handle = orm.Context

// Repository is a Handle that also carries the publisher its committed
// updates go out on (db.TestDB.UpdatePublisher). It is what the tests build
// services from; production passes the publisher itself (NewFromORM).
type Repository interface {
	Handle
	UpdatePublisher() core.UpdatePublisher
}

// Over is the service over repo, publishing through its own publisher (a
// test database's db.TestDB.Pub): the tests' form. Production builds the
// service with the app's publisher (NewFromORM), never a handle's own.
func Over(repo Repository) Service {
	return NewFromORM(repo, repo, repo.UpdatePublisher())
}
