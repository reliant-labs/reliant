package cli

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/pkg/release"
)

// protectionProject writes a project whose envs all render the same main.k: a
// hosted API exposing a port, a hosted worker exposing none, and three hosted
// frontends (one undeclared, one explicitly public, one declaring a password
// gate). Each env in previews also gets the marker `forge env preview create`
// writes, which is the only thing that makes it a preview instance.
func protectionProject(t *testing.T, envs []string, previews ...string) string {
	t.Helper()
	dir := t.TempDir()
	mainK := `import forge
import forge.workloads as fw

_site = lambda name: str, rt: forge.OnHosted -> forge.Frontend {
    forge.Frontend {name = name, image = "ghcr.io/acme/" + name, path = "frontends/" + name, type = "vite", public_dir = "dist", runtime = rt}
}

output = forge.render(forge.Bundle {
    project = "acme"
    control_plane = forge.ControlPlane {endpoint = "https://cp.example"}
    workloads = [
        fw.Workload {name = "api", image = "ghcr.io/acme/api:v1", ports = [fw.Port {name = "http", port = 8080, expose = True}], runtime = forge.OnHosted {}}
        fw.Workload {name = "worker", image = "ghcr.io/acme/worker:v1", runtime = forge.OnHosted {}}
    ]
    frontends = [
        _site("docs", forge.OnHosted {})
        _site("www", forge.OnHosted {protection = forge.Protection {modes = []}})
        _site("admin", forge.OnHosted {protection = forge.Protection {
            modes = ["org_members", "password"]
            password = forge.ManagedSecret {name = "ADMIN_PASSWORD"}
            exempt_paths = ["/webhooks"]
        }})
    ]
})
`
	files := map[string]string{
		"forge.yaml":         "name: acme\nmodule_path: github.com/example/acme\n",
		"deploy/kcl/kcl.mod": "[package]\nname = \"acme_deploy\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n",
	}
	for _, env := range envs {
		files["deploy/kcl/"+env+"/main.k"] = mainK
	}
	for _, env := range previews {
		files["deploy/kcl/"+env+"/"+kclrender.PreviewMarkerFile] = `{"of":"preview","expires_at":"2026-11-15T12:00:00Z","source":"pr-12"}`
	}
	for rel, body := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestRenderKCL_ProtectionPreviewDefault: a preview instance — recognised by
// the marker `forge env preview create` writes, so its main.k is a verbatim
// copy of the template's — protects every undeclared hosted URL with the
// preview default, while the template env rendering the SAME main.k keeps them
// public. A declared gate is the same in both, an explicit `modes = []` is
// public in both, and a hosted workload with no port has no URL to gate.
func TestRenderKCL_ProtectionPreviewDefault(t *testing.T) {
	if testing.Short() {
		t.Skip("renders KCL; skipped in -short")
	}
	dir := protectionProject(t, []string{"preview", "preview-pr-12"}, "preview-pr-12")
	admin := release.ShapeProtection{
		Target: "admin", Modes: []string{"org_members", "password"}, PasswordSecret: "ADMIN_PASSWORD",
		ExemptPaths: []string{"/webhooks"}, SessionHours: 168, Source: release.ProtectionSourceDeclared,
	}
	previewDefault := func(target string) release.ShapeProtection {
		return release.ShapeProtection{Target: target, Modes: []string{"bypass_token", "org_members"}, SessionHours: 168, Source: release.ProtectionSourcePreviewDefault}
	}
	cases := []struct {
		env  string
		want []release.ShapeProtection
	}{
		{"preview", []release.ShapeProtection{admin}},
		{"preview-pr-12", []release.ShapeProtection{admin, previewDefault("api"), previewDefault("docs")}},
	}
	for _, tc := range cases {
		t.Run(tc.env, func(t *testing.T) {
			entities, err := RenderKCL(context.Background(), dir, tc.env)
			if err != nil {
				t.Fatalf("RenderKCL(%s): %v", tc.env, err)
			}
			if !reflect.DeepEqual(entities.Protection, tc.want) {
				t.Fatalf("Protection =\n  %+v\nwant\n  %+v", entities.Protection, tc.want)
			}
			// The render's projection is already canonical, so the shape
			// records it unchanged and it validates.
			shape := release.Shape{Kind: release.EnvPreview, Protection: entities.Protection}
			if err := shape.Validate(); err != nil {
				t.Fatalf("shape with the rendered protection does not validate: %v", err)
			}
			if got := shape.Canonical().Protection; !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Canonical moved the rendered protection: %+v", got)
			}
		})
	}
}

// TestProtectionRenderNotice: the render names each gate and its source, and
// says what enforces it rather than claiming it is live. Silent when every
// binding is public.
func TestProtectionRenderNotice(t *testing.T) {
	e := &KCLEntities{Protection: []release.ShapeProtection{
		{Target: "admin", Modes: []string{"org_members", "password"}, Source: release.ProtectionSourceDeclared},
		{Target: "docs", Modes: []string{"bypass_token", "org_members"}, Source: release.ProtectionSourcePreviewDefault},
	}}
	got := protectionRenderNotice("preview-pr-12", e)
	for _, want := range []string{
		"env preview-pr-12",
		"admin (org_members, password; declared)",
		"docs (bypass_token, org_members; preview default)",
		`"` + release.CapabilityEnforcesProtection + `"`,
		"any other may serve these URLs to anyone, or ask visitors to sign in",
		"modes = [] keeps a URL public",
		"deploy/protection",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("notice does not say %q:\n%s", want, got)
		}
	}
	for name, e := range map[string]*KCLEntities{"nil": nil, "public": {}} {
		if got := protectionRenderNotice("prod", e); got != "" {
			t.Errorf("%s: notice = %q, want none", name, got)
		}
	}
}
