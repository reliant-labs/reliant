// Copyright (c) 2025 Reliant Labs
package db

import (
	"github.com/reliant-labs/reliant/internal/chatactivity"
)

// ChatActivity is the chat activity announcer over r (internal/chatactivity),
// publishing what it commits through the repository's update publisher
// (SetUpdatePublisher), as chatupdates.Over does. It is what the packages
// built from a *Repo announce through.
func ChatActivity(r *Repo) chatactivity.Service {
	return chatactivity.NewFromORM(r.ORM(), r, r.UpdatePublisher())
}
