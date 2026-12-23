package cli

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// A credential-free --plan rehearsal renders the seal under the build's
// placeholder-scoped control plane, so its hosted records compose the same
// addresses as the rehearsed sites (control-plane#5145: a fresh render learned
// no org, the rehearsal refused itself with "names no registry host" before it
// built the bundle, and never showed the bundle refusal the real cut hit). A
// real cut, and a rehearsal with a resolved org, still render fresh.
func TestRenderSealShapeTakesTheRehearsalsPlaceholderOrg(t *testing.T) {
	testkit.Slow(t, "execs git to stamp the render's provenance")
	dir := t.TempDir()
	initGitRepo(t, dir, map[string]string{
		"forge.yaml":             "name: shop\n",
		"deploy/kcl/prod/main.k": "output = {manifests = []}\n",
	})
	t.Chdir(dir)
	unresolvableOrg(t)
	previous := renderKCLRawHook
	t.Cleanup(func() { renderKCLRawHook = previous })
	renderKCLRawHook = func(context.Context, string, string, ...string) ([]byte, error) {
		return []byte(`{"output":{"control_plane":{"endpoint":"http://127.0.0.1:1","token_env":"SHOP_CP_TOKEN"}}}`), nil
	}
	placeholder := (&ControlPlaneEntity{Endpoint: "http://127.0.0.1:1"}).withPlaceholderOrg(unresolvedOrgSegment)
	resolved := &ControlPlaneEntity{Endpoint: "http://127.0.0.1:1"}
	resolved.setResolvedOrg("org-1")

	for _, tc := range []struct {
		name      string
		rehearsal bool
		cp        *ControlPlaneEntity
		wantPlace bool
	}{
		{"a credential-free rehearsal takes the placeholder", true, placeholder, true},
		{"a real cut renders fresh", false, placeholder, false},
		{"a rehearsal with a resolved org renders fresh", true, resolved, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entities := &KCLEntities{ControlPlane: tc.cp}
			opts := buildOptions{env: "prod", release: "v1", composition: &compositionRun{Rehearsal: tc.rehearsal, Entities: entities}}
			doc, err := renderSealShape(context.Background(), entities, opts)
			if err != nil {
				t.Fatal(err)
			}
			cp := doc.entities.ControlPlane
			if cp == nil {
				t.Fatal("the seal's render declares no control plane")
			}
			if got := cp == tc.cp && cp.placeholderOrg; got != tc.wantPlace {
				t.Errorf("seal render under the build's placeholder control plane = %v, want %v", got, tc.wantPlace)
			}
			if !tc.wantPlace && cp.placeholderOrg {
				t.Error("a fresh render must never carry the plan's placeholder org")
			}
		})
	}
}
