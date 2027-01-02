// Copyright (c) 2027 Reliant Labs
package question_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/chathold"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// An answer in a held chat is refused before it is recorded: blocking, async and
// a node's question alike stay open.
func TestResolveQuestion_HeldChatKeepsTheQuestionOpen(t *testing.T) {
	t.Parallel()
	for name, shape := range map[string]func(*db.Question){
		"blocking":      func(*db.Question) {},
		"async":         func(q *db.Question) { q.Async = true },
		"recorded only": func(q *db.Question) { q.Async, q.RecordAnswerOnly = true, true },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPendingQuestionFixture(t)
			read := f.repo.GetQuestionByIDFunc
			f.repo.GetQuestionByIDFunc = func(ctx context.Context, id string) (*db.Question, error) {
				q, err := read(ctx, id)
				shape(q)
				return q, err
			}
			f.signals.RefuseWhileHeldFunc = func(_ context.Context, chatID string) error {
				assert.Equal(t, "chat-1", chatID)
				return &chathold.Error{Holds: []core.ChatHold{{Reason: core.ChatHoldOrgSuspended}}}
			}

			_, err := f.resolve(auth.WithCredential(auth.WithUser(context.Background(), "test-user", "authenticated", ""), auth.CredentialSession))

			require.Error(t, err)
			assert.True(t, chathold.Held(err), "err = %v", err)
			for _, write := range []string{"ResolveQuestion", "AnswerQuestion", "ClaimAsyncAnswer", "AnswerQuestionOwingDelivery"} {
				assert.Zero(t, f.resolver.CallCount(write), write)
			}
			assert.Zero(t, f.signals.CallCount("SignalWithRecovery"))
		})
	}
}
