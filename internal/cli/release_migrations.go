package cli

// THE MIGRATION-ORDER GUARD on a release (pkg/release migrations.go has the
// why). Two refusals, both before anything ships:
//
//  1. PASSED MIGRATIONS — a release carries a migration the target env's
//     schema has already gone past without applying: a file no release the
//     env applied carried, at a version at or below the highest one any of
//     them did. The env's migrator would refuse it at boot, after the build,
//     with the new pods crash-looping. Judged at `forge env build <env>
//     --release` (before the build, and again at the cut over what the build
//     recorded) and at `forge env deploy <env> <version>`.
//     --allow-passed-migrations waives it, for the one honest case: the SQL
//     was applied to the env's database by hand and recorded in
//     schema_migrations_applied.
//
//  2. UNMERGED MIGRATIONS — a release, for an env on a control plane, cut from
//     a commit carrying one of the PROJECT'S OWN migrations that is not on the
//     default branch. Once such a
//     release reaches an env, that env's schema is ahead of main, and main's
//     next migration can land below it while passing every merge-time check
//     (those compare against main). Requiring release migrations to be merged
//     first keeps main's head at or above every env's, which is what makes
//     the merge-time lint sufficient. --allow-unmerged-migrations waives it
//     (a hotfix that genuinely cannot land on main first); the passed-
//     migration guard still protects the next release. An anonymous
//     deploy (`forge env deploy <env> --claimable`) is exempt: its env is a
//     throwaway preview no team's main races, and it applies the migrations
//     of the working tree it was run from (claimableMigrationNote).
//
// Sibling checkouts are judged only by (1). Their commits are already held to
// the project's pins (source_pin.go), and the pin is the sibling's business.
//
// EVERYTHING THAT CANNOT BE KNOWN IS A NOTE, NEVER A REFUSAL. A ledger that
// cannot list history, an applied release cut before manifests existed, a
// checkout with no default branch: each is said once, and the env's own
// migrator remains the last line of defence. Refusing on missing evidence
// would block every deploy of every project that predates this check.

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/buildtarget"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/migrationgit"
	"github.com/reliant-labs/forge/pkg/release"
)

// Waiver flag names, named by every refusal that can be waived.
const (
	allowPassedMigrationsFlag   = "allow-passed-migrations"
	allowUnmergedMigrationsFlag = "allow-unmerged-migrations"
)

// migrationHistoryCap bounds how many promotions the guard reads back. An
// env's schema head is the highest version ANY applied release carried, so
// the guard reads the whole history it can; the cap only keeps a pathological
// ledger from making a deploy wait.
const migrationHistoryCap = 5000

// migrationSourceID is a migrations directory's identity across machines:
// the canonical repository plus the directory's path inside it. A checkout
// with no remote falls back to the project name, which is stable on the one
// machine such a ledger can be read from.
func migrationSourceID(repo, fallback, relDir string) string {
	base := repo
	if base == "" {
		base = "project:" + fallback
	}
	return strings.TrimSuffix(base, "/") + "/" + strings.TrimPrefix(relDir, "/")
}

// projectMigrationsDir is the project's own migrations directory, absolute,
// and whether it exists: forge.yaml's database.migrations_dir, else
// db/migrations.
func projectMigrationsDir(projectDir string) (string, bool) {
	abs, err := filepath.Abs(config.MigrationsPathIn(projectDir))
	if err != nil {
		return "", false
	}
	info, err := os.Stat(abs)
	return abs, err == nil && info.IsDir()
}

// projectMigrationSet is the project's directory as the build embeds it:
// read from DISK, because go:embed embeds the working tree — a dirty cut's
// bytes include files no commit holds.
func projectMigrationSet(projectDir string, prov release.Provenance) (*release.MigrationSet, error) {
	dir, ok := projectMigrationsDir(projectDir)
	if !ok {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	root := migrationgit.RepoRoot(projectDir)
	rel, ok := migrationgit.RepoRelative(root, dir)
	if !ok {
		rel = config.MigrationsDirIn(projectDir)
	}
	commit := prov.Commit
	if prov.Dirty || !release.ValidObjectID(commit) {
		commit = ""
	}
	s := release.NewMigrationSet(migrationSourceID(prov.Repo, hostedProjectName(), rel), commit, names)
	return &s, nil
}

// siblingMigrationSet is one external checkout's directory, read from git at
// the commit the build recorded — the checkout on disk may have moved since.
// Only a forge project has one: a sibling with no forge.yaml embeds no
// forge migrations.
func siblingMigrationSet(src *buildtarget.Source) (*release.MigrationSet, string) {
	if src == nil || src.Project || src.Dir == "" {
		return nil, ""
	}
	if _, err := os.Stat(filepath.Join(src.Dir, "forge.yaml")); err != nil {
		return nil, ""
	}
	dir := config.MigrationsPathIn(src.Dir)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return nil, ""
	}
	if !release.ValidObjectID(src.Commit) {
		return nil, fmt.Sprintf("%s records no commit, so its migrations were not recorded", src.Dir)
	}
	names, ok := migrationgit.FilesAt(src.Dir, dir, src.Commit)
	if !ok {
		return nil, fmt.Sprintf("%s: commit %s could not be read, so its migrations were not recorded", src.Dir, shortSHA(src.Commit))
	}
	rel, ok := migrationgit.RepoRelative(src.Dir, dir)
	if !ok {
		rel = config.MigrationsDirIn(src.Dir)
	}
	s := release.NewMigrationSet(migrationSourceID(src.Repo, filepath.Base(src.Dir), rel), src.Commit, names)
	return &s, ""
}

// captureReleaseMigrations is the manifest a release records: the project's
// own directory plus every sibling checkout's the build ran in. Nil when the
// release embeds none. A var so a test states the manifest instead of
// staging repositories.
var captureReleaseMigrations = func(projectDir string, prov release.Provenance, uses []sourceUse) (*release.MigrationManifest, []string, error) {
	return captureMigrationSources(projectDir, prov, uses, true)
}

func captureMigrationSources(projectDir string, prov release.Provenance, uses []sourceUse, project bool) (*release.MigrationManifest, []string, error) {
	var (
		m     release.MigrationManifest
		notes []string
		seen  = map[string]bool{}
	)
	var own *release.MigrationSet
	var decls []release.FloorDeclaration
	if project {
		var err error
		own, err = projectMigrationSet(projectDir, prov)
		if err != nil {
			return nil, nil, err
		}
		// Declarations are read beside the sets they describe (see
		// release_floor_declarations.go). A sibling whose commit cannot be read
		// is already a note above and records no set, so it can record no
		// declarations either; that is the one gap, and it is the same one.
		decls, err = projectSchemaDeclarations(own, projectDir)
		if err != nil {
			return nil, nil, err
		}
		fileDecls, err := projectFileDeclarations(projectDir, prov)
		if err != nil {
			return nil, nil, err
		}
		decls = append(decls, fileDecls...)
	}
	if own != nil {
		m.Sets = append(m.Sets, *own)
		seen[own.Source] = true
	}
	seenDeclDirs := map[string]bool{}
	for _, use := range uses {
		s, note := siblingMigrationSet(use.src)
		if note != "" {
			notes = append(notes, note)
		}
		if siblingReadable(use.src) && !seenDeclDirs[use.src.Dir] {
			seenDeclDirs[use.src.Dir] = true
			fd, note, err := siblingFileDeclarations(use.src)
			if err != nil {
				return nil, nil, err
			}
			if note != "" {
				notes = append(notes, note)
			}
			decls = append(decls, fd...)
		}
		if s == nil || seen[s.Source] {
			continue
		}
		sd, err := siblingSchemaDeclarations(s, use.src, config.MigrationsPathIn(use.src.Dir))
		if err != nil {
			return nil, nil, err
		}
		decls = append(decls, sd...)
		seen[s.Source] = true
		m.Sets = append(m.Sets, *s)
	}
	if len(m.Sets) == 0 && len(decls) == 0 {
		return nil, notes, nil
	}
	if m.Sets == nil {
		// "sets": [] rather than null on the wire and in a hosted store's
		// JSON column, for a project whose only entries are declarations.
		m.Sets = []release.MigrationSet{}
	}
	m.Declarations = dedupeDeclarations(decls)
	m.DeclarationsRecorded = true
	for i := range m.Sets {
		m.Sets[i].Adopts = dedupeVersions(m.Sets[i].Adopts)
	}
	m.Normalize()
	if err := m.Validate(); err != nil {
		return nil, nil, err
	}
	return &m, notes, nil
}

// appliedMigrationHistory is the input the passed-migration guard judges
// against: every release env's promotion history names whose deploy did not
// FAIL, newest first, with the manifest it recorded.
//
// A failed promotion is left out on purpose. A rollout the migrator refused
// applied nothing, and counting its files as applied would wave through the
// very file that refused it. A promotion with no recorded outcome counts as
// applied — the common case for a deploy that never waited — so the guard can
// under-refuse there, never over-refuse; the migrator backstops it.
func appliedMigrationHistory(ctx context.Context, projectDir, env string, ledger envLedger) (applied []release.AppliedManifest, unrecorded []string, ok bool, err error) {
	reader, isReader := ledger.Bindings.(bindingHistoryReader)
	if !isReader || ledger.Releases == nil {
		return nil, nil, false, nil
	}
	ctx, span := startUpSpan(ctx, "migration-history")
	defer func() { span.end(err) }()
	var versions []string
	seen := map[string]bool{}
	q := historyQuery{Limit: maxHistoryLimit}
	read := 0
	for read < migrationHistoryCap {
		page, err := reader.HistoryPage(ctx, env, q)
		if err != nil {
			return nil, nil, false, fmt.Errorf("read the promotion history of %s (%s): %w", env, ledger.Bindings.Location(), err)
		}
		for _, p := range page.Promotions {
			read++
			if seen[p.Release] || applyOf(projectDir, env, p).Failed {
				continue
			}
			seen[p.Release] = true
			versions = append(versions, p.Release)
		}
		if page.Next == "" {
			break
		}
		q.Before = page.Next
	}
	listed := listPromotedReleases(ctx, env, ledger.Releases, seen)
	for _, version := range versions {
		rel := listed[version]
		if rel == nil {
			// Not listed is not "records no migrations": ask for it.
			if rel, err = ledger.Releases.Get(ctx, version); err != nil {
				return nil, nil, false, fmt.Errorf("read release %s from %s: %w", version, ledger.Releases.Location(), err)
			}
		}
		if rel == nil || rel.Migrations == nil {
			unrecorded = append(unrecorded, version)
			continue
		}
		applied = append(applied, release.AppliedManifest{Release: version, Manifest: *rel.Migrations})
	}
	return applied, unrecorded, true, nil
}

// promotedReleaseLister is a release ledger that answers the releases ever
// promoted to an env in pages. Optional: a Get is an RPC on a control plane,
// and an env's history grows by a release with every deploy, while the machine
// ledger's Get is a file read.
type promotedReleaseLister interface {
	// PromotedReleases is the releases of want it can list, by version. One it
	// leaves out is unknown, not absent: the caller asks Get.
	PromotedReleases(ctx context.Context, env string, want map[string]bool) (map[string]*release.Release, error)
}

// listPromotedReleases is what releases lists of want, nil when it cannot
// list or the read failed: every release is then read with Get, whose failure
// is the one reported.
func listPromotedReleases(ctx context.Context, env string, releases releaseLedger, want map[string]bool) map[string]*release.Release {
	lister, ok := releases.(promotedReleaseLister)
	if !ok || len(want) == 0 {
		return nil
	}
	listed, err := lister.PromotedReleases(ctx, env, want)
	if err != nil {
		return nil
	}
	return listed
}

// releaseRef names one release of one project against one env: what the
// migration guards judge together.
type releaseRef struct {
	projectDir string
	env        string
	version    string
}

// checkPassedMigrations refuses target (the release `version` carries) when
// env's schema has already passed one of its migrations, unless allow.
// prefix is the caller's log prefix ("[build]", "[deploy]").
func checkPassedMigrations(ctx context.Context, out io.Writer, prefix string, rel releaseRef, target *release.MigrationManifest, ledger envLedger, allow bool) error {
	if target == nil {
		return nil
	}
	projectDir, env, version := rel.projectDir, rel.env, rel.version
	applied, unrecorded, ok, err := appliedMigrationHistory(ctx, projectDir, env, ledger)
	if err != nil {
		// Could not look, which is not a finding: the cut and the deploy
		// own their ledger failures, and env's migrator backstops this.
		fmt.Fprintf(out, "%s note: release %s's migrations were not checked against what %s has applied: %v\n", prefix, version, env, err)
		return nil
	}
	if !ok {
		fmt.Fprintf(out, "%s note: the ledger at %s cannot list %s's history, so release %s's migrations were not checked against what %s has applied\n",
			prefix, ledgerLocation(ledger), env, version, env)
		return nil
	}
	if len(unrecorded) > 0 {
		sort.Strings(unrecorded)
		fmt.Fprintf(out, "%s note: %d release(s) %s applied record no migrations (cut before forge recorded them: %s), so the check knows only what the others carried — "+
			"record them with `forge env releases backfill-migrations %s`\n",
			prefix, len(unrecorded), env, strings.Join(unrecorded, ", "), env)
	}
	passed := release.PassedMigrations(*target, applied)
	if len(passed) == 0 {
		return nil
	}
	msg := passedMigrationsMessage(env, version, passed)
	if allow {
		fmt.Fprintf(out, "%s WARNING (--%s): %s\n", prefix, allowPassedMigrationsFlag, msg)
		return nil
	}
	return exitCodeError{code: exitRefused, msg: msg + passedMigrationsRemedy(env)}
}

func passedMigrationsMessage(env, version string, passed []release.PassedMigration) string {
	var b strings.Builder
	fmt.Fprintf(&b, "release %s carries %d migration(s) %s's schema has already passed, so %s's migrator would refuse them at boot and apply nothing:",
		version, len(passed), env, env)
	for _, p := range passed {
		fmt.Fprintf(&b, "\n  %s  (%s) — at or below %d (%s), which %s applied with %s",
			p.File, p.Source, p.Head, p.HeadFile, env, p.HeadRelease)
	}
	return b.String()
}

func passedMigrationsRemedy(env string) string {
	return "\n  The fix gives each file a version newer than the head, and how depends on whether it has merged:" +
		"\n    not yet merged: `forge db migration rebase <file>` in its repository" +
		"\n    already merged (databases created since have run it): delete the file and add the same SQL, re-runnably (IF NOT EXISTS), with `forge db migration new <name>`" +
		fmt.Sprintf("\n  Only if the SQL was already applied to %s's database by hand and recorded in schema_migrations_applied, pass --%s.", env, allowPassedMigrationsFlag)
}

// unmergedMigrationGuard is THE rule for when the unmerged-migration check
// applies, shared by the cut and the build's preflight, including when its
// ledger could not be resolved. It applies only to an env that keeps its
// ledger on a control plane (hosted; see releaseMigrationGuard for why), not
// to a project whose migrations another tool applies (foreignToolGuardNote).
// The anonymous release-cut path explicitly opts out at its callers; merely
// holding a claimable credential never changes this rule.
func unmergedMigrationGuard(out io.Writer, prefix, projectDir, version string, hosted, allow bool) error {
	if !hosted || foreignToolGuardNote(projectDir) != "" {
		return nil
	}
	return checkUnmergedMigrations(out, prefix, projectDir, version, allow)
}

// envKeepsHostedLedger is whether env's ledger is a control plane, decided
// from its render alone, exactly as ledgerForEntities decides it: the env
// declares a control plane and FORGE_LEDGER does not send it to this machine.
// For the callers that must judge unmergedMigrationGuard without resolving
// the ledger itself (which needs a credential).
func envKeepsHostedLedger(entities *KCLEntities) bool {
	if declarationFromEntities(entities) == nil {
		return false
	}
	sel, err := ledgerSelectionFromEnv()
	return err == nil && sel != ledgerSelectMachine
}

// checkUnmergedMigrations refuses a cut whose own migrations include a file
// the default branch does not hold, unless allow. Unknowable without a
// default branch, and then a note.
func checkUnmergedMigrations(out io.Writer, prefix, projectDir, version string, allow bool) error {
	u, err := findUnmergedMigrations(projectDir)
	if err != nil {
		return err
	}
	if u.noDefaultBranch {
		fmt.Fprintf(out, "%s note: no default branch to compare with, so release %s's migrations were not checked for being merged\n", prefix, version)
		return nil
	}
	if len(u.files) == 0 {
		return nil
	}
	msg := fmt.Sprintf("release %s carries %d migration(s) that are not on %s: %s — "+
		"an env that applies them gets a schema ahead of the default branch, and the next migration main merges can land below it while passing every merge-time check",
		version, len(u.files), u.ref, strings.Join(u.files, ", "))
	if allow {
		fmt.Fprintf(out, "%s WARNING (--%s): %s\n", prefix, allowUnmergedMigrationsFlag, msg)
		return nil
	}
	return exitCodeError{code: exitRefused, msg: msg + unmergedMigrationsRemedy(u.ref, u.dir)}
}

// unmergedMigrations is the checkout's own migrations the default branch does
// not hold. files is empty when there are none (or no migrations at all);
// noDefaultBranch says there was nothing to compare with, so it is unknown.
type unmergedMigrations struct {
	files           []string
	noDefaultBranch bool
	// ref is the default branch as migrationgit.DefaultBranchFiles names it;
	// dir is the migrations directory, repository-relative.
	ref, dir string
}

// findUnmergedMigrations judges the checkout at projectDir: the one
// predicate the release cut's refusal and the anonymous deploy's note share.
func findUnmergedMigrations(projectDir string) (unmergedMigrations, error) {
	dir, ok := projectMigrationsDir(projectDir)
	if !ok {
		return unmergedMigrations{}, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return unmergedMigrations{}, fmt.Errorf("read %s: %w", dir, err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	files := release.NewMigrationSet("", "", names).Files
	if len(files) == 0 {
		return unmergedMigrations{}, nil
	}
	root := migrationgit.RepoRoot(projectDir)
	onMain, ref, ok := migrationgit.DefaultBranchFiles(root, dir)
	if !ok {
		return unmergedMigrations{noDefaultBranch: true}, nil
	}
	u := unmergedMigrations{ref: ref}
	for _, f := range files {
		if !onMain[f] {
			u.files = append(u.files, f)
		}
	}
	if u.dir, ok = migrationgit.RepoRelative(root, dir); !ok {
		u.dir = config.MigrationsDirIn(projectDir)
	}
	return u, nil
}

// unmergedMigrationsRemedy is the refusal's fix, with the commands for the
// common case — a fresh project whose migrations were never committed — as
// well as the merge a team's branch needs. ref is the default branch as
// DefaultBranchFiles names it ("main", "origin/main",
// "refs/remotes/origin/main"); dir is the migrations directory, repository-relative.
func unmergedMigrationsRemedy(ref, dir string) string {
	// Every ref defaultBranchRef answers with a slash in it is a remote's.
	branch, remote := strings.TrimPrefix(ref, "refs/remotes/"), ""
	if r, b, ok := strings.Cut(branch, "/"); ok {
		remote, branch = r, b
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n  Put them on %s first, then deploy from a commit that carries them:", branch)
	// A conventional-commit message: a scaffolded project's commitlint hook
	// refuses "Add migrations" (type-enum, subject-case).
	fmt.Fprintf(&b, "\n    not committed yet:  git switch %s && git add %s && git commit -m \"feat: add migrations\"", branch, dir)
	b.WriteString("\n    on another branch:  merge it into " + branch + " (a hotfix branch can cherry-pick the merged file)")
	if remote != "" {
		fmt.Fprintf(&b, "\n    then:               git push %s %s", remote, branch)
	}
	fmt.Fprintf(&b, "\n  Or pass --%s for a hotfix that cannot wait — the passed-migration check still guards the next release.", allowUnmergedMigrationsFlag)
	return b.String()
}

// releaseMigrationGuard is a release build's two migration checks, run
// against the sources given: the checkouts on disk before the build, the ones
// the build state recorded at the cut. It returns the manifest the release
// records.
//
// THE UNMERGED CHECK APPLIES ONLY TO AN ENV ON A CONTROL PLANE. An env on
// this machine's ledger is this machine's: a feature branch deployed to it,
// new migration and all, is the dev loop, and no one else's main has to
// respect its schema. An env on a control plane is shared — prod, staging —
// and its schema is what every later merge to main must stay above.
func releaseMigrationGuard(ctx context.Context, out io.Writer, rel releaseRef, prov release.Provenance, uses []sourceUse, ledger envLedger, opts buildOptions) (*release.MigrationManifest, error) {
	projectDir, version := rel.projectDir, rel.version
	m, notes, err := captureReleaseMigrations(projectDir, prov, uses)
	if err != nil {
		return nil, fmt.Errorf("--release %s: record its migrations: %w", version, err)
	}
	for _, n := range notes {
		fmt.Fprintf(out, "[build]   note: %s\n", n)
	}
	if note := foreignToolGuardNote(projectDir); note != "" {
		fmt.Fprintf(out, "[build]   note: %s\n", note)
		return m, nil
	}
	if err := unmergedMigrationGuard(out, "[build]  ", projectDir, version, ledger.Hosted && !opts.claimableRelease, opts.allowUnmergedMigrations); err != nil {
		return nil, err
	}
	if err := checkPassedMigrations(ctx, out, "[build]  ", rel, m, ledger, opts.allowPassedMigrations); err != nil {
		return nil, err
	}
	return m, nil
}

// preflightReleaseMigrations is releaseMigrationGuard before a release-bound
// build, over the checkouts as they are, so a refused release builds and
// pushes nothing. A ledger that cannot be resolved here is left to the cut,
// which needs it anyway and fails loudly — but the unmerged-migration half
// needs no ledger, only whether the env keeps one on a control plane, which
// the render already says. So that half is judged here regardless: a
// checkout the cut would refuse for it is refused before the build, not
// after twenty minutes of it.
func preflightReleaseMigrations(ctx context.Context, projectDir string, entities *KCLEntities, opts buildOptions) error {
	if opts.release == "" || opts.env == "" {
		return nil
	}
	ledger, err := ledgerForRendered(ctx, projectDir, opts.env, entities)
	if err != nil {
		// The cut resolves the ledger again and owns that failure.
		return unmergedMigrationGuard(os.Stdout, "[build]  ", projectDir, opts.release, envKeepsHostedLedger(entities) && !opts.claimableRelease, opts.allowUnmergedMigrations)
	}
	var uses []sourceUse
	if entities != nil {
		if uses, err = liveShellSources(ctx, projectDir, entities); err != nil {
			return fmt.Errorf("--release %s: %w", opts.release, err)
		}
	}
	_, err = releaseMigrationGuard(ctx, os.Stdout, releaseRef{projectDir, opts.env, opts.release}, captureReleaseProvenance(ctx, projectDir), uses, ledger, opts)
	return err
}

// checkDeployMigrations is the guard at `forge env deploy <env> <version>`:
// the release as its cut recorded it, against env's history.
func checkDeployMigrations(ctx context.Context, out io.Writer, projectDir, env, version string, ledger envLedger, allow bool) error {
	if ledger.Releases == nil {
		return nil
	}
	rel, err := ledger.Releases.Get(ctx, version)
	if err != nil || rel == nil {
		// The promote reads the release itself and owns both failures.
		return nil //nolint:nilerr // see above
	}
	if rel.Migrations == nil {
		if !projectHasMigrations(projectDir) {
			// Nothing to record: a release of a project with no
			// migrations (a static site) records none by design.
			return nil
		}
		fmt.Fprintf(out, "[deploy] note: release %s records no migrations (cut before forge recorded them), so its migrations were not checked against what %s has applied\n", version, env)
		return nil
	}
	if note := foreignToolGuardNote(projectDir); note != "" {
		fmt.Fprintf(out, "[deploy] note: %s\n", note)
		return nil
	}
	return checkPassedMigrations(ctx, out, "[deploy]", releaseRef{projectDir, env, version}, rel.Migrations, ledger, allow)
}

// foreignToolGuardNote is why the migration-order guards do not run in a
// project whose migrations another tool applies (forge.yaml
// database.migrations.tool), or "" when forge's migrator applies them. Both
// guards judge forge's ordering rule — a file at a version at or below the
// env's head that was never applied is one forge's migrator refuses — and
// another tool numbers, orders and accepts out-of-order files by its own
// rules. A guard that cannot know is a note, never a refusal (see the top of
// this file); the tool itself stays the last line of defence. The release
// still records the directory's files.
func foreignToolGuardNote(projectDir string) string {
	tool := config.MigrationToolIn(projectDir)
	if tool == config.MigrationToolForge {
		return ""
	}
	return fmt.Sprintf("migration-order guards skipped (tool: %s): they judge forge's migrator's version order, and %s applies this project's migrations by its own", tool, tool)
}

func ledgerLocation(l envLedger) string {
	if l.Bindings != nil {
		return l.Bindings.Location()
	}
	return "this env's ledger"
}

// projectHasMigrations reports whether the project keeps a migrations
// directory. A release of one that does not (a static site, a project with no
// database) records no migrations and no rollback-floor declarations because
// there are none, whatever forge cut it, so "cut before forge recorded them"
// would be untrue there.
func projectHasMigrations(projectDir string) bool {
	fi, err := os.Stat(config.MigrationsPathIn(projectDir))
	return err == nil && fi.IsDir()
}
