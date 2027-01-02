// Copyright (c) 2025 Reliant Labs
package questions

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// formatAnswersReply must mirror parseQuestionResponse's feedback semantics
// (inline_workflow_executor.go): bare Continue = no feedback = no message.
func TestFormatAnswersReply(t *testing.T) {
	cases := []struct {
		name string
		data string
		want string
	}{
		{"freetext feedback", `{"answers":[{"question":"Q1","selected":[],"freetext":"use dark mode"}]}`, "use dark mode"},
		{"continue only is not feedback", `{"answers":[{"question":"Q1","selected":["Continue"],"freetext":""}]}`, ""},
		{"selection feedback", `{"answers":[{"question":"Q1","selected":["Option B"],"freetext":""}]}`, "Option B"},
		{"continue plus freetext keeps freetext", `{"answers":[{"question":"Q1","selected":["Continue"],"freetext":"but fix the header"}]}`, "but fix the header"},
		{"multiple questions labeled", `{"answers":[{"question":"Color","selected":["Blue"],"freetext":""},{"question":"Tone","selected":[],"freetext":"playful"}]}`, "Color: Blue\nTone: playful"},
		{"empty answers", `{"answers":[]}`, ""},
		{"not the answers shape", `{"foo":"bar"}`, ""},
		{"invalid json", `not json`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatAnswersReply(tc.data); got != tc.want {
				t.Errorf("formatAnswersReply(%s) = %q, want %q", tc.data, got, tc.want)
			}
		})
	}
}

func TestReplyText(t *testing.T) {
	askUser, node := `{"type":"ask_user"}`, `{"title":"Ship it?"}`
	const bold = `{"answers":[{"question":"Which style?","selected":["Bold"]}]}`
	for name, tc := range map[string]struct {
		q        db.Question
		response string
		want     string
	}{
		"a choice":                   {db.Question{ThreadID: "t", Metadata: &askUser}, bold, "Bold"},
		"a reply":                    {db.Question{ThreadID: "t", Metadata: &askUser}, `{"reply":"yes","text":"no"}`, "yes"},
		"a text":                     {db.Question{ThreadID: "t", Metadata: &askUser}, `{"text":"yes"}`, "yes"},
		"not JSON":                   {db.Question{ThreadID: "t", Metadata: &askUser}, "yes", "yes"},
		"a bare Continue":            {db.Question{ThreadID: "t", Metadata: &askUser}, `{"answers":[{"selected":["Continue"]}]}`, ""},
		"closed with its run":        {db.Question{ThreadID: "t", Metadata: &askUser}, `{"action":"terminated","reason":"workflow terminated by operator"}`, ""},
		"nothing":                    {db.Question{ThreadID: "t", Metadata: &askUser}, "", ""},
		"asked outside a thread":     {db.Question{Metadata: &askUser}, bold, ""},
		"nobody waits for it":        {db.Question{ThreadID: "t", Metadata: &askUser, Async: true}, bold, ""},
		"a node's, of another type":  {db.Question{ThreadID: "t", Metadata: &node}, bold, ""},
		"a node's, with no metadata": {db.Question{ThreadID: "t"}, bold, ""},
	} {
		assert.Equal(t, tc.want, replyText(&tc.q, tc.response), name)
	}
}

// A saved answer gets its message once. One an older server wrote, under an id of
// its own, counts; the same words from before the question, in another thread or
// from an agent do not.
func TestEnsureReply(t *testing.T) {
	const bold = `{"answers":[{"question":"Which style?","selected":["Bold"]}]}`
	for name, tc := range map[string]struct {
		thread, answer, answeredBy string
		// before is what the chat holds already.
		before func(ctx context.Context, w messagewrite.Service, chatID string, age func(string)) error
		want   int
	}{
		"missing":            {answer: bold, want: 1},
		"a member's":         {answer: bold, answeredBy: "dana", want: 1},
		"a bare Continue":    {answer: `{"answers":[{"selected":["Continue"]}]}`},
		"its thread is gone": {thread: "gone", answer: bold},
		"an older server's": {answer: bold, want: 1, before: func(ctx context.Context, w messagewrite.Service, chatID string, _ func(string)) error {
			_, err := w.SaveMessageToThread(ctx, chatID, chatID, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "Bold", &chatID, nil, nil)
			return err
		}},
		"the same words before the question": {answer: bold, want: 2, before: func(ctx context.Context, w messagewrite.Service, chatID string, age func(string)) error {
			m, err := w.SaveMessageToThread(ctx, chatID, chatID, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "Bold", &chatID, nil, nil)
			if err == nil {
				age(m.ID)
			}
			return err
		}},
		"the same words in another thread": {answer: bold, want: 2, before: func(ctx context.Context, w messagewrite.Service, chatID string, _ func(string)) error {
			_, err := w.SaveMessageToThread(ctx, chatID, "other", int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "Bold", &chatID, nil, nil)
			return err
		}},
		"the same words from the model": {answer: bold, want: 2, before: func(ctx context.Context, w messagewrite.Service, chatID string, _ func(string)) error {
			_, err := w.SaveMessageToThread(ctx, chatID, chatID, int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), "Bold", &chatID, nil, nil)
			return err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			tree := newQuestionTree(t)
			ctx := context.Background()
			_, err := rowreads.Of(tree.repo).CreateThread(ctx, &db.Thread{ID: "other", ChatID: tree.chatID, CreatedAt: time.Now().UTC()})
			require.NoError(t, err)
			if tc.thread == "" {
				tc.thread = tree.chatID
			}
			metadata := `{"type":"ask_user"}`
			require.NoError(t, tree.svc.CreateQuestion(ctx, &db.Question{ID: "q", ChatID: tree.chatID, WorkflowID: tree.chatID, ThreadID: tc.thread,
				StepID: "ask", Status: db.QuestionStatusPending, Metadata: &metadata, CreatedAt: time.Now().UTC()}))
			if tc.before != nil {
				require.NoError(t, tc.before(ctx, messagewrite.Over(tree.repo), tree.chatID, func(id string) {
					_, err := tree.repo.ORM().Exec(ctx, `UPDATE messages SET created_at = created_at - interval '1 hour' WHERE id = $1`, id)
					require.NoError(t, err)
				}))
			}
			answered, err := tree.svc.AnswerQuestion(ctx, "q", &tc.answer, tc.answeredBy)
			require.NoError(t, err)
			require.True(t, answered)

			for range 2 {
				q, err := rowreads.Of(tree.repo).GetQuestionByID(ctx, "q")
				require.NoError(t, err)
				require.NoError(t, tree.svc.EnsureReply(ctx, q))
			}
			var authors []string
			require.NoError(t, tree.repo.ORM().Bun().NewRaw(`SELECT COALESCE(author_user_id, '') FROM messages WHERE chat_id = ? ORDER BY seq`, tree.chatID).Scan(ctx, &authors))
			require.Len(t, authors, tc.want)
			if tc.want > 0 {
				assert.Equal(t, tc.answeredBy, authors[len(authors)-1])
			}
		})
	}
}
