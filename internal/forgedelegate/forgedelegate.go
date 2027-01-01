// Package forgedelegate finds, and if need be builds, the forge a project pins,
// so a forge of another version can hand a command to it.
//
// WHY. forge's templates, KCL schemas and analyzers ship inside the binary, so
// a command run by the wrong forge rewrites a project with the wrong output or
// fails with errors that blame the project. The forge on PATH is routinely
// not the project's: a Reliant workspace bundles one at image-build time, and
// every project pins its own. Refusing and printing a `go run …@<pin>` line
// made the version skew a wall that every agent climbed by hand. Delegating
// removes it: the project says which forge it is, and that forge runs.
//
// WHERE THE PINNED FORGE COMES FROM, cheapest first:
//
//  1. the project's own .tools/bin/forge, when it reports the pinned version
//     (`task tools` / scripts/install-tools.sh installs it there);
//  2. the content-addressed cache, <user cache>/forge/pinned/<version>/…
//     A pseudo-version names one commit, so an entry never goes stale;
//  3. the pin's signed release binary (release.go): forge_<os>_<arch>.tar.gz,
//     about 60 MB, verified against the checksums signed for the release and
//     installed into that cache entry. The scaffolded scripts/forge.sh fills
//     the same entry the same way, so either one serves the other;
//  4. when no release serves the pin (a pseudo-version, a platform releases
//     do not cover, no network to GitHub), a build, saying why:
//     `go install github.com/reliant-labs/forge/cmd/forge@<version>` (about
//     1.5 GB of modules and a minute or more of linking, once).
//
// Steps 3 and 4 work in a temp dir that is renamed into the cache, so an
// install that dies never leaves a half-written binary where step 2 would
// trust it. One process installs an entry at a time; a build also takes a
// heavy slot, and keeps its scratch inside the temp dir (stage).
//
// A pin carrying +dirty (a forge built from a modified working tree, which
// `forge project new` stamps as it is) is the exception to 2, 3 and 4: it names
// no commit, so no build can be it and no cache keyed by its spelling can hold
// it. `go install …@<pin>+dirty` drops the metadata and builds the clean
// commit, WITHOUT the edits, and a cache entry of that build was served for
// every later rebuild of the dirty forge — a fix made in the working tree
// "did not work" until FORGE_ALLOW_VERSION_SKEW=1 ran the forge actually
// built. Such a pin resolves only to a project .tools/bin/forge reporting it
// exactly (a file, read fresh each time), and otherwise fails, saying why
// (dirtyPinError).
//
// A project whose go.mod or go.work points forge at a local checkout (the
// dev link) is a different case: the forge it runs is that checkout, built
// where it stands (Bridge).
//
// This package only resolves and executes. Whether to delegate is the
// caller's decision (internal/cli/forge_pin_delegate.go).
package forgedelegate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/forgecompat"
	"github.com/reliant-labs/forge/internal/goexec"
	"github.com/reliant-labs/forge/internal/pathshadow"
	"github.com/reliant-labs/forge/pkg/hostslot"
)

// MarkerEnv is set in the environment of a forge that was delegated to. It
// ends the hand-off: the parent has already decided this is the right forge,
// and a child that second-guessed it (its own version string can differ in
// spelling from the pin) would delegate again, forever.
//
// The marker is good for ONE process: the forge the hand-off exec'd. It used
// to be a bare `=1` that every descendant inherited, so a `reliant forge` run
// anywhere under a delegated `forge env up` (its services, a daemon, an agent
// shell that daemon spawned) skipped the pin check for good and ran whatever
// forge it embedded. Now:
//
//   - its value names the process it is for, `<pid>:<target>` (markerOwner:
//     the pid exec(2) keeps on Unix, the relaying parent on Windows), so a
//     copy that reaches any other process is not believed;
//   - it is consumed when this package initialises — before main, so before
//     anything can spawn — and removed from this process's environment, so no
//     child inherits it at all.
const MarkerEnv = "FORGE_VERSION_DELEGATED"

// delegated is the marker's verdict for this process, decided once at init.
var delegated = consumeMarker()

// consumeMarker reads the marker, clears it from the environment, and reports
// whether it was addressed to this process.
func consumeMarker() bool {
	v, ok := os.LookupEnv(MarkerEnv)
	if !ok {
		return false
	}
	_ = os.Unsetenv(MarkerEnv)
	return markerFor(v, markerOwner())
}

// markerFor reports whether marker value v was written for owner: the forge a
// hand-off started, and no other process.
func markerFor(v string, owner int) bool {
	pid, _, ok := strings.Cut(strings.TrimSpace(v), ":")
	if !ok {
		return false
	}
	n, err := strconv.Atoi(pid)
	return err == nil && n > 0 && n == owner
}

// Delegated reports whether this process is the forge a hand-off started.
func Delegated() bool { return delegated }

// modulePath is forge's module; cmdPackage its command.
const (
	modulePath = "github.com/reliant-labs/forge"
	cmdPackage = modulePath + "/cmd/forge"
)

// keepVersions is how many other pinned builds the cache keeps beside the one
// just used. Each is a ~200 MB binary, so this bounds the cache near 3.5 GB.
//
// IT MUST EXCEED THE PINS IN USE AT ONCE, or the cache thrashes. One machine
// hosting a handful of projects and their worktrees runs a dozen distinct pins
// (13 on a shared cloud machine, 2026-11-04), and reliant's daemon resolves
// each project's pin for every session. With 4 kept, each resolution evicted
// another project's build, so the next session in that project rebuilt it:
// a continuous stream of full forge links, minutes each under load, which is
// what kept timing out and leaking work directories into /tmp.
const keepVersions = 16

// Result is a forge ready to exec.
type Result struct {
	// Path is the executable.
	Path string
	// Source says where it came from, for the one-line notice.
	Source string
	// Kind says where it came from, for a program: KindTools, KindCache,
	// KindDownloaded or KindBuilt.
	Kind string
}

// The Kinds of Result.
const (
	// KindTools is the project's own .tools/bin/forge.
	KindTools = "tools"
	// KindCache is a build this resolver made earlier and kept.
	KindCache = "cache"
	// KindBuilt is a build this call made.
	KindBuilt = "built"
	// KindDownloaded is a release binary this call downloaded and verified.
	KindDownloaded = "downloaded"
)

// CacheDirEnv relocates the builds the resolver keeps (default
// <user cache dir>/forge/pinned), for read-only home directories and test
// isolation.
const CacheDirEnv = "FORGE_PINNED_CACHE"

// Resolver finds, downloads or builds forge binaries. The zero value is
// usable; the func fields are seams for tests and default to the real thing.
type Resolver struct {
	// PublishedOnly takes the pinned forge from the published module only:
	// LocalPinned finds nothing, and Bridge refuses.
	PublishedOnly bool

	// Log receives the notice that a download or a build is starting (a
	// minute of silence reads as a hang).
	Log io.Writer

	// Version runs a forge binary and returns the version it reports.
	Version func(ctx context.Context, path string) (string, error)
	// CommandVersion is Version for a forge reached through args before
	// forge's own (`reliant forge`): it runs `path args... version`.
	// VersionOf uses it when set, else Version for a bare path.
	CommandVersion func(ctx context.Context, path string, args []string) (string, error)
	// Same reports whether version got is the forge want names.
	Same func(want, got string) bool
	// Fetch installs pin's release binary into dir (dir/forge, forge.exe on
	// Windows). An error wrapping ErrNoRelease means no release serves the
	// pin, and Pinned builds it with Install instead; any other error is
	// final. Nil is the Release NewRelease configures from the environment.
	Fetch func(ctx context.Context, pin, dir string) error
	// Install runs `go install pkg` with GOBIN=gobin.
	Install func(ctx context.Context, pkg, gobin string) error
	// Build runs `go build` of cmd/forge in checkout dir, writing out.
	Build func(ctx context.Context, dir, out string) error
	// Slot takes one of the machine's heavy slots for a build (label names
	// it to waiters) and returns its release. Nil is hostslot's heavy class.
	Slot func(ctx context.Context, label string) (release func(), err error)
}

// VersionOf runs the forge that `path args...` names and returns the version
// it reports, through CommandVersion, else Version when args is empty. It
// errors when the resolver has no probe for the command.
func (r *Resolver) VersionOf(ctx context.Context, path string, args []string) (string, error) {
	switch {
	case r.CommandVersion != nil:
		return r.CommandVersion(ctx, path, args)
	case len(args) == 0 && r.Version != nil:
		return r.Version(ctx, path)
	}
	return "", fmt.Errorf("no version probe for %s", strings.Join(append([]string{path}, args...), " "))
}

func (r *Resolver) logw() io.Writer {
	if r.Log != nil {
		return r.Log
	}
	return io.Discard
}

func (r *Resolver) cacheDir() (string, error) {
	if dir := strings.TrimSpace(os.Getenv(CacheDirEnv)); dir != "" {
		return dir, nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("no user cache directory to keep the pinned forge in (set %s): %w", CacheDirEnv, err)
	}
	return filepath.Join(base, "forge", "pinned"), nil
}

func exeName() string {
	if runtime.GOOS == "windows" {
		return "forge.exe"
	}
	return "forge"
}

// LocalPinned reports the project's own .tools/bin/forge when it exists and
// reports the pinned version. It runs the binary (`forge version`), never
// builds anything.
func (r *Resolver) LocalPinned(ctx context.Context, projectRoot, pin string) (string, bool) {
	if r.PublishedOnly || r.Version == nil || r.Same == nil {
		return "", false
	}
	local := filepath.Join(projectRoot, ".tools", "bin", exeName())
	if st, err := os.Stat(local); err != nil || st.IsDir() {
		return "", false
	}
	got, err := r.Version(ctx, local)
	if err != nil || !r.Same(pin, got) {
		return "", false
	}
	// A +dirty pin is matched by its exact spelling only. Same compares
	// commits, and a clean build of the pin's commit — what `task tools`
	// installs for it — lacks the very edits the pin names.
	if forgecompat.DirtyVersion(pin) && strings.TrimSpace(got) != strings.TrimSpace(pin) {
		return "", false
	}
	return local, true
}

// Pinned returns the forge named by pin (forge.yaml's forge_version), for the
// project at projectRoot.
func (r *Resolver) Pinned(ctx context.Context, projectRoot, pin string) (Result, error) {
	if strings.TrimSpace(pin) == "" {
		return Result{}, errors.New("forge.yaml pins no forge_version")
	}
	if local, ok := r.LocalPinned(ctx, projectRoot, pin); ok {
		return Result{Path: local, Source: "the project's .tools/bin/forge", Kind: KindTools}, nil
	}

	dir, err := r.cacheDir()
	if err != nil {
		return Result{}, err
	}
	entry := filepath.Join(dir, safeName(pin), runtime.GOOS+"-"+runtime.GOARCH)
	bin := filepath.Join(entry, exeName())
	if forgecompat.DirtyVersion(pin) {
		// Checked before the cache: an older forge built and cached the
		// clean commit under this spelling, and that entry is not this pin.
		return Result{}, dirtyPinError(pin, bin)
	}
	if st, err := os.Stat(bin); err == nil && !st.IsDir() {
		touch(entry)
		return Result{Path: bin, Source: "the cached build of " + pin, Kind: KindCache}, nil
	}

	if err := os.MkdirAll(entry, 0o755); err != nil {
		return Result{}, err
	}
	// The entry's lock, without a heavy slot: a download is not a build,
	// and must not queue behind the machine's builds.
	tmp, done, err := r.claim(ctx, entry, bin)
	if err != nil {
		return Result{}, err
	}
	defer done()
	if tmp == "" {
		touch(entry)
		return Result{Path: bin, Source: "the cached build of " + pin, Kind: KindCache}, nil
	}

	// The release binary first (release.go), in a directory of its own so
	// nothing a failed download left behind reaches the build below.
	downloaded := filepath.Join(tmp, "release")
	if err := os.Mkdir(downloaded, 0o755); err != nil {
		return Result{}, err
	}
	err = r.fetch(ctx, pin, downloaded)
	if err == nil {
		if err := builtInTime(ctx); err != nil {
			return Result{}, err
		}
		if err := publish(filepath.Join(downloaded, exeName()), bin); err != nil {
			return Result{}, err
		}
		touch(entry)
		r.prune(dir, safeName(pin))
		return Result{Path: bin, Source: "forge " + pin + " (just downloaded)", Kind: KindDownloaded}, nil
	}
	if !errors.Is(err, ErrNoRelease) {
		return Result{}, fmt.Errorf("could not install the release binary of forge %s: %w", pin, err)
	}
	fmt.Fprintf(r.logw(), "forge: no release binary to download for forge %s (%v); building it from source\n", pin, err)

	release, err := r.slot()(ctx, "forge: building forge "+pin)
	if err != nil {
		return Result{}, err
	}
	defer release()
	fmt.Fprintf(r.logw(), "forge: building forge %s (one time; cached in %s)\n", pin, dir)
	install := r.Install
	if install == nil {
		install = goInstall
	}
	if err := install(ctx, cmdPackage+"@"+pin, tmp); err != nil {
		return Result{}, fmt.Errorf("could not build forge %s (offline, or the version is not published?): %w", pin, err)
	}
	if err := builtInTime(ctx); err != nil {
		return Result{}, err
	}
	if err := publish(filepath.Join(tmp, exeName()), bin); err != nil {
		return Result{}, err
	}
	touch(entry)
	r.prune(dir, safeName(pin))
	return Result{Path: bin, Source: "forge " + pin + " (just built)", Kind: KindBuilt}, nil
}

// fetch installs pin's release binary into dir through Fetch, else the
// Release the environment configures.
func (r *Resolver) fetch(ctx context.Context, pin, dir string) error {
	if r.Fetch != nil {
		return r.Fetch(ctx, pin, dir)
	}
	rel, err := NewRelease(r.logw())
	if err != nil {
		return err
	}
	return rel.Fetch(ctx, pin, dir)
}

// dirtyPinError says why the +dirty pin cannot be obtained, naming the clean
// build an older forge cached under its spelling (cached) when there is one,
// so a reader who saw it run before knows what it was.
func dirtyPinError(pin, cached string) error {
	base, _, _ := strings.Cut(strings.TrimSpace(pin), "+")
	commit := "its commit"
	if c := forgecompat.VersionCommit(base); c != "" {
		commit = "commit " + c
	}
	var b strings.Builder
	fmt.Fprintf(&b, "forge_version %s names a forge built from a modified working tree (+dirty), which nothing can fetch or rebuild:\n", pin)
	fmt.Fprintf(&b, "`go install` of it builds the clean %s without the edits, so no build, and no cached one, is that forge", commit)
	if st, err := os.Stat(cached); err == nil && !st.IsDir() {
		fmt.Fprintf(&b, ".\nNot running %s (built %s): it is that clean build, cached by an older forge",
			cached, st.ModTime().UTC().Format(time.RFC3339))
	}
	b.WriteString(".\nRun the forge binary you built (it reports this version), or pin a version that names a commit")
	return errors.New(b.String())
}

// Bridge returns a forge built from the checkout at dir, the forge a project
// bridged to it (go.work `use`, or a directory `replace`) compiles against.
// stamp must change whenever the checkout's contents do (HEAD plus its
// uncommitted edits), so an unchanged checkout is built once. The build's own
// settings join the key (buildSettingsKey): two callers whose GOFLAGS differ
// (one with -trimpath, one without) build different bytes from the same
// checkout, and must not share — or replace — one cached binary.
func (r *Resolver) Bridge(ctx context.Context, dir, stamp string) (Result, error) {
	if r.PublishedOnly {
		return Result{}, fmt.Errorf("not building forge from the checkout %s: only a published forge is wanted here", dir)
	}
	if st, err := os.Stat(filepath.Join(dir, "cmd", "forge")); err != nil || !st.IsDir() {
		return Result{}, fmt.Errorf("%s has no cmd/forge to build", dir)
	}
	cache, err := r.cacheDir()
	if err != nil {
		return Result{}, err
	}
	sum := sha256.Sum256([]byte(dir + "\x00" + stamp + "\x00" + buildSettingsKey(goexec.Env(buildEnvExtra()...))))
	entry := filepath.Join(cache, "checkout-"+hex.EncodeToString(sum[:8]), runtime.GOOS+"-"+runtime.GOARCH)
	bin := filepath.Join(entry, exeName())
	if st, err := os.Stat(bin); err == nil && !st.IsDir() {
		touch(entry)
		return Result{Path: bin, Source: "the build of checkout " + dir, Kind: KindCache}, nil
	}
	if err := os.MkdirAll(entry, 0o755); err != nil {
		return Result{}, err
	}
	tmp, done, err := r.stage(ctx, entry, bin, "forge: building forge from "+dir)
	if err != nil {
		return Result{}, err
	}
	defer done()
	if tmp == "" {
		touch(entry)
		return Result{Path: bin, Source: "the build of checkout " + dir, Kind: KindCache}, nil
	}

	fmt.Fprintf(r.logw(), "forge: building forge from the checkout %s (cached until it changes)\n", dir)
	build := r.Build
	if build == nil {
		build = goBuild
	}
	out := filepath.Join(tmp, exeName())
	if err := build(ctx, dir, out); err != nil {
		return Result{}, fmt.Errorf("could not build forge from %s: %w", dir, err)
	}
	if err := builtInTime(ctx); err != nil {
		return Result{}, err
	}
	if err := publish(out, bin); err != nil {
		return Result{}, err
	}
	touch(entry)
	r.prune(cache, filepath.Base(filepath.Dir(entry)))
	return Result{Path: bin, Source: "forge built from checkout " + dir, Kind: KindBuilt}, nil
}

// buildSettings are the environment variables that change the bytes `go
// build` / `go install` produce from the same source. GOOS and GOARCH are
// here as well as in the entry path: the path names the running forge's
// platform, the variables the one being built.
var buildSettings = []string{"GOFLAGS", "GOEXPERIMENT", "CGO_ENABLED", "GOOS", "GOARCH", "GOAMD64", "GOARM64", "GOTOOLCHAIN"}

// buildSettingsKey is env's values for buildSettings, the last assignment
// winning as it does for exec.
func buildSettingsKey(env []string) string {
	vals := map[string]string{}
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			vals[k] = v
		}
	}
	var b strings.Builder
	for _, k := range buildSettings {
		b.WriteString(k + "=" + vals[k] + "\x00")
	}
	return b.String()
}

// builtInTime is the check between a build returning and its publication: a
// build whose ctx ended is never published, even one that reported success.
// A go command killed by the cancel can exit 0 having written part of its
// output, and a builder that finishes as the cancel lands cannot be told from
// one cut short; either way the caller is gone and nothing may make the
// output trusted. The error goes back through stage's done, which removes the
// staging directory and wakes the next waiter on the entry, who builds it.
func builtInTime(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("canceled before the build was published: %w", err)
	}
	return nil
}

// publish moves a finished build into the cache. A binary already there wins
// and is never replaced: another process may be running it right now, and a
// generate run that fingerprints its own executable before and after would
// see it change underneath it. Two processes that build the same entry race;
// the loser's build is discarded with its temp directory.
func publish(from, to string) error {
	if _, err := os.Stat(from); err != nil {
		return fmt.Errorf("the build produced no %s: %w", filepath.Base(from), err)
	}
	// A hard link fails when the target exists, which is the no-replace
	// rename os.Rename cannot express.
	lerr := os.Link(from, to)
	if lerr == nil {
		return nil
	}
	if st, serr := os.Stat(to); serr == nil && !st.IsDir() {
		return nil
	}
	// No hard links on this filesystem: fall back to a rename, which can
	// replace only a binary that appeared since the Stat just above.
	if err := os.Rename(from, to); err != nil {
		return fmt.Errorf("publish %s: %w (link: %v)", to, err, lerr)
	}
	return nil
}

// prune removes the least recently used entries beyond keepVersions, never
// the one named keep.
func (r *Resolver) prune(dir, keep string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type ent struct {
		name string
		mod  time.Time
	}
	var old []ent
	for _, e := range entries {
		if !e.IsDir() || e.Name() == keep {
			continue
		}
		if info, err := e.Info(); err == nil {
			old = append(old, ent{e.Name(), info.ModTime()})
		}
	}
	if len(old) <= keepVersions {
		return
	}
	sort.Slice(old, func(i, j int) bool { return old[i].mod.After(old[j].mod) })
	for _, e := range old[keepVersions:] {
		_ = os.RemoveAll(filepath.Join(dir, e.name))
	}
}

// stagingPrefix names a build's staging directory inside a cache entry.
const stagingPrefix = ".build-"

// stage makes this process the one builder of entry and returns the staging
// directory to build in, and done, which removes it and gives the entry up.
// tmp is "" when bin appeared while this process waited for the entry: a
// concurrent build of the same version published it, and there is nothing to
// build.
//
// Why one builder. Every caller that finds the entry empty used to build it,
// so a daemon asking for one pin from several projects at once ran as many
// concurrent `go install`s of the same forge, each a few cores for minutes. On
// a loaded machine they outlived their callers' deadlines, were killed, and
// were retried, each time leaving its scratch behind (2026-11-03: ~1,500
// go-build* directories, 222 GB, in /tmp). The entry's lock serializes them,
// and the heavy slot bounds builds of different versions like every other
// heavy job on the machine.
//
// Holding the lock is also what proves a staging directory left in the entry
// is a dead build's: only the lock holder builds here, so any .build-* the
// holder finds is from a process that died holding it, and is removed.
func (r *Resolver) stage(ctx context.Context, entry, bin, label string) (tmp string, done func(), err error) {
	tmp, unstage, err := r.claim(ctx, entry, bin)
	if err != nil || tmp == "" {
		return tmp, unstage, err
	}
	release, err := r.slot()(ctx, label)
	if err != nil {
		unstage()
		return "", nil, err
	}
	return tmp, func() {
		release()
		unstage()
	}, nil
}

// claim is stage without the heavy slot: the entry's lock and a staging
// directory in it. Pinned claims an entry this way, and takes a slot only
// when it must build (a download needs none).
func (r *Resolver) claim(ctx context.Context, entry, bin string) (tmp string, done func(), err error) {
	unlock, err := lockEntry(ctx, filepath.Join(entry, ".lock"))
	if err != nil {
		return "", nil, fmt.Errorf("waiting for another build of %s: %w", entry, err)
	}
	if st, err := os.Stat(bin); err == nil && !st.IsDir() {
		unlock()
		return "", func() {}, nil
	}
	if entryLocks {
		sweepStaging(entry)
	}
	tmp, err = os.MkdirTemp(entry, stagingPrefix)
	if err != nil {
		unlock()
		return "", nil, err
	}
	return tmp, func() {
		_ = os.RemoveAll(tmp)
		unlock()
	}, nil
}

// slot is Slot, else the machine's heavy slots.
func (r *Resolver) slot() func(ctx context.Context, label string) (func(), error) {
	if r.Slot != nil {
		return r.Slot
	}
	return heavySlot(r.logw())
}

// sweepStaging removes the staging directories of builds that died in entry.
// The caller holds the entry's lock.
func sweepStaging(entry string) {
	ents, err := os.ReadDir(entry)
	if err != nil {
		return
	}
	for _, e := range ents {
		if e.IsDir() && strings.HasPrefix(e.Name(), stagingPrefix) {
			_ = os.RemoveAll(filepath.Join(entry, e.Name()))
		}
	}
}

// heavySlot takes one of the machine's heavy slots (forge/pkg/hostslot), the
// pool forge's own heavy lanes and Reliant's heavy commands share.
func heavySlot(log io.Writer) func(ctx context.Context, label string) (func(), error) {
	return func(ctx context.Context, label string) (func(), error) {
		s, err := hostslot.Acquire(ctx, hostslot.Heavy, hostslot.Options{Env: os.Environ(), Out: log, Label: label})
		if err != nil {
			return nil, err
		}
		return func() { _ = s.Release() }, nil
	}
}

// touch marks an entry used now, which is what prune ranks by. Failing is
// harmless: the entry just looks older than it is.
func touch(entry string) {
	now := time.Now()
	_ = os.Chtimes(entry, now, now)
	_ = os.Chtimes(filepath.Dir(entry), now, now)
}

// safeName makes a version a single path element.
func safeName(v string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			return r
		}
		return '_'
	}, v)
}

// buildEnvExtra is what building forge adds to goexec.Env. It is the recipe
// scripts/install-tools.sh uses for the project's own pin: forge's modules are
// fetched straight from GitHub because the module proxy lags a fresh commit by
// ~20 minutes, and the checksum database cannot know a commit that new.
// GOWORK=off keeps a go.work above the temp directory from being consulted.
func buildEnvExtra(more ...string) []string {
	extra := []string{"GOWORK=off"}
	if os.Getenv("GOPRIVATE") == "" {
		extra = append(extra, "GOPRIVATE=github.com/reliant-labs/*")
	}
	if os.Getenv("GONOSUMDB") == "" {
		extra = append(extra, "GONOSUMDB=github.com/reliant-labs/*")
	}
	return append(extra, more...)
}

func goInstall(ctx context.Context, pkg, gobin string) error {
	scratch, err := scratchDir(gobin)
	if err != nil {
		return err
	}
	cmd := goexec.Graceful(exec.CommandContext(ctx, "go", "install", pkg))
	cmd.Dir = scratch
	cmd.Env = goexec.Env(buildEnvExtra(append(scratchEnv(scratch), "GOBIN="+gobin)...)...)
	return runCaptured(cmd)
}

func goBuild(ctx context.Context, dir, out string) error {
	scratch, err := scratchDir(filepath.Dir(out))
	if err != nil {
		return err
	}
	cmd := goexec.Graceful(exec.CommandContext(ctx, "go", "build", "-buildvcs=true",
		"-ldflags", "-X "+modulePath+"/internal/buildinfo.DevForgeRoot="+dir,
		"-o", out, "./cmd/forge"))
	cmd.Dir = dir
	cmd.Env = goexec.Env(buildEnvExtra(scratchEnv(scratch)...)...)
	return runCaptured(cmd)
}

// scratchDir is the build's scratch directory inside its staging directory.
//
// A build's scratch is the go command's work directory (go-build*, holding
// the ~280 MB linked forge until it is installed) and the external linker's
// (go-link-*). Both default to TMPDIR, and a go command killed before it
// exits leaves its work directory there for good: nothing on the machine can
// tell a dead build's from a live one's. Inside the staging directory it is
// removed with the staging directory, and a dead build's is swept by the next
// build of the entry, which knows it is the entry's only builder (stage).
func scratchDir(staging string) (string, error) {
	d := filepath.Join(staging, ".work")
	return d, os.MkdirAll(d, 0o755)
}

// scratchEnv points the go command's and the linker's scratch at dir.
func scratchEnv(dir string) []string {
	return []string{"GOTMPDIR=" + dir, "TMPDIR=" + dir}
}

// runCaptured runs cmd, keeping its output for the error and not for the
// terminal: the notice already said what is happening, and a failed build's
// last lines are what the reader needs.
func runCaptured(cmd *exec.Cmd) error {
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%w\n%s", err, tail(buf.String(), 12))
	}
	return nil
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// RunVersion is Resolver.Version's default: `<path> version`, first line,
// the token after "version".
func RunVersion(ctx context.Context, path string) (string, error) {
	return RunCommandVersion(ctx, path, nil)
}

// RunCommandVersion is RunVersion for a forge reached through arguments
// before forge's own: `<path> <args...> version`. A host that embeds forge is
// probed as `reliant forge version`, since `reliant version` is the host's.
func RunCommandVersion(ctx context.Context, path string, args []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// A path (not a bare name looked up on PATH) is made absolute first: the
	// probe runs in another directory (below).
	if filepath.Base(path) != path {
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
	}
	// No marker: `version` runs as the forge it is in every forge that has
	// the hand-off, and a marker is good only for a process exec'd in place.
	cmd := exec.CommandContext(ctx, path, append(slices.Clone(args), "version")...)
	// Probed from OUTSIDE every project. A forge run inside a project whose
	// pin it does not match checks that skew even for `version`, and its
	// warning's remedy probes the project's .tools/bin/forge — this very
	// binary, when it is the stale one — through RunVersion again: each probe
	// launched the next until timeouts or process limits stopped them. With no
	// forge.yaml up the tree there is no pin, so no skew check, no hand-off
	// and no remedy, in this forge and in every older one.
	cmd.Dir = outsideAnyProject()
	// Nor does the probed forge scan PATH for other forges and run each one's
	// `version` in turn: that check is for a person reading the output.
	cmd.Env = append(os.Environ(), pathshadow.DisableEnv+"=1")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	first, _, _ := strings.Cut(string(out), "\n")
	fields := strings.Fields(first)
	for i, f := range fields {
		if f == "version" && i+1 < len(fields) {
			return fields[i+1], nil
		}
	}
	return "", fmt.Errorf("unrecognised version output %q", first)
}

// outsideAnyProject is a directory no project lookup can resolve from: the
// root of the temp directory's volume, which holds no forge.yaml. (The temp
// directory itself may sit inside a project, when TMPDIR points into one.)
func outsideAnyProject() string {
	return filepath.VolumeName(os.TempDir()) + string(filepath.Separator)
}

// Env is the environment to give the delegated forge: ours, plus the marker.
// target names the forge it is handed to, for whoever reads the environment;
// the pid is what makes the marker good for that forge alone. Any marker
// already in the environment is replaced, never doubled.
func Env(target string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, MarkerEnv+"=") {
			env = append(env, kv)
		}
	}
	return append(env, MarkerEntry(os.Getpid(), target))
}

// MarkerEntry is the MarkerEnv=… entry a process with pid writes for the forge
// it hands target to.
func MarkerEntry(pid int, target string) string {
	return MarkerEnv + "=" + strconv.Itoa(pid) + ":" + target
}
