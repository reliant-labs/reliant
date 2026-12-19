package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// legacyExpressRepo is a repo whose legacy Express app lives in legacy/,
// where a new Go project will grow beside it.
func legacyExpressRepo(t *testing.T) string {
	t.Helper()
	return writeAppTree(t, map[string]string{
		"legacy/package.json":  `{"name":"todo-api","scripts":{"dev":"node --watch src/server.js","start":"node src/server.js"},"dependencies":{"express":"^4.19.0","pg":"^8.11.0"}}`,
		"legacy/src/server.js": "const express = require('express');\nexpress().listen(process.env.PORT || 3000);\n",
		"legacy/Dockerfile":    "FROM node:20-slim\nWORKDIR /app\nCOPY . .\nEXPOSE 3000\nCMD [\"node\", \"src/server.js\"]\n",
		"README.md":            "# shop\n",
	})
}

// --beside reads the legacy app as --kind app does, then names its workloads
// so they never meet the Go project's (api, migrate) and roots their paths
// at the project; the root and anything outside the project are refused.
func TestDetectBeside(t *testing.T) {
	root := legacyExpressRepo(t)
	b, err := detectBeside(root, "legacy", "shop")
	if err != nil {
		t.Fatal(err)
	}
	if len(b.det.spec.Workloads) != 1 {
		t.Fatalf("workloads = %+v, want the legacy app's one", b.det.spec.Workloads)
	}
	w := b.det.spec.Workloads[0]
	if w.Name != "legacy" || w.Image != "legacy" || w.Build == nil || w.Build.Dockerfile != "legacy/Dockerfile" || w.Build.Context != "legacy" || w.DevDir != "legacy" || w.Port != 3000 {
		t.Errorf("legacy workload = %+v (build %+v), want legacy built from legacy/Dockerfile in context legacy, dev in legacy/, port 3000", w, w.Build)
	}
	if !w.UsesDatabase {
		t.Error("the pg dependency did not mark the legacy app as using the database")
	}

	// A legacy app in a directory named like a Go workload is renamed.
	api := writeAppTree(t, map[string]string{"api/Dockerfile": "FROM scratch\nEXPOSE 80\n"})
	if b, err := detectBeside(api, "api", "shop"); err != nil || b.det.spec.Workloads[0].Name != "legacy" {
		t.Errorf("--beside api = %+v, %v; want the workload renamed legacy (api is the Go project's)", b, err)
	}

	for _, tc := range []struct{ beside, want string }{
		{".", "project root"},
		{"..", "outside the project"},
		{"missing", "not a directory"},
	} {
		if _, err := detectBeside(root, tc.beside, "shop"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("--beside %s: %v, want a refusal naming %q", tc.beside, err, tc.want)
		}
	}
	noApp := writeAppTree(t, map[string]string{"legacy/README.md": "# no Dockerfile\n"})
	if _, err := detectBeside(noApp, "legacy", "shop"); err == nil || !strings.Contains(err.Error(), "no Dockerfile") {
		t.Errorf("--beside a directory with no Dockerfile: %v, want a refusal", err)
	}
}

// --beside with another kind, or over a root whose Dockerfile the Go image
// would build, is refused before anything is written.
func TestNewBeside_Refusals(t *testing.T) {
	root := legacyExpressRepo(t)
	before := treeFiles(t, root)
	for _, kind := range []string{"cli", "app", "observe"} {
		if err := runProjectNew(t, root, "--in-place", "--kind", kind, "--name", "shop", "--beside", "legacy"); err == nil || !strings.Contains(err.Error(), "--beside") {
			t.Errorf("--kind %s --beside: %v, want a refusal", kind, err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "Dockerfile"), []byte("FROM scratch\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runProjectNew(t, root, "--in-place", "--name", "shop", "--beside", "legacy", "--skip-tools"); err == nil || !strings.Contains(err.Error(), "./Dockerfile") {
		t.Errorf("--beside over a root Dockerfile: %v, want a refusal naming ./Dockerfile", err)
	}
	if err := os.Remove(filepath.Join(root, "Dockerfile")); err != nil {
		t.Fatal(err)
	}
	if after := treeFiles(t, root); len(after) != len(before) {
		t.Errorf("a refusal wrote files: %v", after)
	}
}

// The strangler path, end to end: a Go service project scaffolded beside a
// legacy app declares the app in its own deploy/kcl, and every env renders
// with it — dev on the host in legacy/, staging and prod on hosting from
// legacy/Dockerfile, sharing the env's managed database.
func TestNewServiceBesideLegacyApp_Renders(t *testing.T) {
	testkit.Slow(t, "scaffolds a service project (execs git and go) and renders three envs")
	isolateGit(t)
	root := legacyExpressRepo(t)
	if err := runProjectNew(t, root, "--in-place", "--name", "shop", "--mod", "github.com/example/shop",
		"--skip-tools", "--link-forge", "--service", "orders", "--beside", "legacy"); err != nil {
		t.Fatal(err)
	}
	wk, _ := os.ReadFile(filepath.Join(root, "deploy", "kcl", "workloads.k"))
	if !strings.Contains(string(wk), `build = forge.DockerBuild {dockerfile = "legacy/Dockerfile", context = "legacy"}`) ||
		!strings.Contains(string(wk), "ALL: [fw.Workload] = [migrate, legacy]") {
		t.Errorf("workloads.k does not declare the legacy app (and list it in ALL):\n%s", wk)
	}
	dev, err := RenderKCL(t.Context(), root, "dev")
	if err != nil {
		t.Fatalf("render dev: %v", err)
	}
	if w := dev.FindWorkload("legacy"); w == nil || !w.OnRuntime(RuntimeHost) || strings.Join(w.Spec.Command, " ") != "npm run dev" || w.HostEnv()["PORT"] == "" || w.HostEnv()["DATABASE_URL"] == "" {
		t.Errorf("dev legacy = %+v, want npm run dev on the host with PORT and the dev DATABASE_URL", w)
	}
	if dev.FindWorkload("api") == nil {
		t.Error("dev lost the Go API")
	}
	for _, env := range []string{"staging", "prod"} {
		e, err := RenderKCL(t.Context(), root, env)
		if err != nil {
			t.Fatalf("render %s: %v", env, err)
		}
		w := e.FindWorkload("legacy")
		if w == nil || !w.OnRuntime(RuntimeHosted) || w.Build.Type != "docker" || w.Build.Docker == nil || w.Build.Docker.Dockerfile != "legacy/Dockerfile" {
			t.Fatalf("%s legacy = %+v, want the hosted DockerBuild of legacy/Dockerfile", env, w)
		}
		var dbRef bool
		for _, v := range w.Spec.Env {
			dbRef = dbRef || (v.Name == "DATABASE_URL" && v.DatabaseRef != nil)
		}
		if !dbRef {
			t.Errorf("%s legacy env %+v, want DATABASE_URL from the env's managed database", env, w.Spec.Env)
		}
		if e.FindWorkload("api") == nil {
			t.Errorf("%s lost the Go API", env)
		}
	}
}
