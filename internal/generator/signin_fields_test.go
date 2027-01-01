package generator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/configproto"
	"github.com/reliant-labs/forge/internal/templates"
)

func writeConfigProto(t *testing.T, dir string, noSignIn bool) (path string, full string) {
	t.Helper()
	layout := configproto.For("acme")
	data := layout.TemplateData("example.com/acme")
	data.NoSignIn = noSignIn
	body, err := templates.ProjectTemplates().Render("config.proto.tmpl", data)
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, filepath.FromSlash(layout.RootPath()))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/acme\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "forge.yaml"), []byte("name: acme\nmodule_path: example.com/acme\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path, string(body)
}

// A project born without sign-in grows exactly the config `forge project new
// --frontend` would have written, and growing twice changes nothing.
func TestScaffoldSignInConfigFields_GrowsTheBornWithoutConfig(t *testing.T) {
	dir := t.TempDir()
	path, _ := writeConfigProto(t, dir, true)
	if config.DeclaresSignInConfigFields(dir) {
		t.Fatal("precondition: a project born without sign-in declares the broker's fields")
	}
	status, err := ScaffoldSignInConfigFields(dir, "example.com/acme")
	if err != nil || status != SignInFieldsWritten {
		t.Fatalf("status %v, err %v; want written", status, err)
	}
	if !config.DeclaresSignInConfigFields(dir) {
		t.Fatal("the broker's fields are still not declared")
	}
	got, _ := os.ReadFile(path)
	_, want := writeConfigProto(t, t.TempDir(), false)
	if string(got) != want {
		t.Errorf("grown config proto differs from the one a project with users is born with")
	}
	if !strings.Contains(string(got), "bool builtin_auth_pages = 55") {
		t.Error("the mobile fields (handoff_redirects ... builtin_auth_pages) were not declared")
	}
	again, err := ScaffoldSignInConfigFields(dir, "example.com/acme")
	if err != nil || again != SignInFieldsPresent {
		t.Fatalf("second run: status %v, err %v; want present", again, err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(got) {
		t.Error("the second run rewrote the config proto")
	}
}

// A config that already uses one of the block's names or field numbers for
// something else is left alone: forge would be guessing.
func TestScaffoldSignInConfigFields_RefusesAClashRatherThanGuessing(t *testing.T) {
	dir := t.TempDir()
	path, body := writeConfigProto(t, dir, true)
	body = strings.Replace(body, "  // ── Roles and key fallback", "  string mine = 30 [(forge.v1.config) = {env_var: \"MINE\"}];\n\n  // ── Roles and key fallback", 1)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	status, err := ScaffoldSignInConfigFields(dir, "example.com/acme")
	if err != nil || status != SignInFieldsNoAnchor {
		t.Fatalf("status %v, err %v; want no-anchor", status, err)
	}
	if after, _ := os.ReadFile(path); string(after) != body {
		t.Error("a clashing config was rewritten")
	}
}
