package cli

// The migration manifest of a snapshot cut. A plain cut records one
// (releaseMigrationGuard); without it a snapshot release raises no declared
// rollback floor when promoted, and an env that has one refuses the release
// although its source carries the file.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/reliant-labs/forge/pkg/release"
)

// preflightCompositionMigrations reads the manifest a snapshot cut will record
// before anything is built, so a malformed declaration costs no build. What a
// plain cut's guards would refuse is a warning here: snapshot cuts passed
// without the guards before they recorded a manifest. A --plan reads no ledger
// and judges the declarations only.
func preflightCompositionMigrations(ctx context.Context, out io.Writer, entities *KCLEntities, opts buildOptions) error {
	projectDir := projectDirForKCL()
	uses, project, err := compositionMigrationSources(ctx, projectDir, entities, opts.composition)
	if err != nil {
		return fmt.Errorf("--release %s: %w", opts.release, err)
	}
	m, _, err := captureMigrationSources(projectDir, captureReleaseProvenance(ctx, projectDir), uses, project)
	if err != nil {
		return fmt.Errorf("--release %s: record its migrations: %w", opts.release, err)
	}
	if opts.plan || foreignToolGuardNote(projectDir) != "" {
		return nil
	}
	ledger := opts.composition.Ledger
	var unmerged error
	if project {
		unmerged = unmergedMigrationGuard(out, "[composition]", projectDir, opts.release, ledger.Hosted, opts.allowUnmergedMigrations)
	}
	for _, guard := range []error{
		unmerged,
		checkPassedMigrations(ctx, out, "[composition]", releaseRef{projectDir, opts.env, opts.release}, m, ledger, opts.allowPassedMigrations),
	} {
		var refused exitCodeError
		switch {
		case errors.As(guard, &refused):
			fmt.Fprintf(out, "[composition] WARNING: a cut without a snapshot refuses this: %s\n", refused.msg)
		case guard != nil:
			return guard
		}
	}
	return nil
}

// compositionMigrationSources considers only selected workload builds. A frontend
// build does not embed the project's backend migrations or rollback declarations.
func compositionMigrationSources(ctx context.Context, projectDir string, entities *KCLEntities, run *compositionRun) ([]sourceUse, bool, error) {
	selected := map[string]bool{}
	for _, k := range run.Selected {
		selected[k.Workload] = true
	}
	narrowed := &KCLEntities{}
	project := false
	if entities != nil {
		for _, w := range entities.Workloads {
			if !selected[w.Name] {
				continue
			}
			narrowed.Workloads = append(narrowed.Workloads, w)
			switch w.Build.Type {
			case "go":
				project = true
			case "docker":
				if w.Build.Docker != nil && w.Build.Docker.ContextSource == nil {
					project = true
				}
			}
		}
	}
	uses, err := liveShellSources(ctx, projectDir, narrowed)
	for _, u := range uses {
		project = project || u.src.Project
	}
	return uses, project, err
}

// compositionMigrations is the manifest of the release a composition cuts: each
// checkout this invocation built from, plus,
// when some consumers are carried, what the base release recorded for the
// repositories only they were built from.
func compositionMigrations(ctx context.Context, out io.Writer, entities *KCLEntities, opts buildOptions, prov release.Provenance, results []buildResult) (*release.MigrationManifest, error) {
	projectDir := projectDirForKCL()
	uses, project, err := compositionMigrationSources(ctx, projectDir, entities, opts.composition)
	if err != nil {
		return nil, fmt.Errorf("--release %s: %w", opts.release, err)
	}
	attestSources(uses, results)
	m, notes, err := captureMigrationSources(projectDir, prov, uses, project)
	if err != nil {
		return nil, fmt.Errorf("--release %s: record its migrations: %w", opts.release, err)
	}
	for _, n := range notes {
		fmt.Fprintf(out, "[composition] note: %s\n", n)
	}
	run := opts.composition
	if run.Base == nil || len(run.Selected) == len(run.Declaration.Consumers) {
		return m, nil
	}
	base, err := run.Ledger.Releases.Get(ctx, run.Base.Release)
	if err != nil {
		return nil, fmt.Errorf("--release %s: read the migrations of its base %s: %w", opts.release, run.Base.Release, err)
	}
	if base == nil || base.Migrations == nil {
		fmt.Fprintf(out, "[composition] note: the base release %s records no migrations, so those of the consumers carried from it are not recorded\n", run.Base.Release)
		return m, nil
	}
	var repos []string
	if project {
		repo := prov.Repo
		if repo == "" {
			repo = "project:" + hostedProjectName()
		}
		repos = append(repos, repo)
	}
	for _, u := range uses {
		repos = append(repos, u.src.Repo)
	}
	return carryMigrations(m, base.Migrations, repos)
}

// attestSources points each checkout at the commit its builder exported, which
// is what the images hold; the checkout may have moved since.
func attestSources(uses []sourceUse, results []buildResult) {
	for i := range uses {
		src := *uses[i].src
		for _, r := range results {
			if r.source != nil && r.source.Dir == src.Dir {
				src = *r.source
			}
			if r.receipt == nil || src.Repo == "" {
				continue
			}
			for _, s := range r.receipt.Inputs.Sources {
				if s.Repo == src.Repo {
					src.Commit, src.Dirty = s.Commit, false
				}
			}
		}
		uses[i].src = &src
	}
}

// carryMigrations adds to built what base recorded for every repository not in
// repos, the ones this cut read itself.
func carryMigrations(built, base *release.MigrationManifest, repos []string) (*release.MigrationManifest, error) {
	out := release.MigrationManifest{Sets: []release.MigrationSet{}, DeclarationsRecorded: true}
	if built != nil {
		out = *built
	}
	read := func(source string) bool {
		for _, repo := range repos {
			if repo != "" && strings.HasPrefix(source, repo+"/") {
				return true
			}
		}
		for _, s := range out.Sets {
			if s.Source == source {
				return true
			}
		}
		return false
	}
	var sets []release.MigrationSet
	for _, s := range base.Sets {
		if !read(s.Source) {
			sets = append(sets, s)
		}
	}
	var decls []release.FloorDeclaration
	for _, d := range base.Declarations {
		if !read(d.Source) {
			decls = append(decls, d)
		}
	}
	if len(sets) == 0 && len(decls) == 0 {
		return built, nil
	}
	out.Sets = append(append([]release.MigrationSet{}, out.Sets...), sets...)
	out.Declarations = dedupeDeclarations(append(append([]release.FloorDeclaration{}, out.Declarations...), decls...))
	out.DeclarationsRecorded = out.DeclarationsRecorded && base.DeclarationsRecorded
	out.Normalize()
	if err := out.Validate(); err != nil {
		return nil, err
	}
	return &out, nil
}
