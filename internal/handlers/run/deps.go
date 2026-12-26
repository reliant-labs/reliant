// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them. rowreads.Repo satisfies Repository.
package run

import (
	"context"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/commandusage"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/runlimit"
	"github.com/reliant-labs/reliant/internal/runstart"
	"github.com/reliant-labs/reliant/internal/store"
)

// Repository is the slice of rowreads.Repo the run handlers use.
// OrgResolver answers the org questions of these rpcs. *orgs.Resolver is
// one; nil (or a nil *orgs.Resolver) is a deployment with no orgs.
type OrgResolver interface {
	ListScope(ctx context.Context, userID, requested string, stamp orgs.Backfill) (*core.OrgScope, error)
}

type Repository interface {
	// AssignUnassignedOrg stamps the caller's rows that have no org with
	// their default org (the lazy backfill, orgs.ListScope).
	AssignUnassignedOrg(ctx context.Context, userID, orgID string) error
	ListRunNodeExecutions(ctx context.Context, workflowID string, limit int) ([]*db.StepExecution, error)
	// SumRunCommandUsage is what the run's finished commands used together.
	SumRunCommandUsage(ctx context.Context, workflowID string) (commandusage.Usage, error)

	ListProjects(ctx context.Context, filters db.ProjectFilters) ([]*db.Project, error)
	ListChildWorkflows(ctx context.Context, parentID string) ([]*db.Workflow, error)
	ListRootWorkflows(ctx context.Context, chatID string) ([]*db.Workflow, error)
	ListRuns(ctx context.Context, f db.RunListFilters) ([]*db.RunListItem, bool, error)
}

// RunLists reads the run log's other halves: the trigger events that started
// no run, each workflow's newest run, and the orgs of the log's rows. store.RunListExtStore satisfies it.
// CarryRuns reads one run's activation carry record (Workflow.carry).
type CarryRuns interface {
	GetCarryRun(ctx context.Context, runID string) (store.CarryRun, bool, error)
}

type RunLists interface {
	ListUnlaunchedTriggerEvents(ctx context.Context, f db.RunListFilters) ([]*db.UnlaunchedTriggerEvent, bool, error)
	LastRunPerWorkflowAndOrg(ctx context.Context, f db.RunListFilters) ([]*db.RunListItem, error)
	ListRunLogOrgs(ctx context.Context, userID string, limit int) ([]string, error)
}

// WorkflowLoader reads one workflow row by id. store.WorkflowExtStore
// satisfies it.
type WorkflowLoader interface {
	LoadWorkflow(ctx context.Context, id string) (*db.Workflow, error)
}

// ChatRows reads a chat's own row, for the access check. store.ChatExtStore
// satisfies it.
type ChatRows interface {
	GetChatRow(ctx context.Context, id string) (*core.ChatRow, error)
}

// ChatViews reads a chat with its computed state (the root run's status).
// store.ChatsWithActivityExtStore satisfies it.
type ChatViews interface {
	GetChat(ctx context.Context, id string) (*core.Chat, error)
}

// StartKeys makes a StartRun that names an idempotency_key idempotent.
// *runstart.Keys satisfies it.
type StartKeys interface {
	Claim(ctx context.Context, userID, key string, req proto.Message) (runstart.Claim, error)
	Complete(ctx context.Context, userID, key, generation, runID string) error
	Release(ctx context.Context, userID, key, generation string) error
}

// StartLimits admits the run starts a service account makes.
// *runlimit.Limiter satisfies it.
type StartLimits interface {
	Admit(ctx context.Context) (*runlimit.Admission, error)
}

// Chat is the slice of the chat service a run is controlled through. The
// chat service implements it; run never imports it.
type Chat interface {
	StartWorkflow(ctx context.Context, req *connect.Request[pb.StartChatRequest]) (*connect.Response[pb.StartChatResponse], error)
	StartChat(ctx context.Context, req *connect.Request[pb.StartChatRequest]) (*connect.Response[pb.StartChatResponse], error)
	SendMessage(ctx context.Context, req *connect.Request[pb.SendMessageRequest]) (*connect.Response[pb.SendMessageResponse], error)
	PauseChat(ctx context.Context, req *connect.Request[pb.PauseChatRequest]) (*connect.Response[pb.PauseChatResponse], error)
	ResumeChat(ctx context.Context, req *connect.Request[pb.ResumeChatRequest]) (*connect.Response[pb.ResumeChatResponse], error)
	TerminateChat(ctx context.Context, req *connect.Request[pb.TerminateChatRequest]) (*connect.Response[pb.TerminateChatResponse], error)
	InterruptThread(ctx context.Context, req *connect.Request[pb.InterruptThreadRequest]) (*connect.Response[pb.InterruptThreadResponse], error)
}
