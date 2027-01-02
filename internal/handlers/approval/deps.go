// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them. rowreads.Repo satisfies Repository.
package approval

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// Repository is the slice of rowreads.Repo the approval handlers use.
type Repository interface {
	RunTx(ctx context.Context, policy orm.TxPolicy, f func(ctx context.Context) error) error

	CreateChatUpdate(ctx context.Context, chatID string, updateType pb.ChatUpdateType, entityID string, data string) error

	ListMessages(ctx context.Context, chatID string, opts db.MessageListOptions) ([]*db.Message, error)
	ListContentBlocks(ctx context.Context, messageID string) ([]*db.MessageContentBlock, error)
	CreateNumberedMessage(ctx context.Context, msg *db.Message) error
	CreateContentBlock(ctx context.Context, block *db.MessageContentBlock) error
}

// ApprovalWriter resolves an approval and announces the chat activity it
// changes. approvalwrite.Service satisfies it.
type ApprovalWriter interface {
	// GetApproval joins RunTx's transaction, so the pending check and status
	// update are serialized together even when Approvals uses another pool.
	GetApproval(ctx context.Context, id string) (*db.Approval, error)
	// DecideApproval resolves an approval and records decidedBy, the person
	// who approved or denied it.
	DecideApproval(ctx context.Context, id string, status int32, denialReason *string, actionTaken *string, metadata *string, decidedBy string) error
}

// Approvals reads the approvals the handlers decide on and lists a chat's
// pending ones. store.ApprovalExtStore satisfies it.
type Approvals interface {
	GetApproval(ctx context.Context, id string) (*db.Approval, error)
	ListPendingApprovalsByChat(ctx context.Context, chatID string) ([]*db.Approval, error)
}

// Chats reads the chat an approval belongs to, so the caller's right to act on
// it can be judged. store.ChatExtStore satisfies it.
type Chats interface {
	GetChatRow(ctx context.Context, id string) (*core.ChatRow, error)
}

// Signaler signals a workflow run, resetting an interrupted one so the
// signal still lands. *workflow.PauseService implements it.
type Signaler interface {
	SignalWithRecovery(ctx context.Context, workflowID, signalName string, signalData interface{}, inputUpdate map[string]interface{}) error
	// SaveDecision runs save unless the chat is held, and lets no hold begin
	// meanwhile. Nothing is sent inside it.
	SaveDecision(ctx context.Context, chatID string, save func(ctx context.Context) error) error
	// SignalOpenRun signals a run that is still open and reports whether it
	// was; it resets none.
	SignalOpenRun(ctx context.Context, workflowID, signalName string, signalData interface{}) (bool, error)
}

// DecisionDeliveries keeps which saved decisions are still to be sent to their
// runs (decision_delivery.go). store.ApprovalDecisionDeliveryExtStore satisfies
// it.
type DecisionDeliveries interface {
	// OweDecisionDelivery joins RunTx's transaction, so a decision and its
	// debt are saved together.
	OweDecisionDelivery(ctx context.Context, id string, due time.Time) error
	SettleDecisionDelivery(ctx context.Context, id string) error
	ClaimDueDecisionDeliveries(ctx context.Context, now time.Time, limit int) ([]*core.Approval, error)
}

// ProposalConnections reads the connection a person made to approve a
// connection proposal, as they see it: their own (Get), or an organization's
// they belong to (GetOrg). *connections.Service implements it.
type ProposalConnections interface {
	Get(ctx context.Context, userID, id string) (*core.Connection, error)
	GetOrg(ctx context.Context, userID, orgID, id string) (*core.Connection, error)
}

// CapabilityGrants writes the pipeline capability grants a capability-grant
// card asks for, once its owner approves it. *grants.Service implements it.
type CapabilityGrants interface {
	GrantApproved(ctx context.Context, approverID string, card *core.Approval) ([]*core.PipelineCapabilityGrant, error)
}

// RunDeciders reads the `approval.decider` each run of some workflows (or,
// when none of them is one, of a chat) recorded at its root, and how many of
// those roots recorded no source to read it from.
// store.WorkflowExtStore satisfies it.
type RunDeciders interface {
	RunApprovalDeciders(ctx context.Context, ids []string, chatID string) ([]string, int, error)
}

// ConnectionGrantDecider decides the access request a connection-grant card
// stands for, as the person who administers its connection (not as the
// chat's owner). *connectiongrants.Service implements it.
type ConnectionGrantDecider interface {
	DecideFromCard(ctx context.Context, caller, requestID string, approve bool) error
}

// SecretRequestReconciler closes a secret-request card to what control-plane
// says of its request, for a caller who administers the request's
// organization. handled is false for any other approval.
// *secretrequests.Service implements it.
type SecretRequestReconciler interface {
	Reconcile(ctx context.Context, caller, approvalID string, approve bool) (handled bool, err error)
}
