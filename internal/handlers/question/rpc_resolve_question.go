package question

import (
	"context"
	"encoding/json"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
)

// ResolveQuestion resolves a pending question with the user's answer
func (s *Service) ResolveQuestion(
	ctx context.Context,
	req *connect.Request[reliantv1.ResolveQuestionRequest],
) (*connect.Response[reliantv1.ResolveQuestionResponse], error) {
	if req.Msg.QuestionId == "" {
		return nil, svcerr.InvalidArgument("question_id is required")
	}
	if req.Msg.Action == "" {
		return nil, svcerr.InvalidArgument("action is required")
	}
	// A machine-bound credential (a daemon's, or one exchanged from it) is
	// what an agent's run executes with, so it never answers a question: an
	// agent must not answer what its own run asked a person. A person's own
	// access token still does (the CLI's `workflow supervise answer`, the
	// SDK's Gates.Answer, the questions:answer scope), and a service account
	// never reaches here (the service-account allowlist). Refused before
	// anything is read, as approvals are.
	if err := auth.RequireNotMachineBound(ctx, "answer a question"); err != nil {
		return nil, err
	}

	// Look up the question
	question, err := s.deps.Repo.GetQuestionByID(ctx, req.Msg.QuestionId)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get question"))
	}
	if question == nil {
		return nil, svcerr.NotFound("question")
	}

	// Ownership is transitive through the chat: resolving a question signals
	// the chat's workflow, so a question id alone is not an authorization. A
	// foreign question is NotFound, never PermissionDenied — no cross-tenant
	// existence oracle.
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok || userID == "" {
		return nil, svcerr.Unauthenticated("user ID not found in context")
	}
	chat, err := s.deps.ChatViews.GetChat(ctx, question.ChatID)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get question"))
	}
	// With collaboration on, a chat's reply and manage members answer too
	// (control-plane docs/design/chat-collaboration.md §2.3); a view-level
	// member, an org-wide viewer and everyone else are NotFound.
	if !s.mayAnswer(ctx, userID, chat) {
		return nil, svcerr.NotFound("question")
	}

	if question.Status != db.QuestionStatusPending {
		// A node's on_answer: continue question answers for itself: the same
		// answer again also sends it, while it is still owed (node_answer.go).
		// An agent's async question has no debt (async_answer.go).
		if repeatsNodeAnswer(chat, question, userID, req.Msg.GetResponseData()) {
			return s.answerNodeAgain(ctx, chat, question)
		}
		// The same answer sent twice to an async question (a double click,
		// a second device) finds it resolved with exactly that answer, which
		// is what the sender asked for; nothing more is done.
		if question.Async && !question.RecordAnswerOnly {
			_, resp, err := s.finishedAsyncAnswer(question.Status, question.ResponseData, question.AnsweredBy,
				question.WithdrawnReason, s.answeredBy(chat, userID), optionalResponse(req.Msg.GetResponseData()))
			return resp, err
		}
		return nil, svcerr.FailedPrecondition("question already resolved")
	}
	return s.resolvePending(ctx, chat, question, userID, req.Msg.Action, req.Msg.GetResponseData())
}

// resolvePending answers question, which is pending, in chat, as userID may:
// recorded for an async ask_question node, messaged to its thread for any
// other async question, else resolved and signalled to the run waiting on
// it. It is ResolveQuestion's resolution and Reliant Engine's
// (AnswerAsEndUser): the run resumes the same way whoever answered.
func (s *Service) resolvePending(
	ctx context.Context,
	chat *db.Chat,
	question *db.Question,
	userID, action, response string,
) (*connect.Response[reliantv1.ResolveQuestionResponse], error) {
	// Nothing is saved in a held chat: the question stays open.
	if err := s.deps.Signals.RefuseWhileHeld(ctx, chat.ID); err != nil {
		return nil, err
	}

	// A member's answer is recorded as theirs: the question's answered_by,
	// and the author of any message it saves (chat-collaboration.md §6.1).
	// Only collaboration lets a member this far (mayAnswer). Unable to
	// record who answered, a member's answer is refused: it would read as
	// the owner's.
	if !authz.IsChatOwner(userID, chat) && s.deps.Replies == nil {
		return nil, svcerr.NotFound("question")
	}
	if s.deps.Replies != nil {
		ctx = db.WithMessageAuthor(ctx, s.deps.Replies.ReplyAuthor(ctx, chat, userID))
	}

	// An async ask_question node's question with on_answer: record (the
	// default): the node reads the answer from the row on a later run, so it
	// is recorded and messaged to nobody — a message would restart the
	// automation's finished chat run.
	if question.Async && question.RecordAnswerOnly {
		return s.recordAsyncAnswer(ctx, chat, question, userID, response)
	}

	// A node's on_answer: continue question: the answer is recorded before
	// the message that makes a run read it is sent (node_answer.go).
	if isNodeQuestion(question) {
		return s.resolveNodeContinueAnswer(ctx, chat, question, userID, response)
	}

	// Nothing waits on an async question: its answer is a message to the
	// thread that asked.
	if question.Async {
		return s.resolveAsyncQuestion(ctx, chat, question, userID, response)
	}

	// Resolve the question in the database
	var responseData *string
	if response != "" {
		responseData = &response
	}

	resolved, err := s.resolve(ctx, chat, question.ID, responseData, userID)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to resolve question"))
	}
	if !resolved {
		// Another person's answer resolved it first: theirs is the one
		// recorded and signalled, and nothing of this one is saved.
		return nil, svcerr.FailedPrecondition("question already resolved")
	}

	// For "reply" action with response_data and ask_user metadata: save user message to thread
	if action == "reply" && responseData != nil && question.Metadata != nil {
		if isAskUserQuestion(question.Metadata) {
			if err := s.saveUserReplyMessage(ctx, question, *responseData); err != nil {
				logging.WarnContext(ctx, "[Question] Failed to save user reply message", "error", err, "questionID", question.ID)
			}
		}
	}

	// Signal the Temporal workflow, handing the run the owner's current
	// sign-in when the owner answered (auth.OwnerSession) and may hand it
	// (auth.WithHandedSession).
	ctx, _ = auth.WithHandedSession(ctx, chat.UserID, s.deps.Attendance.ChatUnattended(ctx, chat))
	signal := map[string]interface{}{
		"status":        "resolved",
		"response_data": stringPtrToString(responseData),
	}
	if session := auth.OwnerSession(ctx, chat.UserID); session != "" {
		signal[auth.SessionSignalKey] = session
	}
	s.signalQuestion(ctx, question, signal)

	return connect.NewResponse(&reliantv1.ResolveQuestionResponse{
		Success: true,
	}), nil
}

// resolve resolves the question id with responseData as userID's answer,
// and reports whether it did. With collaboration on, the answer is recorded
// as the answerer's (questions.answered_by; NULL for the chat's owner) and
// only a question still pending is answered, so of two people answering
// exactly one wins (chat-collaboration.md §6.1, §7). Off, only the owner
// answers and the question resolves as it always has.
func (s *Service) resolve(ctx context.Context, chat *db.Chat, id string, responseData *string, userID string) (bool, error) {
	if !s.deps.Collaboration.GetEnabled() {
		return true, s.deps.Resolver.ResolveQuestion(ctx, id, responseData)
	}
	answeredBy := ""
	if !authz.IsChatOwner(userID, chat) {
		answeredBy = userID
	}
	return s.deps.Resolver.AnswerQuestion(ctx, id, responseData, answeredBy)
}

// mayAnswer reports whether userID may answer chat's questions: its owner,
// and with chat collaboration on a member holding reply or manage.
func (s *Service) mayAnswer(ctx context.Context, userID string, chat *db.Chat) bool {
	if s.deps.Collaboration.GetEnabled() {
		return authz.CanReplyChat(ctx, userID, chat)
	}
	return authz.CanOwnChat(ctx, userID, chat)
}

// signalQuestion sends a signal to the workflow using PauseService.SignalWithRecovery
func (s *Service) signalQuestion(ctx context.Context, question *db.Question, signalData map[string]interface{}) {
	if question.TemporalWorkflowID == "" {
		logging.WarnContext(ctx, "[Question] No temporal_workflow_id on question, cannot signal", "questionID", question.ID)
		return
	}
	signalName := "signal.question." + question.ID
	if err := s.deps.Signals.SignalWithRecovery(ctx, question.TemporalWorkflowID, signalName, signalData, nil); err != nil {
		logging.WarnContext(ctx, "[Question] Failed to signal question resolution",
			"error", err,
			"questionID", question.ID,
			"temporalWorkflowID", question.TemporalWorkflowID,
		)
	}
}

// isAskUserQuestion checks if the question metadata indicates an ask_user type
func isAskUserQuestion(metadata *string) bool {
	if metadata == nil {
		return false
	}
	var m map[string]interface{}
	if err := json.Unmarshal([]byte(*metadata), &m); err != nil {
		return false
	}
	if t, ok := m["type"].(string); ok {
		return t == "ask_user"
	}
	return false
}

// saveUserReplyMessage saves the user's reply as a user message in the question's thread
func (s *Service) saveUserReplyMessage(ctx context.Context, question *db.Question, responseData string) error {
	// Parse response data to get the user's reply text
	var response map[string]interface{}
	if err := json.Unmarshal([]byte(responseData), &response); err != nil {
		// If not JSON, use the raw string as the reply
		_, err := s.deps.Writer.SaveMessageToThread(ctx, question.ChatID, question.ThreadID,
			int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), responseData, &question.WorkflowID, nil, nil)
		return err
	}

	replyText, _ := response["reply"].(string)
	if replyText == "" {
		replyText, _ = response["text"].(string)
	}
	if replyText == "" {
		// The web client's ask_user form submits {"answers":[{question,
		// selected, freetext}]} — the same shape parseQuestionResponse
		// (inline_workflow_executor.go) reads for has_feedback. The two must
		// agree: whenever the workflow sees feedback and loops into another
		// LLM call, a user message MUST exist in the thread, or the next
		// call fails with "conversation history ends with assistant
		// message" and retries to exhaustion.
		replyText = formatAnswersReply(responseData)
	}
	if replyText == "" {
		return nil
	}

	_, err := s.deps.Writer.SaveMessageToThread(ctx, question.ChatID, question.ThreadID,
		int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), replyText, &question.WorkflowID, nil, nil)
	return err
}

// stringPtrToString safely dereferences a string pointer
func stringPtrToString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// optionalResponse is a response as the question stores it: nil for none.
func optionalResponse(response string) *string {
	if response == "" {
		return nil
	}
	return &response
}
