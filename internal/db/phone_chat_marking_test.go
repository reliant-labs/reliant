// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// Marking finds the chats a voice call started and nothing else: the exact
// message, first in the chat, from the start that made it. It goes in batches,
// and a second run finds nothing left.
func TestMarkPhoneChats(t *testing.T) {
	t.Parallel()

	repo, raw, cleanup := SetupTestDBWithRawDB(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Now().UTC()
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := raw.Exec(q, args...)
		require.NoError(t, err, q)
	}
	type said struct {
		role int
		text string
	}
	person, agent := 1, 2
	call := said{person, core.PhoneChatOpening}
	// chat is one as an earlier release left it: not marked.
	chat := func(id, prompt string, origin core.ChatOrigin, kind string, messages ...said) {
		t.Helper()
		createActivityTestChat(t, repo, id)
		setTestChatOrigin(t, repo, id, origin)
		exec(`UPDATE chats SET workflow_id = $1 WHERE id = $1`, id)
		if kind != "" {
			exec(`INSERT INTO trigger_events (id, user_id, kind, dedupe_key, occurred_at, payload, outcome, chat_id, created_at)
			      VALUES ('e-' || $1::text, 'test-user', $2, $1::text, $4, jsonb_build_object('start', jsonb_build_object('prompt', $3::text), 'message_count', 1, 'attachment_count', 0), 'launched', $1::text, $4)`, id, kind, prompt, now)
		}
		exec(`INSERT INTO context_windows (id, thread_id, sequence, created_at) VALUES ($1 || '-cw', $1, 1, $2)`, id, now)
		for i, m := range messages {
			message := fmt.Sprintf("%s-m%d", id, i)
			exec(`INSERT INTO messages (id, chat_id, ordinal, thread_id, context_window_id, role, created_at, updated_at, seq)
			      VALUES ($1, $2, $3, $2, $2 || '-cw', $4, $5, $5, $3)`, message, id, i+1, m.role, now)
			exec(`INSERT INTO message_content_blocks (id, message_id, "position", block_type, content, created_at, updated_at)
			      VALUES ($1 || '-b', $1, 0, 1, $2, $3, $3)`, message, m.text, now)
		}
	}
	chat("a-call", call.text, core.ChatOriginUser, "chat.start", call, said{agent, "ok"})
	chat("b-renamed", call.text, core.ChatOriginUser, "chat.start", call)
	exec(`UPDATE chats SET title = 'Holiday plans' WHERE id = 'b-renamed'`)
	chat("c-typed", "hello", core.ChatOriginUser, "chat.start", said{person, "hello"})
	exec(`UPDATE chats SET title = 'Voice call · Dec 21' WHERE id = 'c-typed'`)
	chat("d-typed-later", "hello", core.ChatOriginUser, "chat.start", said{person, "hello"}, call)
	chat("e-longer", call.text+" Why?", core.ChatOriginUser, "chat.start", said{person, call.text + " Why?"})
	chat("f-agent-said-it", "hello", core.ChatOriginUser, "chat.start", said{agent, call.text})
	chat("g-copy", "", core.ChatOriginUser, "", call, said{agent, "ok"})
	chat("h-automation", call.text, core.ChatOriginAutomation, "schedule", call)
	chat("i-extra-block", call.text, core.ChatOriginUser, "chat.start", call)
	exec(`INSERT INTO message_content_blocks (id, message_id, "position", block_type, content, created_at, updated_at)
	      VALUES ('extra', 'i-extra-block-m0', 1, 1, 'beside the bootstrap', $1, $1)`, now)
	chat("j-multiple-inputs", call.text, core.ChatOriginUser, "chat.start", call)
	exec(`UPDATE trigger_events SET payload = jsonb_set(payload, '{message_count}', '2') WHERE chat_id = 'j-multiple-inputs'`)
	chat("k-attachment", call.text, core.ChatOriginUser, "chat.start", call)
	exec(`UPDATE trigger_events SET payload = jsonb_set(payload, '{attachment_count}', '1') WHERE chat_id = 'k-attachment'`)
	chat("l-missing-counts", call.text, core.ChatOriginUser, "chat.start", call)
	exec(`UPDATE trigger_events SET payload = payload #- '{message_count}' #- '{attachment_count}' WHERE chat_id = 'l-missing-counts'`)
	chat("z-call", call.text, core.ChatOriginUser, "chat.start", call)

	pass := func() (marked int) {
		t.Helper()
		after := ""
		for batches := 0; ; batches++ {
			require.Less(t, batches, 20, "marking did not end")
			last, n, err := store.MarkPhoneChats(ctx, repo.ORM(), after, 2)
			require.NoError(t, err)
			marked += n
			if last == "" {
				return marked
			}
			require.Greater(t, last, after)
			after = last
		}
	}
	assert.Equal(t, 3, pass())
	var phone []string
	rows, err := raw.Query(`SELECT id FROM chats WHERE phone_chat ORDER BY id`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		phone = append(phone, id)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{"a-call", "b-renamed", "z-call"}, phone)
	assert.Zero(t, pass(), "nothing is left to mark")

	// A server of the previous release goes on creating them during a rollout.
	chat("m-meanwhile", call.text, core.ChatOriginUser, "chat.start", call)
	assert.Equal(t, 1, pass())
}
