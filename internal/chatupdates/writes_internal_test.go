// Copyright (c) 2025 Reliant Labs
package chatupdates

import (
	"context"
	"errors"
	"testing"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// A user update for a chat deleted after it was read is refused by the
// chat_id foreign key. That is a chat with nothing left to announce, not a
// transaction failure: chatDeletedUnder recognises it, so the announcement
// and the state-change update say so at DEBUG instead of paging.
func TestUserUpdateForADeletedChatIsRecognised(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	gone := "chat-deleted-under-update"
	err := Over(repo).CreateUserUpdate(ctx, &core.UserUpdate{
		UserID:     "test-user",
		ChatID:     &gone,
		UpdateType: reliantv1.UserUpdateType_USER_UPDATE_TYPE_CHAT_STATE_CHANGE,
		EntityType: reliantv1.EntityType_ENTITY_TYPE_CHAT,
		EntityID:   gone,
		Data:       []byte(`{}`),
	})
	if err == nil {
		t.Fatal("CreateUserUpdate for a chat that does not exist succeeded; want the chat_id foreign key to refuse it")
	}
	if !chatDeletedUnder(err) {
		t.Fatalf("chatDeletedUnder(%v) = false; want the chat_id foreign-key violation recognised", err)
	}
	var outcome db.TxOutcome
	if !errors.As(err, &outcome) {
		t.Errorf("the refusal is not a TxOutcome, so RunTx logs it as \"Transaction failed\": %v", err)
	}

	if chatDeletedUnder(errors.New("insert or update on table \"user_updates\" violates foreign key constraint")) {
		t.Error("chatDeletedUnder matched an error with no constraint: it must read the driver's constraint name, not text")
	}
}
