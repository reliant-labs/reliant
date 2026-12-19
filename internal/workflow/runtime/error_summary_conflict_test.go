package runtime

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db"
)

// conflictSummary is what a user reads for a transient write conflict.
const conflictSummary = "Busy saving several things at once — retrying automatically"

// forgeConflict is what forge's RunTx really returns for a body failing with
// raw on its only attempt: svcerr.Aborted, with raw as its server-only cause.
func forgeConflict(t *testing.T, raw error) error {
	t.Helper()
	err := db.NewTestRepo(t).ORM().RunTx(context.Background(), orm.Serializable.WithMaxAttempts(1),
		func(context.Context) error { return raw })
	require.Error(t, err)
	require.NotContains(t, err.Error(), "40001", "the premise: forge's Aborted keeps the SQLSTATE out of its text")
	return err
}

// Once a conflict crosses Temporal only its text is left, and forge's Aborted
// text no longer names the SQLSTATE: its own message must still read as the
// self-correcting conflict it is.
func TestTransactionConflictSummaryFromForgeAbortedText(t *testing.T) {
	t.Parallel()
	err := forgeConflict(t, &pgconn.PgError{Code: "40001", Message: "could not serialize access due to concurrent update"})

	require.Equal(t, conflictSummary,
		extractLLMErrorSummary("activity error (type: SaveMessage, scheduledEventID: 5, startedEventID: 6, identity: w): save message: "+err.Error()))
}
