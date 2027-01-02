// Copyright (c) 2027 Reliant Labs
package questions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
)

// The answer to an ask_user question a run waits for is also a message in the
// question's thread: the run's next turn reads it, and fails without one. The
// question service saves the two together (SaveReply). A server from before it
// did could save an answer and stop before the message, so whoever takes a saved
// answer to its run adds a missing one first (EnsureReply).

// ReplyThreads reads the thread a reply goes to: a missing one is
// svcerr.NotFound.
type ReplyThreads interface {
	GetThread(ctx context.Context, id string) (*db.Thread, error)
}

// ReplyWriter saves a message under a caller-chosen id at most once.
// messagewrite.Service satisfies it.
type ReplyWriter interface {
	SaveMessageToThreadOnce(ctx context.Context, chatID, thread string, role int32, content string, workflowID *string, attachmentIDs []string, displayStyle *int32, messageID string) (*db.Message, bool, error)
}

// replyLookup finds the message that carries an answer. store.QuestionExtStore
// satisfies it.
type replyLookup interface {
	QuestionReplySaved(ctx context.Context, chatID, threadID, messageID, text string, since time.Time) (bool, error)
}

// replies is what EnsureReply reads and writes.
type replies struct {
	threads ReplyThreads
	writer  ReplyWriter
	lookup  replyLookup
}

var errNoReplies = errors.New("questions: this service has no writer for an answer's message")

// replyNamespace names the messages that carry answers.
var replyNamespace = uuid.MustParse("0d0c6c1e-3f0b-4a55-8f0e-7b9f5d1a2c64")

// replyMessageID is the id of the message that carries questionID's answer, so
// the answer has one message however often it is saved.
func replyMessageID(questionID string) string {
	return uuid.NewSHA1(replyNamespace, []byte(questionID)).String()
}

// SaveReply saves the message that carries response to q's thread, if the answer
// has one: response holds text, a run waits for q, an ask_user, and the thread is
// there. Saved again, it writes nothing.
func SaveReply(ctx context.Context, threads ReplyThreads, writer ReplyWriter, q *db.Question, response string) error {
	text := replyText(q, response)
	if text == "" {
		return nil
	}
	// A question asked outside a thread, or whose thread is gone, has no
	// message. A failed read is an error, not a no.
	_, err := threads.GetThread(ctx, q.ThreadID)
	if svcerr.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to read the question's thread: %w", err)
	}
	if _, _, err := writer.SaveMessageToThreadOnce(ctx, q.ChatID, q.ThreadID,
		int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), text, &q.WorkflowID, nil, nil, replyMessageID(q.ID)); err != nil {
		return fmt.Errorf("failed to save the reply message: %w", err)
	}
	return nil
}

// EnsureReply adds the message of q's saved answer if it has none.
func (s *Service) EnsureReply(ctx context.Context, q *db.Question) error {
	if q == nil || q.ResponseData == nil {
		return nil
	}
	text := replyText(q, *q.ResponseData)
	if text == "" {
		return nil
	}
	if s.replies == nil {
		return errNoReplies
	}
	saved, err := s.replies.lookup.QuestionReplySaved(ctx, q.ChatID, q.ThreadID, replyMessageID(q.ID), text, q.CreatedAt)
	if err != nil || saved {
		return err
	}
	// The chat's owner answered when nobody is named: like every message
	// nobody vouches for, theirs then names no author.
	if q.AnsweredBy != nil {
		ctx = db.WithMessageAuthor(ctx, db.MessageAuthor{UserID: *q.AnsweredBy})
	}
	return SaveReply(ctx, s.replies.threads, s.replies.writer, q, *q.ResponseData)
}

// replyText is the text of the message that carries response to q, or "" when it
// has none.
func replyText(q *db.Question, response string) string {
	if response == "" || q.Async || q.ThreadID == "" || !isAskUser(q.Metadata) {
		return ""
	}
	var fields map[string]interface{}
	if err := json.Unmarshal([]byte(response), &fields); err != nil {
		return response
	}
	for _, key := range []string{"reply", "text"} {
		if text, _ := fields[key].(string); text != "" {
			return text
		}
	}
	// The web client's ask_user form submits {"answers":[{question, selected,
	// freetext}]}, the shape parseQuestionResponse
	// (inline_workflow_executor.go) reads for has_feedback. The two must agree:
	// whenever the workflow sees feedback and loops into another LLM call, a
	// user message MUST exist in the thread, or the next call fails with
	// "conversation history ends with assistant message" and retries to
	// exhaustion.
	return formatAnswersReply(response)
}

// isAskUser reports whether metadata is an ask_user question's.
func isAskUser(metadata *string) bool {
	if metadata == nil {
		return false
	}
	var m struct {
		Type string `json:"type"`
	}
	return json.Unmarshal([]byte(*metadata), &m) == nil && m.Type == "ask_user"
}

// formatAnswersReply extracts a user-visible reply from the ask_user answers
// payload. Mirrors parseQuestionResponse's feedback semantics: a bare
// "Continue" selection with no freetext is not feedback and yields "" (no
// message saved — the workflow exits its loop without another LLM call).
// Unlike the workflow (which only consumes the first answer), all answered
// questions are preserved in the saved message.
func formatAnswersReply(responseData string) string {
	var payload struct {
		Answers []struct {
			Question string   `json:"question"`
			Selected []string `json:"selected"`
			Freetext string   `json:"freetext"`
		} `json:"answers"`
	}
	if err := json.Unmarshal([]byte(responseData), &payload); err != nil || len(payload.Answers) == 0 {
		return ""
	}

	var parts []string
	for _, a := range payload.Answers {
		answer := a.Freetext
		if answer == "" {
			selected := make([]string, 0, len(a.Selected))
			for _, s := range a.Selected {
				if s != "Continue" {
					selected = append(selected, s)
				}
			}
			answer = strings.Join(selected, ", ")
		}
		if answer == "" {
			continue
		}
		if a.Question != "" && len(payload.Answers) > 1 {
			parts = append(parts, a.Question+": "+answer)
		} else {
			parts = append(parts, answer)
		}
	}
	return strings.Join(parts, "\n")
}
