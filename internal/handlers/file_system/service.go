package file_system

import (
	"fmt"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	reliantv1connect "github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/config"
)

// Deps holds dependencies for the file_system service. The composition graph
// constructs it (internal/app/compose.go); every rpc reaches a daemon through
// the router, because the files live on the user's machines, never on this
// server. The rpc methods on *Service are where this service's logic lives;
// see the forge `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config

	// Router carries each request to the machine that holds its workspace.
	Router Router
	// Repo reads the chat a request names.
	Repo Repository
	// Placement resolves a request's workspace, the machine it is on, and
	// that machine's owner.
	Placement Placement

	// API is the API server's config: max_workspace_upload_size
	// (MAX_WORKSPACE_UPLOAD_SIZE) caps a file BeginFileUpload accepts, in
	// bytes. Nil, or a zero size, takes the default, 2 GiB.
	// forge:optional-dep
	API *config.ApiServerConfig
}

// workspaces is daemonplacement.WorkspaceReader (and
// filepreview.BasePathReader): the chat from Repo, the rest from Placement.
func (s *Service) workspaces() workspaceReader {
	return workspaceReader{Repository: s.deps.Repo, Placement: s.deps.Placement}
}

type workspaceReader struct {
	Repository
	Placement
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("file_system: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("file_system: Deps.Config is required")
	}
	if d.Router == nil {
		return fmt.Errorf("file_system: Deps.Router is required")
	}
	if d.Repo == nil {
		return fmt.Errorf("file_system: Deps.Repo is required")
	}
	if d.Placement == nil {
		return fmt.Errorf("file_system: Deps.Placement is required")
	}
	return nil
}

// Service implements the file_system Connect RPC service.
type Service struct {
	reliantv1connect.UnimplementedFileSystemServiceHandler
	deps Deps
}

// New creates a new file_system service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "file_system"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	// The user chain reads requests of any size (ReadMaxBytes -1). This
	// service's largest request is an UploadFileChunk (4 MiB) or a whole file
	// for a legacy daemon (20 MiB), in the proto or JSON codec (base64 is
	// 4/3 of that), so 48 MiB holds every legitimate request and nothing
	// unbounded is buffered. Appended last, it wins: connect applies handler
	// options in order, each setting the field.
	opts = append(opts[:len(opts):len(opts)], connect.WithReadMaxBytes(fileSystemReadMaxBytes))
	path, handler := reliantv1connect.NewFileSystemServiceHandler(s, opts...)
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
var _ = pb.File_reliant_v1_filesystem_proto
