// Copyright (c) 2025 Reliant Labs
package messagewrite

import (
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
