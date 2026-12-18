package runtime

import (
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

// While the failure is still an error value, a conflict is recognised by its
// driver error, raw or as forge's cause, before any text is matched.
func TestTransactionConflictSummaryFromErrorValue(t *testing.T) {
	t.Parallel()
	raw := &pgconn.PgError{Code: "40001", Message: "could not serialize access due to concurrent update"}
	deadlock := &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}

	for name, err := range map[string]error{
		"raw 40001":     raw,
		"raw 40P01":     deadlock,
		"forge aborted": forgeConflict(t, raw),
	} {
		require.Equal(t, transactionConflictSummary,
			extractActivityFailureSummary("SaveMessage", fmt.Errorf("save message: %w", err)), name)
	}
	require.Equal(t, conflictSummary, transactionConflictSummary)

	require.NotEqual(t, transactionConflictSummary,
		extractActivityFailureSummary("SaveMessage", fmt.Errorf("save: %w", &pgconn.PgError{Code: "23505"})),
		"a unique violation is not a conflict the step retries away")
}
