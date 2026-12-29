package supabaseimport

import (
	"context"
	"database/sql"
)

// Service reads the source catalog; translation and report methods operate
// on the resulting data, not on the database.
type Service interface {
	ReadCatalog(ctx context.Context) (*Catalog, error)
}

// Deps supplies the read-only source database.
type Deps struct {
	DB queryer
}

// queryer is the slice of *sql.DB the catalog reads through.
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// New constructs a catalog reader for the source database.
//
// forge:no-observe
// The CLI owns the import's progress reporting and lifetime.
func New(deps Deps) Service { return &reader{db: deps.DB} }

type reader struct {
	db queryer
}

func (r *reader) ReadCatalog(ctx context.Context) (*Catalog, error) {
	return ReadCatalog(ctx, r.db)
}

var (
	_ queryer = (*sql.DB)(nil)
	_ Service = (*reader)(nil)
)
