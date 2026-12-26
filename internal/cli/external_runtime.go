package cli

// forge.OnExternal on the CLI side: turning a rendered external workload into
// the deploytarget.ExternalSpec its hooks run with. The deploy dispatch and
// `forge env verify` both build it here, so the two hand a hook the same
// environment for the same workload.

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/internal/secrets"
	"github.com/reliant-labs/forge/pkg/release"
)

// hookSecretResolver is what pass_env needs of the env's secret provider:
// a value by env-var name.
type hookSecretResolver interface {
	Resolve(name string) (string, bool)
}

// externalSpecFor is the spec a workload bound to forge.OnExternal runs its
// hooks with. Image is the rendered spec image — `repo@sha256:…` when the
// render had the deploy's digests — and Version and Release are stamped by
// the caller that knows them (stampExternalRelease). warn names every
// pass_env secret the provider could not resolve; nil discards.
func externalSpecFor(envName string, w WorkloadEntity, entities *KCLEntities, prov hookSecretResolver, warn io.Writer) *deploytarget.ExternalSpec {
	rt := w.Runtime.External
	spec := &deploytarget.ExternalSpec{
		Runtime:    *rt,
		EnvName:    envName,
		Workload:   w.Name,
		ProjectDir: projectDirForKCL(),
		Image:      w.Spec.Image,
	}
	if entities != nil {
		spec.Project = entities.Project
	}
	if rt.PassEnv {
		spec.WorkloadEnv = externalWorkloadEnv(w, prov, warn)
	}
	return spec
}

// externalWorkloadEnv is the env pass_env hands the hooks: every literal
// value, and every secret-backed entry the env's secret provider resolves by
// name (the provider's key IS the env var name). An entry it cannot resolve
// is named on warn and left out — never passed empty, which a hook could not
// tell from a deliberately blank value.
func externalWorkloadEnv(w WorkloadEntity, prov hookSecretResolver, warn io.Writer) map[string]string {
	env := map[string]string{}
	var missing []string
	for _, e := range w.Spec.Env {
		switch {
		case e.SecretRef != nil || e.ManagedSecret != nil:
			if prov == nil {
				missing = append(missing, e.Name)
				continue
			}
			if v, ok := prov.Resolve(e.Name); ok {
				env[e.Name] = v
			} else {
				missing = append(missing, e.Name)
			}
		case e.Value != "":
			env[e.Name] = e.Value
		}
	}
	if len(missing) > 0 && warn != nil {
		sort.Strings(missing)
		fmt.Fprintf(warn, "warning: %s: pass_env: the env's secret provider resolves no value for %s; not passed to its hooks\n",
			w.Name, strings.Join(missing, ", "))
	}
	return env
}

// stampExternalRelease fills in what only the deploy knows: the image tag
// (FORGE_VERSION), the release the env is promoted to (FORGE_RELEASE, from
// the render context the deploy armed with kclrender.WithRelease), and the
// file artifact that release carries for each workload (FORGE_ARTIFACT_*).
// readRelease reads the release from the env's ledger; it is called at most
// once, only when an external workload is deployed to a release, and nil
// reads none.
//
// fetchCopy lets a file the checkout does not hold be materialized from the
// copy the cut kept (materializeReleaseFile): true for a deploy that runs
// the hooks, false for a dry run, which must not download a release's files.
func stampExternalRelease(ctx context.Context, entities *KCLEntities, groups []deploytarget.ServiceGroup, readRelease func(context.Context, string) (*release.Release, error), fetchCopy bool, warn io.Writer) {
	version := kclrender.Release(ctx)
	var (
		rel  *release.Release
		read bool
	)
	releaseRecord := func() *release.Release {
		if read || version == "" || readRelease == nil {
			return rel
		}
		read = true
		r, err := readRelease(ctx, version)
		if err != nil || r == nil {
			fmt.Fprintf(warn, "warning: could not read release %s's artifacts for its external workloads (FORGE_ARTIFACT_* are empty): %v\n", version, err)
			return nil
		}
		rel = r
		return rel
	}
	for gi := range groups {
		for si := range groups[gi].Services {
			s := groups[gi].Services[si].External
			if s == nil {
				continue
			}
			if s.Version == "" {
				s.Version = groups[gi].ImageTag
			}
			if s.Release == "" {
				s.Release = version
			}
			s.Image = pinDeclaredRef(releaseRecord(), s.Image)
			if s.Artifact == nil {
				s.Artifact = externalArtifactFor(ctx, s.ProjectDir, s.Workload, releaseRecord(), entities, fetchCopy, warn)
			}
			if s.Commit == "" {
				s.Commit = externalReleaseCommit(releaseRecord(), s.Workload)
			}
		}
	}
}

// externalReleaseCommit is FORGE_RELEASE_COMMIT for workload: the commit rel
// pins for it (a from_commit workload's git artifact), else the commit the
// release was cut from (cleanReleaseCommit).
func externalReleaseCommit(rel *release.Release, workload string) string {
	if rel == nil {
		return ""
	}
	if a, ok := rel.Artifacts[workload]; ok && a.Kind == release.KindGit && a.Source != nil && a.Source.Commit != "" {
		return a.Source.Commit
	}
	return cleanReleaseCommit(rel)
}

// cleanReleaseCommit is the commit rel was cut from (FORGE_RELEASE_COMMIT),
// as releaseCommit reads it. "" when it records none, or the tree had
// uncommitted changes: those bytes are no commit's, and a platform that
// builds the commit would ship something else.
func cleanReleaseCommit(rel *release.Release) string {
	if rel == nil || rel.Git.Dirty || (rel.Provenance != nil && rel.Provenance.Dirty) {
		return ""
	}
	return releaseCommit(*rel)
}

// envReleaseReader reads a release from env's ledger, for stampExternalRelease.
func envReleaseReader(envName string) func(context.Context, string) (*release.Release, error) {
	return func(ctx context.Context, version string) (*release.Release, error) {
		ledger, err := ledgerFor(ctx, projectDirForKCL(), envName)
		if err != nil {
			return nil, err
		}
		return ledger.Releases.Get(ctx, version)
	}
}

// externalArtifactFor is the file artifact rel carries for workload — the one
// file its build's declared outputs recorded (`<workload>/<path>`) — or nil
// when it carries none. A workload whose outputs recorded several files has
// no one artifact to hand a hook, so it gets none and the files are named on
// warn: forge does not guess which one a deploy means.
//
// File is the file in this checkout only when its bytes are the release's:
// a deploy run from a checkout that rebuilt it since must not hand a hook
// different bytes under the release's name. Otherwise it is the copy the cut
// kept (materializeReleaseFile), fetched and verified by hash, when fetchCopy
// allows it.
func externalArtifactFor(ctx context.Context, projectDir, workload string, rel *release.Release, entities *KCLEntities, fetchCopy bool, warn io.Writer) *deploytarget.ExternalArtifact {
	if rel == nil {
		return nil
	}
	var names []string
	for name, a := range rel.Artifacts {
		if a.Kind == release.KindFile && strings.HasPrefix(name, workload+"/") {
			names = append(names, name)
		}
	}
	switch len(names) {
	case 0:
		return nil
	case 1:
	default:
		sort.Strings(names)
		fmt.Fprintf(warn, "warning: %s: release %s records %d files for it (%s); FORGE_ARTIFACT_* name one, so they are empty — declare the file the deploy ships as the workload's only output\n",
			workload, rel.Version, len(names), strings.Join(names, ", "))
		return nil
	}
	a := rel.Artifacts[names[0]]
	art := &deploytarget.ExternalArtifact{Name: names[0], Version: a.Version, URI: a.URI, Integrity: a.Integrity}
	if f, ok := declaredOutputFiles(ctx, projectDir, entities)[names[0]]; ok {
		if sum, ok := sha256File(f.abs()); ok && sum == a.Integrity {
			art.File = f.abs()
		}
	}
	if art.File == "" {
		// The usual case on a rollback: the checkout holds a newer build
		// (or none). The cut kept a copy of the release's bytes
		// (release_file_copies.go); hand the hook that, by hash.
		file, from, why := "", "", "this run does not fetch release copies (a dry run, or a read-only check)"
		if fetchCopy {
			file, from, why = materializeReleaseFile(ctx, projectDir, workload, rel, names[0], a, entities)
		}
		if file != "" {
			art.File = file
			fmt.Fprintf(warn, "note: %s: this checkout does not hold release %s's %s, so FORGE_ARTIFACT_FILE is the release's copy from %s (%s)\n",
				workload, rel.Version, names[0], from, a.Integrity)
			return art
		}
		// Said here, before the hook runs, so a hook that fails for want
		// of the file is not the first anyone hears of it.
		where := "fetch it from FORGE_ARTIFACT_URI, or deploy from a checkout whose build matches"
		if a.URI != "" {
			where = fmt.Sprintf("fetch it from FORGE_ARTIFACT_URI (%s), or deploy from a checkout whose build matches", a.URI)
		}
		fmt.Fprintf(warn, "warning: %s: this checkout does not hold release %s's %s (%s), and %s, so FORGE_ARTIFACT_FILE is empty; a deploy hook that uploads the file has nothing to upload — %s\n",
			workload, rel.Version, names[0], a.Integrity, why, where)
	}
	return art
}

// externalHookSecretProvider is the env's secret provider for pass_env, or nil
// (with a warning) when it cannot be built: a deploy of an external workload
// must not fail because a store it may never read is broken.
func externalHookSecretProvider(entities *KCLEntities) secrets.Provider {
	prov, err := secretProviderFromEntities(entities, projectDirForKCL())
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: secret provider: %v (pass_env secrets will not be passed)\n", err)
		return nil
	}
	return prov
}
