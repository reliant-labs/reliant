package engine_usage

import (
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	enginev1connect "github.com/reliant-labs/reliant/gen/reliant/engine/v1/enginev1connect"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/engineusage"
)

// Deps holds dependencies for the engine_usage service. Composition
// (internal/app/compose.go) supplies Logger/Config and resolves added fields
// by type. The rpc methods on *Service are where this service's logic lives;
// see the forge `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config
	// Usage is the usage read (internal/engineusage). It resolves and
	// authorizes the caller's org itself; this service only translates the
	// wire.
	Usage engineusage.Service
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("engine_usage: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("engine_usage: Deps.Config is required")
	}
	if d.Usage == nil {
		return fmt.Errorf("engine_usage: Deps.Usage is required")
	}
	return nil
}

// Service implements the engine_usage Connect RPC service.
type Service struct {
	enginev1connect.UnimplementedEngineUsageServiceHandler
	deps Deps
}

// New creates a new engine_usage service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "engine_usage"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := enginev1connect.NewEngineUsageServiceHandler(s, opts...)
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

// groupBy is the wire's dimensions as engineusage's. An unspecified or
// unknown dimension is InvalidArgument (the request validator refuses it
// first; this keeps the handler safe without it).
func groupBy(in []pb.UsageGroupBy) ([]engineusage.GroupBy, error) {
	out := make([]engineusage.GroupBy, len(in))
	for i, g := range in {
		d, ok := groupByDims[g]
		if !ok {
			return nil, svcerr.InvalidArgument("group_by holds an unknown dimension")
		}
		out[i] = d
	}
	return out, nil
}

var groupByDims = map[pb.UsageGroupBy]engineusage.GroupBy{
	pb.UsageGroupBy_USAGE_GROUP_BY_END_USER:   engineusage.GroupByEndUser,
	pb.UsageGroupBy_USAGE_GROUP_BY_WORKFLOW:   engineusage.GroupByWorkflow,
	pb.UsageGroupBy_USAGE_GROUP_BY_RUN:        engineusage.GroupByRun,
	pb.UsageGroupBy_USAGE_GROUP_BY_MODEL:      engineusage.GroupByModel,
	pb.UsageGroupBy_USAGE_GROUP_BY_DAY:        engineusage.GroupByDay,
	pb.UsageGroupBy_USAGE_GROUP_BY_ENGINE_APP: engineusage.GroupByEngineApp,
}

// timeOf is ts as a time, zero when unset (engineusage refuses a zero
// bound).
func timeOf(ts *timestamppb.Timestamp) time.Time {
	if ts == nil {
		return time.Time{}
	}
	return ts.AsTime()
}
