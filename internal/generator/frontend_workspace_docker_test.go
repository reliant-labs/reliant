package generator

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/buildtarget"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/templates"
)

// This is a scaffold/packaging contract, not a Docker runtime test.
func TestWorkspaceDockerScaffoldContract(t *testing.T) {
	for _, output := range []string{"static", "standalone", "server"} {
		t.Run(output, func(t *testing.T) {
			root := t.TempDir()
			if err := WriteFrontendWorkspaceFiles(root, "demo", true); err != nil {
				t.Fatal(err)
			}
			if err := generateFrontendFiles(root, "example.com/demo", "demo", "web", 8080, "nextjs", FrontendGenOptions{Workspaces: true, Output: output}, ""); err != nil {
				t.Fatal(err)
			}
			// A real lock is produced by pnpm install, not the scaffolder.
			if err := os.WriteFile(filepath.Join(root, "pnpm-lock.yaml"), []byte("lockfileVersion: '9.0'\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			docker := mustRead(t, filepath.Join(root, "frontends/web/Dockerfile"))
			ignore := mustRead(t, filepath.Join(root, "frontends/web/Dockerfile.dockerignore"))
			for _, excluded := range []string{".reliant", ".forge", "secrets", "**/.env", "**/node_modules", "**/.next-prod", "**/public/config.js"} {
				if !strings.Contains(ignore, excluded) {
					t.Errorf("workspace ignore missing %q", excluded)
				}
			}
			for _, want := range []string{"# forge:frontend-workspace-root-context", "WORKDIR /src\nCOPY . .", "WORKDIR /src/frontends/web", "pnpm install --frozen-lockfile"} {
				if !strings.Contains(docker, want) {
					t.Errorf("Dockerfile missing %q", want)
				}
			}
			for _, path := range []string{"pnpm-workspace.yaml", "pnpm-lock.yaml", "packages/api/package.json", "packages/hooks/package.json", "packages/ui-web/package.json"} {
				if _, err := os.Stat(filepath.Join(root, path)); err != nil {
					t.Errorf("workspace input %s: %v", path, err)
				}
			}
			if strings.Contains(docker, "COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./") {
				t.Error("workspace Dockerfile still copies frontend-local lock")
			}
			switch output {
			case "static":
				if !strings.Contains(docker, "/src/frontends/web/out /usr/share/nginx/html") {
					t.Error("static output missing")
				}
			case "standalone":
				for _, want := range []string{"./frontends/web/.next-prod/static", "./frontends/web/public", `CMD ["node", "frontends/web/server.js"]`} {
					if !strings.Contains(docker, want) {
						t.Errorf("standalone missing %q", want)
					}
				}
			case "server":
				for _, want := range []string{"/src/node_modules /src/node_modules", "/src/packages /src/packages", "/src/frontends/web/node_modules /src/frontends/web/node_modules"} {
					if !strings.Contains(docker, want) {
						t.Errorf("server loses workspace symlink targets: %s", want)
					}
				}
				if strings.Contains(docker, " /src /src") {
					t.Error("server copies entire repository")
				}
			}
			cfg := &config.ProjectConfig{Name: "demo"}
			ci := CIWorkflowDataFor(root, cfg, CIInputs{Frontends: []templates.FrontendCIConfig{{Name: "web", Path: "frontends/web"}}})
			if len(ci.Frontends) != 1 || !ci.Frontends[0].RootDockerContext {
				t.Error("CI did not select root context")
			}
			ci.HasDocker = true
			ci.HasFrontends = true
			workflow, err := templates.CITemplates("github").Render("ci.yml.tmpl", ci)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(workflow), "context: .\n          file: frontends/web/Dockerfile") {
				t.Error("CI does not use root context for workspace Dockerfile")
			}
		})
	}
}

// Exercise Docker's actual context walker and ignore-file precedence, not
// just the presence of exclusion strings in the generated template.
func TestWorkspaceDockerIgnoreContext(t *testing.T) {
	root := t.TempDir()
	if err := generateFrontendFiles(root, "example.com/demo", "demo", "web", 8080, "nextjs", FrontendGenOptions{Workspaces: true}, ""); err != nil {
		t.Fatal(err)
	}
	rootIgnore, err := templates.ProjectTemplates().Get(".dockerignore")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		".dockerignore":                         string(rootIgnore),
		"frontends/web/.next-prod/cache":        "excluded",
		"frontends/web/public/config.js":        "excluded",
		"frontends/web/node_modules/dependency": "excluded",
		"secrets/prod.yaml":                     "excluded",
		"frontends/web/.env.production":         "excluded",
		"packages/api/src/index.ts":             "included",
	}
	for path, content := range files {
		p := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	dockerfile := filepath.Join(root, "frontends/web/Dockerfile")
	sent, err := buildtarget.ReadSentContext(context.Background(), root, dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	if sent.IgnoreFile != dockerfile+".dockerignore" {
		t.Fatalf("ignore file = %q", sent.IgnoreFile)
	}
	present := make(map[string]bool, len(sent.Files))
	for _, f := range sent.Files {
		present[f] = true
	}
	for name, content := range files {
		if name == ".dockerignore" {
			continue
		}
		if present[name] != (content == "included") {
			t.Errorf("%s sent = %v, want %s", name, present[name], content)
		}
	}
	// A direct backend build still reads the root ignore file, not the
	// frontend-specific one, and thus keeps its pre-existing semantics.
	backend := filepath.Join(root, "Dockerfile")
	if err := os.WriteFile(backend, []byte("FROM scratch\n"), 0644); err != nil {
		t.Fatal(err)
	}
	direct, err := buildtarget.ReadSentContext(context.Background(), root, backend)
	if err != nil {
		t.Fatal(err)
	}
	if direct.IgnoreFile != filepath.Join(root, ".dockerignore") {
		t.Errorf("backend ignore = %q", direct.IgnoreFile)
	}
}

func TestWorkspaceDockerAdoptedContextUnchanged(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "frontends/web")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM node:22\nCOPY . .\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg := &config.ProjectConfig{Name: "demo"}
	ci := CIWorkflowDataFor(root, cfg, CIInputs{Frontends: []templates.FrontendCIConfig{{Name: "web", Path: "frontends/web"}}})
	if len(ci.Frontends) != 1 || ci.Frontends[0].RootDockerContext {
		t.Fatal("adopted Dockerfile context changed")
	}
}
