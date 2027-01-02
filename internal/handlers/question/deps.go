// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them. rowreads.Repo satisfies Repository.
package question

import (
	"context"
	"time"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/orm"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// Questions lists a chat's or a user's questions. Each takes the chat or user
// the handler already authorized, and fails closed on an empty one.
// store.QuestionExtStore satisfies it.
type Questions interface {
	ListAnswerablePendingQuestionsByChat(ctx context.Context, chatID string) ([]*db.Question, error)
	ListAnswerablePendingQuestionsByUser(ctx context.Context, userID string) ([]*db.Question, error)
	ListAsyncQuestionsByChat(ctx context.Context, chatID string) ([]*db.Question, error)
	PendingQuestionsByThread(ctx context.Context, chatID string) (map[string]*db.Question, error)
}

// ChatRows reads a chat's own row, for the access check. store.ChatExtStore
// satisfies it.
type ChatRows interface {
	GetChatRow(ctx context.Context, id string) (*db.ChatRow, error)
}

// ChatViews reads a chat with its computed state (its main thread), for
// answering an async question. store.ChatsWithActivityExtStore satisfies it.
type ChatViews interface {
	GetChat(ctx context.Context, id string) (*db.Chat, error)
}

// ChatAttendance answers whether nobody attends a chat
// (activities/handlers.Attendance, which satisfies it): one that cannot be
// decided has nobody.
type ChatAttendance interface {
	ChatUnattended(ctx context.Context, chat *db.Chat) bool
}

// Repository is the slice of rowreads.Repo the question handlers use.
type Repository interface {
	GetQuestionByID(ctx context.Context, id string) (*db.Question, error)
	// GetThread answers whether a question's thread can take a message: a
	// missing one is svcerr.NotFound.
	GetThread(ctx context.Context, id string) (*db.Thread, error)
	// RunTx saves an answer and the message that carries it together.
	RunTx(ctx context.Context, policy orm.TxPolicy, f func(ctx context.Context) error) error
}

// MessageWriter saves the user's reply after the question is authorized.
// messagewrite.Service satisfies it.
type MessageWriter interface {
	SaveMessageToThreadOnce(ctx context.Context, chatID, thread string, role int32, content string, workflowID *string, attachmentIDs []string, displayStyle *int32, messageID string) (*db.Message, bool, error)
}

// Resolver resolves a question and announces the chat's activity; AnswerQuestion
// also records who answered, and only a question still pending. The rest is
// the claim an async question's answer holds while it is delivered
// (async_answer.go): the question's answer lock, the claim's steps, and the
// lookups of the messages a claimed answer left. *questions.Service satisfies
// it.
type Resolver interface {
	ResolveQuestion(ctx context.Context, id string, responseData *string) error
	AnswerQuestion(ctx context.Context, id string, responseData *string, answeredBy string) (bool, error)

	LockAsyncAnswer(ctx context.Context, id string) (release func(), err error)
	AsyncAnswerState(ctx context.Context, id string) (*store.AsyncAnswerState, error)
	ClaimAsyncAnswer(ctx context.Context, id, claimedBy string, response *string) (string, error)
	ResolveAsyncAnswerClaim(ctx context.Context, id, token string, responseData *string, answeredBy string) (bool, error)
	SettleAsyncAnswerClaim(ctx context.Context, id, token, chatID string, ids []string, resolveIfLanded bool, responseData *string, answeredBy string) (store.AsyncAnswerSettlement, error)
	AsyncAnswerLandedIDs(ctx context.Context, chatID string, ids []string) ([]string, error)
	ClearUndeliveredAsyncAnswer(ctx context.Context, chatID string, ids []string) (int, error)
	ReclaimRefusedAsyncAnswer(ctx context.Context, chatID, thread string, ids []string) (deleted int, delivered bool, err error)
	// The rest record an answer a node's on_answer: continue question owes
	// its chat, and track the debt (node_answer.go).
	AnswerQuestionOwingDelivery(ctx context.Context, id string, responseData *string, answeredBy string, byPerson bool, lease time.Duration) (bool, error)
	ReopenUndeliveredAnswer(ctx context.Context, id string, recordedAt time.Time) (bool, error)
	SettleAnswerDelivery(ctx context.Context, id string, recordedAt time.Time) error
	RecordAnswerDeliveryRun(ctx context.Context, id string, recordedAt time.Time, runID *string) error
	RetryAnswerDeliveryIn(ctx context.Context, id string, recordedAt time.Time, delay time.Duration) error
	OwedAnswer(ctx context.Context, id string) (*store.DueAnswer, error)
	// EnsureReply adds the message of a saved answer that has none.
	EnsureReply(ctx context.Context, question *db.Question) error
	ClaimDueAnswerDeliveries(ctx context.Context, limit int) ([]store.DueAnswer, error)
}

// Signaler signals a workflow run, resetting an interrupted one so the
// signal still lands. *workflow.PauseService implements it.
type Signaler interface {
	// SignalOpenRun signals a run that is still open and reports whether it
	// was; it resets none.
	SignalOpenRun(ctx context.Context, workflowID, signalName string, signalData interface{}) (bool, error)
	SignalWithRecovery(ctx context.Context, workflowID, signalName string, signalData interface{}, inputUpdate map[string]interface{}) error
	// RefuseWhileHeld refuses while the chat is held, asked before a decision
	// is saved that could then not be delivered.
	RefuseWhileHeld(ctx context.Context, chatID string) error
	// SaveDecision runs save unless the chat is held, and lets no hold begin
	// meanwhile. Nothing is sent inside it.
	SaveDecision(ctx context.Context, chatID string, save func(ctx context.Context) error) error
}

// Messenger sends a user's message to a chat's thread: SendMessage for the
// main thread, SendAgentMessage for a sub-agent's. *chat.Service implements
// it.
type Messenger interface {
	SendMessage(ctx context.Context, req *connect.Request[pb.SendMessageRequest]) (*connect.Response[pb.SendMessageResponse], error)
	SendAgentMessage(ctx context.Context, req *connect.Request[pb.SendAgentMessageRequest]) (*connect.Response[pb.SendAgentMessageResponse], error)
	// SendWritten reports whether a SendMessage under clientMessageID left
	// its message in chat, saved or queued, whatever it went on to return.
	SendWritten(ctx context.Context, chat *db.Chat, clientMessageID string) (bool, error)
}

// Mailbox queues the answer given behind a blocking question and announces it
// to the chat's open clients. *agentmailbox.Mailbox satisfies it.
type Mailbox interface {
	EnqueueAgentMessageOnce(ctx context.Context, msg *db.AgentMessage) (bool, error)
}

// UserRefetch tells a user's clients to re-read data of a given type (a
// user_updates refetch). chatupdates.Service satisfies it.
type UserRefetch interface {
	EmitUserRefetch(ctx context.Context, userID string, refetchType core.RefetchType, opts core.RefetchOpts) error
}

// ReplyGate is what the question service asks the chat service about a
// person answering in someone else's chat (control-plane
// docs/design/chat-collaboration.md §6.1): who an answer's message is
// recorded as from. *chat.Service satisfies it.
type ReplyGate interface {
	ReplyAuthor(ctx context.Context, chat *db.Chat, sender string) db.MessageAuthor
}
