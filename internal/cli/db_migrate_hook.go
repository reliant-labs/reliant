package cli

// `forge db` under the migrations hook (forge.yaml `database.migrations.tool`).
//
// A project that keeps goose, atlas, flyway, dbmate, golang-migrate, prisma,
// drizzle, alembic, django, rails, knex, sequelize or a command of its own gets the verbs that mean the same thing whatever applies
// the migrations — `migrate up` and `migrate status` (and `version`, its
// script-facing twin) run the project's tool through internal/migrationhook,
// and `reset` re-migrates with it — and a refusal naming the tool's own
// equivalent for the verbs that act on forge's migrator's state or file
// shape: `migrate force`, `migration new`, `migration rebase`, `squash`.
// Running them would write forge-shaped files into another tool's directory,
// or repair a ledger (schema_migrations_applied) that tool never wrote.

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/forge/internal/database"
	"github.com/reliant-labs/forge/internal/migrationhook"
)

// projectMigrationHook returns the migration hook of the database the db
// commands act on — the one whose migrations live in migDir (the resolved
// --dir, or the --db database's), else the primary — with its directory set
// to migDir, and false when forge's own migrator applies them. With several
// declared databases, a migDir none of them names is an error
// (config.ErrMigrationsDirUnowned): handing it to the primary's tool could run
// the wrong migrator over another tool's files.
func projectMigrationHook(migDir string) (migrationhook.Hook, bool, error) {
	h, ok := migrationhook.ResolveIn(dbProjectRoot())
	if migDir != "" {
		var err error
		if h, ok, err = migrationhook.ResolveForNamedDir(dbProjectRoot(), migDir); err != nil {
			return h, false, err
		}
	}
	if !ok {
		return h, false, nil
	}
	if migDir != "" {
		if abs, err := filepath.Abs(migDir); err == nil {
			h.Dir = abs
			if rel, rerr := filepath.Rel(h.ProjectDir, abs); rerr == nil {
				h.RelDir = filepath.ToSlash(rel)
			}
		}
	}
	return h, true, nil
}

// runHookMigrate runs the hook's apply (status false) or status argv against
// dsn, streaming the tool's output.
func runHookMigrate(w io.Writer, h migrationhook.Hook, dsn string, status bool) error {
	inv := migrationhook.Invocation{DSN: dsn, Phase: migrationhook.PhaseCLI, Stdout: w, Stderr: os.Stderr}
	if status {
		if len(h.Status) == 0 && h.HasLedger() {
			return printHookLedger(w, h, dsn)
		}
		_, _ = fmt.Fprintf(w, "Migration status from %s (forge.yaml database.migrations.tool):\n", h.Tool)
		return migrationhook.Status(context.Background(), h, inv)
	}
	_, _ = fmt.Fprintf(w, "Applying %s with %s (forge.yaml database.migrations.tool)...\n", h.RelDir, h.Tool)
	if err := migrationhook.Apply(context.Background(), h, inv); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "✅ %s applied the migrations\n", h.Tool)
	return nil
}

// printHookLedger is `migrate status` for a tool with no status command of
// its own (drizzle-kit has none): what forge reads from the tool's history
// table, the same reading the deploy and seed gates trust.
func printHookLedger(w io.Writer, h migrationhook.Hook, dsn string) error {
	ctx := context.Background()
	db, err := database.ConnectDB(ctx, dsn)
	if err != nil {
		return fmt.Errorf("connect to read %s's history: %w", h.Tool, err)
	}
	defer func() { _ = db.Close() }()
	l, exists, err := h.ReadLedger(ctx, db)
	if err != nil {
		return err
	}
	table := l.Table.Name
	if l.Table.Schema != "" {
		table = l.Table.Schema + "." + table
	}
	_, _ = fmt.Fprintf(w, "Migration status from %s's history table %s (forge.yaml database.migrations.tool):\n", h.Tool, table)
	if !exists {
		_, _ = fmt.Fprintf(w, "  no history table: nothing applied\n")
		return nil
	}
	_, _ = fmt.Fprintf(w, "  applied: %d\n", len(l.Applied))
	if head := l.Head(); head != "" {
		_, _ = fmt.Fprintf(w, "  head:    %s\n", head)
	}
	if l.Dirty != "" {
		_, _ = fmt.Fprintf(w, "  FAILED part-way: %s (repair it with %s, then migrate again)\n", l.Dirty, h.Tool)
	}
	if len(l.Applied) > 0 {
		_, _ = fmt.Fprintf(w, "  %s\n", strings.Join(l.Applied, "\n  "))
	}
	return nil
}

// refuseUnderMigrationHook is the error for a db verb that only exists for
// forge's own migrator.
func refuseUnderMigrationHook(verb string, h migrationhook.Hook, instead string) error {
	return fmt.Errorf("`forge db %s` acts on forge's own migrator, but %s applies this project's migrations (forge.yaml database.migrations.tool) — %s",
		verb, h.Tool, instead)
}
