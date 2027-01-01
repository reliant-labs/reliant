// Copyright (c) 2026 Reliant Labs
package accountpurge_test

import (
	"context"
	"testing"

	"github.com/reliant-labs/reliant/internal/accountpurge/purgetest"
	"github.com/reliant-labs/reliant/internal/db"
)

// TestPurge_RemovesTheListOfDeletedChatsAttachments: attachment_delete_queue
// names a deleted chat's attachments by id alone. The purged user's rows go
// with their attachments; another user's rows and attachments stay.
func TestPurge_RemovesTheListOfDeletedChatsAttachments(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()
	purger := purgetest.New(t, repo)

	const victim, bystander = "user-gone", "user-kept"
	for _, user := range []string{victim, bystander} {
		seedChatOwner(t, rawDB, user)
		mustExec(t, rawDB, `INSERT INTO attachments (id, user_id, filename, size, mime_type, file_path, created_at, updated_at, attachment_type)
			VALUES ('att-' || $1, $1, 'notes.txt', 5, 'text/plain', '', $2, $2, 'file')`, user, chatTablesNow)
		mustExec(t, rawDB, `INSERT INTO attachment_delete_queue (attachment_id) VALUES ('att-' || $1), ('att-' || $1)`, user)
	}

	if _, err := purger.Purge(context.Background(), victim); err != nil {
		t.Fatalf("Purge: %v", err)
	}
	for user, want := range map[string][2]int{victim: {0, 0}, bystander: {2, 1}} {
		var got [2]int
		if err := rawDB.QueryRow(`SELECT (SELECT count(*) FROM attachment_delete_queue WHERE attachment_id = 'att-' || $1),
			(SELECT count(*) FROM attachments WHERE id = 'att-' || $1)`, user).Scan(&got[0], &got[1]); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s has %d listed rows and %d attachments after the purge, want %d and %d", user, got[0], got[1], want[0], want[1])
		}
	}
}
