// Copyright (c) 2025 Reliant Labs
package messagewrite

import (
	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/store"
)

// Repository is one database handle a writer runs over: its transactions,
// its chat update writer and publisher, and the ORM the generated stores read
// and write through. *db.Repo satisfies it.
type Repository interface {
	Tx
	Updates
	Publisher
	ORM() *orm.Client
}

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
		Updates:     repo,
		Publisher:   repo,
	})
	if err != nil {
		panic(err) // only a missing dependency, which the literal above rules out
	}
	return svc
}
