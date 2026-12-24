// Copyright (c) 2025 Reliant Labs
package db

import (
	"github.com/reliant-labs/reliant/internal/chatactivity"
)

// ChatActivity is the chat activity announcer over r (internal/chatactivity),
// publishing what it commits through the test database's publisher
// (TestDB.Pub), as chatupdates.Over does: the tests' form. Production
// builds chatactivity.NewFromORM with the app's publisher.
func ChatActivity(r *TestDB) chatactivity.Service {
	return chatactivity.NewFromORM(r.ORM(), r, r.UpdatePublisher())
}
