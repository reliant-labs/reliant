// Copyright (c) 2025 Reliant Labs
package messagewrite

import (
	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// Handle is one database handle a writer runs over: its transactions and the
// ORM the generated stores read and write through. *db.Repo satisfies it.
type Handle = chatupdates.Handle

// Repository is a Handle that also carries the publisher its chat updates go
// out on (db.Repo.UpdatePublisher): what the tests build a writer from.
type Repository = chatupdates.Repository

// Over is the writer over repo, publishing through the repository's update
// publisher: the tests' form. Production passes the app's publisher
// (Publishing).
func Over(repo Repository) Service {
	return Publishing(repo, repo.UpdatePublisher())
}

// Publishing is the writer as the app wires it (app.Graph.newMessagewrite),
// over h: its RunTx joins a transaction the caller's context already carries,
// and its chat updates publish through pub after that commits.
func Publishing(h Handle, pub core.UpdatePublisher) Service {
	o := h.ORM()
	svc, err := New(Deps{
		Tx:          h,
		Order:       store.NewMessageOrderCounterExtStore(o),
		Messages:    store.NewMessageExtStore(o),
		Windows:     store.NewContextWindowExtStore(o),
		Threads:     store.NewThreadExtStore(o),
		Workflows:   store.NewWorkflowExtStore(o),
		Blocks:      store.NewMessageContentBlockExtStore(o),
		Attachments: store.NewAttachmentExtStore(o),
		Updates:     chatupdates.NewFromORM(o, h, pub),
		Publisher:   pub,
	})
	if err != nil {
		panic(err) // only a missing dependency, which the literal above rules out
	}
	return svc
}

// NewFromORM is the writer over db, its transactions included, publishing
// its chat updates through pub after they commit: Publishing for a caller
// that holds forge's handle rather than a Handle.
func NewFromORM(db orm.Context, pub core.UpdatePublisher) Service {
	svc, err := New(Deps{
		Tx:          db,
		Order:       store.NewMessageOrderCounterExtStore(db),
		Messages:    store.NewMessageExtStore(db),
		Windows:     store.NewContextWindowExtStore(db),
		Threads:     store.NewThreadExtStore(db),
		Workflows:   store.NewWorkflowExtStore(db),
		Blocks:      store.NewMessageContentBlockExtStore(db),
		Attachments: store.NewAttachmentExtStore(db),
		Updates:     chatupdates.NewFromORM(db, db, pub),
		Publisher:   pub,
	})
	if err != nil {
		panic(err) // only a missing dependency, which the literal above rules out
	}
	return svc
}
