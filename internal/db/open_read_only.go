// Copyright (c) 2025 Reliant Labs
package db

import (
	"fmt"

	"github.com/reliant-labs/forge/pkg/observe/dbtrace"
	"github.com/reliant-labs/forge/pkg/orm"
)

// OpenReadOnly opens forge's client over the Postgres database url names
// WITHOUT running migrations. It is for read-only tooling (run analysis, node
// inspection) that must not mutate the target database: Open applies
// migrations under MigrateApply, which is a write.
//
// The caller owns the returned client and must Close() it. The pgx stdlib
// driver is registered by this package's connect.go import, so callers need
// not import it themselves.
func OpenReadOnly(url string) (*orm.Client, error) {
	if url == "" {
		return nil, fmt.Errorf("database URL is required")
	}
	sqlDB, err := dbtrace.Open("pgx", url)
	if err != nil {
		return nil, fmt.Errorf("failed to open postgres database: %w", err)
	}
	client, err := orm.NewClientWithDB(sqlDB, "postgres")
	if err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("failed to connect to postgres database: %w", err)
	}
	return client, nil
}
