// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authortag"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/orgfunding"
	"github.com/reliant-labs/reliant/internal/runstart"
	"github.com/reliant-labs/reliant/internal/store"
)

// A chat's reply and manage members may send into it (control-plane
// docs/design/chat-collaboration.md §5). A member's message is delivered to
// the OWNER's agent: it runs on the owner's machine, under the owner's run
// identity and model choices, paid for by the org. So SendMessage keeps two
// people apart from its first lines:
//
//   - the sender (auth.MustGetUserID) is who is authorized, who the message is
//     recorded as from (messages.author_user_id), whose queue is capped and
//     whose client ids are theirs;
//   - the run user (chat.UserID) is everyone the run itself is about: model
//     preferences and routing, the live-run updates, the machine it wakes,
//     the launch, and the owner's attendance.
//
// With one writer the two were always the same person. Every call below that
// touches the run takes the run user; nothing a member sends can reach the
// owner's settings, because a member's request may carry text, a target
// thread and a client id only (§5.2; attachments are refused, see
// refuseMemberAttachments).

// maxQueuedPerMember bounds the undelivered messages one member may hold in
// someone else's chat, so a member cannot bury the owner's own follow-ups
// (§7). The owner is never bounded.
const maxQueuedPerMember = 20

// collaborationOn reports whether chat collaboration is on
// (chat_collaboration.enabled): only then may anyone but a chat's owner send
// or answer in it.
func (s *Service) collaborationOn() bool {
	return s.deps.Collaboration.GetEnabled()
}

// chatForSend reads the chat a send is for, if sender may send to it: its
// owner always, and with collaboration on a member holding reply or manage
// (authz.CanReplyChat, which a visibility never satisfies). Anyone else is
// core.ErrChatNotFound, exactly as a chat that does not exist.
func (s *Service) chatForSend(ctx context.Context, chatID, sender string) (*db.Chat, error) {
	if !s.collaborationOn() {
		return s.getChatForUser(ctx, chatID, sender)
	}
	chat, err := s.deps.ChatViews.GetChat(ctx, chatID)
	if err != nil {
		return nil, err
	}
	if chat == nil || !authz.CanReplyChat(ctx, sender, chat) {
		return nil, chatNotFound(chatID)
	}
	return chat, nil
}

// chatNotFound is the refusal of a chat a caller cannot reach.
func chatNotFound(chatID string) error {
	return fmt.Errorf("%w: %s", core.ErrChatNotFound, chatID)
}

// memberMailboxAccess decides whose mailbox rows userID may see and remove in
// a chat: every row for its owner (member false), and with collaboration on
// only their own for a member who may reply (member true). Anyone else is
// refused with core.ErrChatNotFound, as chatForSend refuses a send.
func (s *Service) memberMailboxAccess(ctx context.Context, chatID, userID string) (member bool, err error) {
	err = s.requireChatOwner(ctx, chatID, userID)
	if err == nil || !s.collaborationOn() || !errors.Is(err, core.ErrChatNotFound) {
		return false, err
	}
	chat, err := s.chatRows().GetChatRow(ctx, chatID)
	if err != nil {
		return false, err
	}
	if authz.IsChatOwner(userID, chat) || !authz.CanReplyChat(ctx, userID, chat) {
		return false, chatNotFound(chatID)
	}
	return true, nil
}

// clearResent removes the undelivered message a member's accepted send was a
// repeat of. "Send again" names the old row as its client message id, so the
// new message's own id is derived from it (memberMessageID) and every repeat
// of it is the one message. Best-effort, and finished even if the client has
// gone: a row left behind is removed by the next repeat, which writes nothing
// else.
func (s *Service) clearResent(ctx context.Context, chatID, sender, clientID string) {
	if clientID == "" {
		return
	}
	if _, err := s.deps.Mailbox.RemoveUndelivered(context.WithoutCancel(ctx), clientID, chatID, sender); err != nil {
		logging.WarnContext(ctx, "Could not remove the undelivered message a member sent again", "error", err, "chatID", chatID, "messageID", clientID)
	}
}

// refuseMemberRequest refuses what a member's send may not carry (§5.2): a
// reply is text, attachments and a client message id. System-role messages
// carry the owner's authority into the prompt (needs_owner); the workflow,
// temperature, token limit, parameters, mode and presets are the run's
// settings (needs_manage). The target thread is where the message goes, as
// SendAgentMessage's is, and stays allowed.
func refuseMemberRequest(msg *reliantv1.SendMessageRequest, systemMessages []*reliantv1.InputMessage) error {
	if len(systemMessages) > 0 {
		return svcerr.WithReason(svcerr.PermissionDenied("only the chat's owner can send system messages"), errreason.NeedsOwner)
	}
	var set []string
	if msg.GetWorkflow() != "" {
		set = append(set, "workflow")
	}
	if msg.Temperature != nil {
		set = append(set, "temperature")
	}
	if msg.MaxTokens != nil {
		set = append(set, "max_tokens")
	}
	if len(msg.WorkflowParams) > 0 {
		set = append(set, "workflow_params")
	}
	if msg.GetMode() != "" {
		set = append(set, "mode")
	}
	if len(msg.SelectedPresets) > 0 {
		set = append(set, "selected_presets")
	}
	if len(set) > 0 {
		return svcerr.WithReason(svcerr.PermissionDenied(fmt.Sprintf(
			"a reply to someone else's chat carries text and attachments only; %s change the chat's run and need manage",
			strings.Join(set, ", "))), errreason.NeedsManage)
	}
	return nil
}

// memberMessageID is the id a member's message is stored under: derived from
// the author and the id their client chose, so a member who learns the
// owner's client id cannot take it, and a retry of the member's own send
// still finds its message (§6.3). "" stays "". It is core.MemberMessageID,
// which the question service also derives an answer's ids with.
func memberMessageID(sender, clientID string) string {
	return core.MemberMessageID(sender, clientID)
}

// lockMemberAdmission takes the chat's run-control lock for a member's send,
// or refuses the send when it cannot be had (runs.TryLockRunControl). The
// bound on a member's queue (requireMemberQueueRoom) holds only while the
// count and the insert it admits are one step for every send of theirs, on
// SendMessage and SendAgentMessage alike, so both take this one lock around
// them; a send admitted without it could exceed the bound.
func (s *Service) lockMemberAdmission(ctx context.Context, chatID string) (func(), error) {
	if s.runs == nil {
		return nil, svcerr.Unavailable("this chat cannot take a member's message right now; try again")
	}
	release, err := s.runs.TryLockRunControl(ctx, chatID)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Unavailable("this chat cannot take a member's message right now; try again"))
	}
	return release, nil
}

// queueThreadMessage queues msg, sender's message to one thread
// (SendAgentMessage), under the chat's run-control lock: the message is queued
// before the chat's compaction starts, or refused while one runs
// (refuseWhileCompacting). A member's is also queued within their bound: a
// retry of a message already queued under its client id finds its row and is
// never refused for the bound; anything else is counted, and queued only with
// room. revive readies the thread for the row, once it is sure to be queued.
//
// The lock is let go before it returns, so nothing the caller does next
// (resuming a paused run or a stopped agent, which take the lock themselves)
// waits on it.
func (s *Service) queueThreadMessage(ctx context.Context, chat *db.Chat, sender string, member bool, msg *db.AgentMessage, named bool, revive func()) (*db.AgentMessage, bool, error) {
	if member {
		release, err := s.lockMemberAdmission(ctx, chat.ID)
		if err != nil {
			return nil, false, err
		}
		defer release()
	} else if s.runs != nil {
		release := s.runs.LockRunControl(ctx, chat.ID)
		defer release()
	}
	if err := s.refuseWhileCompacting(ctx, chat.ID); err != nil {
		return nil, false, err
	}
	if member {
		if err := s.memberQueueRoomFor(ctx, chat.ID, sender, msg.ID, named); err != nil {
			return nil, false, err
		}
	}
	revive()
	if member {
		return s.enqueueHumanMessage(ctx, msg, named)
	}
	// The owner's own message is their turn in a launched chat, as one sent
	// with SendMessage is (queueIncomingMessage). A hidden one is their answer
	// to a sub-agent's async question, which is none.
	var queued *db.AgentMessage
	var inserted bool
	err := s.deps.Repo.RunTx(ctx, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) (err error) {
		if msg.DisplayStyle == nil {
			if err := s.recordPersonTurn(txCtx, sender, chat); err != nil {
				return err
			}
		}
		queued, inserted, err = s.enqueueHumanMessage(txCtx, msg, named)
		return err
	})
	return queued, inserted, err
}

// memberQueueRoomFor refuses a member's message id while they hold
// maxQueuedPerMember undelivered messages in the chat, unless it is a retry:
// a named id already queued is a message accepted before, and re-sending it
// queues nothing more (§6.3, §7). Only under the run-control lock is its
// answer the bound (queueThreadMessage); outside it, it is an early refusal
// that spares a send the work before it is queued.
func (s *Service) memberQueueRoomFor(ctx context.Context, chatID, sender, id string, named bool) error {
	if named {
		prior, err := s.deps.AgentMessages.GetAgentMessage(ctx, id)
		if err != nil {
			return svcerr.WrapOr(err, svcerr.Internal("failed to check for an earlier send"))
		}
		if prior != nil && prior.Status == core.AgentMessageStatusQueued {
			return nil
		}
	}
	return s.requireMemberQueueRoom(ctx, chatID, sender)
}

// requireMemberQueueRoom refuses a member's send while they already hold
// maxQueuedPerMember undelivered messages in the chat (§7). Callers hold the
// chat's run-control lock from the count through the insert it admits
// (lockMemberAdmission).
func (s *Service) requireMemberQueueRoom(ctx context.Context, chatID, sender string) error {
	n, err := s.deps.AgentMessages.CountQueuedHumanMessagesByAuthor(ctx, chatID, sender)
	if err != nil {
		return svcerr.WrapOr(err, svcerr.Internal("failed to count queued messages"))
	}
	if n >= maxQueuedPerMember {
		return svcerr.WithReason(svcerr.ResourceExhausted(fmt.Sprintf(
			"you already have %d messages waiting in this chat; send again once the agent has read them", n)),
			errreason.ReplyQueueFull)
	}
	return nil
}

// refuseMemberAttachments refuses a member's send that names any
// attachment, before any id is looked up, with one answer whatever the ids
// are: the member's own uploads, the owner's, or ids that do not exist. An
// attachment in a chat's message must be the chat owner's own
// (chatattach.UsableInChat), so none of a member's could reach the owner's
// agent, and an owner's file is not a member's to put there; a uniform
// refusal also tells the member nothing about which ids exist. Members reply
// with text alone until the owner decides how a member's file may enter
// someone else's chat (chat-collaboration.md §6.4).
func refuseMemberAttachments(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	return svcerr.WithReason(svcerr.FailedPrecondition(
		"Only the chat's owner can attach files here for now; send your message as text."),
		errreason.MemberAttachmentsUnsupported)
}

// displayName is userID's display name in the chat's org, "" when the chat
// has no org, no directory is wired, or control-plane has none (an older
// control plane, an outage, a member with no name). Never an email or an id.
func (s *Service) displayName(ctx context.Context, chat *db.Chat, userID string) string {
	if chat.OrgID == nil || *chat.OrgID == "" || s.deps.Members == nil {
		return ""
	}
	m, ok, err := s.deps.Members.Membership(ctx, userID, *chat.OrgID)
	if err != nil {
		logging.WarnContext(ctx, "Could not read a chat author's display name; recording none", "error", err, "chatID", chat.ID)
		return ""
	}
	if !ok || !m.Member {
		return ""
	}
	return strings.TrimSpace(m.DisplayName)
}

// sendAuthor is who a send's human messages are recorded as from (§6.1). A
// member: their id and display name. The owner, in a chat of an org: their
// display name alone (author_user_id stays NULL, which means the owner), so
// their turns are named once a second person writes, and so the worker can
// tell that the owner spoke after a member (store.LatestHumanTurnAuthor). A
// chat with no org has no members, and its owner's messages stay unstamped.
//
// A message sent with a machine's own credential stays unstamped too: an
// agent's shell holds one, so it does not show that the owner spoke, and it
// must not end a member's span. Nor does it pass for the owner's turn that
// preceded it (store.OwnerPromptedLast). The owner's own is marked verified: the
// name alone does not show it, as older releases gave a machine's send one.
//
// The owner's name is read only with collaboration on; with it off their
// rows carry authortag's neutral fallback, which is what they render as
// anyway.
func (s *Service) sendAuthor(ctx context.Context, chat *db.Chat, sender string) db.MessageAuthor {
	if chat.OrgID == nil || *chat.OrgID == "" {
		return db.MessageAuthor{}
	}
	if !authz.IsChatOwner(sender, chat) {
		return db.MessageAuthor{UserID: sender, Name: s.displayName(ctx, chat, sender)}
	}
	if auth.RequireNotMachineBound(ctx, "speak for the chat's owner") != nil {
		return db.MessageAuthor{}
	}
	name := ""
	if s.collaborationOn() {
		name = s.displayName(ctx, chat, sender)
	}
	if name == "" {
		name = authortag.FallbackOwnerName
	}
	return db.MessageAuthor{Name: name, OwnerVerified: true}
}

// withStartAuthor records a chat's first message as its owner's (sendAuthor),
// so the worker can tell the owner prompted the first turn too. Only a start
// a person makes is: a command-line or agent-started run, and a Reliant Engine
// end user's, stay unstamped.
func (s *Service) withStartAuthor(ctx context.Context, userID, chatID, orgID string, kind core.TriggerEventKind) context.Context {
	if _, endUser := runstart.EndUserFrom(ctx); endUser || !kind.StartedByPerson() {
		return ctx
	}
	chat := &db.Chat{UserID: userID, OrgID: &orgID}
	if chatID != "" {
		// A branch's first send: the branch has its own org. The launcher
		// refuses one the caller cannot start.
		branch, err := s.getChatForUser(ctx, chatID, userID)
		if err != nil || branch == nil || branch.EndUserID != nil {
			return ctx
		}
		chat = branch
	}
	return db.WithMessageAuthor(ctx, s.sendAuthor(ctx, chat, userID))
}

// ownerLabel is how a refusal names the chat's owner to a member.
func (s *Service) ownerLabel(ctx context.Context, chat *db.Chat) string {
	if name := s.displayName(ctx, chat, chat.UserID); name != "" {
		return name
	}
	return "the chat's owner"
}

// refusePersonallyFunded refuses a member's send to a chat its owner put on
// their own AI account (§5.3 rule 1): a live personal-funding lease, a
// personal_first funding order, or a provider the owner picked in the
// composer. Subscriptions are never shared, and the funding choice is the
// owner's alone, so only the owner may send then. Nothing is queued. A read
// that fails, or a reader that is not wired, refuses too: the worker would
// hold the turn anyway (rule 2), and a refusal the member can read beats a
// silent wait.
func (s *Service) refusePersonallyFunded(ctx context.Context, chat *db.Chat) error {
	if chat.OrgID == nil || *chat.OrgID == "" {
		return nil
	}
	personal, err := s.chatPersonallyFunded(ctx, chat)
	if err != nil {
		logging.WarnContext(ctx, "Could not read how a chat is funded; refusing a member's send", "error", err, "chatID", chat.ID)
	}
	if err == nil && !personal {
		return nil
	}
	return svcerr.WithReason(svcerr.FailedPrecondition(fmt.Sprintf(
		"this chat runs on %s's own AI account, so only they can send to it until it is back on the organization's accounts",
		s.ownerLabel(ctx, chat))), errreason.ChatPersonallyFunded)
}

// chatPersonallyFunded reports whether the chat's owner has put it on their
// own account, by the same three rows the worker's funding plan reads
// (activities/handlers personal_funding.go fundingPlanFor).
func (s *Service) chatPersonallyFunded(ctx context.Context, chat *db.Chat) (bool, error) {
	if s.deps.FundingLeases == nil || s.deps.PersonPicks == nil || s.deps.Settings == nil {
		return false, fmt.Errorf("chat funding readers are not wired")
	}
	lease, err := s.deps.FundingLeases.GetChatPersonalFunding(ctx, chat.ID)
	if err != nil {
		return false, fmt.Errorf("read the chat's personal funding: %w", err)
	}
	// A row of another person or org says nothing about this chat (as
	// fundingPlanFor ignores it). An unserved-model lease holds while the
	// chat stays on its model; the lease's own model is that model.
	if lease != nil && authz.IsChatOwner(lease.UserID, chat) && lease.OrgID == *chat.OrgID &&
		lease.LeaseActive(time.Now(), lease.Model) {
		return true, nil
	}
	// The chat's own order outranks the owner's per-org setting, as in the
	// worker; either one at personal_first puts the owner's account first.
	sel, err := s.deps.Selections.GetChatSelection(ctx, chat.ID)
	if err != nil {
		return false, fmt.Errorf("read the chat's funding order: %w", err)
	}
	var order orgfunding.Order
	if sel != nil {
		order = orgfunding.ParseOrder(string(sel.Policy.Funding))
	}
	if order == "" {
		if v, ok := s.deps.Settings.GetSettingValue(ctx, chat.UserID, orgfunding.SettingKey); ok {
			order = orgfunding.Parse(v).For(*chat.OrgID).Order
		}
	}
	if order == orgfunding.OrderPersonalFirst {
		return true, nil
	}
	pick, err := s.deps.PersonPicks.ChatPersonPickDriver(ctx, chat.ID, *chat.OrgID)
	if err != nil {
		return false, fmt.Errorf("read the chat's provider pick: %w", err)
	}
	return pick != "", nil
}

// memberSendChecks are the refusals of a member's send (§5.2, §5.3, §6.4),
// all before anything is written.
func (s *Service) memberSendChecks(ctx context.Context, req *reliantv1.SendMessageRequest, chat *db.Chat, sender string, systemMessages []*reliantv1.InputMessage) error {
	if err := refuseMemberRequest(req, systemMessages); err != nil {
		return err
	}
	if err := refuseMemberAttachments(req.Attachments); err != nil {
		return err
	}
	return s.refusePersonallyFunded(ctx, chat)
}

// MemberReplyRefusal is the refusal of a member's answer to a question in
// chat, for the question service: the same funding rule a member's send
// meets (§5.3 rule 1), because an answer drives the owner's run as a message
// does. nil for the owner.
func (s *Service) MemberReplyRefusal(ctx context.Context, chat *db.Chat, sender string) error {
	if chat == nil || authz.IsChatOwner(sender, chat) {
		return nil
	}
	return s.refusePersonallyFunded(ctx, chat)
}

// ReplyAuthor is who a human message sender writes into chat is recorded as
// from (sendAuthor), for the question service's answers.
func (s *Service) ReplyAuthor(ctx context.Context, chat *db.Chat, sender string) db.MessageAuthor {
	if chat == nil {
		return db.MessageAuthor{}
	}
	return s.sendAuthor(ctx, chat, sender)
}

// resolveQuestionAsSender answers the pending question id with responseData
// as the person ctx carries, for a send that is the answer to it. With
// collaboration on, a chat member's answer is recorded as theirs
// (questions.answered_by), the owner's leaves it NULL, and only a question
// still pending is answered, so of two people answering one is recorded
// (chat-collaboration.md §6.1, §7). Off, it resolves as it always has.
func (s *Service) resolveQuestionAsSender(ctx context.Context, chat *db.Chat, id string, responseData *string) error {
	if !s.collaborationOn() {
		return s.questionResolver().ResolveQuestion(ctx, id, responseData)
	}
	answeredBy := ""
	if sender, ok := auth.GetUserIDFromContext(ctx); ok && !authz.IsChatOwner(sender, chat) {
		answeredBy = sender
	}
	answered, err := s.questionResolver().AnswerQuestion(ctx, id, responseData, answeredBy)
	if err == nil && !answered {
		logging.InfoContext(ctx, "A question a send answered was already resolved; the earlier answer stands",
			"questionID", id, "chatID", chat.ID)
	}
	return err
}
