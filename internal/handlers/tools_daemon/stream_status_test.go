// Copyright (c) 2025 Reliant Labs
package tools_daemon

import (
	"context"
	"fmt"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db"
)

// storageConflict is what forge's RunTx returns for a serialization failure
// it could not retry away: Aborted, with the driver error as its cause.
func storageConflict() error {
	return svcerr.WithCause(
		svcerr.Aborted("the operation conflicted with concurrent changes; retry it"),
		fmt.Errorf("orm: transaction still conflicting after 1 attempts: %w",
			&pgconn.PgError{Code: "40001", Message: "could not serialize access due to concurrent update"}))
}

// conflictingRepo fails every daemon upsert with a storage conflict.
type conflictingRepo struct{ *ownershipRepo }

func (conflictingRepo) UpsertDaemon(context.Context, *db.Daemon) error { return storageConflict() }

// A storage conflict while registering must not end the stream as Aborted:
// the daemon reads that code as "another process claimed this id" and stops
// reconnecting for good (isFatalError in internal/toolexec/daemonruntime).
func TestConnectDaemonStorageConflictIsNotTheSupersedeSignal(t *testing.T) {
	svc := newTestService(conflictingRepo{newOwnershipRepo(map[string]string{})})
	t.Cleanup(svc.Close)

	_, err := connectAs(t, svc, "user-A", "", uuid.NewString())

	require.Error(t, err)
	require.Equal(t, connect.CodeUnavailable, svcerr.Code(err),
		"a storage conflict must put the daemon on its redial path: %v", err)
}
