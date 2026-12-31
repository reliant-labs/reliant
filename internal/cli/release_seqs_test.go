package cli

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// orderLedger is a releaseLedger holding releases by version; err fails
// every read of the versions it names.
type orderLedger struct {
	releases map[string]release.Release
	err      map[string]error
	gets     []string
}

func (l *orderLedger) Cut(context.Context, release.Release) (bool, error) { return false, nil }
func (l *orderLedger) List(context.Context) ([]release.Release, error)    { return nil, nil }
func (l *orderLedger) Location() string                                   { return "the test ledger" }
func (l *orderLedger) Get(_ context.Context, version string) (*release.Release, error) {
	l.gets = append(l.gets, version)
	if err := l.err[version]; err != nil {
		return nil, err
	}
	r, ok := l.releases[version]
	if !ok {
		return nil, nil
	}
	return &r, nil
}

var (
	cutR20 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	cutR30 = time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
)

func testOrderLedger() *orderLedger {
	return &orderLedger{releases: map[string]release.Release{
		"r20":     {Version: "r20", CreatedAt: cutR20},
		"r30":     {Version: "r30", CreatedAt: cutR30},
		"undated": {Version: "undated"},
	}}
}

func skewEntities(floors map[string]string) *KCLEntities {
	e := &KCLEntities{}
	for name, floor := range floors {
		w := WorkloadEntity{Name: name}
		if floor != "" {
			w.Skew = &WorkloadSkewEntity{MinClientRelease: floor}
		}
		e.Workloads = append(e.Workloads, w)
	}
	return e
}

func TestReleaseSeqIsCutTimeInMilliseconds(t *testing.T) {
	if got := releaseSeq(release.Release{}); got != 0 {
		t.Fatalf("an undated release has no sequence, got %d", got)
	}
	if got := releaseSeq(release.Release{CreatedAt: cutR30}); got != cutR30.UnixMilli() {
		t.Fatalf("releaseSeq = %d, want %d", got, cutR30.UnixMilli())
	}
	// Exact in a browser's Number, which the web runtime compares as.
	if releaseSeq(release.Release{CreatedAt: cutR30}) > 1<<53 {
		t.Fatal("a sequence must stay below 2^53")
	}
}

func TestSkewFloorsOf(t *testing.T) {
	got := skewFloorsOf(skewEntities(map[string]string{"web": "r20", "api": "r20", "admin": "r10", "worker": ""}))
	want := []skewFloor{{Release: "r10", Workloads: []string{"admin"}}, {Release: "r20", Workloads: []string{"api", "web"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("skewFloorsOf = %+v, want %+v", got, want)
	}
	if got := skewFloorsOf(nil); len(got) != 0 {
		t.Fatalf("no declaration, no floors: %+v", got)
	}
}

func TestReleaseSeqs(t *testing.T) {
	floors := []skewFloor{
		{Release: "r20", Workloads: []string{"api"}},
		{Release: "r05", Workloads: []string{"web"}},
		{Release: "undated", Workloads: []string{"admin"}},
		{Release: "broken", Workloads: []string{"jobs"}},
	}
	tests := []struct {
		name     string
		ledger   *orderLedger
		version  string
		floors   []skewFloor
		want     map[string]int64
		warnings []string
	}{
		{
			name: "release and a floor the ledger holds", ledger: testOrderLedger(), version: "r30", floors: floors[:1],
			want: map[string]int64{"r30": cutR30.UnixMilli(), "r20": cutR20.UnixMilli()},
		},
		{
			name: "a floor the ledger lacks, or holds undated, or cannot read, is named", version: "r30", floors: floors,
			ledger: func() *orderLedger {
				l := testOrderLedger()
				l.err = map[string]error{"broken": errors.New("boom")}
				return l
			}(),
			want: map[string]int64{"r30": cutR30.UnixMilli(), "r20": cutR20.UnixMilli()},
			warnings: []string{
				"skew.min_client_release r05 (workload web) is not in the test ledger — the floor is named but not enforced",
				"skew.min_client_release undated (workload admin) is not in the test ledger",
				"skew.min_client_release broken (workload jobs) could not be read from the test ledger: boom",
			},
		},
		{
			name: "a ledger that cannot read the release binds nothing", version: "r30", floors: floors[:1],
			ledger: func() *orderLedger {
				l := testOrderLedger()
				l.err = map[string]error{"r30": errors.New("unavailable")}
				return l
			}(),
			want:     nil,
			warnings: []string{"release order unavailable: read release r30 (the test ledger): unavailable — skew floors are named but not enforced"},
		},
		{
			name: "a floor that is the release is read once", ledger: testOrderLedger(), version: "r30",
			floors: []skewFloor{{Release: "r30", Workloads: []string{"api"}}},
			want:   map[string]int64{"r30": cutR30.UnixMilli()},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var errOut bytes.Buffer
			got := releaseSeqs(context.Background(), tt.ledger, tt.version, tt.floors, &errOut)
			if len(got) == 0 && len(tt.want) == 0 {
				got = nil
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("releaseSeqs = %v, want %v", got, tt.want)
			}
			for _, w := range tt.warnings {
				if !strings.Contains(errOut.String(), w) {
					t.Errorf("warnings %q lack %q", errOut.String(), w)
				}
			}
			if len(tt.warnings) == 0 && errOut.Len() > 0 {
				t.Errorf("unexpected warnings: %s", errOut.String())
			}
		})
	}
	if got := releaseSeqs(context.Background(), nil, "r30", floors, &bytes.Buffer{}); got != nil {
		t.Fatalf("no ledger, no order: %v", got)
	}
}

func TestWithReleaseOrder(t *testing.T) {
	l := testOrderLedger()
	ctx := withReleaseOrder(context.Background(), l, "", skewEntities(map[string]string{"api": "r20"}), &bytes.Buffer{})
	if kclrender.ReleaseSeqs(ctx) != nil || len(l.gets) != 0 {
		t.Fatalf("a render that names no release orders nothing: %v, read %v", kclrender.ReleaseSeqs(ctx), l.gets)
	}
	ctx = withReleaseOrder(context.Background(), l, "r30", skewEntities(map[string]string{"api": "r20"}), &bytes.Buffer{})
	want := map[string]int64{"r30": cutR30.UnixMilli(), "r20": cutR20.UnixMilli()}
	if got := kclrender.ReleaseSeqs(ctx); !reflect.DeepEqual(got, want) {
		t.Fatalf("bound order = %v, want %v", got, want)
	}
}

// TestRenderWithReleaseOrder pins the two-pass render: one evaluation when the
// declaration names no floor the release order lacks, a second only when it
// does and the ledger orders it.
func TestRenderWithReleaseOrder(t *testing.T) {
	tests := []struct {
		name    string
		ledger  releaseLedger
		version string
		floors  map[string]string
		renders int
		want    map[string]int64
	}{
		{name: "no floor: one render", ledger: testOrderLedger(), version: "r30", floors: map[string]string{"api": ""}, renders: 1,
			want: map[string]int64{"r30": cutR30.UnixMilli()}},
		{name: "a floor: rendered again with it", ledger: testOrderLedger(), version: "r30", floors: map[string]string{"api": "r20"}, renders: 2,
			want: map[string]int64{"r30": cutR30.UnixMilli(), "r20": cutR20.UnixMilli()}},
		{name: "a floor the ledger lacks: one render", ledger: testOrderLedger(), version: "r30", floors: map[string]string{"api": "r05"}, renders: 1,
			want: map[string]int64{"r30": cutR30.UnixMilli()}},
		{name: "the floor is the release: one render", ledger: testOrderLedger(), version: "r30", floors: map[string]string{"api": "r30"}, renders: 1,
			want: map[string]int64{"r30": cutR30.UnixMilli()}},
		{name: "no ledger: one unordered render", ledger: nil, version: "r30", floors: map[string]string{"api": "r20"}, renders: 1},
		{name: "no release: one unordered render", ledger: testOrderLedger(), version: "", floors: map[string]string{"api": "r20"}, renders: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var seen []map[string]int64
			out, ctx, err := renderWithReleaseOrder(context.Background(), tt.ledger, tt.version, &bytes.Buffer{},
				func(ctx context.Context) (int, *KCLEntities, error) {
					seen = append(seen, kclrender.ReleaseSeqs(ctx))
					return len(seen), skewEntities(tt.floors), nil
				})
			if err != nil {
				t.Fatal(err)
			}
			if len(seen) != tt.renders || out != tt.renders {
				t.Fatalf("renders = %d (result of render %d), want %d", len(seen), out, tt.renders)
			}
			last := seen[len(seen)-1]
			if len(last) == 0 && len(tt.want) == 0 {
				last = nil
			}
			if !reflect.DeepEqual(last, tt.want) {
				t.Fatalf("last render's order = %v, want %v", last, tt.want)
			}
			if got := kclrender.ReleaseSeqs(ctx); !reflect.DeepEqual(got, seen[len(seen)-1]) {
				t.Fatalf("returned ctx's order %v is not the last render's %v", got, seen[len(seen)-1])
			}
		})
	}
}

// TestRenderWithReleaseOrderKeepsAFailedRender: a render that fails is
// returned as it is, with its result (env diff reads what it wrote).
func TestRenderWithReleaseOrderKeepsAFailedRender(t *testing.T) {
	boom := errors.New("render failed")
	calls := 0
	out, _, err := renderWithReleaseOrder(context.Background(), testOrderLedger(), "r30", &bytes.Buffer{},
		func(context.Context) (string, *KCLEntities, error) {
			calls++
			return "wrote x", skewEntities(map[string]string{"api": "r20"}), boom
		})
	if !errors.Is(err, boom) || out != "wrote x" || calls != 1 {
		t.Fatalf("out=%q err=%v calls=%d", out, err, calls)
	}
}

// TestReleaseSeqsFromTheMachineLedger reads the order through the real file
// ledger a self-managed env deploys from: a release cut later orders after
// one cut earlier, and the floor resolves to its own cut.
func TestReleaseSeqsFromTheMachineLedger(t *testing.T) {
	testkit.Slow(t, "execs git")
	dir := t.TempDir()
	for _, r := range []release.Release{
		{Version: "r20", CreatedAt: cutR20, Artifacts: map[string]release.Artifact{"api": {Kind: release.KindOCI, Mode: release.ModeShared, Digests: map[string]string{release.SharedVariant: sha("a")}}}},
		{Version: "r30", CreatedAt: cutR30, Artifacts: map[string]release.Artifact{"api": {Kind: release.KindOCI, Mode: release.ModeShared, Digests: map[string]string{release.SharedVariant: sha("b")}}}},
	} {
		if err := testCutRelease(t, dir, r); err != nil {
			t.Fatalf("cut %s: %v", r.Version, err)
		}
	}
	var errOut bytes.Buffer
	got := releaseSeqs(context.Background(), testReleases(t, dir), "r30", []skewFloor{{Release: "r20", Workloads: []string{"api"}}}, &errOut)
	if got["r20"] <= 0 || got["r30"] <= got["r20"] {
		t.Fatalf("order = %v: the floor and the release must both resolve, the later cut ordering after (%s)", got, errOut.String())
	}
}
