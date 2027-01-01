// Package storage owns host storage budgets and the lifecycle of explicitly
// registered local development caches. Persistent application data is never GC'd.
//
//forge:exclude-contract: local CLI maintenance with explicit policy and process adapters, not an injected application component
package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/gocache"
)

// GiB is one gibibyte in bytes.
const GiB = uint64(1 << 30)

// Policy defines one machine’s cache budgets and protected references.
type Policy struct {
	Projects       []string `json:"projects,omitempty"`
	LogBudgetGiB   uint64   `json:"log_budget_gib"`
	HostReserveGiB uint64   `json:"host_reserve_gib"` // 0 turns the admission check off
	HostPaths      []string `json:"host_paths,omitempty"`
	// BuildCacheGiB is the size each registered builder's BuildKit cache is
	// pruned down to, least recently used first. It is enforced by size
	// alone: nothing used in the last build_cache_floor is removed, and
	// nothing else is spared for being younger than build_cache_unused.
	BuildCacheGiB uint64 `json:"build_cache_gib"`
	// BuildCacheUnused bounded the budget before it was enforced by size:
	// only cache unused this long could be pruned toward build_cache_gib, so a
	// cache filled by a week of builds was never pruned at all. It still caps
	// the floor (the floor is the shorter of the two), and it is the whole
	// rule again with build_cache_floor "off".
	BuildCacheUnused string `json:"build_cache_unused"`
	// BuildCacheFloor is the safety floor of the build-cache budget: cache
	// used this recently is never pruned, whatever the budget says. BuildKit
	// never prunes a record a running build holds; the floor also keeps the
	// layers a build just wrote for the next build of the same commit. Empty
	// means the default (2h); minimum 1h. "off" turns the size rule off and
	// restores the earlier, age-gated budget (only cache unused for
	// build_cache_unused is pruned toward build_cache_gib).
	// $FORGE_STORAGE_BUILD_CACHE_FLOOR overrides it for one process.
	BuildCacheFloor string `json:"build_cache_floor,omitempty"`
	// ImageUnused is how long an image no container uses is kept: by the
	// kubelet inside k3d's nodes (KubeletConfig), and on the host by the full
	// pass's unused-image layer (unusedimages.go), counted there from when
	// the image was last built, pulled or tagged.
	ImageUnused string `json:"image_unused"`
	// GoCacheUnused is how long a Go build cache entry (in every Go-format
	// cache the trim reaches) may sit unused before it is trimmed. The
	// default is forge/pkg/gocache's DefaultUnused. The age rule never reaches
	// inside gocache.Floor (2h): Go refreshes an entry's mtime on use once it
	// is an hour stale, so that floor is what keeps the trim safe under
	// running builds.
	GoCacheUnused string `json:"go_cache_unused"`
	// GoCacheGiB is the size each Go build cache is trimmed down to, oldest
	// first, when age alone leaves it larger: the shared GOCACHE and every
	// cache in go_caches, each on its own.
	GoCacheGiB uint64 `json:"go_cache_gib"`
	// GoCaches are Go build caches the trim reaches beyond the shared `go env
	// GOCACHE`: caches other processes on the machine build into (a CI
	// runner's per-repository cache, a container's mounted cache). Absolute
	// paths. Each is trimmed like the shared cache, under the same age rule
	// and its own go_cache_gib budget; a path that is absent or not a Go cache
	// (no toolchain README) is skipped.
	GoCaches []string `json:"go_caches,omitempty"`
	// GoCacheVolumePercent caps that budget at this share of the volume the
	// cache lives on, so the default works on a 40 GiB build volume as well as
	// on a 1 TB laptop: the budget is the smaller of go_cache_gib and this
	// share. Zero means the default (15); 100 leaves go_cache_gib alone.
	GoCacheVolumePercent int `json:"go_cache_volume_percent,omitempty"`
	// GoCachePressureFreeGiB is the hard disk-pressure line of every Go
	// build cache's trim: when the free space of the volume a cache over its
	// low-water mark lives on falls under it, the trim reaches inside the
	// safety floor and the live-build lease, down to gocache.PressureFloor,
	// oldest first, until the free space is back a quarter above the line
	// (or the cache at its low-water mark). A build that loses an entry then
	// fails, so this line is for a disk nearly full. Zero means
	// host_reserve_gib, the free space under which a heavy build is no longer
	// admitted: above it the soft line trims, never past a running build.
	GoCachePressureFreeGiB uint64 `json:"go_cache_pressure_free_gib,omitempty"`
	// GoCacheSoftPressureFreePercent is the soft disk-pressure line, as a
	// share of the volume the cache lives on (never under the hard line):
	// under it the trim of a cache over its low-water mark reaches inside the
	// 2h floor down to the minimum floor (1h05), but never past the
	// live-build lease, so no running build loses an entry. A share, so one
	// default holds a laptop and a build box alike well before full. Zero
	// means the default (gocache.DefaultSoftPressureFreePercent, 35); 1-99.
	GoCacheSoftPressureFreePercent int `json:"go_cache_soft_pressure_free_percent,omitempty"`
	// GolangciCacheGiB is the size the golangci-lint cache is trimmed down
	// to, least recently used first, like go_cache_gib for the build cache
	// and capped the same way. Its own budget because its entries are tiny
	// and recomputed in seconds: under go_cache_gib it was never trimmed.
	GolangciCacheGiB uint64 `json:"golangci_cache_gib"`
	// SourceCacheUnused is how long a cross-repo source clone may go
	// unresolved before it becomes an eviction candidate. Longer than the
	// image and build-cache windows because the cost of being wrong is a
	// full re-clone of a repository, not a re-pull of a layer.
	SourceCacheUnused string `json:"source_cache_unused"`
	// SourceCacheKeep is how many of the most recently used clones of one
	// repository are retained regardless of age. This is the floor that
	// keeps an idle project's current pin warm, so it is validated at 1 or
	// more: a policy that can empty a repository's only pin is not a policy
	// anyone wants by accident.
	SourceCacheKeep int `json:"source_cache_keep"`
	// SourceCacheGiB is the size the source cache is evicted down to, least
	// recently used clone first, never touching the newest source_cache_keep
	// clones of a repository. The age rule alone does not bound it: a project
	// that bumps its pin every few hours produces more clones in
	// source_cache_unused than any age can hold.
	SourceCacheGiB uint64 `json:"source_cache_gib"`
	// SourceCacheSlimAfter is how long a clone beyond the newest
	// source_cache_keep of its repository may sit unused before its installed
	// dependencies (node_modules) are removed. Those are 80% of a clone's
	// bytes and a build reinstalls them (frontenddeps.Ensure); the pristine
	// checkout stays.
	SourceCacheSlimAfter string     `json:"source_cache_slim_after"`
	RegistryDays         int        `json:"registry_days"`
	RegistryKeep         int        `json:"registry_keep"`
	DockerContext        string     `json:"docker_context,omitempty"`
	Builders             []string   `json:"builders"`
	Registries           []Registry `json:"registries,omitempty"`
	Clusters             []string   `json:"clusters,omitempty"`
	Pins                 []string   `json:"pins,omitempty"`

	// Repos are git repositories whose linked worktrees the worktree layer
	// reclaims, beyond the repository of each registered project: sibling
	// repos a project builds from (docker.build_contexts, go.mod replaces).
	// Filled by Converge; git itself enumerates the worktrees, wherever they live.
	Repos []string `json:"repos,omitempty"`
	// WorktreeRebuildable replaces the built-in allowlist of ignored paths a
	// removable worktree may contain. Nil means the defaults.
	WorktreeRebuildable []string `json:"worktree_rebuildable,omitempty"`
	// WorktreeReap lets an explicit `forge storage gc --apply` remove
	// worktrees. Off, the layer only reports. No automatic pass ever removes
	// one, whatever this says (Runner.Explicit).
	WorktreeReap bool `json:"worktree_reap,omitempty"`
	// WorktreeReapReliantManaged is ignored. It once extended worktree_reap to
	// worktrees under Reliant's worktree root, which were held by location;
	// they are now held only when Reliant has locked them (HoldManaged), so
	// nothing is left for it to widen. Kept so a policy that sets it loads.
	WorktreeReapReliantManaged bool `json:"worktree_reap_reliant_managed,omitempty"`

	// MaxDeletesPerPass bounds how many filesystem entries one maintenance
	// pass may unlink, across every layer. What is left is retained and the
	// next pass continues, so a budget is reached over several passes rather
	// than by one burst of six-figure unlinks. Zero means the default.
	MaxDeletesPerPass int `json:"max_deletes_per_pass"`
	// DeleteRatePerSec paces those unlinks. Zero means the default.
	DeleteRatePerSec int `json:"delete_rate_per_sec"`

	// AnonymousVolumeUnused is how long forge must have seen an anonymous
	// Docker volume referenced by no container, running or stopped, before
	// an explicit `forge storage gc --apply` may remove it (anonvolumes.go).
	// Minimum 24h; "off" disables the layer. Named volumes are never removed,
	// whatever this says.
	AnonymousVolumeUnused string `json:"anonymous_volume_unused"`
	// MaxDockerRemovalsPerPass bounds how many Docker images and volumes one
	// pass asks the daemon to remove. Zero means the default.
	MaxDockerRemovalsPerPass int `json:"max_docker_removals_per_pass"`
}

// anonymousVolumesOff is the AnonymousVolumeUnused value that turns the
// anonymous-volume layer off entirely: no observation, no removal.
const anonymousVolumesOff = "off"

// minAnonymousVolumeUnused is the shortest unused window a policy may set. A
// volume holds data a container wrote, not a rebuildable artifact, so the
// window is a recovery period after the last container using it went away.
const minAnonymousVolumeUnused = 24 * time.Hour

// Registry explicitly identifies a local registry and all of its consumers.
type Registry struct {
	Container    string   `json:"container"`
	Repositories []string `json:"repositories"`
	Aliases      []string `json:"aliases"`
	Contexts     []string `json:"contexts"`
}

// defaultGoCacheUnused is gocache.DefaultUnused as the policy writes it.
var defaultGoCacheUnused = strconv.Itoa(int(gocache.DefaultUnused/time.Hour)) + "h"

// legacyGoCacheUnused is go_cache_unused's default before it was lowered to a
// day. Save writes every field, so every machine policy an older forge saved
// carries it whether or not anyone chose it; Load reads it as the current
// default, or the lower default would never reach those machines. To keep
// two days on purpose, write it another way ("48h0m0s").
const legacyGoCacheUnused = "48h"

// defaultImageUnused is image_unused's default: the age at which kubelet
// removes an image no container on a k3d node uses. Two days, so a cluster
// that deploys many builds a day does not hold a week of them; a re-pull from
// the local registry is seconds. A saved policy keeps the value it holds
// (an older forge saved "168h"): lowering it there is the machine's choice.
const defaultImageUnused = "48h"

// DefaultPolicy returns conservative local development budgets. The Go build
// cache rules are forge/pkg/gocache's, the one copy the Reliant daemon reads too.
func DefaultPolicy() Policy {
	return Policy{LogBudgetGiB: 1, HostReserveGiB: 20, BuildCacheGiB: 20, BuildCacheUnused: "168h", GoCacheUnused: defaultGoCacheUnused, GoCacheGiB: gocache.DefaultBudgetGiB, GolangciCacheGiB: gocache.DefaultGolangciBudgetGiB, ImageUnused: defaultImageUnused, SourceCacheUnused: "168h", SourceCacheKeep: 2, SourceCacheGiB: 6, SourceCacheSlimAfter: "24h", RegistryDays: 14, RegistryKeep: 5, Builders: []string{"default"},
		MaxDeletesPerPass: defaultMaxDeletesPerPass, DeleteRatePerSec: defaultDeleteRatePerSec,
		AnonymousVolumeUnused: "336h", MaxDockerRemovalsPerPass: defaultMaxDockerRemovalsPerPass}
}

// DefaultPath resolves the machine policy location.
func DefaultPath() (string, error) {
	if path := os.Getenv("FORGE_STORAGE_POLICY"); path != "" {
		return filepath.Abs(path)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "forge", "storage.json"), nil
}

// Load overlays a JSON document on the default policy, tolerating unknown keys.
func Load(path string) (Policy, error) {
	p := DefaultPolicy()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return p, fmt.Errorf("storage policy: %w", err)
	}
	if p.GoCacheUnused == legacyGoCacheUnused {
		p.GoCacheUnused = defaultGoCacheUnused
	}
	warnUnknownPolicyKeys(path, b)
	return p, p.Validate()
}

// PolicyWarnings receives the notice that storage.json holds keys this build
// does not know (written by a newer or older forge, or misspelled). Per-machine
// state is shared across forge versions, so an unknown key must never fail an
// unrelated command; strictness belongs to forge.yaml. Unknown keys fall back to
// defaults here but are preserved on Save for other versions. Warned once per path.
var PolicyWarnings io.Writer = os.Stderr

var warnedPolicyPaths sync.Map

// retiredPolicyKeys are keys an older forge wrote and this one no longer
// reads: the module-cache bound and the tool-cache eviction, both removed when
// forge stopped managing the Go module cache and its own tool installs. A
// machine's storage.json keeps them (Save preserves unknown keys, so an older
// forge sharing the file still sees its settings), and they are not worth a
// warning on every command.
var retiredPolicyKeys = map[string]bool{
	"go_mod_cache_gib":  true,
	"tool_cache_unused": true,
	"tool_cache_keep":   true,
}

func warnUnknownPolicyKeys(path string, doc []byte) {
	var raw map[string]json.RawMessage
	if json.Unmarshal(doc, &raw) != nil {
		return
	}
	known := map[string]bool{}
	t := reflect.TypeOf(Policy{})
	for i := 0; i < t.NumField(); i++ {
		known[strings.Split(t.Field(i).Tag.Get("json"), ",")[0]] = true
	}
	var unknown []string
	for k := range raw {
		if !known[k] && !retiredPolicyKeys[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) == 0 {
		return
	}
	if _, seen := warnedPolicyPaths.LoadOrStore(path, true); seen {
		return
	}
	sort.Strings(unknown)
	fmt.Fprintf(PolicyWarnings, "warning: %s has keys this forge does not recognise (%s); ignoring them (written by a different forge version, or misspelled?)\n", path, strings.Join(unknown, ", "))
}

// Validate rejects unbounded budgets and unscoped registry targets.
func (p Policy) Validate() error {
	// HostReserveGiB may be 0: that turns the admission check off.
	if p.LogBudgetGiB == 0 || p.BuildCacheGiB == 0 || p.GoCacheGiB == 0 || p.GolangciCacheGiB == 0 || p.SourceCacheGiB == 0 || p.RegistryDays < 1 || p.RegistryKeep < 2 {
		return fmt.Errorf("storage: positive budgets and retention, and at least two registry versions are required")
	}
	if p.SourceCacheKeep < 1 {
		return fmt.Errorf("storage: source_cache_keep must retain at least one clone per repository, got %d", p.SourceCacheKeep)
	}
	for _, c := range p.GoCaches {
		if !filepath.IsAbs(c) {
			return fmt.Errorf("storage: go_caches entries must be absolute paths, got %q", c)
		}
	}
	if p.GoCacheVolumePercent < 0 || p.GoCacheVolumePercent > 100 {
		return fmt.Errorf("storage: go_cache_volume_percent must be 1-100 (0 means the default %d), got %d", defaultGoCacheVolumePercent, p.GoCacheVolumePercent)
	}
	if p.GoCacheSoftPressureFreePercent < 0 || p.GoCacheSoftPressureFreePercent >= 100 {
		return fmt.Errorf("storage: go_cache_soft_pressure_free_percent must be 1-99 (0 means the default %d), got %d", defaultGoCacheSoftPressureFreePercent, p.GoCacheSoftPressureFreePercent)
	}
	if p.MaxDeletesPerPass < 0 || p.DeleteRatePerSec < 0 || p.MaxDockerRemovalsPerPass < 0 {
		return fmt.Errorf("storage: max_deletes_per_pass, delete_rate_per_sec and max_docker_removals_per_pass must be positive (0 means the default), got %d, %d and %d", p.MaxDeletesPerPass, p.DeleteRatePerSec, p.MaxDockerRemovalsPerPass)
	}
	if _, err := p.anonymousVolumeUnused(); err != nil {
		return err
	}
	if _, _, err := parseBuildCacheFloor(p.BuildCacheFloor); err != nil {
		return fmt.Errorf("storage: build_cache_floor: %w", err)
	}
	for _, v := range []string{p.ImageUnused, p.BuildCacheUnused, p.SourceCacheUnused, p.SourceCacheSlimAfter, p.GoCacheUnused} {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Hour {
			return fmt.Errorf("storage: invalid unused duration %q (minimum 1h)", v)
		}
	}
	for _, r := range p.Registries {
		if !strings.HasPrefix(r.Container, "k3d-") || len(r.Contexts) == 0 || len(r.Repositories) == 0 || len(r.Aliases) == 0 {
			return fmt.Errorf("registry %q requires explicit repositories, aliases, and protecting cluster contexts", r.Container)
		}
		for _, c := range r.Contexts {
			if !strings.HasPrefix(c, "k3d-") {
				return fmt.Errorf("registry retention only accepts local k3d contexts: %s", c)
			}
		}
	}
	return nil
}

// ErrMachinePolicyUnderTest refuses a write to the developer's real machine
// policy from inside `go test`. Callers on a warn-never-fail path (the
// zero-touch converge hooks, builder registration, release pinning) treat it
// as "skip": a test has nothing real to register.
var ErrMachinePolicyUnderTest = errors.New("storage: refusing to write the machine storage policy under test " +
	"(set FORGE_STORAGE_POLICY to a t.TempDir() path to exercise policy writes)")

// guardMachinePolicy refuses path when it is the machine-default policy and
// the process is a test binary that did not name it explicitly.
//
// The zero-touch activation (converge.go) makes `forge build`, a release cut
// and the cluster phase WRITE the policy as a side effect. Under `go test`
// those paths are exercised constantly by tests that are about something else
// entirely, and each one wrote the developer's real storage.json — measured:
// 65 leaked `TestBuildTag_*/001` temp projects and fake pins in one machine's
// policy, and Policy.Projects is the set the Logs layer expires files under.
// This is the same hole TempRoot and SourceCacheRoot close (tempsweep.go,
// sources.go), closed the same way: the default is unreachable from a test, so
// a silent write becomes a message naming what to set.
//
// FORGE_STORAGE_POLICY set explicitly by a test is a deliberate scope and is
// honoured — DefaultPath returns it, so it is never "the default" here. The
// value the process INHERITED is not: a Reliant agent's shell exports the
// machine's real policy there, and honouring it let `task test` on such a host
// write fake pins into it and queue every release-cut test behind the host's
// own maintenance pass for minutes. Reads are not guarded: loading the policy
// cannot change the machine.
func guardMachinePolicy(path string) error {
	if !testing.Testing() {
		return nil
	}
	if inheritedPolicyPath != "" && samePath(path, inheritedPolicyPath) {
		return ErrMachinePolicyUnderTest
	}
	if os.Getenv("FORGE_STORAGE_POLICY") != "" {
		return nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		// No resolvable machine policy location means path cannot be it.
		return nil
	}
	if samePath(path, filepath.Join(dir, "forge", "storage.json")) {
		return ErrMachinePolicyUnderTest
	}
	return nil
}

// inheritedPolicyPath is FORGE_STORAGE_POLICY as the process started with it,
// read before any test can t.Setenv it: under `go test` that is the host's
// policy, never a fixture (guardMachinePolicy).
var inheritedPolicyPath = os.Getenv("FORGE_STORAGE_POLICY")

func samePath(a, b string) bool {
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	return errA == nil && errB == nil && filepath.Clean(absA) == filepath.Clean(absB)
}

// marshalPolicyPreservingUnknown keeps settings owned by other Forge versions.
// Read at save time (not only Load): registration can construct a fresh Policy,
// and must not silently reset retention understood by an older running daemon.
// Callers serialize read-modify-write through WithLock; atomic rename alone is
// not a transaction with writers that do not participate in that lock.
func marshalPolicyPreservingUnknown(path string, p Policy) ([]byte, error) {
	known, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	var next map[string]json.RawMessage
	if err := json.Unmarshal(known, &next); err != nil {
		return nil, err
	}
	existing, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read existing storage policy: %w", err)
	}
	if err == nil {
		var previous map[string]json.RawMessage
		if err := json.Unmarshal(existing, &previous); err != nil || previous == nil {
			return nil, fmt.Errorf("storage: cannot preserve settings from invalid policy %s", path)
		}
		// Include omitempty fields in the known set: their deliberate removal
		// must not resurrect them from the previous document.
		typ := reflect.TypeOf(p)
		knownKeys := make(map[string]bool, typ.NumField())
		for i := 0; i < typ.NumField(); i++ {
			knownKeys[strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]] = true
		}
		for key, value := range previous {
			if !knownKeys[key] {
				next[key] = value
			}
		}
	}
	return json.MarshalIndent(next, "", "  ")
}

// Save atomically replaces a validated policy, preserving unknown settings.
// Read-modify-write callers must hold WithLock across their Load and Save.
func Save(path string, p Policy) error {
	if err := guardMachinePolicy(path); err != nil {
		return err
	}
	if err := p.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	b, err := marshalPolicyPreservingUnknown(path, p)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".storage-*.json")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(append(b, '\n'))
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Disk describes physical filesystem capacity.
type Disk struct {
	Path      string `json:"path"`
	Available uint64 `json:"available_bytes"`
	Capacity  uint64 `json:"capacity_bytes"`
	// Measured is the directory statfs read: Path itself, or its nearest
	// existing parent when Path is a directory a build has yet to create.
	Measured string `json:"measured_path,omitempty"`
	// FSType names the measured filesystem (tmpfs, ext4, apfs, ...) where the
	// platform reports one.
	FSType string `json:"fs_type,omitempty"`
	// FilesystemID identifies the underlying volume, including through bind
	// mounts and symlinks. It is local to this host, not a diagnostic field.
	FilesystemID string `json:"-"`
	// Unreadable is why no reading of Path could be taken. Available and
	// Capacity are then zero and mean nothing, and CheckSpace does not judge
	// Path against the reserve.
	Unreadable string `json:"unreadable,omitempty"`
}

// ReserveError is a MEASURED shortfall: the filesystem under Path was read and
// holds less than the build may start on. It is a distinct type because
// it is the one CheckSpace outcome a caller may knowingly accept — an
// ephemeral CI runner, whose disk is discarded with the job.
type ReserveError struct {
	Path      string
	Available uint64
	// ReserveGiB is the reserve Path was held to, when a reserve refused.
	ReserveGiB uint64
	// NeedBytes is what the build is estimated to write under Path, when
	// CheckNeeds refused: the build would not fit.
	NeedBytes uint64
	// Capacity, Measured and FSType describe the filesystem that was read,
	// so a refusal shows WHICH filesystem is short: a 32 MiB tmpfs masking a
	// sandboxed home directory is not a full disk, and the message must let a
	// user tell the two apart. Zero values are omitted from the message.
	Capacity uint64
	Measured string
	FSType   string
}

// TempDirEnv is the variable that moves os.TempDir on this platform.
var TempDirEnv = func() string {
	if runtime.GOOS == "windows" {
		return "TMP"
	}
	return "TMPDIR"
}()

// Error names the path, the free space, the need and the setting that gets
// past it.
func (e *ReserveError) Error() string {
	head := fmt.Sprintf("host disk %s has %s free%s", e.Path, reserveSize(e.Available), e.filesystem())
	var elsewhere string
	if samePath(e.Path, os.TempDir()) {
		elsewhere = "point " + TempDirEnv + " at a filesystem with more room, "
	}
	if e.NeedBytes > 0 {
		return fmt.Sprintf("%s; this build needs about %s there. Free space ('forge storage gc --apply'), %sor set %s=0 to build anyway",
			head, reserveSize(e.NeedBytes), elsewhere, ReserveOverrideEnv)
	}
	return fmt.Sprintf("%s, below the %d GiB reserve; run 'forge storage status' and 'forge storage gc --apply' before building (persistent volumes are never automatically deleted), %sor set %s=<GiB> to build under a smaller reserve for this run only (%s=0 turns it off, as does \"host_reserve_gib\": 0 in storage.json)",
		head, e.ReserveGiB, elsewhere, ReserveOverrideEnv, ReserveOverrideEnv)
}

// filesystem describes the measured filesystem for the message:
// " of a 32 MiB tmpfs filesystem (measured at /home/u)".
func (e *ReserveError) filesystem() string {
	var s string
	switch {
	case e.Capacity > 0 && e.FSType != "":
		s = fmt.Sprintf(" of a %s %s filesystem", reserveSize(e.Capacity), e.FSType)
	case e.Capacity > 0:
		s = fmt.Sprintf(" of a %s filesystem", reserveSize(e.Capacity))
	case e.FSType != "":
		s = fmt.Sprintf(" on a %s filesystem", e.FSType)
	}
	if e.Measured != "" && e.Measured != e.Path {
		s += fmt.Sprintf(" (measured at %s, its nearest existing parent)", e.Measured)
	}
	return s
}

// reserveSize renders a size in GiB, or in MiB below one GiB, where "0.0 GiB"
// would hide whether the filesystem is a full disk or a tiny mount.
func reserveSize(n uint64) string {
	if n < GiB {
		return fmt.Sprintf("%.0f MiB", float64(n)/float64(1<<20))
	}
	return fmt.Sprintf("%.1f GiB", float64(n)/float64(GiB))
}

// ReserveOverrideEnv overrides the host reserve for ONE run: every admission
// check in the process (and in the processes it starts — air's rebuild runs
// `forge storage check`) refuses below this many GiB instead of below the
// policy's reserve, whatever the build, and 0 turns the check off. The policy is machine-wide and often
// set by whoever administers a shared box; a developer whose build needs
// megabytes on a disk with 40 GiB free had no way to proceed short of
// rewriting that file for everyone (Ranger friction #1). The override is never
// persisted: storage.json is untouched.
const ReserveOverrideEnv = "FORGE_STORAGE_RESERVE_GIB"

// ReserveOverride reads ReserveOverrideEnv through getenv: the reserve in GiB
// and true when it is set, an error when it is set to anything but a whole
// number of GiB. Zero turns the check off.
func ReserveOverride(getenv func(string) string) (uint64, bool, error) {
	v := strings.TrimSpace(getenv(ReserveOverrideEnv))
	if v == "" {
		return 0, false, nil
	}
	n, err := strconv.ParseUint(v, 10, 64)
	if err != nil {
		return 0, false, fmt.Errorf("%s=%q: want a whole number of GiB (the free space a build may not start below; 0 turns the check off)", ReserveOverrideEnv, v)
	}
	return n, true, nil
}

// HostBuildReserveGiB caps the host reserve for a HOST build: the go build of
// one binary for a process `forge env up` runs on the developer's machine, and
// air's rebuild of it. The binary is tens of megabytes and an incremental build
// adds little to the Go build cache, so holding it to a reserve sized for image
// builds and cluster nodes refused a ~30 MB rebuild with 39 GiB free (Ranger
// friction #1). Between this floor and the policy's reserve the build proceeds
// with a warning, so the shortfall stays visible.
const HostBuildReserveGiB = 10

// HostBuild is the policy a host build is admitted under: HostReserveGiB
// lowered to HostBuildReserveGiB when it is larger, everything else as is.
func (p Policy) HostBuild() Policy {
	if p.HostReserveGiB > HostBuildReserveGiB {
		p.HostReserveGiB = HostBuildReserveGiB
	}
	return p
}

// MemoryScratchFloorGiB caps the reserve a memory filesystem (tmpfs, ramfs)
// is held to. The host reserve guards a disk that accumulates images and
// caches; a tmpfs /tmp holds a running build's scratch and is often smaller
// than that reserve however empty it is (an agent sandbox, or any distro that
// mounts /tmp at half the RAM), which refused every build there.
const MemoryScratchFloorGiB = 2

// memoryFS reports a filesystem held in memory.
func memoryFS(fsType string) bool { return fsType == "tmpfs" || fsType == "ramfs" }

// ReserveFor is the free space, in GiB, a filesystem of type fsType is held
// to: the host reserve, capped at MemoryScratchFloorGiB for one held in
// memory.
func (p Policy) ReserveFor(fsType string) uint64 {
	if memoryFS(fsType) {
		return min(p.HostReserveGiB, MemoryScratchFloorGiB)
	}
	return p.HostReserveGiB
}

// MemoryBacked reports a shortfall on a memory filesystem rather than a disk.
func (e *ReserveError) MemoryBacked() bool { return memoryFS(e.FSType) }

// CheckSpace refuses builds that would start below the physical host reserve.
// It measures paths, the policy's HostPaths and the user-level caches a build
// fills (userWritePaths), and returns a *ReserveError for the first measured
// shortfall, a disk's before a memory filesystem's. A memory filesystem is
// held to at most MemoryScratchFloorGiB. A reserve of 0 refuses nothing.
//
// A path whose free space cannot be read — statfs fails, or the filesystem
// reports zero size — is returned as a Disk with Unreadable set and is not
// judged: "could not measure" is not "full", and refusing on it failed runs
// with no remedy (a sandboxed shell answered statfs with nothing usable). The
// caller reports it (Disk.Unreadable) so the gap is never silent.
func CheckSpace(p Policy, paths ...string) ([]Disk, error) {
	paths = append(paths, p.HostPaths...)
	paths = append(paths, userWritePaths()...)
	var disks []Disk
	var onDisk, inMemory *ReserveError
	seen := map[string]bool{}
	for _, path := range paths {
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		d := measureDisk(path)
		disks = append(disks, d)
		if d.Unreadable != "" {
			continue
		}
		reserve := p.ReserveFor(d.FSType)
		if d.Available >= reserve*GiB {
			continue
		}
		short := &ReserveError{Path: path, Available: d.Available, ReserveGiB: reserve, Capacity: d.Capacity, Measured: d.Measured, FSType: d.FSType}
		switch {
		case short.MemoryBacked() && inMemory == nil:
			inMemory = short
		case !short.MemoryBacked() && onDisk == nil:
			onDisk = short
		}
	}
	switch {
	case onDisk != nil:
		return disks, onDisk
	case inMemory != nil:
		return disks, inMemory
	}
	return disks, nil
}

// Need is what one build is estimated to write under Path.
type Need struct {
	Path  string
	Bytes uint64
}

// CheckNeeds refuses a build that would not fit: it returns a *ReserveError
// for the first filesystem with less free than the build is estimated to
// write there, naming its first destination. No reserve is applied; this is
// the admission of a build small enough to estimate. Needs sharing a
// filesystem are added up, and an unreadable path is not judged (CheckSpace).
func CheckNeeds(needs []Need) ([]Disk, error) {
	total := map[string]uint64{}
	var paths []string
	for _, n := range needs {
		if n.Path == "" {
			continue
		}
		// A refusal names the whole path, not "." or "frontends/web".
		path, err := filepath.Abs(n.Path)
		if err != nil {
			path = n.Path
		}
		if _, ok := total[path]; !ok {
			paths = append(paths, path)
		}
		total[path] += n.Bytes
	}
	var disks []Disk
	type filesystemNeed struct {
		disk  Disk
		bytes uint64
	}
	var filesystems []filesystemNeed
	byID := map[string]int{}
	for _, path := range paths {
		d := measureDisk(path)
		disks = append(disks, d)
		if d.Unreadable != "" {
			continue
		}
		i, ok := byID[d.FilesystemID]
		if !ok || d.FilesystemID == "" {
			i = len(filesystems)
			filesystems = append(filesystems, filesystemNeed{disk: d})
			byID[d.FilesystemID] = i
		}
		f := &filesystems[i]
		f.bytes += total[path]
		// Measurements of the same volume can differ as other processes
		// write. Use the lowest available reading, keeping the first path.
		f.disk.Available = min(f.disk.Available, d.Available)
	}
	for _, f := range filesystems {
		d := f.disk
		if d.Available < f.bytes {
			return disks, &ReserveError{Path: d.Path, Available: d.Available, NeedBytes: f.bytes, Capacity: d.Capacity, Measured: d.Measured, FSType: d.FSType}
		}
	}
	return disks, nil
}

// diskSpaceFn is DiskSpace; tests replace it to present a zero-size, an
// unreadable, a nearly full or a healthy filesystem.
var diskSpaceFn = DiskSpace

// SetDiskSpaceForTest replaces the filesystem reading every admission check
// takes, so another package's test can present a nearly full disk or a small
// tmpfs on any host. It returns the restore.
func SetDiskSpaceForTest(fn func(path string) (Disk, error)) (restore func()) {
	prev := diskSpaceFn
	diskSpaceFn = fn
	return func() { diskSpaceFn = prev }
}

// measureDisk reads the filesystem path will be written to: path itself, or
// its nearest existing parent.
func measureDisk(path string) Disk {
	existing, err := existingStoragePath(path)
	if err != nil {
		return Disk{Path: path, Unreadable: err.Error()}
	}
	d, err := diskSpaceFn(existing)
	d.Path, d.Measured = path, existing
	if err != nil {
		d.Available, d.Capacity = 0, 0
		d.Unreadable = fmt.Sprintf("statfs %s: %v", existing, err)
		return d
	}
	if d.Capacity == 0 {
		// A real filesystem has blocks. Zero is a pseudo filesystem or a
		// platform that answered without a reading: its "0 bytes free" is
		// not a measurement of anything a build writes.
		d.Available = 0
		d.Unreadable = fmt.Sprintf("statfs %s reports a zero-size filesystem, so it gave no reading", existing)
	}
	return d
}

// userWritePaths are the per-user directories a build fills: the user cache
// directory (Go's default GOCACHE, golangci-lint's cache, forge's source
// cache) and, unless GOMODCACHE names it (CheckBuildSpace measures that),
// Go's default module cache. They are measured INSTEAD of the home directory
// itself: no build writes into the home directory's own top level, and on a
// machine where it shares a filesystem with these the answer is the same. Where
// it does not — a sandbox that masks the home directory with a small tmpfs and
// binds the real directories back in beneath it, as a Reliant credentials:none
// shell does — measuring the home directory refused `forge env up` with
// "0.0 GiB free" beside hundreds of GiB on the disk it writes (obs 68c8a14e).
func userWritePaths() []string {
	var paths []string
	if dir, err := os.UserCacheDir(); err == nil {
		paths = append(paths, dir)
	}
	if os.Getenv("GOMODCACHE") == "" {
		gopath := ""
		if list := filepath.SplitList(os.Getenv("GOPATH")); len(list) > 0 {
			gopath = list[0]
		}
		if gopath == "" {
			if home, err := os.UserHomeDir(); err == nil {
				gopath = filepath.Join(home, "go")
			}
		}
		if gopath != "" {
			paths = append(paths, filepath.Join(gopath, "pkg", "mod"))
		}
	}
	return paths
}

// KubeletConfig relies on kubelet's own usage tracking and GC, never on deleting
// containerd files underneath it. Unused age is independent of VM disk fullness.
func (p Policy) KubeletConfig() []byte {
	b, _ := json.MarshalIndent(map[string]any{"apiVersion": "kubelet.config.k8s.io/v1beta1", "kind": "KubeletConfiguration", "imageMaximumGCAge": p.ImageUnused, "imageMinimumGCAge": "10m", "imageGCHighThresholdPercent": 80, "imageGCLowThresholdPercent": 70, "containerLogMaxSize": "10Mi", "containerLogMaxFiles": 3}, "", "  ")
	return b
}

// CheckBuildSpace includes build scratch and explicitly configured Go caches,
// which can live on different filesystems from the project and home directory.
func CheckBuildSpace(p Policy, paths ...string) ([]Disk, error) {
	paths = append(paths, os.TempDir())
	for _, name := range []string{"GOTMPDIR", "GOCACHE", "GOMODCACHE"} {
		if path := os.Getenv(name); path != "" && path != "off" {
			paths = append(paths, path)
		}
	}
	return CheckSpace(p, paths...)
}

// A new output/cache directory consumes the filesystem of its nearest existing
// parent. Check that filesystem before the build creates the directory.
func existingStoragePath(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(path); err == nil {
			return path, nil
		} else if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(path)
		if parent == path {
			return "", fmt.Errorf("no existing parent for %s", path)
		}
		path = parent
	}
}
