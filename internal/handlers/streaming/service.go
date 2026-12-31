package streaming

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	reliantv1connect "github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/streaming"
)

// Deps holds dependencies for the streaming service. The composition graph
// constructs it (internal/app/compose.go). The rpc methods on *Service are
// where this service's logic lives; see the forge `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config

	// Repo reads the user and chat update logs and everything a chat
	// snapshot is assembled from. Repository (deps.go) is what the handlers
	// call plus the roles of threads.Service and messageproto, which the
	// snapshot reads messages and tool calls through.
	Repo Repository
	// TriggerReads reads the launch event that started a chat (the focus
	// filter walks agent.start_run chains through it).
	TriggerReads TriggerReads
	// Senders titles the senders of the messages a snapshot assembles
	// (store.ThreadExtStore satisfies it).
	Senders Senders
	// Projects reads the org of the project a user update is about
	// (store.ProjectExtStore satisfies it).
	Projects Projects
	// ChatRows reads the chat a subscription is for (store.ChatExtStore).
	ChatRows ChatRows
	// Heads, UserLog, OrgFeed and Siblings are the update and message reads
	// that have left the Repository (deps.go).
	Heads    Heads
	UserLog  UserLog
	OrgFeed  OrgFeed
	Siblings Siblings
	// SpawnCalls maps child threads to their spawn tool calls for the
	// reconnect snapshot.
	SpawnCalls SpawnCalls
	// Deltas carries a chat's ephemeral streaming deltas (LLM output as it
	// is generated) to a subscriber of that chat. The API server always has
	// one; without it a chat subscription still gets its snapshot and its
	// persisted updates, only no deltas.
	// forge:optional-dep
	Deltas DeltaSubscriber
	// UserUpdates pushes user-level events as they are persisted. Without
	// it the stream reads them from the user update log on each tick.
	// forge:optional-dep
	UserUpdates UserUpdateSubscriber
	// ChatUpdates pushes chat-level events as they are persisted. Without
	// it the stream reads them from the chat update log on each tick.
	// forge:optional-dep
	ChatUpdates ChatUpdateSubscriber
	// Orgs resolves the org an org feed (StreamOrgUpdates) follows and
	// re-asks the caller's membership of it while it is open. Without one
	// (a deployment with no control plane) there are no orgs and the feed
	// is empty.
	// forge:optional-dep
	Orgs OrgFeedResolver
	// Collaboration gates chat collaboration (chat_collaboration.enabled):
	// only with it on does a member at reply or manage follow the chat's
	// activity (memberActivityFrame). Nil is off.
	// forge:optional-dep
	Collaboration *configv1.ChatCollaborationConfig
	// ChatActivity reads a chat's activity as it is now, for the frame a
	// replying member's stream opens with. Without it the stream opens with
	// none and the member follows the changes alone.
	// forge:optional-dep
	ChatActivity ChatActivityReader
}

// ChatActivityReader reads a chat's activity state
// (store.ChatsWithActivityExtStore).
type ChatActivityReader interface {
	GetChatActivityState(ctx context.Context, chatID string) (core.ChatActivityState, error)
}

// OrgFeedResolver is what StreamOrgUpdates asks of org membership.
// *orgs.Resolver is one.
type OrgFeedResolver interface {
	Named(ctx context.Context, userID, requested string) (string, error)
	DefaultOrg(ctx context.Context, userID string) (string, error)
	IsMember(ctx context.Context, userID, orgID string) (member, ok bool, err error)
}

// DeltaSubscriber subscribes to one chat's streaming deltas.
// streaming.StreamingHub implements it.
type DeltaSubscriber interface {
	Subscribe(ctx context.Context, chatID string) streaming.Subscription
}

// UserUpdateSubscriber subscribes to one user's persisted user updates.
// streaming.UpdateHub[db.UserUpdate] implements it.
type UserUpdateSubscriber interface {
	Subscribe(ctx context.Context, userID string) streaming.UpdateSubscription[db.UserUpdate]
}

// ChatUpdateSubscriber subscribes to one chat's persisted chat updates.
// streaming.UpdateHub[db.ChatUpdate] implements it.
type ChatUpdateSubscriber interface {
	Subscribe(ctx context.Context, chatID string) streaming.UpdateSubscription[db.ChatUpdate]
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("streaming: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("streaming: Deps.Config is required")
	}
	if d.Repo == nil {
		return fmt.Errorf("streaming: Deps.Repo is required")
	}
	if d.TriggerReads == nil {
		return fmt.Errorf("streaming: Deps.TriggerReads is required")
	}
	if d.Senders == nil {
		return fmt.Errorf("streaming: Deps.Senders is required")
	}
	if d.SpawnCalls == nil {
		return fmt.Errorf("streaming: Deps.SpawnCalls is required")
	}
	if d.ChatRows == nil {
		return fmt.Errorf("streaming: Deps.ChatRows is required")
	}
	if d.Heads == nil || d.UserLog == nil || d.OrgFeed == nil || d.Siblings == nil {
		return fmt.Errorf("streaming: Deps.Heads, UserLog, OrgFeed and Siblings are required")
	}
	return nil
}

// Service implements the streaming Connect RPC service. Authentication is
// handled by the API server's interceptor chain, as for every service.
type Service struct {
	reliantv1connect.UnimplementedStreamingServiceHandler
	deps Deps

	// heartbeatInterval is how often an idle user stream sends a heartbeat.
	// Always defaultHeartbeatInterval in production; a field only so a test
	// can observe a real heartbeat frame without waiting 30 seconds for it.
	heartbeatInterval time.Duration

	// reauthorizeInterval is how often an open chat stream re-asks authz
	// whether its caller may still read the chat. Always
	// defaultReauthorizeInterval in production; a field so a test can watch
	// a removal end a stream without waiting for it.
	reauthorizeInterval time.Duration

	// unassignedOrgRecheck bounds how often the user stream's org gate
	// re-reads a resource it last found with no org (orgGate). Always
	// defaultUnassignedOrgRecheck in production; a field so a test can
	// watch a stamp take effect without waiting for it.
	unassignedOrgRecheck time.Duration

	// orgFeedPollInterval is how often an open org feed reads the org's
	// new rows. The feed is coarse (a few rows per shared chat per turn),
	// so it is read, not pushed. Always defaultOrgFeedPollInterval in
	// production; a field so a test need not wait.
	orgFeedPollInterval time.Duration
}

// New creates a new streaming service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps, heartbeatInterval: defaultHeartbeatInterval, reauthorizeInterval: defaultReauthorizeInterval,
		unassignedOrgRecheck: defaultUnassignedOrgRecheck, orgFeedPollInterval: defaultOrgFeedPollInterval}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "streaming"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewStreamingServiceHandler(s, opts...)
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
var _ = pb.File_reliant_v1_streaming_proto
