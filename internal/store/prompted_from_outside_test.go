// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"testing"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// What counts as prompting a run from outside it, with each row written the way
// its writer writes it. A wrong "false" lets an injected message accept work
// out of triage, so every shape not known to be the run's own counts.
func TestPromptedFromOutside(t *testing.T) {
	t.Parallel()
	const seedID = "seed"
	background := context.Background()
	user := int32(reliantv1.MessageRole_MESSAGE_ROLE_USER)
	hidden := int32(reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN)
	transcript := int32(reliantv1.DisplayStyle_DISPLAY_STYLE_TRANSCRIPT)
	info := int32(reliantv1.DisplayStyle_DISPLAY_STYLE_INFO)

	// send writes through the path the chat service, the server and the drain
	// save through: the context says who is speaking.
	send := func(ctx context.Context, role int32, style *int32) func(*testing.T, *msgFixture) {
		return func(t *testing.T, f *msgFixture) {
			t.Helper()
			if _, err := messagewrite.Over(f.env.Repo).SaveMessageToThread(ctx, f.chat, f.main, role, "text", nil, nil, style); err != nil {
				t.Fatalf("save: %v", err)
			}
		}
	}
	from := func(kind core.AgentMessageKind) context.Context {
		return db.WithMessageOrigin(background, db.MessageOrigin{ThreadID: "another-thread", Kind: kind})
	}
	// row writes a user row with the columns a case needs.
	row := func(set func(*core.Message)) func(*testing.T, *msgFixture) {
		return func(t *testing.T, f *msgFixture) {
			t.Helper()
			msg := f.msg("row", f.main, f.mainCW0, 50, reliantv1.MessageRole_MESSAGE_ROLE_USER)
			msg.DisplayStyle, msg.ActivityID = nil, nil
			set(msg)
			if err := store.InsertMessage(context.Background(), f.env.ORM, msg); err != nil {
				t.Fatalf("insert: %v", err)
			}
		}
	}
	question := func(status int, withdrawn *string) func(*testing.T, *msgFixture) {
		return func(t *testing.T, f *msgFixture) {
			t.Helper()
			mustExec(t, f.env, `INSERT INTO questions (id, chat_id, workflow_id, temporal_workflow_id, thread_id, step_id, status, created_at, withdrawn_reason)
				VALUES ('q', $1, $1, $1, $1, 'step', $2, now(), $3)`, f.chat, status, withdrawn)
		}
	}
	withdrawn := "no longer needed"

	cases := []struct {
		name  string
		write func(*testing.T, *msgFixture)
		// noSeed reads as a launch that seeded nothing: "" excludes no row.
		noSeed bool
		want   bool
	}{
		{name: "only the seed", want: false},
		{name: "a seed read as none", noSeed: true, want: true},

		{name: "the owner's message", write: send(db.WithMessageAuthor(background, db.MessageAuthor{Name: "Alex"}), user, nil), want: true},
		{name: "a chat member's message", write: send(db.WithMessageAuthor(background, db.MessageAuthor{UserID: "dana", Name: "Dana"}), user, nil), want: true},
		{name: "a machine credential's send, or a later delivery", write: send(background, user, nil), want: true},
		{name: "another run's send_to_run", write: send(from(core.AgentMessageKindRunMessage), user, nil), want: true},
		{name: "a name stamp with no send time", write: row(func(m *core.Message) { m.AuthorName = sp("Alex") }), want: true},
		{name: "a voice call transcript", write: send(background, user, &transcript), want: true},
		{name: "a user row of an unknown style", write: send(background, user, &info), want: true},

		{name: "the run's workflow", write: row(func(m *core.Message) { m.ActivityID = sp("wf-run-7") }), want: false},
		{name: "an empty activity id", write: row(func(m *core.Message) { m.ActivityID = sp("") }), want: true},
		{name: "the server, for the model alone", write: send(background, user, &hidden), want: false},
		{name: "a sub-agent's message", write: send(from(core.AgentMessageKindMessage), user, nil), want: false},
		{name: "a wait's result", write: send(from(core.AgentMessageKindWaitResult), user, nil), want: false},
		{name: "a system note", write: send(background, int32(reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM), nil), want: false},
		{name: "the model's reply", write: send(background, int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), nil), want: false},

		{name: "an open question", write: question(core.QuestionStatusPending, nil), want: false},
		{name: "a withdrawn question", write: question(core.QuestionStatusResolved, &withdrawn), want: false},
		{name: "an answered question", write: question(core.QuestionStatusResolved, nil), want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newMsgFixture(t, "chat-outside")
			seed := f.msg(seedID, f.main, f.mainCW0, 0, reliantv1.MessageRole_MESSAGE_ROLE_USER)
			seed.DisplayStyle, seed.ActivityID = nil, nil
			if err := store.InsertMessage(background, f.env.ORM, seed); err != nil {
				t.Fatalf("seed: %v", err)
			}
			if tc.write != nil {
				tc.write(t, f)
			}
			id := seedID
			if tc.noSeed {
				id = ""
			}
			got, err := store.PromptedFromOutside(background, f.env.ORM, f.chat, id)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			if got != tc.want {
				t.Errorf("prompted from outside = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPromptedFromOutsideNeedsAChat(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	if _, err := store.PromptedFromOutside(context.Background(), env.ORM, "", "seed"); err == nil {
		t.Fatal("no chat read as an answer")
	}
}

// It runs on each call of a work tool, and on a long run the answer is nearly
// always "no", so nothing may be read by walking the chat: the workflow's rows,
// nearly all of them, are never read.
func TestPromptedFromOutsideReadsByIndex(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	for _, chat := range []string{"long", "other"} {
		mustExec(t, env, `INSERT INTO chats (id, title, project_id, user_id, workflow_id, state, created_at, updated_at, last_active)
			VALUES ($1, 'chat', $2, $3, $1, 3, now(), now(), now())`, chat, storetest.SeedProjectID, storetest.SeedUserID)
		mustExec(t, env, `INSERT INTO threads (id, chat_id, origin, created_at) VALUES ($1, $1, 'main', now())`, chat)
		mustExec(t, env, `INSERT INTO context_windows (id, thread_id, sequence, created_at) VALUES ($1, $1, 0, now())`, chat)
		// 40,000 of the workflow's rows, a quarter of them user-role, and 200
		// the server wrote for the model alone.
		mustExec(t, env, `INSERT INTO messages (id, chat_id, thread_id, context_window_id, ordinal, seq, role, activity_id, display_style, created_at, updated_at)
			SELECT $1 || '-' || n, $1, $1, $1, n, n, CASE WHEN n % 4 = 0 THEN 1 ELSE 2 END,
				CASE WHEN n > 200 THEN 'activity-' || n END, CASE WHEN n <= 200 THEN $2::int END, now() + n * interval '1 millisecond', now()
			FROM generate_series(1, 40000) n`, chat, int32(reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN))
	}
	mustExec(t, env, `INSERT INTO questions (id, chat_id, workflow_id, temporal_workflow_id, thread_id, step_id, status, created_at)
		SELECT 'q-' || n, 'other', 'other', 'other', 'other', 'step', 2, now() FROM generate_series(1, 5000) n`)
	mustExec(t, env, `ANALYZE chats, threads, messages, questions`)

	got, err := store.PromptedFromOutside(ctx, env.ORM, "long", "")
	if err != nil || got {
		t.Fatalf("prompted = %v, %v; want false", got, err)
	}
	var raw string
	if err := env.ORM.QueryRow(ctx, `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) `+store.PromptedFromOutsideSQL,
		"long", int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "", int32(reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN),
		int32(core.AgentMessageKindRunMessage), core.QuestionStatusResolved).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var plan []struct{ Plan planNode }
	if err := json.Unmarshal([]byte(raw), &plan); err != nil {
		t.Fatal(err)
	}
	var indexes []string
	for _, match := range regexp.MustCompile(`"Index Name": "([^"]+)"`).FindAllStringSubmatch(raw, -1) {
		indexes = append(indexes, match[1])
	}
	slices.Sort(indexes)
	indexes = slices.Compact(indexes)
	for _, want := range []string{"idx_messages_chat_activity", "idx_messages_chat_author", "idx_messages_chat_owner_turn", "idx_questions_chat_id"} {
		if !slices.Contains(indexes, want) {
			t.Errorf("the plan does not use %s; it uses %v. Plan:\n%s", want, indexes, raw)
		}
	}
	// The 200 hidden rows, and nothing of the other 40,000.
	if read := plan[0].Plan.read(); read > 400 {
		t.Errorf("%.0f rows read of the chat's 40,000, want only its unattributed ones. Plan:\n%s", read, raw)
	}
}
