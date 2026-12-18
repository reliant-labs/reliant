package cli

import (
	"encoding/json"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// Version-skew declarations render and decode end to end: Frontend.skew
// with `reload` resolved, OnHosted.keep_asset_releases on a hosted frontend's
// runtime, OnBucket.keep_asset_releases (default 2) and Workload.skew. What
// is not declared decodes as nil, so an env that declares none reads exactly
// as it did before the fields.
func TestVersionSkew_RenderDecodes(t *testing.T) {
	testkit.Slow(t, "renders a KCL env")
	e := renderFrontendEnv(t, `[
        forge.Frontend {name = "nav", path = "nav", type = "vite", image = "ghcr.io/acme/nav", skew = forge.FrontendSkew {reload = "navigation"}, runtime = forge.OnHosted {keep_asset_releases = 4}}
        forge.Frontend {name = "quiet", path = "quiet", type = "vite", image = "ghcr.io/acme/quiet", skew = forge.FrontendSkew {handshake = False}, runtime = forge.OnHosted {}}
        forge.Frontend {name = "plain", path = "plain", type = "vite", image = "ghcr.io/acme/plain", runtime = forge.OnHosted {}}
        forge.Frontend {name = "bucket", path = "bucket", type = "vite", runtime = forge.OnBucket {bucket = "gs://acme-web"}}
    ]`, `    control_plane = forge.ControlPlane {}
    workloads = [
        fw.Workload {name = "api", image = "ghcr.io/acme/api:v1", skew = forge.WorkloadSkew {min_client_release = "4f1c2a9b7d3e"}, runtime = forge.OnHosted {}}
        fw.Workload {name = "other", image = "ghcr.io/acme/other:v1", runtime = forge.OnHosted {}}
    ]`)

	fe := map[string]FrontendEntity{}
	for _, f := range e.Frontends {
		fe[f.Name] = f
	}
	if got := fe["nav"].SkewPolicy(); got != (FrontendSkewEntity{Handshake: true, Reload: FrontendSkewReloadNavigation, ReloadOnChunkError: true}) {
		t.Errorf("nav skew = %+v", got)
	}
	if got := fe["quiet"].SkewPolicy(); got.Handshake || got.Reload != FrontendSkewReloadOff {
		t.Errorf("quiet skew = %+v, want the handshake off and reload resolved to off", got)
	}
	if fe["plain"].Skew != nil || fe["plain"].SkewPolicy() != DefaultFrontendSkew {
		t.Errorf("plain skew = %+v, want undeclared (nil) read as the default", fe["plain"].Skew)
	}
	if h := fe["nav"].Runtime.Hosted; h == nil || h.KeepAssetReleases == nil || *h.KeepAssetReleases != 4 {
		t.Errorf("nav hosted runtime = %+v, want keep_asset_releases 4", h)
	}
	if fe["plain"].Runtime.Type != FrontendRuntimeHosted || fe["plain"].Runtime.Hosted != nil {
		t.Errorf("plain runtime = %+v, want hosted with no block of its own", fe["plain"].Runtime)
	}
	if b := fe["bucket"].Runtime.Bucket; b == nil || b.KeepAssetReleases != 2 {
		t.Errorf("bucket runtime = %+v, want keep_asset_releases defaulted to 2", b)
	}

	wl := map[string]WorkloadEntity{}
	for _, w := range e.Workloads {
		wl[w.Name] = w
	}
	if s := wl["api"].Skew; s == nil || s.MinClientRelease != "4f1c2a9b7d3e" {
		t.Errorf("api skew = %+v", s)
	}
	if wl["other"].Skew != nil {
		t.Errorf("other skew = %+v, want nil", wl["other"].Skew)
	}
}

// A declared hosted asset retention depth reaches the StaticSite spec, and
// raises the archive retention to at least that many releases (the carried
// assets live in them). Undeclared, the spec is the one published before
// the field.
func TestHostedStaticSpec_KeepAssetReleasesOnlyWhenDeclared(t *testing.T) {
	for _, c := range []struct {
		keep int
		want string
	}{
		{4, `{"keepReleases":10,"keepAssetReleases":4}`},
		{16, `{"keepReleases":16,"keepAssetReleases":16}`},
	} {
		keep := c.keep
		f := FrontendEntity{Name: "web", Runtime: FrontendRuntime{Type: FrontendRuntimeHosted, Hosted: &HostedFrontendRuntime{KeepAssetReleases: &keep}}}
		b, err := json.Marshal(hostedStaticSpec(f))
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != c.want {
			t.Errorf("keep_asset_releases %d publishes %s, want %s", c.keep, b, c.want)
		}
	}
	b, _ := json.Marshal(hostedStaticSpec(FrontendEntity{Name: "web", Runtime: FrontendRuntime{Type: FrontendRuntimeHosted}}))
	if want := `{"keepReleases":10}`; string(b) != want {
		t.Errorf("undeclared publishes %s, want %s", b, want)
	}
}

// A hosted runtime decodes its block only when it carries a field; the bare
// `{type: hosted}` every existing env renders stays Hosted == nil.
func TestFrontendRuntime_HostedBlock(t *testing.T) {
	var bare FrontendRuntime
	if err := json.Unmarshal([]byte(`{"type":"hosted"}`), &bare); err != nil || bare.Hosted != nil {
		t.Errorf("bare hosted = %+v, %v; want no block", bare, err)
	}
	var kept FrontendRuntime
	if err := json.Unmarshal([]byte(`{"type":"hosted","keep_asset_releases":6}`), &kept); err != nil ||
		kept.Hosted == nil || kept.Hosted.KeepAssetReleases == nil || *kept.Hosted.KeepAssetReleases != 6 {
		t.Errorf("hosted with keep_asset_releases = %+v, %v", kept, err)
	}
}
