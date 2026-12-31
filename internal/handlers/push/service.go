// Package push serves reliant.v1.PushService: the browsers and phones a person
// gets push notifications on. It registers, lists and removes them, and sends
// a test. Everything else that is sent goes through internal/notify.
package push

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/authn"
	"github.com/reliant-labs/forge/pkg/session"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/types/known/timestamppb"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	reliantv1connect "github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/runenv"
)

const (
	// maxDevices is how many devices one person may have.
	maxDevices = 20
	// testInterval is how often a test may be sent to one device.
	testInterval = 5 * time.Second
)

// Deps holds dependencies for the push service. Composition
// (internal/app/compose.go) supplies Logger/Config and resolves added fields
// by type. The rpc methods on *Service are where this service's logic lives;
// see the forge `api` / `services` skill.
type Deps struct {
	Logger   *slog.Logger
	Config   *config.Config
	Devices  Devices
	Sender   Sender
	Channel  Channel
	Settings Settings
	// Notifications holds the switch that stops all sending, tests too.
	Notifications *configv1.NotificationsConfig
	// Sessions ties a device to the sign-in it was registered from. nil in a
	// deployment that keeps no sign-in sessions: the browser then drops its
	// subscription itself as it signs out.
	//
	// forge:optional-dep
	Sessions Sessions
	// Now is the clock; nil is time.Now.
	//
	// forge:optional-dep
	Now func() time.Time
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("push: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("push: Deps.Config is required")
	}
	if d.Devices == nil {
		return fmt.Errorf("push: Deps.Devices is required")
	}
	if d.Sender == nil {
		return fmt.Errorf("push: Deps.Sender is required")
	}
	if d.Channel == nil {
		return fmt.Errorf("push: Deps.Channel is required")
	}
	if d.Settings == nil {
		return fmt.Errorf("push: Deps.Settings is required")
	}
	return nil
}

// Service implements the push Connect RPC service.
type Service struct {
	reliantv1connect.UnimplementedPushServiceHandler
	deps Deps
	now  func() time.Time
}

// New creates a new push service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &Service{deps: deps, now: now}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "push"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewPushServiceHandler(s, opts...)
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

// person is the calling person's user id; software is refused.
func person(ctx context.Context) (string, error) {
	if err := auth.RequirePerson(ctx, "manage where their notifications are sent"); err != nil {
		return "", err
	}
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok || userID == "" {
		return "", svcerr.Unauthenticated("sign in to manage your notification devices")
	}
	return userID, nil
}

// session is the lookup hash of the server-side sign-in session the request
// was made with, nil when it was made with another kind of credential. It
// fails closed: a session that cannot be read is an error, or the device would
// outlive the sign-out.
func (s *Service) session(ctx context.Context, h http.Header) ([]byte, error) {
	if s.deps.Sessions == nil {
		return nil, nil
	}
	id, channel := auth.CredentialFromHeader(h, runenv.IsDev())
	if channel != authn.ChannelCookie || !session.IsID(id) {
		return nil, nil
	}
	info, err := s.deps.Sessions.Info(ctx, id)
	if errors.Is(err, session.ErrNoSession) {
		return nil, svcerr.Unauthenticated("your session has ended; sign in again")
	}
	if err != nil {
		return nil, svcerr.WithCause(svcerr.Unavailable("could not check your session; try again"), err)
	}
	return hex.DecodeString(info.Handle)
}

func toProto(d *core.PushDevice) *pb.PushDevice {
	out := &pb.PushDevice{Id: d.ID, Label: d.Label, CreatedAt: timestamppb.New(d.CreatedAt)}
	if d.LastSentAt != nil {
		out.LastSentAt = timestamppb.New(*d.LastSentAt)
	}
	return out
}
