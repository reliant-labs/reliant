// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

type blockReads struct {
	Node     string       `json:"Node Type"`
	Relation string       `json:"Relation Name"`
	Rows     float64      `json:"Actual Rows"`
	Loops    float64      `json:"Actual Loops"`
	Removed  float64      `json:"Rows Removed by Filter"`
	Plans    []blockReads `json:"Plans"`
}

// of is how many content blocks the plan read, and whether it read the whole
// table to do it.
func (n blockReads) of() (read float64, scanned bool) {
	if n.Relation == "message_content_blocks" {
		read, scanned = (n.Rows+n.Removed)*n.Loops, n.Node == "Seq Scan"
	}
	for _, child := range n.Plans {
		childRead, childScanned := child.of()
		read, scanned = read+childRead, scanned || childScanned
	}
	return read, scanned
}

// Nothing indexes a block's content, so which files a chat's history holds is
// read from the chat's windows outward. A read that started from the blocks
// would read every chat's: the blocks read must be the asked chat's own.
func TestChatHeldAttachmentsReadsOnlyTheChatsBlocks(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	// c0 has 20 messages; a hundred other chats have 20,000 between them.
	mustExec(t, env, `INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
		SELECT 'c' || n, 't', $1, $2, now(), now(), now() FROM generate_series(0, 100) n`, storetest.SeedProjectID, storetest.SeedUserID)
	mustExec(t, env, `INSERT INTO threads (id, chat_id, origin, created_at) SELECT id, id, 'main', now() FROM chats`)
	mustExec(t, env, `INSERT INTO context_windows (id, thread_id, sequence, created_at) SELECT id, id, 0, now() FROM threads`)
	mustExec(t, env, `INSERT INTO messages (id, chat_id, thread_id, context_window_id, ordinal, seq, role, created_at, updated_at)
		SELECT 'c' || n || '-' || m, 'c' || n, 'c' || n, 'c' || n, m, m, 2, now(), now()
		FROM generate_series(0, 100) n, generate_series(1, CASE WHEN n = 0 THEN 20 ELSE 200 END) m`)
	mustExec(t, env, `INSERT INTO message_content_blocks (id, message_id, position, block_type, content, created_at, updated_at)
		SELECT id, id, 0, 1, repeat('x', 200), now(), now() FROM messages`)
	mustExec(t, env, `UPDATE message_content_blocks SET block_type = 4, content = 'held' WHERE id = 'c0-7'`)

	explain := func(when string) {
		t.Helper()
		args := []any{"c0", orm.Arg([]string{"held", "not-held"}), 4, 6, 7}
		var held []string
		require.NoError(t, env.ORM.Bun().NewRaw(store.ChatHeldAttachmentsSQL, args...).Scan(ctx, &held))
		require.Equal(t, []string{"held"}, held, when)
		var lines []string
		require.NoError(t, env.ORM.Bun().NewRaw(`EXPLAIN (ANALYZE, TIMING OFF, FORMAT JSON) `+store.ChatHeldAttachmentsSQL, args...).Scan(ctx, &lines))
		var plan []struct{ Plan blockReads }
		require.NoError(t, json.Unmarshal([]byte(strings.Join(lines, "\n")), &plan))
		read, scanned := plan[0].Plan.of()
		if scanned || read == 0 || read > 40 {
			t.Errorf("%s: %.0f content blocks read (whole table scanned: %t), want the chat's 20. Plan:\n%s", when, read, scanned, strings.Join(lines, "\n"))
		}
	}
	explain("before ANALYZE")
	mustExec(t, env, `ANALYZE chats, threads, context_windows, messages, message_content_blocks`)
	explain("after ANALYZE")
}
