// Package notification serves reliant.v1.NotificationService: how a person
// chooses to be told, outside the app, what waits in their Inbox. It stores
// their settings, finds their own address for a channel, and sends the test they
// ask for. Everything else is sent by internal/notify.
package notification

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	reliantv1connect "github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
)

const (
	// sendTimeout bounds one call to Slack, and one test on any channel.
	sendTimeout = 10 * time.Second
	// testInterval is how often a person may send themselves a test.
	testInterval = 10 * time.Second
)

// Deps holds dependencies for the notification service. The rpc methods on
// *Service are where this service's logic lives; see the forge `api` /
// `services` skill.
type Deps struct {
	Logger      *slog.Logger
	Config      *config.Config
	Settings    Settings
	Connections Connections
	Slack       Slack
	Push        Push
	// Notifications holds the web app's address and the switch that stops all
	// sending.
	Notifications *configv1.NotificationsConfig
	// Now is the clock; nil is time.Now.
	//
	// forge:optional-dep
	Now func() time.Time
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("notification: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("notification: Deps.Config is required")
	}
	if d.Settings == nil {
		return fmt.Errorf("notification: Deps.Settings is required")
	}
	if d.Connections == nil {
		return fmt.Errorf("notification: Deps.Connections is required")
	}
	if d.Slack == nil {
		return fmt.Errorf("notification: Deps.Slack is required")
	}
	if d.Push == nil {
		return fmt.Errorf("notification: Deps.Push is required")
	}
	return nil
}

// Service implements the notification Connect RPC service.
type Service struct {
	reliantv1connect.UnimplementedNotificationServiceHandler
	deps Deps
	now  func() time.Time
}

// New creates a new notification service instance with the supplied Deps.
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
	return "notification"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewNotificationServiceHandler(s, opts...)
	mux.Handle(path, handler)
}

// RegisterHTTP registers plain HTTP handlers (callbacks, REST endpoints)
// outside Connect RPC. There are none.
func (s *Service) RegisterHTTP(_ *http.ServeMux, _ func(http.Handler) http.Handler) {}

// person is the calling person's user id; software is refused.
func person(ctx context.Context) (string, error) {
	if err := auth.RequirePerson(ctx, "manage how they are notified"); err != nil {
		return "", err
	}
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok || userID == "" {
		return "", svcerr.Unauthenticated("sign in to manage your notifications")
	}
	return userID, nil
}
