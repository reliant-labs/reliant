package cli

// KEEPING A RELEASE'S FILES (release.FileCopy).
//
// A release records a declared build output (a Supabase functions bundle, a
// Vercel prebuilt archive) by hash; the bytes were only ever in the checkout
// that built it. Rolling back is deploying an earlier release, and the deploy
// that does it usually runs from a NEWER checkout (or a clean CI one), so its
// hook had nothing to upload — the rollback lane could only warn.
//
// So the cut keeps a copy, where the env's later deploys can reach it:
//
//   - an env whose ledger is a control plane: its platform registry, as an
//     OCI artifact (internal/deploytarget/file_copy_oci.go), the subtree the
//     project's images and source maps already live in, under the
//     credential the build already has;
//   - any other env: this machine's ledger (internal/ledgerfile/files.go) —
//     the machine ledger is the only place that env can be deployed from.
//
// and every deploy of a release whose checkout does not hold a file's bytes
// materializes them by hash before the hook runs, so FORGE_ARTIFACT_FILE is
// the release's bytes whichever checkout deploys it (materializeReleaseFile).
//
// NOT FATAL, AND SAID. A copy is evidence beside the release, like its SBOM:
// a registry that refuses it (a size limit, a registry that takes only
// images, a repository that must be created first) does not refuse a cut
// that succeeded before this existed. The copy falls back to this machine,
// the cut says so with the fix, and the release records why
// (FileCopy.Reason), so a rollback months later explains itself.
//
// NOT EVERY FILE. An output that declares keep_copy = False (its pipeline
// publishes it, and uri_cmd records where) keeps none. Irreversible workloads
// still need copies for forward promotions from clean runners.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/hostedimage"
	"github.com/reliant-labs/forge/internal/ledgerfile"
	"github.com/reliant-labs/forge/pkg/release"
)

// Seams: a test states the registry's answers instead of needing one.
var (
	// fileCopyRegistryBase is the project's subtree in env's platform
	// registry (`<host>/<org>/<project>`), with docker logged in to it —
	// the base source maps are filed under.
	fileCopyRegistryBase = func(ctx context.Context, env string, e *KCLEntities) (string, error) {
		return sourcemapsPushBase(ctx, env, "", "", e)
	}
	fileCopyRegistryPush  = deploytarget.PushFileCopy
	fileCopyRegistryFetch = deploytarget.FetchFileCopy
)

// fileCopyCut is what keeping a cut's file copies reads.
type fileCopyCut struct {
	ProjectDir, Env, Version string
	Entities                 *KCLEntities
	// Hosted is whether env's ledger is a control plane: whether the copy
	// goes to its platform registry.
	Hosted bool
	Log    io.Writer
}

// keepReleaseFileCopies records, on every file artifact a declared build
// output put in artifacts, where forge kept a copy of its bytes (or why it
// kept none). It never fails the cut; see the file comment.
func keepReleaseFileCopies(ctx context.Context, cut fileCopyCut, artifacts map[string]release.Artifact) {
	files := declaredOutputFiles(ctx, cut.ProjectDir, cut.Entities)
	keys := make([]string, 0, len(files))
	for key := range files {
		if a, ok := artifacts[key]; ok && a.Kind == release.KindFile {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return
	}
	sort.Strings(keys)
	k := fileKeeper{cut: cut}
	for _, key := range keys {
		f, a := files[key], artifacts[key]
		a.Copy = k.keep(ctx, f, a)
		artifacts[key] = a
		k.report(key, a)
	}
}

// fileKeeper keeps one cut's copies, opening each store at most once.
type fileKeeper struct {
	cut fileCopyCut

	registryBase string
	registryErr  error
	registryRead bool

	machine    *ledgerfile.Store
	machineErr error
	machineRan bool
}

// keep keeps f's bytes and returns the record of where.
func (k *fileKeeper) keep(ctx context.Context, f declaredOutputFile, a release.Artifact) *release.FileCopy {
	if !f.Output.KeepsCopy() {
		return &release.FileCopy{Store: release.FileCopyNone, Reason: "the build output declares keep_copy = False"}
	}
	var fallback string
	if k.cut.Hosted && platformRegistryHost(k.cut.Entities) != "" {
		ref, err := k.pushFileCopy(ctx, f, a)
		if err == nil {
			return &release.FileCopy{Store: release.FileCopyRegistry, Ref: ref}
		}
		fallback = fmt.Sprintf("the registry copy failed (%v), so it is kept on the machine that cut the release only", err)
		fmt.Fprintf(k.cut.Log, "[build]   Warning: %s: %s.\n[build]     %s\n", declaredOutputKey(f.Workload, f.Rel), err, fileCopyRefusalFix(err))
	}
	if err := k.putMachine(f, a); err != nil {
		reason := fmt.Sprintf("no copy could be kept: %v", err)
		if fallback != "" {
			reason = fallback + "; and " + reason
		}
		return &release.FileCopy{Store: release.FileCopyNone, Reason: reason}
	}
	return &release.FileCopy{Store: release.FileCopyMachine, Reason: fallback}
}

func (k *fileKeeper) pushFileCopy(ctx context.Context, f declaredOutputFile, a release.Artifact) (string, error) {
	if !k.registryRead {
		k.registryRead = true
		k.registryBase, k.registryErr = fileCopyRegistryBase(ctx, k.cut.Env, k.cut.Entities)
	}
	if k.registryErr != nil {
		return "", k.registryErr
	}
	repo, err := release.FileCopyRepository(k.registryBase, f.Workload)
	if err != nil {
		return "", err
	}
	return fileCopyRegistryPush(ctx, repo, deploytarget.FileCopySource{
		Path: f.abs(), Integrity: a.Integrity, Size: fileSizeOf(f.abs(), a.Size), Tag: k.cut.Version,
	})
}

func (k *fileKeeper) putMachine(f declaredOutputFile, a release.Artifact) error {
	if !k.machineRan {
		k.machineRan = true
		k.machine, k.machineErr = openMachineLedger(k.cut.ProjectDir)
	}
	if k.machineErr != nil {
		return k.machineErr
	}
	src, err := os.Open(f.abs()) //nolint:gosec // a file the project's own build outputs declared
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	_, err = k.machine.PutFile(a.Integrity, path.Base(f.Rel), src)
	return err
}

// report prints one line per file: where its copy is, or why there is none.
func (k *fileKeeper) report(key string, a release.Artifact) {
	c := a.Copy
	switch {
	case c == nil:
	case c.Store == release.FileCopyRegistry:
		fmt.Fprintf(k.cut.Log, "[build]   %s: copy kept in %s\n", key, c.Ref)
	case c.Store == release.FileCopyMachine:
		fmt.Fprintf(k.cut.Log, "[build]   %s: copy kept in this machine's ledger\n", key)
	default:
		fmt.Fprintf(k.cut.Log, "[build]   %s: no copy kept (%s)\n", key, c.Reason)
	}
}

// fileSizeOf is the file's size: the recorded one, else read from disk.
func fileSizeOf(path string, recorded int64) int64 {
	if recorded > 0 {
		return recorded
	}
	if info, err := os.Stat(path); err == nil {
		return info.Size()
	}
	return 0
}

// fileCopyRefusalFix is the line that names the fix for a registry that
// would not take a file copy.
func fileCopyRefusalFix(err error) string {
	msg := strings.ToLower(err.Error())
	cause := "Fix the registry and re-cut"
	switch {
	case hostedimage.IsDenied(err, ""):
		cause = "The registry refused the credential: log in to it (the same login an image push needs) and re-cut"
	case strings.Contains(msg, "413") || strings.Contains(msg, "too large") || strings.Contains(msg, "size_invalid") || strings.Contains(msg, "blob_upload_invalid"):
		cause = "The registry refused the file's size"
	case strings.Contains(msg, "manifest_invalid") || strings.Contains(msg, "manifest invalid") || strings.Contains(msg, "unsupported") || strings.Contains(msg, "415"):
		cause = "The registry does not accept an OCI artifact that is not an image (artifactType " + release.FileCopyArtifactType + ")"
	case strings.Contains(msg, "name_unknown") || strings.Contains(msg, "does not exist"):
		cause = "The registry has no such repository and does not create one on push: create it, and re-cut"
	}
	return cause + ". Until then a deploy of this release from another machine has no copy of the file; " +
		"to publish it yourself instead, set keep_copy = False on the build output and record where with uri_cmd, so a hook fetches FORGE_ARTIFACT_URI"
}

// materializeReleaseFile returns a file on this machine holding the bytes of
// release rel's file artifact name (a), fetched from forge's copy when this
// machine does not hold one yet, and how it was found; or "" and why there
// is none. Every path verifies the bytes against a.Integrity.
func materializeReleaseFile(ctx context.Context, projectDir, workload string, rel *release.Release, name string, a release.Artifact, entities *KCLEntities) (file, from, why string) {
	base := path.Base(name)
	store, err := openMachineLedger(projectDir)
	if err != nil {
		return "", "", fmt.Sprintf("this machine's ledger cannot be opened (%v)", err)
	}
	if p, err := store.File(a.Integrity, base); err == nil {
		return p, "this machine's ledger", ""
	} else if !errors.Is(err, ledgerfile.ErrFileNotFound) {
		return "", "", err.Error()
	}
	c := a.Copy
	switch {
	case c != nil && c.Store == release.FileCopyNone:
		return "", "", "release " + rel.Version + " kept no copy of it: " + c.Reason
	case c != nil && c.Store == release.FileCopyMachine:
		return "", "", "release " + rel.Version + "'s copy is in the ledger of the machine that cut it, not this one"
	}
	repo, _, ok := c.SplitRef()
	hosted := entities != nil && entities.ControlPlane != nil && strings.TrimSpace(entities.ControlPlane.Endpoint) != ""
	if !ok && !hosted {
		return "", "", "release " + rel.Version + " records no copy of it (cut before forge kept copies)"
	}
	if hosted {
		// The platform registry's login, and — when the ledger did not
		// return the copy's ref (a control plane that does not store it
		// yet) — the repository the cut pushed it to.
		regBase, err := fileCopyRegistryBase(ctx, entities.Env, entities)
		switch {
		case err != nil && !ok:
			return "", "", fmt.Sprintf("the platform registry cannot be reached for release %s's copy (%v)", rel.Version, err)
		case err != nil:
			// The recorded ref still names the repository; the ambient
			// docker login may reach it.
		case !ok:
			if repo, err = release.FileCopyRepository(regBase, workload); err != nil {
				return "", "", err.Error()
			}
		}
	}
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(fileCopyRegistryFetch(ctx, repo, a.Integrity, a.Size, pw)) }()
	p, err := store.PutFile(a.Integrity, base, pr)
	_ = pr.CloseWithError(err)
	if err != nil {
		return "", "", fmt.Sprintf("release %s's copy could not be fetched from %s (%v)", rel.Version, repo, err)
	}
	return p, repo, ""
}
