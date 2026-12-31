package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// expressApp lays down an existing Express app with its own Dockerfile and
// no Go — the shape the `adopt` skill takes onto forge — and returns its root.
func expressApp(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for rel, body := range map[string]string{
		"package.json": `{"name":"realworld","scripts":{"start":"node dist/main.js"},"dependencies":{"express":"^4"}}`,
		"Dockerfile":   "FROM node:20-slim\nWORKDIR /app\nCOPY . .\nEXPOSE 3000\nCMD [\"node\", \"dist/main.js\"]\n",
		"src/main.ts":  "import express from 'express';\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// The service scaffold over an app with a Dockerfile and no Go module used
// to write ~40 Go files into it and break its image build. With no --kind it
// now stops before writing anything, and names the `adopt` skill (and
// --kind service for a Go scaffold).
func TestProjectNewInPlaceOverADockerfileAppPointsAtTheAdoptSkill(t *testing.T) {
	root := expressApp(t)
	err := runNew(t.Context(), "realworld", root, "", "", nil, nil, "", true, false, nil, "reliant", true, "local", "per-service", false, false, false, false, newFrontendOptions{})
	if err == nil || !strings.Contains(err.Error(), "skill load adopt") || !strings.Contains(err.Error(), "--kind service") {
		t.Fatalf("want a refusal naming the adopt skill (and --kind service for a Go server), got %v", err)
	}
	entries, rerr := os.ReadDir(root)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if len(entries) != 3 {
		t.Errorf("the refusal must come before anything is written; the app now holds %d entries", len(entries))
	}
}

// The memory of an adopted app (workloads.k, no go.mod, no module_path, no
// root frontend) is the any-language one, read off the tree, and it points
// at the skill the project was adopted by.
func TestProjectMemoryForAnAdoptedApp(t *testing.T) {
	root := expressApp(t)
	if err := os.WriteFile(filepath.Join(root, "forge.yaml"), []byte("name: realworld\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Without workloads it is an adopted project that uses nothing of forge
	// yet: never the Go guide, never an app forge deploys.
	bare, err := RenderProjectMemory(root)
	if err != nil {
		t.Fatal(err)
	}
	if b := string(bare); strings.Contains(b, "adopted app") || strings.Contains(b, "This is a Go project") || !strings.Contains(b, "adopted project") {
		t.Fatalf("a bare forge.yaml in a Node app must read as an adopted project, not the Go guide or a deployed app:\n%s", b)
	}
	if err := os.MkdirAll(filepath.Join(root, "deploy", "kcl"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "deploy", "kcl", "workloads.k"), []byte("import forge\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := RenderProjectMemory(root)
	if err != nil {
		t.Fatal(err)
	}
	memory := string(out)
	for _, want := range []string{"adopted app", "deploy/kcl/workloads.k", "skill load adopt", "env up dev", "obs check"} {
		if !strings.Contains(memory, want) {
			t.Errorf("adopted-app memory lacks %q", want)
		}
	}
	for _, banned := range []string{"This is a Go project", "## Where logic goes", "static site", "--kind container"} {
		if strings.Contains(memory, banned) {
			t.Errorf("adopted-app memory contains %q", banned)
		}
	}
}

// Bug 83c47908: an explicit Go service scaffold (--kind service, or a
// --service) in place over another app's Dockerfile kept that Dockerfile, and
// the project image — which always builds ./Dockerfile — shipped the Node app
// as the Go server. It is refused before anything is written, dry run
// included, naming --beside, --kind app and --force; --force replaces the
// Dockerfile with forge's Go one.
func TestProjectNewInPlaceServiceOverAForeignDockerfileIsRefused(t *testing.T) {
	for name, args := range map[string][]string{
		"--kind service":           {"--in-place", "--kind", "service", "--name", "realworld", "--skip-tools"},
		"--service":                {"--in-place", "--service", "order", "--name", "realworld", "--skip-tools"},
		"--kind service --dry-run": {"--in-place", "--kind", "service", "--name", "realworld", "--skip-tools", "--dry-run"},
	} {
		t.Run(name, func(t *testing.T) {
			root := expressApp(t)
			err := runProjectNew(t, root, args...)
			if err == nil {
				t.Fatal("want a refusal: the Go image would build the app's ./Dockerfile")
			}
			for _, want := range []string{"./Dockerfile", "--beside legacy", "--kind app", "--force"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("refusal does not name %q: %v", want, err)
				}
			}
			entries, rerr := os.ReadDir(root)
			if rerr != nil {
				t.Fatal(rerr)
			}
			if len(entries) != 3 {
				t.Errorf("the refusal must come before anything is written; the app now holds %d entries", len(entries))
			}
		})
	}
}

// With --force the user asked for forge's files over theirs: the Go
// scaffold's Dockerfile replaces the app's, so the image is the Go server.
func TestProjectNewInPlaceServiceForceReplacesAForeignDockerfile(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a whole service scaffold; runs in task test")
	}
	root := expressApp(t)
	if err := runProjectNew(t, root, "--in-place", "--kind", "service", "--name", "realworld", "--skip-tools", "--force", "--envs", "dev"); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(root, "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "FROM node:20-slim") || !strings.Contains(string(body), "FROM golang:") {
		t.Errorf("--force kept the app's Dockerfile:\n%s", body)
	}
}
