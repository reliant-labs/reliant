// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"encoding/base64"
	"fmt"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
)

func hydrationJWT(sub string, exp time.Time) string {
	return "h." + base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"sub":%q,"exp":%d}`, sub, exp.Unix()))) + ".s"
}

func checkOwnerHydration(t *testing.T, chat *db.Chat, hydrate func(string)) {
	t.Helper()
	now := time.Now()
	member := hydrationJWT("member", now.Add(2*time.Hour))
	owner := hydrationJWT(chat.UserID, now.Add(time.Hour))
	for i, token := range []string{member, owner, member} {
		hydrate(token)
		got, ok := auth.GetUserJWT(chat.UserID)
		require.True(t, ok)
		want := owner
		if i == 0 {
			want = member
		}
		require.Equal(t, want, got, "owner handoff must survive subsequent member hydration")
	}
}

func TestOfferRunUserJWTMovesToOwner(t *testing.T) {
	chat := &db.Chat{UserID: uuid.NewString()}
	checkOwnerHydration(t, chat, func(token string) {
		ctx := context.WithValue(context.Background(), runUserJWTKey{}, token)
		offerRunUserJWT(ctx, chat)
	})
}

func TestCallLLMHydrationMovesToOwner(t *testing.T) {
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()
	project := h.CreateTestProject(ctx, uuid.NewString(), uuid.NewString())
	chat := h.CreateTestChat(ctx, uuid.NewString(), project.ID, project.UserID)
	handler := NewCallLLMActivity(CallLLMDeps{Store: catalogpintest.Repo(t, h.Repo())})
	checkOwnerHydration(t, chat, func(token string) {
		input := callLLMInput(chat.ID, chat.ID, "mock-model")
		input.Runtime.UserJWT = token
		var out CallLLMOutput
		// Stop after hydration, before any provider is needed.
		err := h.ExecuteActivity(handler.Execute, input, &out)
		require.ErrorContains(t, err, "cannot call LLM with empty message history")
	})
}
