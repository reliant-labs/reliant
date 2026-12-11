// Copyright (c) 2025 Reliant Labs
package chat

import (
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/store"
)

// testMessageWriter is the chat writer role as the app wires it
// (app.Graph.newMessagewrite), over the test database: its RunTx joins a
// transaction the caller's context already carries.
func testMessageWriter(repo *db.Repo) messagewrite.Service {
	o := repo.ORM()
	svc, err := messagewrite.New(messagewrite.Deps{
		Tx:          repo,
		Order:       store.NewMessageOrderCounterExtStore(o),
		Messages:    store.NewMessageExtStore(o),
		Windows:     store.NewContextWindowExtStore(o),
		Threads:     store.NewThreadExtStore(o),
		Workflows:   store.NewWorkflowExtStore(o),
		Blocks:      store.NewMessageContentBlockExtStore(o),
		Attachments: store.NewAttachmentExtStore(o),
		Updates:     repo,
	})
	if err != nil {
		panic(err) // only a missing dependency, which the literal above rules out
	}
	return svc
}
