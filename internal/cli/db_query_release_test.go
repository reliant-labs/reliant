package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/releasetimeline"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// The lookup behind `forge db query` and `forge obs trace` reads the promotion
// in force and its rollout, never the project's release list.
func TestLiveReleaseAtReadsNoReleaseList(t *testing.T) {
	var (
		mu    sync.Mutex
		calls []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method := path.Base(r.URL.Path)
		mu.Lock()
		calls = append(calls, method)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ListEnvironments": map[string]any{"environments": []map[string]any{{"id": "env-1", "name": "prod"}}},
			"ListPromotions": map[string]any{"nextBeforePromotionId": "p-9", "promotions": []map[string]any{
				{"id": "p-9", "releaseVersion": "v1.4.2", "createdAt": "2026-10-01T12:00:00Z"}}},
			"ListConvergences": map[string]any{"convergences": []map[string]any{
				{"id": "c-9", "promotionId": "p-9", "state": "converged", "healthyAt": "2026-10-01T12:02:00Z"}}},
		}[method])
	}))
	t.Cleanup(srv.Close)
	prev := openReleasesBackend
	t.Cleanup(func() { openReleasesBackend = prev })
	openReleasesBackend = func(context.Context, string) (releasesBackend, error) {
		c := releasetimeline.NewCloud(cloud.NewClient(cloud.Endpoint{URL: srv.URL}, cloud.Credential{Token: "tok"}), "app")
		return releasesBackend{Name: backendCloud, Source: c, Cloud: &c}, nil
	}

	got, err := liveReleaseAt(context.Background(), "prod", time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Version != "v1.4.2" || got.PromotionID != "p-9" || got.Unsettled {
		t.Errorf("live release = %+v, want v1.4.2, settled", got)
	}
	if want := []string{"ListEnvironments", "ListPromotions", "ListConvergences"}; !slices.Equal(calls, want) {
		t.Errorf("calls = %v, want %v", calls, want)
	}
}

// A lookup that hangs, even one that ignores its context, costs the release and
// one short note, never the rows that wait for it.
func TestStampReleaseDoesNotWaitPastItsContext(t *testing.T) {
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	var errOut bytes.Buffer
	rel := stampRelease(ctx, func(context.Context, string, time.Time) (*liveRelease, error) {
		<-hang
		return &liveRelease{Version: "late"}, nil
	}, &errOut, "prod", time.Now())
	if rel != nil {
		t.Errorf("release = %+v, want none", rel)
	}
	if got := errOut.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "release live in prod is unknown: its release ledger did not answer in time") {
		t.Errorf("note = %q", got)
	}
}

// `forge db query` has rendered the env to find its database, so its release
// lookup reads that render: with no stamp on disk it still renders nothing.
func TestReleasesBackendReadsTheRenderItIsHanded(t *testing.T) {
	testkit.Slow(t, "execs git")
	srv, _ := obsCloudForbidden(t)
	obsTargetProject(t, srv.URL)
	renders := stubObsRender(t, srv.URL, nil)
	e, err := RenderKCL(context.Background(), ".", "prod")
	if err != nil {
		t.Fatal(err)
	}
	obsTargetMu.Lock()
	clear(obsTargetLast)
	obsTargetMu.Unlock()
	before := renders.Load()

	b, err := openReleasesBackend(withRenderedEnv(context.Background(), "prod", e), "prod")
	if err != nil {
		t.Fatalf("openReleasesBackend: %v", err)
	}
	if b.Name != backendCloud || b.Ledger != srv.URL {
		t.Errorf("want the declared control plane's ledger, got %s at %q", b.Name, b.Ledger)
	}
	if n := renders.Load() - before; n != 0 {
		t.Errorf("the lookup rendered the env %d time(s) again", n)
	}
}
