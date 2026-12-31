// Copyright (c) 2025 Reliant Labs
package activities

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/interceptor"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// The "<node>-save" step row stores the id of the message its save wrote and
// not the message, so that id has to name a message that is there after the
// activity's retries replaced, kept or followed it.

// saveStepRow is one "call_llm-save" row joined to the message it names.
type saveStepRow struct {
	attempt   int
	messageID string
	text      string // the named message's text now; "" when there is none
	toolCalls int    // the row's tool_call_count
}

func (r *msgRig) saveStepRows() []saveStepRow {
	rows, err := r.repo.ORM().Query(context.Background(), `
SELECT se.attempt, coalesce(se.saved_message_id, ''),
       coalesce((SELECT string_agg(b.content, ' ' ORDER BY b.position) FROM message_content_blocks b
                 WHERE b.message_id = m.id AND coalesce(b.tool_call_id, '') = ''), ''),
       coalesce((se.output_json::jsonb->>'tool_call_count')::int, 0)
FROM step_executions se LEFT JOIN messages m ON m.id = se.saved_message_id
WHERE se.workflow_id = $1 AND se.step_id = 'call_llm-save' AND se.attempt IS NOT NULL
  AND se.loop_iteration = 0
ORDER BY se.attempt, se.created_at, se.id`, r.chat)
	require.NoError(r.t, err)
	defer rows.Close()
	var out []saveStepRow
	for rows.Next() {
		var x saveStepRow
		require.NoError(r.t, rows.Scan(&x.attempt, &x.messageID, &x.text, &x.toolCalls))
		out = append(out, x)
	}
	require.NoError(r.t, rows.Err())
	return out
}

func (r *msgRig) assistantIDs() []string {
	var ids []string
	for _, row := range r.rows() {
		if row.role == "2" {
			ids = append(ids, row.id)
		}
	}
	return ids
}

func TestSaveStepRowNamesTheMessageLeftByARetry(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")

	// forkAtReply makes attempt 1's reply one that has to stay.
	forkAtReply := func(t *testing.T, r *msgRig) {
		rows := r.rows()
		_, err := rowreads.Of(r.repo).CreateThread(context.Background(), &db.Thread{ID: "fork-" + r.chat, ChatID: r.chat,
			ParentThreadID: &r.chat, ForkAtMessageID: &rows[len(rows)-1].id})
		assert.NoError(t, err)
	}

	// The later attempt replaces the reply in place. The earlier attempt's row
	// keeps its own count, of a call the message no longer makes.
	t.Run("replaced", func(t *testing.T) {
		r := newMsgRigFrom(t, answeredTurn, []interceptor.WorkerInterceptor{&lostReport{}},
			msgTurn{text: "attempt 1", call: true, callID: "first"}, msgTurn{text: "attempt 2"})
		require.Equal(t, "attempt 2", r.answer(r.start()))
		ids := r.assistantIDs()
		require.Len(t, ids, 1)
		assert.Equal(t, []saveStepRow{
			{attempt: 1, messageID: ids[0], text: "attempt 2", toolCalls: 1},
			{attempt: 2, messageID: ids[0], text: "attempt 2"},
		}, r.saveStepRows())
		// The replaced reply is no longer a message; the record of it is the
		// earlier attempt's own call_llm row.
		var replaced string
		require.NoError(t, r.repo.ORM().QueryRow(context.Background(), `SELECT output_json::jsonb->>'response_text'
FROM step_executions WHERE workflow_id = $1 AND step_id = 'call_llm' AND attempt = 1 AND loop_iteration = 0`, r.chat).Scan(&replaced))
		assert.Equal(t, "attempt 1", replaced)
	})

	for name, c := range map[string]struct {
		second string
		want   func(ids []string) []saveStepRow
	}{
		// The reply has to stay and says the same: the retry's save keeps it.
		"kept": {second: "attempt 1", want: func(ids []string) []saveStepRow {
			return []saveStepRow{{attempt: 1, messageID: ids[0], text: "attempt 1"}, {attempt: 2, messageID: ids[0], text: "attempt 1"}}
		}},
		// The reply has to stay and says something else: the retry's reply is
		// a message of its own, which its row names.
		"saved after the kept one": {second: "attempt 2", want: func(ids []string) []saveStepRow {
			return []saveStepRow{{attempt: 1, messageID: ids[0], text: "attempt 1"}, {attempt: 2, messageID: ids[1], text: "attempt 2"}}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			lost := &lostReport{}
			r := newMsgRigFrom(t, answeredTurn, []interceptor.WorkerInterceptor{lost},
				msgTurn{text: "attempt 1"}, msgTurn{text: c.second})
			lost.between = func() { forkAtReply(t, r) }
			require.Equal(t, c.second, r.answer(r.start()))
			ids := r.assistantIDs()
			want := 1
			if c.second != "attempt 1" {
				want = 2
			}
			require.Len(t, ids, want)
			assert.Equal(t, c.want(ids), r.saveStepRows())
		})
	}

	// A cut-off attempt saves a partial and no step row; the finished reply
	// takes the partial's place, under the partial's id.
	t.Run("partial replaced", func(t *testing.T) {
		lost := &lostReport{cancelAt: make(chan struct{})}
		taken := make(chan struct{})
		r := newMsgRigWith(t, []interceptor.WorkerInterceptor{lost}, msgTurn{text: "half", hang: true, taken: taken}, msgTurn{text: "the whole reply"})
		var partial []string
		lost.between = func() { partial = r.assistantIDs() }
		run := r.start()
		testkit.Receive(t, "the activity to take the streamed text", taken, testkit.Within(40*time.Second))
		close(lost.cancelAt)
		r.complete(run)
		require.Len(t, partial, 1)
		require.Equal(t, partial, r.assistantIDs())
		assert.Equal(t, []saveStepRow{{attempt: 2, messageID: partial[0], text: "the whole reply"}}, r.saveStepRows())
	})
}
