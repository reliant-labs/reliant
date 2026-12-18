// Copyright (c) 2025 Reliant Labs
package messagewrite

import (
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/store"
)

// Repository is one database handle a writer runs over: its transactions,
// the publisher its chat updates go out on, and the ORM the generated stores
// read and write through. *db.Repo satisfies it.
type Repository = chatupdates.Repository

// Over is the writer as the app wires it (app.Graph.newMessagewrite), over
// repo: its RunTx joins a transaction the caller's context already carries,
// and its chat updates publish after that commits.
func Over(repo Repository) Service {
	o := repo.ORM()
	svc, err := New(Deps{
		Tx:          repo,
		Order:       store.NewMessageOrderCounterExtStore(o),
		Messages:    store.NewMessageExtStore(o),
		Windows:     store.NewContextWindowExtStore(o),
		Threads:     store.NewThreadExtStore(o),
		Workflows:   store.NewWorkflowExtStore(o),
		Blocks:      store.NewMessageContentBlockExtStore(o),
		Attachments: store.NewAttachmentExtStore(o),
		Updates:     chatupdates.Over(repo),
		Publisher:   repo.UpdatePublisher(),
	})
	if err != nil {
		panic(err) // only a missing dependency, which the literal above rules out
	}
	return svc
}
