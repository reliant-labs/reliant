package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/topology"
)

// seedReleases cuts n releases into fake, oldest first, each padded to about
// pad bytes on the wire, the way a release's snapshot and artifacts make
// prod's rows large. Versions are v0000 (oldest) … v<n-1>.
func seedReleases(fake *fakeDeployService, n, pad int) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	filler := strings.Repeat("x", pad)
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := range n {
		v := fmt.Sprintf("v%04d", i)
		fake.releases[v] = wireRelease{
			ID: "rel-" + v, Version: v, CreatedAt: base.Add(time.Duration(i) * time.Minute),
			CreatedByUserID: filler, Artifacts: []wireArtifact{}, RecordOnly: true,
		}
	}
}

// A ledger whose newest 500 releases are over the client's 8 MiB read limit
// — prod's on 2026-12-02, which failed every ledger read — lists in pages
// that each stay far under it, and still answers the newest 500, newest
// first.
func TestHostedStore_ListPagesALedgerOverTheReadLimit(t *testing.T) {
	fake := newFakeDeployService(map[string]string{"prod": "env-prod-uuid"})
	seedReleases(fake, 650, 20<<10)
	store, srv := newHostedTestStore(t, fake)
	ctx := context.Background()

	// The ledger is genuinely over the limit: one 500-release answer is
	// what forge used to ask for, and a client with the default limit
	// refuses it.
	var unpaged struct {
		Releases []wireRelease `json:"releases"`
	}
	bare := cloud.NewClient(cloud.Endpoint{Env: "prod", URL: srv.URL, TokenEnv: "T"}, cloud.Credential{Token: "rlat_test"})
	if err := bare.Call(ctx, procListReleases, map[string]any{"limit": 500}, &unpaged); !errors.Is(err, cloud.ErrResponseTooLarge) {
		t.Fatalf("an unpaged 500-release read = %v, want ErrResponseTooLarge (the seed is too small to prove anything)", err)
	}
	fake.listReleasesLimits = nil

	listed, err := store.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(listed) != hostedReleaseListLimit {
		t.Fatalf("List = %d releases, want the newest %d", len(listed), hostedReleaseListLimit)
	}
	if listed[0].Version != "v0649" || listed[len(listed)-1].Version != "v0150" {
		t.Errorf("List spans %s … %s, want v0649 … v0150 (newest first)", listed[0].Version, listed[len(listed)-1].Version)
	}
	if want := hostedReleaseListLimit / hostedReleasePageSize; len(fake.listReleasesLimits) != want {
		t.Errorf("List made %d ListReleases calls, want %d pages", len(fake.listReleasesLimits), want)
	}
	for i, limit := range fake.listReleasesLimits {
		if limit > hostedReleasePageSize {
			t.Errorf("call %d asked for %d releases, want at most a page (%d)", i, limit, hostedReleasePageSize)
		}
	}
}

// The unimported-ledger check asks about the OLDEST versions — the ones the
// retired checkout ledger holds — so it reads past List's newest 500, and
// stops paging once it has seen every version it asked about.
func TestHostedStore_HeldVersionsPagesTheWholeLedger(t *testing.T) {
	fake := newFakeDeployService(map[string]string{"prod": "env-prod-uuid"})
	seedReleases(fake, 650, 0)
	store, _ := newHostedTestStore(t, fake)
	ctx := context.Background()

	want := map[string]struct{}{"v0000": {}, "v0001": {}, "v0649": {}, "v9999": {}}
	have, err := store.HeldVersions(ctx, want)
	if err != nil {
		t.Fatalf("HeldVersions: %v", err)
	}
	for _, v := range []string{"v0000", "v0001", "v0649"} {
		if _, ok := have[v]; !ok {
			t.Errorf("HeldVersions missed %s, which the ledger holds", v)
		}
	}
	if _, ok := have["v9999"]; ok || len(have) != 3 {
		t.Errorf("HeldVersions = %v, want exactly the three held versions", have)
	}
	if got, want := len(fake.listReleasesLimits), 7; got != want {
		t.Errorf("a not-held version read %d pages, want the whole ledger (%d)", got, want)
	}

	fake.listReleasesLimits = nil
	if have, err := store.HeldVersions(ctx, map[string]struct{}{"v0640": {}}); err != nil || len(have) != 1 {
		t.Fatalf("HeldVersions(v0640) = %v, %v", have, err)
	}
	if len(fake.listReleasesLimits) != 1 {
		t.Errorf("a version on the first page read %d pages, want 1", len(fake.listReleasesLimits))
	}

	fake.listReleasesLimits = nil
	if have, err := store.HeldVersions(ctx, nil); err != nil || len(have) != 0 || len(fake.listReleasesLimits) != 0 {
		t.Errorf("HeldVersions(nothing) = %v, %v after %d calls; want nothing, asked of nobody", have, err, len(fake.listReleasesLimits))
	}
}

// ledgerReleaseVersions reaches the hosted ledger's HeldVersions, so the
// checkout's releases count as imported however far back they sit.
func TestLedgerReleaseVersions_HostedReadsPastTheNewest500(t *testing.T) {
	fake := newFakeDeployService(map[string]string{"prod": "env-prod-uuid"})
	seedReleases(fake, 650, 0)
	store, _ := newHostedTestStore(t, fake)
	l := envLedger{Bindings: store, Releases: store, Hosted: true}

	have, err := ledgerReleaseVersions(context.Background(), l, map[string]struct{}{"v0003": {}})
	if err != nil {
		t.Fatalf("ledgerReleaseVersions: %v", err)
	}
	if _, ok := have["v0003"]; !ok {
		t.Errorf("ledgerReleaseVersions = %v, want v0003 held (it is the 647th newest)", have)
	}
}

// `env status` reads a hosted env's releases only down to the one it runs, and
// its provenance and lag are what the whole list gives.
func TestGatherTopologyEnv_ReadsReleasesDownToTheBoundOne(t *testing.T) {
	for _, tc := range []struct {
		name, bound   string
		pages, behind int
		known         bool
	}{
		{name: "the newest", bound: "v0649", pages: 1, behind: 0, known: true},
		{name: "on the third page", bound: "v0420", pages: 3, behind: 229, known: true},
		{name: "older than the newest 500", bound: "v0003", pages: 5},
		{name: "never promoted", pages: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeDeployService(map[string]string{"prod": "env-prod-uuid"})
			seedReleases(fake, 650, 0)
			store, _ := newHostedTestStore(t, fake)
			bound := map[string]release.Promotion{}
			if tc.bound != "" {
				bound["prod"] = release.Promotion{ID: "prm-1", Release: tc.bound}
			}
			opts := envTopologyOptions{
				Resolver: stubResolver{},
				Ledgers: func(context.Context, string) (envLedger, error) {
					return envLedger{Bindings: newMemBindingStore(bound), Releases: store, Hosted: true}, nil
				},
				Rollouts: func(context.Context, string, string) (wireRollout, error) { return wireRollout{}, nil },
			}

			in := gatherTopologyEnv(context.Background(), t.TempDir(), "prod", false, nil, opts)
			if got := len(fake.listReleasesLimits); got != tc.pages {
				t.Errorf("read %d release pages, want %d", got, tc.pages)
			}
			row := topology.Assemble(topology.Input{Envs: []topology.EnvInput{in}}).Environments[0]
			if row.ReleaseKnown != tc.known {
				t.Fatalf("ReleaseKnown = %v, want %v", row.ReleaseKnown, tc.known)
			}
			if !tc.known {
				return
			}
			if row.Lag == nil || row.Lag.LatestRelease != "v0649" || row.Lag.ReleasesBehind != tc.behind {
				t.Errorf("lag = %+v, want %d behind v0649", row.Lag, tc.behind)
			}
		})
	}
}

// A control plane that predates the cursor answers one page and names no
// next one. A full first page from it is read again at the old 500, so
// List sees what it saw before it paged.
func TestHostedStore_ListOnAControlPlaneWithoutTheCursor(t *testing.T) {
	fake := newFakeDeployService(map[string]string{"prod": "env-prod-uuid"})
	fake.legacyListReleases = true
	seedReleases(fake, 150, 0)
	store, _ := newHostedTestStore(t, fake)

	listed, err := store.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(listed) != 150 {
		t.Errorf("List = %d releases, want all 150", len(listed))
	}
	if got := fmt.Sprint(fake.listReleasesLimits); got != fmt.Sprint([]int{hostedReleasePageSize, hostedReleaseListLimit}) {
		t.Errorf("ListReleases limits = %s, want a page then the old 500", got)
	}
}

// A page of releases each large enough that one page is over 8 MiB still
// reads: the hosted ledger declares ListReleases' larger limit.
func TestHostedStore_ListReadsAPageOverTheDefaultLimit(t *testing.T) {
	fake := newFakeDeployService(map[string]string{"prod": "env-prod-uuid"})
	seedReleases(fake, 120, 100<<10) // a 100-release page is ~10 MiB
	store, _ := newHostedTestStore(t, fake)

	listed, err := store.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(listed) != 120 {
		t.Errorf("List = %d releases, want 120", len(listed))
	}
}

// A control plane that names the same page twice would page forever; the
// read fails instead.
func TestHostedStore_ListRefusesARepeatedCursor(t *testing.T) {
	store := &hostedStore{client: repeatingCursorCaller{}, project: "acme"}
	_, err := store.List(context.Background())
	if err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("List = %v, want a repeated-cursor failure", err)
	}
}

type repeatingCursorCaller struct{}

func (repeatingCursorCaller) Call(_ context.Context, _ string, _, out any) error {
	resp := out.(*struct {
		Releases []wireRelease `json:"releases"`
		Next     string        `json:"nextBeforeReleaseId"`
	})
	resp.Releases = []wireRelease{{ID: "rel-a", Version: "a", Artifacts: []wireArtifact{}}}
	resp.Next = "rel-a"
	return nil
}
