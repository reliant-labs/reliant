// forge:deps — consumer-declared interfaces for this package's Deps.
// yours: scaffolded once, never touched again — forge will not overwrite this file
// Dependency interfaces; canonical pattern in `forge skill load service-layer`.
package catalogpin

import (
	"context"

	"github.com/reliant-labs/forge/pkg/orm"
)

// DB is the database the pinned catalogs are stored in, and the one whose
// transactions decide whether a read may use or fill the cache. *orm.Client
// satisfies it.
type DB interface {
	orm.Context
	// InTx reports whether ctx carries an active transaction on this
	// database's pool (orm.Client.InTx).
	InTx(ctx context.Context) bool
}
