// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// A member's open chat re-reads their mailbox, so the read must not grow with
// the other chats' messages: nothing indexes chat_id.
func TestMemberMailboxReadsOnlyItsChat(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	// Each chat has 100 threads with 5 messages each: delivered, but for one in
	// each thread of the member's, half queued and half undelivered.
	seed := func(from, to int) {
		mustExec(t, env, `INSERT INTO chats (id, title, project_id, user_id, workflow_id, state, created_at, updated_at, last_active)
			SELECT 'c-' || n, 'chat', $1, $2, 'c-' || n, 3, now(), now(), now() FROM generate_series($3::int, $4::int) n`,
			storetest.SeedProjectID, storetest.SeedUserID, from, to)
		mustExec(t, env, `INSERT INTO threads (id, chat_id, origin, created_at)
			SELECT 'c-' || n || '-t-' || th, 'c-' || n, 'spawn', now() FROM generate_series($1::int, $2::int) n, generate_series(1, 100) th`, from, to)
		mustExec(t, env, `INSERT INTO agent_messages (id, chat_id, from_thread_id, to_thread_id, kind, body, status, created_at, delivered_at, author_user_id)
			SELECT 'c-' || n || '-m-' || th || '-' || m, 'c-' || n, 'c-' || n || '-t-' || th, 'c-' || n || '-t-' || th, 5, 'hello',
				CASE WHEN m > 1 THEN 2 WHEN th % 2 = 0 THEN 1 ELSE 3 END, now() + th * interval '1 second', CASE WHEN m > 1 THEN now() END, 'dana'
			FROM generate_series($1::int, $2::int) n, generate_series(1, 100) th, generate_series(1, 5) m`, from, to)
		mustExec(t, env, `ANALYZE chats, threads, agent_messages`)
	}
	measure := func(rows int) {
		t.Helper()
		queued, undelivered, err := store.ListMemberAgentMessages(ctx, env.ORM, "c-1", "dana")
		if err != nil || len(queued) != 50 || len(undelivered) != 50 {
			t.Fatalf("%d queued, %d undelivered, %v; want 50 and 50", len(queued), len(undelivered), err)
		}
		for _, q := range []struct {
			name, sql string
			args      []any
			// most is the chat's own rows the query may read.
			most float64
		}{
			{"list", store.ListMemberAgentMessagesSQL, []any{"c-1", "dana", 50}, 900},
		} {
			var raw string
			if err := env.ORM.QueryRow(ctx, `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) `+q.sql, q.args...).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var plan []struct{ Plan planNode }
			if err := json.Unmarshal([]byte(raw), &plan); err != nil {
				t.Fatal(err)
			}
			if read := plan[0].Plan.read(); read == 0 || read > q.most {
				t.Errorf("%s with %d messages in the table: %.0f rows read, want at most %.0f. Plan:\n%s", q.name, rows, read, q.most, raw)
			}
			if testing.Verbose() {
				lines, err := env.ORM.Query(ctx, `EXPLAIN (ANALYZE, BUFFERS) `+q.sql, q.args...)
				if err != nil {
					t.Fatal(err)
				}
				var out []string
				for lines.Next() {
					var line string
					if err := lines.Scan(&line); err != nil {
						t.Fatal(err)
					}
					out = append(out, line)
				}
				lines.Close()
				t.Logf("%s, %d messages:\n%s", q.name, rows, strings.Join(out, "\n"))
			}
		}
	}
	// Enough rows that reading the whole table is not the cheaper plan, as it
	// is for a small one.
	seed(1, 110)
	measure(55000)
}
