package question

import (
	"fmt"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	reliantv1connect "github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/config"
)

// Deps holds dependencies for the question service. The composition graph
// constructs it (internal/app/compose.go). The rpc methods on *Service are
// where this service's logic lives; see the forge `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config

	// Repo reads and resolves questions and the chats that own them.
	Repo Repository
	// Writer persists a user's reply to an authorized question.
	Writer MessageWriter
	// Refetch tells the user\'s clients to re-read what a write changed
	// (UserRefetch, deps.go).
	Refetch UserRefetch
	// ChatRows and ChatViews read the chat a question belongs to
	// (store.ChatExtStore, store.ChatsWithActivityExtStore).
	ChatRows  ChatRows
	ChatViews ChatViews
	// Attendance tells an automation's chat from a person's, for which answers
	// hand the run a sign-in (ChatAttendance, deps.go).
	Attendance ChatAttendance
	// Questions lists the questions a chat or a user has open.
	Questions Questions
	// Resolver resolves a question (Resolver, deps.go).
	Resolver Resolver
	// Mailbox queues an answer given behind a blocking question (Mailbox,
	// deps.go).
	Mailbox Mailbox
	// Signals delivers a resolved question to the workflow parked on it.
	Signals Signaler
	// Messages delivers the answer to an async question to the thread that
	// asked it, as a message from the user. It is the chat service: taking
	// its send paths rather than rebuilding them is what makes the answer
	// behave exactly like a message the user typed to that thread.
	Messages Messenger
	// Collaboration gates chat collaboration (chat_collaboration.enabled):
	// only with it set may a chat's reply and manage members answer its
	// questions. nil is off: the owner answers alone, as before.
	// forge:optional-dep
	Collaboration *configv1.ChatCollaborationConfig
	// Replies refuses a member's answer to a chat on the owner's own
	// account, and names who an answer is from. Without it a member's answer
	// is refused (fail closed) and answers record no author.
	// forge:optional-dep
	Replies ReplyGate
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("question: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("question: Deps.Config is required")
	}
	if d.Repo == nil {
		return fmt.Errorf("question: Deps.Repo is required")
	}
	if d.Writer == nil {
		return fmt.Errorf("question: Deps.Writer is required")
	}
	if d.Refetch == nil {
		return fmt.Errorf("question: Deps.Refetch is required")
	}
	if d.ChatRows == nil {
		return fmt.Errorf("question: Deps.ChatRows is required")
	}
	if d.ChatViews == nil {
		return fmt.Errorf("question: Deps.ChatViews is required")
	}
	if d.Attendance == nil {
		return fmt.Errorf("question: Deps.Attendance is required")
	}
	if d.Resolver == nil {
		return fmt.Errorf("question: Deps.Resolver is required")
	}
	if d.Questions == nil {
		return fmt.Errorf("question: Deps.Questions is required")
	}
	if d.Mailbox == nil {
		return fmt.Errorf("question: Deps.Mailbox is required")
	}
	if d.Signals == nil {
		return fmt.Errorf("question: Deps.Signals is required")
	}
	if d.Messages == nil {
		return fmt.Errorf("question: Deps.Messages is required")
	}
	return nil
}

// Service implements the question Connect RPC service.
type Service struct {
	reliantv1connect.UnimplementedQuestionServiceHandler
	deps Deps
}

// New creates a new question service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "question"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewQuestionServiceHandler(s, opts...)
	mux.Handle(path, handler)
}

// RegisterHTTP registers plain HTTP handlers (callbacks, REST endpoints)
// outside Connect RPC. The stack provides recovery/logging/audit; auth is
// per-route. Override to add endpoints — forge.yaml webhooks are wired
// automatically (do not call RegisterWebhookRoutes here). See the forge
// `api` skill.
func (s *Service) RegisterHTTP(_ *http.ServeMux, _ func(http.Handler) http.Handler) {
	// No HTTP endpoints by default. Example:
	//   mux.Handle("POST /api/callbacks/oauth", stack(http.HandlerFunc(s.HandleOAuthCallback)))
}

// Ensure the generated protobuf package import remains referenced even before methods exist.
var _ = pb.File_reliant_v1_question_proto
