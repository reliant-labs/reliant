package dbanalyze_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/dbanalyze"
)

// envHypopgURL names a database with hypopg available (CREATE EXTENSION
// hypopg is run in it), for the one test that needs it: no postgres forge
// embeds ships hypopg. For one, in docker:
//
//	docker run -d --name hypopg -e POSTGRES_PASSWORD=pw -p 127.0.0.1:55439:5432 postgres:16
//	docker exec hypopg sh -c 'apt-get update && apt-get install -y postgresql-16-hypopg'
//	FORGE_TEST_HYPOPG_URL='postgres://postgres:pw@127.0.0.1:55439/postgres?sslmode=disable' \
//	  go test -run TestSourceExplainHypotheticalWithHypopg ./pkg/dbanalyze/
const envHypopgURL = "FORGE_TEST_HYPOPG_URL"

func TestSourceExplainHypotheticalWithHypopg(t *testing.T) {
	dsn := os.Getenv(envHypopgURL)
	if dsn == "" {
		t.Skip(envHypopgURL + " is unset: it names a postgres with hypopg installed (no embedded postgres has it)")
	}
	ctx := context.Background()
	s, err := dbanalyze.Open(ctx, dsn, dbanalyze.SessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, q := range []string{
		"CREATE EXTENSION IF NOT EXISTS hypopg",
		"DROP TABLE IF EXISTS forge_hypopg_events",
		"CREATE TABLE forge_hypopg_events (id bigint PRIMARY KEY, account_id bigint NOT NULL)",
		"INSERT INTO forge_hypopg_events SELECT g, g % 2000 FROM generate_series(1, 50000) g",
		"ANALYZE forge_hypopg_events",
	} {
		if err := s.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	t.Cleanup(func() { _ = s.Exec(context.Background(), "DROP TABLE IF EXISTS forge_hypopg_events") })

	src, err := dbanalyze.OpenSource(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	plan, err := src.ExplainHypothetical(ctx, "SELECT * FROM forge_hypopg_events WHERE account_id = $1",
		[]string{"CREATE INDEX CONCURRENTLY ON forge_hypopg_events (account_id)"})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Method != dbanalyze.HypotheticalHypopg || !plan.Improves() || !strings.Contains(plan.Indexes[0].Name, "btree") {
		t.Errorf("plan = %+v, indexes %+v", plan, plan.Indexes)
	}
	// hypopg's index lived in the source's backend only, and is gone.
	snap, err := src.StatsSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, ix := range snap.Indexes {
		if ix.Table == "forge_hypopg_events" && !ix.Primary {
			t.Errorf("index %s exists", ix.Name)
		}
	}
	// The second definition aborts the transaction after the first has
	// allocated backend-local state. Reusing the source must start clean.
	if _, err := src.ExplainHypothetical(ctx, "SELECT * FROM forge_hypopg_events WHERE account_id = 3",
		[]string{"CREATE INDEX ON forge_hypopg_events (account_id)", "CREATE INDEX ON forge_hypopg_events (missing_column)"}); err == nil {
		t.Fatal("expected the second definition to fail")
	}
	clean, err := src.ExplainHypothetical(ctx, "SELECT * FROM forge_hypopg_events WHERE account_id = 3",
		[]string{"CREATE INDEX ON forge_hypopg_events (id)"})
	if err != nil {
		t.Fatal(err)
	}
	if clean.BeforeCost != plan.BeforeCost || clean.Improves() {
		t.Fatalf("hypopg leaked after an aborted transaction: %+v", clean)
	}
	// The session path takes hypopg too when the database has it.
	plan, err = s.ExplainHypothetical(ctx, "SELECT * FROM forge_hypopg_events WHERE account_id = 3",
		[]string{"CREATE INDEX ON forge_hypopg_events (account_id)"})
	if err != nil || plan.Method != dbanalyze.HypotheticalHypopg || !plan.Improves() {
		t.Errorf("session plan = %+v, %v", plan, err)
	}
}
