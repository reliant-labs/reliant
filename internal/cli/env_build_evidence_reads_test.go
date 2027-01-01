package cli

// An evidence seal reads each distinct image from its registry once, several
// at a time, and reads nothing at all when a frontend refuses the seal
// (bindEvidenceSlots). What it binds, and in what order, is what binding
// every slot one after another with its own registry read binds.

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/pkg/release"
)

// countingRegistry is a registry whose descriptor for a pinned ref is its
// digest, counting reads per ref and the most reads in flight at once.
type countingRegistry struct {
	mu       sync.Mutex
	reads    map[string]int
	inFlight atomic.Int32
	peak     atomic.Int32
	delay    time.Duration
}

func (r *countingRegistry) resolve(_ context.Context, ref string) (string, []string, error) {
	n := r.inFlight.Add(1)
	defer r.inFlight.Add(-1)
	for {
		p := r.peak.Load()
		if n <= p || r.peak.CompareAndSwap(p, n) {
			break
		}
	}
	time.Sleep(r.delay)
	r.mu.Lock()
	r.reads[ref]++
	r.mu.Unlock()
	at := strings.LastIndex(ref, "@")
	if at < 0 {
		return "", nil, errors.New("unpinned")
	}
	return ref[at+1:], []string{"linux/amd64"}, nil
}

func (r *countingRegistry) total() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, c := range r.reads {
		n += c
	}
	return n
}

// evidenceReadsFixture is an env of n cluster workloads on one image, each
// with a sidecar on a second image: 2n slots over two references.
func evidenceReadsFixture(n int) (*release.Snapshot, *KCLEntities, release.Release, map[release.ConsumerKey]map[string]string) {
	app := "registry.example.com/shop/app@sha256:" + strings.Repeat("a", 64)
	side := "registry.example.com/shop/side@sha256:" + strings.Repeat("b", 64)
	entities := &KCLEntities{}
	refs := map[release.ConsumerKey]map[string]string{}
	candidate := &release.Snapshot{Artifacts: map[release.ArtifactID]release.SnapshotArtifact{}}
	for i := 0; i < n; i++ {
		name := "w" + string(rune('a'+i))
		entities.Workloads = append(entities.Workloads, WorkloadEntity{
			Name: name, Runtime: RuntimeEntity{Type: RuntimeCluster, Cluster: &ClusterRuntime{Cluster: "c1"}},
		})
		key := release.ConsumerKey{Cluster: "c1", Workload: name}
		candidate.Consumers = append(candidate.Consumers, release.Consumer{Key: key, Slots: []string{"container:" + name, "container:side"}})
		refs[key] = map[string]string{"container:" + name: app, "container:side": side}
	}
	return candidate, entities, release.Release{Version: "v1"}, refs
}

func TestEvidenceSealReadsEachImageOnceAndBindsAsBefore(t *testing.T) {
	const workloads = 12
	reg := &countingRegistry{reads: map[string]int{}, delay: 5 * time.Millisecond}
	prev := externalImageDigestResolver
	externalImageDigestResolver = reg.resolve
	t.Cleanup(func() { externalImageDigestResolver = prev })

	candidate, entities, rel, refs := evidenceReadsFixture(workloads)
	if err := bindEvidenceSlots(context.Background(), candidate, entities, rel, refs); err != nil {
		t.Fatal(err)
	}
	if got := reg.total(); got != 2 {
		t.Errorf("registry reads = %d (%v), want one per distinct image (2)", got, reg.reads)
	}

	// The same slots bound one after another, each reading the registry
	// itself: the bindings must be identical, in the same order.
	want, entities, rel, refs := evidenceReadsFixture(workloads)
	var ordered []struct {
		key  release.ConsumerKey
		slot string
	}
	for _, c := range want.Consumers {
		for _, s := range c.Slots {
			if compositionPrimarySlot(entities, c.Key, s) {
				ordered = append(ordered, struct {
					key  release.ConsumerKey
					slot string
				}{c.Key, s})
			}
		}
	}
	for _, c := range want.Consumers {
		for _, s := range c.Slots {
			if !compositionPrimarySlot(entities, c.Key, s) {
				ordered = append(ordered, struct {
					key  release.ConsumerKey
					slot string
				}{c.Key, s})
			}
		}
	}
	for _, s := range ordered {
		if err := bindEvidenceSlot(context.Background(), want, entities, rel, refs, reg.resolve, s.key, s.slot); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(candidate.Bindings, want.Bindings) {
		t.Errorf("bindings differ from slot-by-slot binding:\n got %+v\nwant %+v", candidate.Bindings, want.Bindings)
	}
	if !reflect.DeepEqual(candidate.Artifacts, want.Artifacts) {
		t.Errorf("artifacts differ from slot-by-slot binding:\n got %+v\nwant %+v", candidate.Artifacts, want.Artifacts)
	}
}

func TestEvidenceSealRefusedByAFrontendReadsNoRegistry(t *testing.T) {
	reg := &countingRegistry{reads: map[string]int{}}
	prev := externalImageDigestResolver
	externalImageDigestResolver = reg.resolve
	t.Cleanup(func() { externalImageDigestResolver = prev })

	candidate, entities, rel, refs := evidenceReadsFixture(4)
	// A git-sourced frontend whose source this render never resolved: its
	// slot refuses the seal, and it is bound after every image slot.
	entities.Frontends = append(entities.Frontends, FrontendEntity{Name: "web", Source: &config.GitSource{Repo: "github.com/acme/web", Ref: "main"}})
	web := release.ConsumerKey{Cluster: snapshotFrontendCluster, Workload: "web"}
	candidate.Consumers = append(candidate.Consumers, release.Consumer{Key: web, Slots: []string{"frontend"}})

	err := bindEvidenceSlots(context.Background(), candidate, entities, rel, refs)
	if err == nil || !strings.Contains(err.Error(), "frontend web source is unresolved or overridden") {
		t.Fatalf("err = %v, want the frontend's refusal", err)
	}
	if got := reg.total(); got != 0 {
		t.Errorf("registry reads = %d (%v), want none for a seal a frontend refuses", got, reg.reads)
	}
}

func TestEvidenceSealInvalidTargetReadsNoRegistry(t *testing.T) {
	for _, tt := range []struct {
		name string
		ref  string
		want string
	}{
		{name: "missing image", want: "wa/container:wa carries no image this deploy can bind"},
		{name: "mutable tag", ref: "registry.example.com/shop/app:latest", want: "wa/container:wa runs registry.example.com/shop/app:latest, a mutable tag rather than a digest"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			candidate, entities, rel, refs := evidenceReadsFixture(2)
			first := candidate.Consumers[0].Key
			refs[first]["container:wa"] = tt.ref
			var reads atomic.Int32
			prev := externalImageDigestResolver
			externalImageDigestResolver = func(context.Context, string) (string, []string, error) {
				reads.Add(1)
				return "", nil, errors.New("registry unavailable")
			}
			t.Cleanup(func() { externalImageDigestResolver = prev })

			err := bindEvidenceSlots(context.Background(), candidate, entities, rel, refs)
			if err == nil || err.Error() != tt.want {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if got := reads.Load(); got != 0 {
				t.Errorf("registry reads = %d, want none for an invalid target", got)
			}
		})
	}
}

func TestImageDigestMemoSharesReadsAndBoundsThem(t *testing.T) {
	reg := &countingRegistry{reads: map[string]int{}, delay: 20 * time.Millisecond}
	m := newImageDigestMemo(reg.resolve)
	var refs []string
	for i := 0; i < 10; i++ {
		ref := "r/img" + string(rune('a'+i)) + "@sha256:" + strings.Repeat("c", 64)
		refs = append(refs, ref, ref, ref)
	}
	refs = append(refs, "r/unpinned:latest")
	m.prefetch(context.Background(), refs, 3)
	if got := reg.total(); got != 11 {
		t.Errorf("reads = %d, want one per distinct reference (11)", got)
	}
	if p := reg.peak.Load(); p > 3 {
		t.Errorf("%d reads in flight at once, want at most 3", p)
	}
	if p := reg.peak.Load(); p < 2 {
		t.Errorf("reads ran one at a time (peak %d), want them concurrent", p)
	}
	// Answers, errors included, come from the memo after the prefetch.
	if d, platforms, err := m.resolve(context.Background(), refs[0]); err != nil || d != "sha256:"+strings.Repeat("c", 64) || len(platforms) != 1 {
		t.Errorf("resolve = %q %v %v", d, platforms, err)
	}
	if _, _, err := m.resolve(context.Background(), "r/unpinned:latest"); err == nil {
		t.Error("a failed read must stay failed")
	}
	if got := reg.total(); got != 11 {
		t.Errorf("reads after resolve = %d, want no new read (11)", got)
	}
	// Each answer's platforms are the caller's own.
	_, a, _ := m.resolve(context.Background(), refs[0])
	_, b, _ := m.resolve(context.Background(), refs[0])
	a[0] = "mutated"
	if b[0] != "linux/amd64" {
		t.Error("two answers share one platforms slice")
	}
}
