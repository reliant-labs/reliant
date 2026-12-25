// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them.
package engine_end_user

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/endusers"
)

// EndUsers is the part of endusers.Service that this package uses through Deps.EndUsers:
// declared here, by its consumer, so the package knows only what it uses
// (forge fix narrow-deps). Add a method when the package calls one.
type EndUsers interface {
	Delete(ctx context.Context, orgID string, id string) (bool, error)
	Get(ctx context.Context, orgID string, id string) (*core.EndUser, error)
	GetByExternalID(ctx context.Context, orgID string, externalID string) (*core.EndUser, error)
	List(ctx context.Context, orgID string, pageSize int, pageToken string) ([]*core.EndUser, string, error)
	Upsert(ctx context.Context, orgID string, in endusers.Upsert) (*core.EndUser, bool, error)
}
