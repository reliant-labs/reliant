// Copyright (c) 2025 Reliant Labs
package chat

import (
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/messagewrite"
)

// testMessageWriter is the chat writer role as the app wires it
// (app.Graph.newMessagewrite), over the test database: its RunTx joins a
// transaction the caller's context already carries.
func testMessageWriter(repo *db.TestDB) messagewrite.Service {
	return messagewrite.Over(repo)
}
