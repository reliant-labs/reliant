// File: internal/cli/db_migrate_kit.go
//
// `forge db migrate` runs forge's migrator — forge/pkg/migratekit, the package
// a project's own `<binary> db migrate up` and a server's AutoMigrate run —
// over the project's migrations directory.
//
// It used to shell out to the golang-migrate CLI, which applies SQL and keeps
// one version number. Every check migratekit adds on top of golang-migrate was
// skipped on that path, and each one mattered:
//
//   - the run lock, which serializes a migration run against a server booting
//     with AUTO_MIGRATE and against another replica;
//   - the applied record and its refusals: a version applied from a different
//     file, and a version the schema passed without applying it. Worse, a
//     version the CLI applied got no record row, so a server's next
//     AutoMigrate refused it as MISSING;
//   - adoption of a database goose migrated (`-- forge:adopts`): the CLI ran
//     the baseline's SQL against goose's schema and failed on its first
//     CREATE TABLE, leaving the database dirty;
//   - the schema-ahead verdict for a binary older than its schema.
//
// The output and refusals follow the scaffolded `<binary> db migrate up`
// (internal/templates/project/cmd-tree-db.go.tmpl), so one database reports
// the same facts whichever command migrated it.

package cli

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/reliant-labs/forge/pkg/dbgrants"
	"github.com/reliant-labs/forge/pkg/migratekit"
	"github.com/reliant-labs/forge/pkg/migratekit/compat"
	"github.com/reliant-labs/forge/pkg/seedplan"
)

// projectMigrations lists the migrations in migDir, in version order, as
// migratekit reads them.
func projectMigrations(migDir string) ([]compat.Migration, error) {
	return compat.Scan(os.DirFS(migDir), ".")
}

// withProjectMigrator opens migratekit over migDir, runs fn and closes it on
// every path. A close error is a warning on w: the command's own outcome has
// already been decided, and turning a failed cleanup into a non-zero exit
// would fail a run whose schema change landed.
func withProjectMigrator(w io.Writer, dsn, migDir string, fn func(*migratekit.Migrator) error) error {
	return withProjectMigratorLimits(w, dsn, migDir, migratekit.Limits{}, fn)
}

// withProjectMigratorLimits is withProjectMigrator with the run's lock and
// statement timeouts and retry set.
func withProjectMigratorLimits(w io.Writer, dsn, migDir string, limits migratekit.Limits, fn func(*migratekit.Migrator) error) error {
	opts := projectMigratorOptions(migDir, dsn)
	opts.Run = migratekit.RunOptions{Limits: limits, Logger: slog.New(slog.NewTextHandler(w, nil))}
	m, err := migratekit.Open(opts)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := m.Close(); cerr != nil {
			_, _ = fmt.Fprintf(w, "warning: close migrator: %v\n", cerr)
		}
	}()
	return fn(m)
}

// projectMigratorOptions is migratekit.Open's input for the migrations in
// migDir. A project's migrations directory sits beside db/grants/, the
// read-only role's grants the migrator applies after every run
// (pkg/migratekit/grants.go), exactly as the embedded set does, so the set is
// opened from the directory ABOVE it. Any other layout is opened as it is.
func projectMigratorOptions(migDir, dsn string) migratekit.Options {
	if filepath.Base(migDir) == "migrations" {
		return migratekit.Options{FS: os.DirFS(filepath.Dir(migDir)), Dir: "migrations", DSN: dsn}
	}
	return migratekit.Options{FS: os.DirFS(migDir), DSN: dsn}
}

// runMigrateUp applies every pending migration in migDir.
//
// A schema that is ALREADY dirty is refused before anything runs, with forge's
// recovery path (dirtyMigrationMessage) rather than golang-migrate's "Dirty
// database version N. Fix and force version." Checking first is what keeps
// that advice off a migration that is simply broken: golang-migrate marks the
// schema dirty as it fails, and forcing past SQL that never ran is worse than
// the raw error.
func runMigrateUp(w io.Writer, dsn, migDir string) error {
	return runMigrateUpWith(w, dsn, migDir, migratekit.Limits{})
}

// runMigrateUpWith is runMigrateUp under the given lock and statement
// timeouts and retry limits (pkg/migratekit/locktimeout.go).
func runMigrateUpWith(w io.Writer, dsn, migDir string, limits migratekit.Limits) error {
	h, ok, herr := projectMigrationHook(migDir)
	if herr != nil {
		return herr
	}
	if ok {
		if limits != (migratekit.Limits{}) {
			_, _ = fmt.Fprintf(w, "note: --lock-timeout / --statement-timeout / --lock-attempts govern forge's migrator; %s runs with its own\n", h.Tool)
		}
		return runHookMigrate(w, h, dsn, false)
	}
	ms, err := projectMigrations(migDir)
	if err != nil {
		return err
	}
	if len(ms) == 0 {
		_, _ = fmt.Fprintf(w, "no migrations in %s — nothing to apply (write one with `forge db migration new <name>`)\n", migDir)
		return nil
	}
	return withProjectMigratorLimits(w, dsn, migDir, limits, func(m *migratekit.Migrator) error {
		state, err := m.State()
		if err != nil {
			return err
		}
		if state.Dirty {
			return fmt.Errorf("%s", dirtyMigrationMessage(&seedplan.MigrationBlock{
				Dirty:   true,
				Version: strconv.FormatUint(uint64(state.Version), 10),
			}, "up"))
		}
		res, err := m.Up()
		if err != nil {
			return fmt.Errorf("migrate up: %w", err)
		}
		reportMigrateUp(w, res)
		return nil
	})
}

// reportMigrateUp prints what an Up did, in the scaffolded binary's words.
func reportMigrateUp(w io.Writer, res migratekit.Result) {
	defer reportGrants(w, res)
	if a := res.Adopted; a != nil {
		_, _ = fmt.Fprintln(w, a.String())
	}
	if a := res.Ahead; a != nil {
		_, _ = fmt.Fprintf(w, "SCHEMA AHEAD OF THESE MIGRATIONS: database is at version %d, the directory holds up to %d; "+
			"version(s) %v were declared backward-compatible — nothing applied\n", a.Version, a.Latest, a.Versions)
		return
	}
	if !res.Changed {
		_, _ = fmt.Fprintf(w, "no pending migrations (version=%d)\n", res.After.Version)
		return
	}
	if !res.Before.Applied {
		_, _ = fmt.Fprintf(w, "migrations applied: none -> %d\n", res.After.Version)
		return
	}
	_, _ = fmt.Fprintf(w, "migrations applied: %d -> %d\n", res.Before.Version, res.After.Version)
}

// reportGrants says what a run did with the read-only role's grants, when the
// project has any. A missing role is said plainly: it is the normal state of a
// database nobody provisioned the role for, and the reason `forge db query`
// has nothing to connect as.
func reportGrants(w io.Writer, res migratekit.Result) {
	if g := res.Grants; g != nil {
		switch {
		case g.RoleMissing:
			_, _ = fmt.Fprintf(w, "read-only grants not applied: this database has no %s role\n", dbgrants.RoleName)
		case g.Applied:
			_, _ = fmt.Fprintf(w, "read-only grants applied (%s)\n", dbgrants.RoleName)
		}
	}
	// The dashboard role's grants are the project's own migrations, so only
	// its creation is news.
	if d := res.Dashboard; d != nil && d.Created {
		_, _ = fmt.Fprintf(w, "dashboard role created (%s, NOLOGIN): migrations can grant to it; the deploy decides whether it logs in\n", dbgrants.DashboardRoleName)
	}
	if d := res.Dashboard; d != nil {
		for _, v := range d.Warnings {
			_, _ = fmt.Fprintf(w, "warning: the %s role can do more than read, which is harmless while it cannot log in but fails migrations once it can: %s\n", dbgrants.DashboardRoleName, v)
		}
	}
	var definers []string
	if res.Grants != nil {
		definers = append(definers, res.Grants.SecurityDefiner...)
	}
	if res.Dashboard != nil {
		definers = append(definers, res.Dashboard.SecurityDefiner...)
	}
	if len(definers) > 0 {
		slices.Sort(definers)
		definers = slices.Compact(definers)
		_, _ = fmt.Fprintf(w, "warning: SECURITY DEFINER functions are executable by a database role forge provisions and run as their owner, so they can return columns the role has no SELECT on: %s\n", strings.Join(definers, ", "))
	}
}

// runMigrateStatus reports the schema's version against the migrations in
// migDir. An unmigrated database is a normal state, not an error.
func runMigrateStatus(w io.Writer, dsn, migDir string) error {
	h, ok, herr := projectMigrationHook(migDir)
	if herr != nil {
		return herr
	}
	if ok {
		return runHookMigrate(w, h, dsn, true)
	}
	ms, err := projectMigrations(migDir)
	if err != nil {
		return err
	}
	return withProjectMigrator(w, dsn, migDir, func(m *migratekit.Migrator) error {
		state, err := m.State()
		if err != nil {
			return err
		}
		switch {
		case !state.Applied:
			_, _ = fmt.Fprintln(w, "version: none (no migrations have been applied)")
		case state.Dirty:
			_, _ = fmt.Fprintf(w, "version: %d, DIRTY (it failed part-way; `forge db migrate up` prints the recovery)\n", state.Version)
		default:
			_, _ = fmt.Fprintf(w, "version: %d\n", state.Version)
		}
		if len(ms) == 0 {
			_, _ = fmt.Fprintf(w, "latest:  none (%s holds no migrations)\n", migDir)
			return nil
		}
		latest := ms[len(ms)-1].Version
		if state.Applied && !state.Dirty && squashedBy(ms[0], state.Version) {
			// A database the squashed history built: `migrate up` adopts it,
			// then applies everything after the baseline.
			_, _ = fmt.Fprintf(w, "latest:  %d (%s)\npending: %d after adopting %s\n", latest, migDir, len(ms)-1, ms[0].Name)
			_, _ = fmt.Fprintf(w, "the schema is at a version %s squashed: `forge db migrate up` adopts the database if it applied every version that baseline lists, running none of its SQL\n", ms[0].Name)
			return nil
		}
		pending := 0
		carried := false
		for _, mig := range ms {
			if !state.Applied || mig.Version > state.Version {
				pending++
			}
			carried = carried || mig.Version == state.Version
		}
		_, _ = fmt.Fprintf(w, "latest:  %d (%s)\npending: %d\n", latest, migDir, pending)
		switch {
		case !state.Applied || carried:
		case state.Version > latest:
			_, _ = fmt.Fprintf(w, "the schema is AHEAD of %s: `forge db migrate up` reports whether that is safe\n", migDir)
		default:
			_, _ = fmt.Fprintf(w, "the schema is at version %d, which no migration in %s carries: `forge db migrate up` reports why, and applies nothing\n", state.Version, migDir)
		}
		return nil
	})
}

// squashedBy reports whether version is one the baseline m declares it
// squashed (`-- forge:adopts forge ...`).
func squashedBy(m compat.Migration, version uint) bool {
	return m.Adopts != nil && m.Adopts.Tool == compat.ToolForge && slices.Contains(m.Adopts.Versions, int64(version))
}

// runMigrateVersion prints the schema's version alone — `N`, or `N (dirty)` —
// for a script to read. No migration applied is an error, as it was from the
// golang-migrate CLI, so a script never reads a version that does not exist.
func runMigrateVersion(w io.Writer, dsn, migDir string) error {
	h, ok, herr := projectMigrationHook(migDir)
	if herr != nil {
		return herr
	}
	if ok {
		// The tool's version is in its own words; forge does not parse it.
		return runHookMigrate(w, h, dsn, true)
	}
	return withProjectMigrator(w, dsn, migDir, func(m *migratekit.Migrator) error {
		state, err := m.State()
		if err != nil {
			return err
		}
		if !state.Applied {
			return fmt.Errorf("no migration has been applied")
		}
		if state.Dirty {
			_, _ = fmt.Fprintf(w, "%d (dirty)\n", state.Version)
			return nil
		}
		_, _ = fmt.Fprintf(w, "%d\n", state.Version)
		return nil
	})
}

// runMigrateForce records version as the schema's, clean, without running
// SQL. migratekit keeps its applied record in step (Migrator.Force), which is
// what lets the `force` → `up` recovery through: forced by golang-migrate
// alone, the version had no record row and the next Up refused it as MISSING.
// -1 is golang-migrate's "no version".
//
// With stoppedAt (--stopped-at), it is migratekit's ForceStopped instead: the
// state is read again under the run lock, and the force is refused, writing
// nothing, unless the schema is still dirty at exactly stoppedAt and version
// is an embedded migration below it.
func runMigrateForce(w io.Writer, dsn, migDir, arg string, stoppedAt *uint) error {
	h, ok, herr := projectMigrationHook(migDir)
	if herr != nil {
		return herr
	}
	if ok {
		return refuseUnderMigrationHook("migrate force", h, "repair the state with "+h.Tool+"'s own command (it keeps its own version table)")
	}
	if stoppedAt != nil {
		version, err := strconv.ParseUint(arg, 10, 0)
		if err != nil {
			return fmt.Errorf("force: %q is not a migration version to step back to (a non-negative integer below --stopped-at)", arg)
		}
		return withProjectMigrator(w, dsn, migDir, func(m *migratekit.Migrator) error {
			if err := m.ForceStopped(*stoppedAt, uint(version)); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(w, "forced version %d: migration %d had stopped part-way; the dirty flag is cleared, no SQL was run, and the next 'up' runs every migration after %d\n", version, *stoppedAt, version)
			return nil
		})
	}
	version, err := strconv.Atoi(arg)
	if err != nil || version < -1 {
		return fmt.Errorf("force: %q is not a migration version (an integer, or -1 for none)", arg)
	}
	return withProjectMigrator(w, dsn, migDir, func(m *migratekit.Migrator) error {
		if err := m.Force(version); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(w, "forced version %d: the dirty flag is cleared and no SQL was run\n", version)
		return nil
	})
}
