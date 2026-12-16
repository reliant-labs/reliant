package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
)

// cf9b8fd0: `forge domain show/bind --env prod` rendered the whole env just to
// find its control plane, so an unrelated frontend's KCL compile error stopped
// a read-only show and a rollback bind. A domain command now falls back to the
// control plane the env last rendered to, and says so.
func TestDomainControlPlane_FallsBackToTheRecordedEndpointWhenTheEnvDoesNotRender(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "forge.yaml"), []byte("name: shop\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	// A render that works records the endpoint.
	t.Setenv("FORGE_KCL_RENDER_FIXTURE", writeKCLFixture(t, envFixture("https://cp.example.com", "")))
	var warn bytes.Buffer
	decl, err := domainControlPlane(context.Background(), "prod", &warn)
	if err != nil {
		t.Fatalf("rendering env: %v", err)
	}
	if decl == nil || decl.Endpoint != "https://cp.example.com" || decl.TokenEnv != "FORGE_TEST_CP_TOKEN" {
		t.Fatalf("declaration = %+v, want the rendered endpoint and token env", decl)
	}
	if warn.Len() != 0 {
		t.Errorf("a rendering env warned: %q", warn.String())
	}

	// The env stops rendering: the recorded endpoint is used, with a warning
	// naming it and the render failure.
	t.Setenv("FORGE_KCL_RENDER_FIXTURE", filepath.Join(dir, "does-not-exist.json"))
	decl, err = domainControlPlane(context.Background(), "prod", &warn)
	if err != nil {
		t.Fatalf("a broken env with a recorded control plane failed: %v", err)
	}
	if decl == nil || decl.Endpoint != "https://cp.example.com" || decl.TokenEnv != "FORGE_TEST_CP_TOKEN" {
		t.Fatalf("fallback declaration = %+v, want the recorded one", decl)
	}
	for _, want := range []string{`env "prod" does not render`, "https://cp.example.com", "render KCL for env"} {
		if !strings.Contains(warn.String(), want) {
			t.Errorf("warning %q does not mention %q", warn.String(), want)
		}
	}

	// Another env never recorded one: the render error stands.
	warn.Reset()
	if _, err := domainControlPlane(context.Background(), "staging", &warn); err == nil {
		t.Fatal("an env with no recorded control plane accepted a failed render")
	}
	if warn.Len() != 0 {
		t.Errorf("a failed lookup with no fallback warned: %q", warn.String())
	}
}

// The obs-target stamp carries the same two fields, so an env only `forge obs`
// commands have rendered still has a fallback; the newer record wins.
func TestRecordedControlPlane_ReadsTheObsTargetStampToo(t *testing.T) {
	dir := t.TempDir()
	stamp := filepath.Join(dir, ".forge", "state", "obs-target-prod.json")
	if err := os.MkdirAll(filepath.Dir(stamp), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stamp, []byte(`{"version":1,"at":"2020-01-01T00:00:00Z","fingerprint":"stale","env":"prod","control_plane":"https://obs.example.com","token_env":"OBS_TOKEN"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	decl, _, ok := recordedControlPlane(dir, "prod")
	if !ok || decl.Endpoint != "https://obs.example.com" || decl.TokenEnv != "OBS_TOKEN" {
		t.Fatalf("recorded = %+v, %v; want the obs-target stamp's control plane", decl, ok)
	}

	recordControlPlane(dir, "prod", &cloud.Declaration{Endpoint: "https://cp.example.com"})
	if decl, _, ok = recordedControlPlane(dir, "prod"); !ok || decl.Endpoint != "https://cp.example.com" {
		t.Fatalf("recorded = %+v, %v; want the newer record", decl, ok)
	}

	if _, _, ok := recordedControlPlane(dir, "../prod"); ok {
		t.Error("an env name that is a path was read")
	}
}
