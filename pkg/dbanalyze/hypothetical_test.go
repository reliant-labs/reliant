package dbanalyze_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/dbanalyze"
)

const hypotheticalSchema = `CREATE TABLE events (id bigint PRIMARY KEY, account_id bigint NOT NULL, kind text, at timestamptz);
INSERT INTO events SELECT g, g % 2000, 'k' || (g % 7), now() FROM generate_series(1, 50000) g;
ANALYZE events;`

// On a database without hypopg a session builds the index in a transaction
// it rolls back: the plan uses it, and the database is left without it.
func TestSessionExplainHypotheticalBuildsAndRollsBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := scratchSession(t, hypotheticalSchema)
	plan, err := s.ExplainHypothetical(ctx, "SELECT * FROM events WHERE account_id = $1",
		[]string{`CREATE INDEX CONCURRENTLY IF NOT EXISTS "events_account_id_idx" ON "public"."events" ("account_id")`})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Method != dbanalyze.HypotheticalBuilt || len(plan.Indexes) != 1 || plan.Indexes[0].Name != "events_account_id_idx" {
		t.Fatalf("plan = %+v", plan)
	}
	if plan.Before.NodeType != "Seq Scan" || !plan.Indexes[0].Used || !plan.Improves() || plan.AfterCost >= plan.BeforeCost {
		t.Errorf("before %s (%.0f), after %+v (%.0f), indexes %+v", plan.Before.NodeType, plan.BeforeCost, plan.After, plan.AfterCost, plan.Indexes)
	}
	snap, err := s.StatsSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, ix := range snap.Indexes {
		if ix.Name == "events_account_id_idx" {
			t.Fatal("the hypothetical index outlived the explain")
		}
	}

	// An index the planner has no use for is reported unused.
	plan, err = s.ExplainHypothetical(ctx, "SELECT * FROM events WHERE account_id = 3",
		[]string{"CREATE INDEX ON events (kind)"})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Indexes[0].Name == "" || plan.Indexes[0].Used || plan.Improves() {
		t.Errorf("an index on another column: %+v", plan.Indexes)
	}
}

func TestExplainHypotheticalRefusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, dsn := scratchSession(t, hypotheticalSchema)
	for _, tc := range []struct {
		name, query string
		indexes     []string
		want        string
	}{
		{"not a query", "DROP TABLE events", []string{"CREATE INDEX ON events (kind)"}, "only a query statement"},
		{"two statements", "SELECT 1; SELECT 2", []string{"CREATE INDEX ON events (kind)"}, "one statement"},
		{"no index", "SELECT 1", nil, "at least one"},
		{"not an index", "SELECT 1", []string{"DROP TABLE events"}, "CREATE INDEX"},
		{"an index and more", "SELECT 1", []string{"CREATE INDEX ON events (kind); DROP TABLE events"}, "not 2 statements"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := s.ExplainHypothetical(ctx, tc.query, tc.indexes); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}

	// A source — read-only, production — never builds: without hypopg it
	// refuses, pointing at a clone.
	src, err := dbanalyze.OpenSource(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if _, err := src.ExplainHypothetical(ctx, "SELECT * FROM events WHERE kind = 'k1'", []string{"CREATE INDEX ON events (kind)"}); !errors.Is(err, dbanalyze.ErrNoHypopg) {
		t.Errorf("err = %v, want ErrNoHypopg", err)
	}
}
