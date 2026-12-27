package cli

// `forge db restore <env> --to <time>`: declare, in the env's main.k, a new
// managed database restored from another one's backups to a point in time
// (db_restore_kcl.go). It is a writer of a declaration, not an imperative
// restore: the deploy that ships the edit is what creates the database, so the
// restore is reviewed, committed and repeatable like any other change, and it
// never touches the database it restores from.

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/atomicfile"
)

// dbRestoreDefaultRetention is the platform default of how far back hosted
// Postgres keeps backups (7 days of point-in-time recovery). It is the
// fallback only: the source's own window, when the control plane reports it
// (dbRestoreWindowOf), is what --to is checked against. A cluster env's
// object store may keep more, so a time outside the window is warned about,
// not refused.
const dbRestoreDefaultRetention = 7 * 24 * time.Hour

// dbRestoreWindowTimeout bounds the read of the source's window: it only
// shapes a warning, so a slow control plane must not hold up the edit.
const dbRestoreWindowTimeout = 15 * time.Second

// dbRestoreObserved is what the control plane reports about a hosted
// source's restorable window. A zero value means not known.
type dbRestoreObserved struct {
	// Earliest is the floor of point-in-time recovery; zero when unknown.
	Earliest time.Time
	// Latest bounds recovery by continuous WAL or the newest completed backup.
	Latest      time.Time
	LatestBasis string
	// RetentionDays is the source's backup retention; 0 when unknown.
	RetentionDays int
	// Unknown says why nothing was read, for the fallback warning.
	Unknown string
}

// dbRestoreWindowOf reads the source database's window from the env's
// control plane, best effort: any failure (not hosted, signed out, never
// deployed, an older control plane) comes back as Unknown. A var so a test
// states the answer instead of rendering and calling out.
var dbRestoreWindowOf = func(ctx context.Context, projectDir, env, source string, now time.Time) dbRestoreObserved {
	ctx, cancel := context.WithTimeout(ctx, dbRestoreWindowTimeout)
	defer cancel()
	e, err := dbBackupsRender(ctx, projectDir, env)
	if err != nil || e == nil {
		return dbRestoreObserved{Unknown: "the env did not render"}
	}
	i := slices.IndexFunc(e.Databases, func(d DatabaseEntity) bool { return d.Name == source })
	if i < 0 || !e.Databases[i].Hosted() {
		return dbRestoreObserved{Unknown: source + " is not on Reliant hosting"}
	}
	r, err := openHostedDBBackups(ctx, env, e)
	if err != nil {
		return dbRestoreObserved{Unknown: err.Error()}
	}
	db, err := r.read(ctx, source, now)
	if err != nil {
		return dbRestoreObserved{Unknown: err.Error()}
	}
	obs := dbRestoreObserved{RetentionDays: db.RetentionDays, LatestBasis: db.LatestRestorableBasis}
	if t, err := time.Parse(time.RFC3339, db.EarliestRestorableAt); err == nil {
		obs.Earliest = t
	}
	if t, err := time.Parse(time.RFC3339, db.LatestRestorableAt); err == nil {
		obs.Latest = t
	}
	switch {
	case db.BackupsActivityUnknown:
		obs.Unknown = "the control plane reports no backup activity state for " + source
	case !db.BackupsActive:
		obs.Unknown = "backups are not active for " + source + " (a free claimable database has none)"
	case obs.Earliest.IsZero() && obs.RetentionDays == 0:
		obs.Unknown = "the control plane reports no window for " + source
	}
	return obs
}

// dbRestoreWindowWarning is the warning for a --to outside the source's
// window, "" when it is inside (or nothing says otherwise).
func dbRestoreWindowWarning(source, pit string, now time.Time, obs dbRestoreObserved) string {
	t, err := time.Parse(time.RFC3339, pit)
	if err != nil {
		return ""
	}
	if !obs.Latest.IsZero() && t.After(obs.Latest) {
		basis := ""
		if obs.LatestBasis == dbRestoreLatestLastBackup {
			basis = " (the newest completed base backup; WAL archiving is not healthy)"
		}
		return fmt.Sprintf("warning: %s is after %s's latest restorable time, %s%s, so a hosted restore to it fails at deploy (%s db backups shows the window)",
			pit, source, obs.Latest.UTC().Format(time.RFC3339), basis, Name())
	}
	if !obs.Earliest.IsZero() && t.Before(obs.Earliest) {
		return fmt.Sprintf("warning: %s is before %s's earliest restorable time, %s, so a hosted restore to it fails at deploy (%s db backups shows the window)",
			pit, source, obs.Earliest.UTC().Format(time.RFC3339), Name())
	}
	if !obs.Earliest.IsZero() {
		return ""
	}
	switch {
	case obs.RetentionDays > 0:
		if now.Sub(t) > time.Duration(obs.RetentionDays)*24*time.Hour {
			return fmt.Sprintf("warning: %s is more than %d days ago; %s keeps %d days of backups, so a hosted restore to it fails at deploy",
				pit, obs.RetentionDays, source, obs.RetentionDays)
		}
	default:
		if now.Sub(t) > dbRestoreDefaultRetention {
			why := ""
			if obs.Unknown != "" {
				why = "; forge could not read " + source + "'s own window: " + firstLine(obs.Unknown)
			}
			return fmt.Sprintf("warning: %s is more than 7 days ago; hosted Postgres keeps 7 days of backups (platform default%s), so a hosted restore to it fails at deploy", pit, why)
		}
	}
	return ""
}

// dbRestoreGuide is the guide that walks the whole procedure.
const dbRestoreGuide = "https://docs.reliantlabs.io/guides/hosting/restore-postgres-point-in-time"

// dbRestoreRender renders env's managed databases; a var so a test states
// the render instead of evaluating KCL.
var dbRestoreRender = func(ctx context.Context, projectDir, env string) ([]DatabaseEntity, error) {
	entities, err := RenderKCL(ctx, projectDir, env)
	if err != nil {
		return nil, err
	}
	return entities.Databases, nil
}

type dbRestoreOptions struct {
	to       string
	database string
	as       string
	dryRun   bool
	now      func() time.Time
	// adopt, repoint and jsonOut are --adopt's (db_restore_adopt.go).
	adopt   string
	repoint bool
	jsonOut bool
}

func newDBRestoreCommand() *cobra.Command {
	opts := dbRestoreOptions{now: time.Now}
	cmd := &cobra.Command{
		Use:   "restore <env> (--to <time> | --adopt <restore-id|name>)",
		Short: "Declare a managed database restored from backups to a point in time, or adopt a restored copy (writes the env's KCL)",
		Long: `Declare a new managed database, restored from an existing one's backups to a
point in time, in deploy/kcl/<env>/main.k.

  forge db restore prod --to 2026-11-20T15:02:00Z
  forge db restore prod --to 2026-11-20T15:02:00Z --database shop --as shop-before-inc12
  forge db restore prod --to 2026-11-20T15:02:00Z --dry-run    # print the edit, write nothing

A restore is a declaration: a forge.ManagedDatabase whose spec.restore names
the source database and the time. This command writes it beside the source
(same runtime and namespace), lists it in the same Bundle databases list, and
renders the env to prove the edit took. It never touches the source: a
restore always creates a NEW database, so a mistaken one cannot make things
worse. The deploy that ships the edit creates it, from the source's newest base
backup before --to, replaying archived changes up to it.

  --to        an RFC 3339 time (2026-11-20T15:02:00Z, or with an offset), not in
              the future. Recovery stops there: a change committed after it is
              not replayed. A hosted source's window (7 days of backups by
              default) is read from its control plane, and a time outside
              it is warned about: forge db backups <env> shows it.
  --database  the database to restore from; default the env's only managed one
  --as        the new database's name; default <source>-restored

Then: review and commit the edit, build and deploy a release, check the
restored rows (forge db query <env> "<sql>" --database <name>), and point the
app at it by passing its name where the env passes the source's.

ADOPTING A RESTORED COPY. A restore made in the Reliant web app (a hosted
database's Backups) creates a restored database the platform runs beside
the declared ones: not in main.k, and discarded 14 days after it is ready
unless adopted. --adopt declares it, by name, in main.k:

  forge db restore prod --adopt shop-restore-202612081500
  forge db restore prod --adopt <restore-id> --repoint     # also switch the app to it
  forge db restore prod --adopt <restore-id> --dry-run     # print the diff, write nothing

  --adopt     the restore's id, or the restored database's name. It must be
              ready. The declaration goes beside the database it was restored
              from, at the copy's size, with a restore block recording where it
              came from (never replayed: the database exists). On a control
              plane that does not list restores, give the restored database's
              name, and --database names its source if the env has several.
  --repoint   also rewrite every reference main.k makes to the source database
              (forge.DatabaseRef {name = "<source>"}, databaseRef {name = ...},
              and <source var>.name) to the restored copy. The render must show
              every workload that read the source reading the copy, or nothing
              is written. The source stays declared, its data kept, until you
              remove its declaration.
  --json      print one document (schema "` + dbAdoptSchema + `"): ok, exit_code,
              error, environment, reason (on a refusal), restore{id, name,
              source_database, point_in_time, state, storage_gib, expires_at,
              source}, file, declared, repointed[{workload, env_var}], dry_run,
              diff and next. A field is absent when unset.

The deploy that ships the edit adopts the copy (its data and id are kept,
its expiry stops). Exit codes: 0 written, or already declared; 1 the request
is wrong (no such restore, one not ready, a refusal); 2 forge could not look
(signed out, the control plane unreachable).

The guide: ` + dbRestoreGuide,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			projectDir, err := requireProjectDir("forge db restore")
			if err != nil {
				return err
			}
			if opts.adopt == "" {
				switch {
				case opts.repoint:
					return fmt.Errorf("--repoint switches the app to a restored database you adopt: use it with --adopt <restore-id|name>")
				case opts.jsonOut:
					return fmt.Errorf("--json is --adopt's: a --to restore prints the edit it writes")
				}
				return runDBRestore(cmd.Context(), cmd.OutOrStdout(), projectDir, args[0], opts)
			}
			if opts.to != "" || opts.as != "" {
				return fmt.Errorf("--adopt declares a restored database the platform already made, under its own name and point in time: drop --to and --as")
			}
			if !opts.jsonOut {
				return runDBRestoreAdopt(cmd.Context(), cmd.OutOrStdout(), projectDir, args[0], opts, nil)
			}
			doc := &dbAdoptDocument{}
			err = runDBRestoreAdopt(cmd.Context(), cmd.ErrOrStderr(), projectDir, args[0], opts, doc)
			doc.stamp(err)
			if werr := writeJSONDocument(cmd.OutOrStdout(), doc); werr != nil {
				return werr
			}
			return err
		},
	}
	cmd.Flags().StringVar(&opts.to, "to", "", "the point in time to restore to, RFC 3339 (required)")
	cmd.Flags().StringVar(&opts.database, "database", "", "the managed database to restore from (default: the env's only one)")
	cmd.Flags().StringVar(&opts.as, "as", "", "the restored database's name (default: <source>-restored)")
	cmd.Flags().BoolVar(&opts.dryRun, "dry-run", false, "print the edit and write nothing")
	cmd.Flags().StringVar(&opts.adopt, "adopt", "", "declare a restored database the platform made (its restore id, or its name) in main.k")
	cmd.Flags().BoolVar(&opts.repoint, "repoint", false, "with --adopt: also switch every reference to the source database to the restored one")
	cmd.Flags().BoolVar(&opts.jsonOut, "json", false, "with --adopt: print one JSON document ("+dbAdoptSchema+")")
	return cmd
}

// dbRestorePointInTime validates --to and spells it in UTC, as the
// ManagedDatabase spec's RFC 3339 check accepts it.
func dbRestorePointInTime(to string, now time.Time) (string, error) {
	if strings.TrimSpace(to) == "" {
		return "", fmt.Errorf("--to <time> is required: the RFC 3339 moment to restore to, e.g. %s", now.UTC().Add(-time.Hour).Truncate(time.Minute).Format(time.RFC3339))
	}
	t, err := time.Parse(time.RFC3339, to)
	if err != nil {
		return "", fmt.Errorf("--to %q is not an RFC 3339 time: write it in full with a zone, e.g. 2026-11-20T15:02:00Z", to)
	}
	if t.After(now) {
		return "", fmt.Errorf("--to %s is in the future (now is %s): a restore replays backups up to a moment that has happened", t.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	}
	return t.UTC().Format(time.RFC3339), nil
}

func runDBRestore(ctx context.Context, out io.Writer, projectDir, env string, opts dbRestoreOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.now == nil {
		opts.now = time.Now
	}
	now := opts.now()
	pit, err := dbRestorePointInTime(opts.to, now)
	if err != nil {
		return err
	}
	if env == "" || strings.ContainsAny(env, `/\`) || strings.HasPrefix(env, ".") {
		return fmt.Errorf("%q is not an env name", env)
	}
	path := filepath.Join(projectDir, "deploy", "kcl", env, "main.k")
	orig, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("env %q has no deploy/kcl/%s/main.k in this checkout: forge db restore writes the restore into an env's main.k", env, env)
		}
		return err
	}
	rel := filepath.ToSlash(relOrAbs(projectDir, path))
	next, source, inserts, err := restoreInKCLInserts(string(orig), opts.database, opts.as, pit)
	if err != nil {
		return fmt.Errorf("forge db restore %s: %w", env, err)
	}
	name := opts.as
	if name == "" {
		name = source + "-restored"
	}
	if w := dbRestoreWindowWarning(source, pit, now, dbRestoreWindowOf(ctx, projectDir, env, source, now)); w != "" {
		_, _ = fmt.Fprintln(out, w)
	}
	if opts.dryRun {
		_, _ = fmt.Fprintf(out, "would declare database %s in %s: %s as it was at %s (nothing written)\n\n", name, rel, source, pit)
		_, _ = fmt.Fprint(out, insertPreview(string(orig), next, inserts))
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if err := atomicfile.WriteFile(path, []byte(next), info.Mode().Perm()); err != nil {
		return err
	}
	if back, err := os.ReadFile(path); err != nil || string(back) != next {
		_ = atomicfile.WriteFile(path, orig, info.Mode().Perm())
		return fmt.Errorf("forge db restore: %s did not read back as written; restored it", rel)
	}
	dbs, rerr := dbRestoreRender(ctx, projectDir, env)
	if rerr == nil {
		rerr = renderedRestore(dbs, source, name, pit)
	}
	if rerr != nil {
		if werr := atomicfile.WriteFile(path, orig, info.Mode().Perm()); werr != nil {
			return fmt.Errorf("forge db restore: %v; and restoring %s failed: %w", rerr, rel, werr)
		}
		return fmt.Errorf("forge db restore %s: %v\n  %s is unchanged", env, rerr, rel)
	}
	_, _ = fmt.Fprintf(out, "declared database %s in %s: %s as it was at %s\n", name, rel, source, pit)
	_, _ = fmt.Fprintf(out, "  the app still reads %s. Next:\n", source)
	_, _ = fmt.Fprintf(out, "    1. review and commit it, then build and deploy a release (forge env build %[1]s --release <v>; forge env deploy %[1]s <v>): the deploy creates %[2]s\n", env, name)
	_, _ = fmt.Fprintf(out, "    2. check the rows: forge db query %s \"<select ...>\" --database %s\n", env, name)
	_, _ = fmt.Fprintf(out, "    3. point the app at it: pass %s's name where the env passes %s's, and deploy again\n", name, source)
	_, _ = fmt.Fprintf(out, "  guide: %s\n", dbRestoreGuide)
	return nil
}

// renderedRestore checks the env's render carries the restore as declared.
func renderedRestore(dbs []DatabaseEntity, source, name, pit string) error {
	var gotSource, gotNew bool
	for _, d := range dbs {
		switch d.Name {
		case source:
			gotSource = true
		case name:
			r := d.Spec.Restore
			if r == nil || r.SourceDatabase != source || r.PointInTime != pit {
				return fmt.Errorf("the rendered database %s does not carry restore {sourceDatabase = %q, pointInTime = %q}", name, source, pit)
			}
			gotNew = true
		}
	}
	// Both must render: the copy, and the source it restores from. Neither
	// alone proves the edit reached the env the restore is for.
	if !gotNew {
		return fmt.Errorf("the edit does not reach the env's rendered databases (the Bundle may be built in another file)")
	}
	if !gotSource {
		return fmt.Errorf("the env renders no database %q to restore from", source)
	}
	return nil
}

// insertPreview shows each insertion as the edited file's lines that hold
// it, prefixed "+ ", with the line of the original it follows.
func insertPreview(orig, next string, ins []kclInsert) string {
	var b strings.Builder
	shift := 0
	for i, in := range ins {
		if i > 0 {
			b.WriteString("\n")
		}
		text := strings.Trim(in.text, "\n")
		lo := in.at + shift + strings.Index(in.text, text)
		hi := lo + len(text)
		shift += len(in.text)
		start := strings.LastIndexByte(next[:lo], '\n') + 1
		end := len(next)
		if j := strings.IndexByte(next[hi:], '\n'); j >= 0 {
			end = hi + j
		}
		fmt.Fprintf(&b, "at line %d:\n", strings.Count(orig[:in.at], "\n")+1)
		for _, l := range strings.Split(next[start:end], "\n") {
			b.WriteString("+ " + l + "\n")
		}
	}
	return b.String()
}
