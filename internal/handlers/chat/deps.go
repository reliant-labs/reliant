// forge:deps — consumer-declared interfaces for this package's Deps.
// Repository is this package's own declaration of what the chat handlers read
// and write; mock_gen.go mocks it. catalogpin.Repo satisfies it, and the composition
// root hands it to New.
//
// It lists the methods the handlers call directly, then embeds the role of
// every callee they hand the repository to (threads, runs, launch, chat
// selection, daemon choice and placement, message assembly), so a callee that
// needs more points the compiler here.
package chat

import (
	"context"
	"time"

	common "go.temporal.io/api/common/v1"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/daemonchoice"
	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/messageproto"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/projectgroups"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/spokencontext"
	"github.com/reliant-labs/reliant/internal/threads"
)

// ProjectGroupReader reads the project group a chat is started on
// (StartChatRequest.project_group_id). store.ProjectGroupExtStore satisfies it.
type ProjectGroupReader interface {
	GetProjectGroup(ctx context.Context, id string) (*core.ProjectGroup, error)
}

// GroupMembers resolves a group's members for the caller.
// projectgroups.Resolver satisfies it.
type GroupMembers interface {
	Resolve(ctx context.Context, userID string, groups []*core.ProjectGroup) (map[string][]projectgroups.Member, error)
}

// OrgResolver answers the org questions of chat rpcs. *orgs.Resolver is one.
type OrgResolver interface {
	Named(ctx context.Context, userID, requested string) (string, error)
	DefaultOrg(ctx context.Context, userID string) (string, error)
	ListScope(ctx context.Context, userID, requested string, stamp orgs.Backfill) (*core.OrgScope, error)
}

// Questions lists a chat's open questions: by thread for a send that answers
// one, and chat-wide for the run lifecycle's terminate. store.QuestionExtStore
// satisfies it.
type Questions interface {
	PendingQuestionsByThread(ctx context.Context, chatID string) (map[string]*db.Question, error)
	ListPendingQuestionsByChat(ctx context.Context, chatID string) ([]*db.Question, error)
}

// MessageWriter saves messages to an already authorized chat thread: system
// notices, and a send's user message. Both join a transaction ctx already
// carries. messagewrite.Service satisfies it.
type MessageWriter interface {
	SaveMessageToThread(ctx context.Context, chatID, thread string, role int32, content string, workflowID *string, attachmentIDs []string, displayStyle *int32) (*core.Message, error)
	// SaveMessageToThreadOnce saves under a caller-chosen id at most once:
	// when a row already holds messageID it writes nothing and returns
	// created=false with a nil message.
	SaveMessageToThreadOnce(ctx context.Context, chatID, thread string, role int32, content string, workflowID *string, attachmentIDs []string, displayStyle *int32, messageID string) (*core.Message, bool, error)
}

// Messages reads one message by id and a thread's newest turn: the send's
// idempotency check asks whether a client message id is already taken and
// whether anything answered it. store.MessageExtStore satisfies it.
type Messages interface {
	FindMessage(ctx context.Context, id string) (*core.Message, error)
	LatestTurnInThread(ctx context.Context, threadID string) (*core.Message, error)
	// ListUnansweredTurns lists the user-role messages no reply has followed,
	// and whether the thread has a reply at all.
	ListUnansweredTurns(ctx context.Context, threadID string) (turns []*core.Message, replied bool, err error)
	// ClaimUserActivation records a message as the user's activation (their
	// first typed message ever) once, durably, and reports whether this call
	// did (user_first_message).
	ClaimUserActivation(ctx context.Context, userID, chatID, messageID string) (bool, error)
	// LatestHumanTurn is who took the chat's latest human turn and when, by
	// the funding span's rule (store.LatestHumanTurnAuthor): "Continue without
	// machine" starts a branch by itself only on the owner's turn.
	LatestHumanTurn(ctx context.Context, chatID string) (author string, at time.Time, stamped bool, err error)
}

// ToolBlocks reads tool-call and tool-result content blocks by tool call id.
// store.MessageContentBlockExtStore satisfies it.
type ToolBlocks interface {
	FindToolBlock(ctx context.Context, toolCallID string, blockType reliantv1.ContentBlockType) (*core.MessageContentBlock, error)
	ListToolBlocks(ctx context.Context, toolCallID string, blockType reliantv1.ContentBlockType) ([]*core.MessageContentBlock, error)
}

// MessageReads reads messages by ID for GetToolResult.
// store.MessageExtStore satisfies it.
type MessageReads interface {
	ListMessagesByIDs(ctx context.Context, ids []string) ([]*core.Message, error)
}

// ContentBlockReads reads content blocks by ID for GetContentBlockBodies.
// store.MessageContentBlockExtStore satisfies it.
type ContentBlockReads interface {
	ListContentBlocksByIDs(ctx context.Context, ids []string) ([]*core.MessageContentBlock, error)
}

// Spawns reads the spawn tree a branch inherits and a resumed run is rebuilt
// from: the sub-agents a branch's chat inherits, the background spawns still
// open in a root execution, and a sub-agent that stopped on a failure.
// store.ToolCallExtStore satisfies it. Each takes the chat, thread or workflow
// id the handler already authorized.
type Spawns interface {
	ListInheritedSpawnChildren(ctx context.Context, threadID string) ([]*core.InheritedSpawnChild, error)
	ListLiveBackgroundSpawns(ctx context.Context, rootWorkflowID string) ([]*core.LiveBackgroundSpawn, error)
	GetStoppedSpawnAgent(ctx context.Context, chatID, threadID string) (*core.StoppedSpawnAgent, error)
}

// durableState is what a resumed run is rebuilt from: the repository's durable
// rows and the spawn tree. It is the one value handed to the runtime's
// *FromDurableState helpers, which declare their own roles over it.
type durableState struct {
	Repository
	Spawns
}

// TriggerReads reads the launch event of a chat, which a restart rebuilds its
// WorkflowInput from (launch.LoadChatTrigger). store.TriggerEventExtStore
// satisfies it.
type TriggerReads interface {
	GetTriggerEventByChatID(ctx context.Context, chatID string) (*core.TriggerEvent, error)
}

// ChatProjects lists, attaches and detaches the projects attached to a chat
// beside its primary (chat_projects), and copies them to a branch. Called with
// a transaction's ctx, each joins it. store.ChatProjectExtStore satisfies it.
type ChatProjects interface {
	ListChatProjectsForChat(ctx context.Context, chatID string) ([]*core.ChatProject, error)
	AttachChatProject(ctx context.Context, cp *core.ChatProject) error
	DeleteChatProject(ctx context.Context, chatID, projectID string) error
	CopyChatProjects(ctx context.Context, fromChatID, toChatID string) error
}

// Plans lists a chat's plans and gives a branch a copy of them.
// planning.Service satisfies it.
type Plans interface {
	ListPlansByChatID(ctx context.Context, chatID string) ([]*db.Plan, error)
	// CopyChatPlansToThread copies every plan of a chat, with its tasks, onto
	// one thread as pending, in one statement (a branch inherits its source
	// chat's plans).
	CopyChatPlansToThread(ctx context.Context, sourceChatID, targetThreadID string) (plans, tasks int, err error)
}

// Locks are the named database locks the chat's runs and launches take:
// a chat's run-control lock (runs.Service.LockRunControl) and the owner's
// org lock a launch holds. locks.Service satisfies it.
type Locks interface {
	runs.RunControlLocks
	launch.OrgLocks
}

// Repository is everything the chat handlers read and write.
type Repository interface {
	EnsureGeneralChatProject(ctx context.Context, userID, orgID string) (string, error)
	// AssignUnassignedOrg stamps the caller's projects and chats that have
	// no org with their default org (the lazy backfill, orgs.ListScope).
	AssignUnassignedOrg(ctx context.Context, userID, orgID string) error
	// Chat rows: listing and search, delete, and the state, unread,
	// adoption and machine flags the handlers flip.
	DeleteChat(ctx context.Context, id string) error
	UpdateChatState(ctx context.Context, chatID string, state db.ChatState, reason string) error
	UpdateChatUnread(ctx context.Context, chatID string, unread bool, reason string) error
	SetChatAdopted(ctx context.Context, chatID, userID string, adopted bool) (bool, error)
	// RecordChatPersonTurn marks a launched chat attended from a person's send on.
	RecordChatPersonTurn(ctx context.Context, chatID, userID string) error
	SetChatDaemonBlocked(ctx context.Context, chatID string, blocked bool) error
	SetChatQueuedForMachine(ctx context.Context, chatID string, queued bool) (bool, error)
	// MoveChatToProject moves an idle chat, with its plans, to another project.
	MoveChatToProject(ctx context.Context, m db.ChatMove) (bool, error)

	// Threads and the workflows that run them.
	ListThreadsByConversation(ctx context.Context, chatID string) ([]*db.Thread, error)
	ReviveThread(ctx context.Context, threadID string) (int64, error)
	ListForkedThreadIDs(ctx context.Context, threadIDs []string) ([]string, error)
	CountMessagesInThread(ctx context.Context, threadID string) (int, error)
	ListTranscriptSiblingMessagesInRange(ctx context.Context, chatID, mainThreadID string, fromSeq int64, toSeq *int64, limit int) ([]*db.Message, error)
	GetWorkflowByThread(ctx context.Context, chatID, thread string) (*db.Workflow, error)
	ListWorkflowsByChat(ctx context.Context, chatID string) ([]*db.Workflow, error)
	// StartCompaction records, before its Temporal start, that the chat's
	// compaction is starting.
	StartCompaction(ctx context.Context, workflow *db.Workflow) error

	// Messages, their content blocks, tool calls and open questions.
	ListMessages(ctx context.Context, chatID string, opts db.MessageListOptions) ([]*db.Message, error)
	ListContentBlocksForMessages(ctx context.Context, messageIDs []string) ([]*db.MessageContentBlock, error)
	GetToolCall(ctx context.Context, id string) (*db.ToolCall, error)

	// Step executions the workflow view renders.
	GetStepExecutionsForChat(ctx context.Context, chatID string) ([]*db.ChatStepExecution, error)
	GetBasicStepExecutionsForChat(ctx context.Context, chatID string) ([]*db.ChatStepExecution, error)

	// The chat and user update logs.
	GetLatestUpdateSequence(ctx context.Context, chatID string) (int64, error)
	// The compaction watermark: at or below it the log keeps only each
	// entity's newest update.
	GetChatCompactedThrough(ctx context.Context, chatID string) (int64, error)
	GetUpdatesSince(ctx context.Context, chatID string, sinceSeq int64, limit int) ([]db.ChatUpdate, error)
	ListErrorUpdatesInRange(ctx context.Context, chatID string, from *time.Time, thread string, beforeSeq int64) ([]db.ChatUpdate, error)
	GetLatestWorkflowNodeUpdates(ctx context.Context, chatID, workflowID string) ([]db.ChatUpdate, error)
	GetLatestUserUpdateSequence(ctx context.Context, userID string) (int64, error)

	// Worktrees a chat list resolves and a branch un-archives.
	ListWorktreesByIDs(ctx context.Context, ids []string) ([]*db.Worktree, error)
	ListMainWorktreesForUser(ctx context.Context, userID string, projects []string) ([]*db.Worktree, error)
	// The projects of a chat list's main workspaces, read at once.
	ListProjectsByIDs(ctx context.Context, ids []string) ([]*db.Project, error)
	UnarchiveWorktree(ctx context.Context, id string) error

	// The durable state a resumed run is rebuilt from. The callees that
	// read it (runtime.ResumeInputFromDurableState,
	// runtime.StoppedSpawnFromDurableState, launch.LoadChatTrigger) declare
	// unexported or anonymous roles, so their methods are written out here.
	GetWorkflowCheckpoint(ctx context.Context, workflowID string) (*db.WorkflowCheckpoint, error)
	ListToolGrants(ctx context.Context, chatID string) ([]*db.ToolGrant, error)
	// CreateNumberedMessage appends a message the handler builds itself (the
	// branch repair), numbered from the counters.
	CreateNumberedMessage(ctx context.Context, msg *db.Message) error

	// What was said in the chat's voice calls since its agent's last turn,
	// written before the message a send contributes.
	spokencontext.Transcripts

	// GetChat, CreateChat, UpdateChat, GetThread, SaveMessageToThread,
	// GetWorkflow, RunTx and the rest of the 74 methods the handlers call
	// directly are declared by the roles below.
	threads.Repository
	runs.Repository
	launch.Store
	// threads.Repository carries GetChat for the attachment check a saved
	// user message makes; the handlers read chats through ChatViews.
	// GetProject reads a project the handler already authorized (the
	// workspace-machine and move-to-project paths).
	GetProject(ctx context.Context, id string) (*db.Project, error)
	daemonchoice.Reader
	daemonplacement.WorktreeReader
	daemonplacement.PinStore
	daemonplacement.Loads
	messageproto.ToolCallReader
}

// Senders titles the senders of the messages a read assembles (a sender that
// is another run's main thread is titled by that run).
// store.ThreadExtStore satisfies it.
type Senders interface {
	SenderTitlesByThreadIDs(ctx context.Context, threadIDs []string) (map[string]string, error)
}

// Mailbox queues the messages a send puts in a thread's mailbox, and takes
// back the ones that will not be read, announcing each change to the chat's
// open clients. *agentmailbox.Mailbox satisfies it.
type Mailbox interface {
	EnqueueAgentMessage(ctx context.Context, msg *db.AgentMessage) error
	EnqueueAgentMessageOnce(ctx context.Context, msg *db.AgentMessage) (inserted bool, err error)
	// WithdrawQueuedAgentMessage is the owner's cancel: a chat member's
	// message is kept as undelivered, any other is deleted.
	WithdrawQueuedAgentMessage(ctx context.Context, id, chatID string) (withdrawn bool, err error)
	// RemoveUndelivered removes a member's own undelivered message.
	RemoveUndelivered(ctx context.Context, id, chatID, authorUserID string) (removed bool, err error)
	// MarkUndelivered marks queued messages no run will read.
	MarkUndelivered(ctx context.Context, chatID, threadID string, ids []string) (marked int64, err error)
}

// AgentMessages reads and removes mailbox rows: the idempotency checks of a
// repeated send, the cancel of a queued message, and the queue depth a send
// gates on. store.AgentMessageExtStore satisfies it.
type AgentMessages interface {
	GetAgentMessage(ctx context.Context, id string) (*db.AgentMessage, error)
	CancelQueuedAgentMessage(ctx context.Context, id, chatID string) (cancelled bool, err error)
	DeleteUndeliveredAgentMessage(ctx context.Context, id, chatID string) (deleted bool, err error)
	CountQueuedAgentMessagesForThread(ctx context.Context, toThreadID string) (int64, error)
	ListQueuedAgentMessagesForThread(ctx context.Context, toThreadID string) ([]*db.AgentMessage, error)
	// ListAgentMessagesDeliveredInto lists the rows of the deliveries that
	// messageIDs opened.
	ListAgentMessagesDeliveredInto(ctx context.Context, messageIDs []string) ([]*db.AgentMessage, error)
	// CountQueuedHumanMessagesByAuthor counts a chat member's undelivered
	// queued messages in a chat: the per-author queue cap.
	CountQueuedHumanMessagesByAuthor(ctx context.Context, chatID, authorUserID string) (int64, error)
	// ListMemberAgentMessages is a chat member's own messages to the chat
	// that no agent has read: still queued, and never delivered.
	ListMemberAgentMessages(ctx context.Context, chatID, authorUserID string) (queued, undelivered []*db.AgentMessage, err error)
}

// WaitDeliveries reads the waits whose results DeliverWaitResult brings into
// their chats, and records each delivery. store.WaitExtStore satisfies it.
type WaitDeliveries interface {
	GetWait(ctx context.Context, id string) (*core.Wait, error)
	// GetWaitByToolCall reads the wait a chat's wait_for call registered:
	// what a WAIT_RESULT mailbox row names (its tool_call_id).
	GetWaitByToolCall(ctx context.Context, chatID, toolCallID string) (*core.Wait, error)
	// MarkWaitDelivered is the resolved → delivered compare-and-set.
	MarkWaitDelivered(ctx context.Context, id, messageID string) (bool, error)
	// CancelChatWaits cancels every open or resolved wait of an archived chat.
	CancelChatWaits(ctx context.Context, chatID, by, reason string) (int64, error)
}

// PersonTurns reads when a person last took a turn in a chat: a wait's
// result resumes the run that registered it as that run was, unless a person
// has spoken in the chat since (waitResumeIdentity). store.ChatExtStore
// satisfies it.
type PersonTurns interface {
	ChatPersonTurnAt(ctx context.Context, chatID string) (*time.Time, error)
}

// ChatAttendance answers whether a chat's next run has nobody behind it, by
// the rule every call made for the chat is judged with
// (activities/handlers.Attendance, which satisfies it): one that cannot be
// decided has nobody.
type ChatAttendance interface {
	ChatUnattended(ctx context.Context, chat *db.Chat) bool
	// AutomationsChat reports, of a chat nobody attends, that a run started
	// there has no one to ask; one started through the API has.
	AutomationsChat(ctx context.Context, chat *db.Chat) bool
	// RunMayHandSession reports that another run's message to the chat, or a
	// resume it asks for, may hand the chat's run the owner's session.
	RunMayHandSession(ctx context.Context, chat *db.Chat) bool
}

// ChatRows reads a chat's own row from the chats table alone: its ownership
// and plain columns. store.ChatExtStore satisfies it.
type ChatRows interface {
	GetChatRow(ctx context.Context, id string) (*db.ChatRow, error)
	UpdateChatActiveDaemon(ctx context.Context, chatID string, daemonID *string) error
	// ChatHasEndUser reports whether the chat was started for an Engine end
	// user, or from one's run.
	ChatHasEndUser(ctx context.Context, chatID string) (bool, error)
	SetChatPausedForMachine(ctx context.Context, chatID string, paused bool) (bool, error)
	// FindNoMachineBranches is the user's live branches with no machine forked
	// at one of these messages, newest first.
	FindNoMachineBranches(ctx context.Context, userID string, forkPointIDs []string) ([]string, error)
}

// ChatViews reads a chat with its computed state (activity, main thread, run).
// store.ChatsWithActivityExtStore satisfies it.
type ChatViews interface {
	GetChat(ctx context.Context, id string) (*db.Chat, error)
}

// QuestionResolver resolves a question and announces the chat's activity;
// AnswerQuestion also records who answered (answered_by), and only a question
// still pending. *questions.Service satisfies it.
type QuestionResolver interface {
	ResolveQuestion(ctx context.Context, id string, responseData *string) error
	AnswerQuestion(ctx context.Context, id string, responseData *string, answeredBy string) (bool, error)
}

// ChatLists lists, searches and pages chats with their computed state.
// store.ChatsWithActivityExtStore satisfies it.
type ChatLists interface {
	ListChats(ctx context.Context, filters db.ChatFilters) ([]*db.Chat, error)
	ListChatOrgs(ctx context.Context, userID string, limit int) ([]string, error)
	SearchChats(ctx context.Context, filters db.ChatSearchFilters) ([]*db.Chat, error)
	ListArchivedChats(ctx context.Context, userID string, org *core.OrgScope, page db.ArchivedChatPage) ([]*db.ArchivedChatInfo, bool, error)
}

// LastRequests reads what each thread's last served turn asked its provider
// for, which a compaction repeats. store.ThreadRequestSnapshotExtStore
// satisfies it.
type LastRequests interface {
	GetThreadRequestSnapshot(ctx context.Context, threadID string) (snapshot string, found bool, err error)
}

// StepExecutions reads the step execution records a workflow node ran.
// store.StepExecutionExtStore satisfies it.
type StepExecutions interface {
	ListStepExecutionRecordsForChat(ctx context.Context, chatID, nodePath string, limit int) ([]*db.StepExecution, error)
}

// MemberDirectory answers who a person is in an org: their display name,
// recorded on the messages they send (chat-collaboration.md §6.2).
// *orgs.Resolver satisfies it.
type MemberDirectory interface {
	Membership(ctx context.Context, userID, orgID string) (accesstokenclient.OrgMembership, bool, error)
}

// FundingLeases reads a chat's personal-funding question and lease
// (chat_personal_funding). store.ChatPersonalFundingExtStore satisfies it.
type FundingLeases interface {
	GetChatPersonalFunding(ctx context.Context, chatID string) (*core.PersonalFunding, error)
}

// PersonPicks reads the provider the owner picked for a chat in the composer
// (chat_person_picks), "" for none. store.ChatPersonPickExtStore satisfies it.
type PersonPicks interface {
	ChatPersonPickDriver(ctx context.Context, chatID, orgID string) (string, error)
}

// SettingsReader reads a person's user-level setting. rowreads.Reads
// satisfies it.
type SettingsReader interface {
	GetSettingValue(ctx context.Context, userID, key string) (string, bool)
}

// DataConverter decodes what Temporal stores: a run's start input. The SDK's
// converter.DataConverter satisfies it.
type DataConverter interface {
	FromPayloads(payloads *common.Payloads, valuePtrs ...any) error
}

// PRLinks reads the pull requests a chat opened for its owner alone; anyone
// else is answered core.ErrChatNotFound. chatprlinks.Service satisfies it.
type PRLinks interface {
	ListForChat(ctx context.Context, userID, chatID string) ([]core.ChatPRLink, error)
}
