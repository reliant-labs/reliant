// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them.
package accountpurge

import (
	"context"
	"database/sql"

	"github.com/reliant-labs/forge/pkg/orm"
)

// DB is the part of orm.Context that this package uses through Deps.DB:
// declared here, by its consumer, so the package knows only what it uses
// (forge fix narrow-deps). Add a method when the package calls one.
type DB interface {
	Exec(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
	QueryRow(ctx context.Context, query string, args ...interface{}) *sql.Row
	RunTx(ctx context.Context, policy orm.TxPolicy, fn func(ctx context.Context) error) error
}
