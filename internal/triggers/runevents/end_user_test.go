// Copyright (c) 2026 Reliant Labs
package runevents

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// chatStore is a MockStore that also reads the run's chat.
type chatStore struct {
	*MockStore
	chat core.Chat
}

func (s chatStore) GetChat(context.Context, string) (*core.Chat, error) { return &s.chat, nil }

// Every run event says whether its run was for an end user, from the chat.
func TestRunEventsSayWhetherTheRunWasForAnEndUser(t *testing.T) {
	t.Parallel()
	endUser := "eu-1"
	for name, tc := range map[string]struct {
		endUser *string
		want    bool
		fields  []any
	}{
		"the owner's run":   {fields: []any{}},
		"an end user's run": {endUser: &endUser, want: true, fields: []any{"summary", "prompt", "error", "chat_title"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var written []*core.RunEvent
			store := chatStore{chat: core.Chat{ID: "c", UserID: "u", EndUserID: tc.endUser}, MockStore: &MockStore{
				HasEnabledTriggerOfKindFunc:   func(context.Context, string, core.TriggerKind) (bool, error) { return true, nil },
				LockChatForRunEventFunc:       func(context.Context, string) error { return nil },
				CountOtherPendingBlockersFunc: func(context.Context, string, string) (int, error) { return 0, nil },
				CreateRunEventFunc: func(_ context.Context, ev *core.RunEvent) (bool, error) {
					written = append(written, ev)
					return true, nil
				},
			}}
			_, err := EmitTerminal(context.Background(), store, Terminal{ChatID: "c", RunID: "r", Outcome: core.RunEventFailed}, time.Now())
			require.NoError(t, err)
			_, err = EmitBlocked(context.Background(), store, Blocked{ChatID: "c", BlockerKind: "question", BlockerID: "q"}, time.Now())
			require.NoError(t, err)
			require.Len(t, written, 2)
			for _, ev := range written {
				assert.Equal(t, tc.want, ev.Payload[EndUserRunKey], ev.Outcome)
				assert.Equal(t, tc.fields, ev.Payload[EndUserFieldsKey], ev.Outcome)
			}
		})
	}
}
