package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/generator"
)

// A repo with no Dockerfile deploys from the Dockerfile forge maintains for
// its stack: --kind app declares it, the build renders it, and
// `project detect --dockerfile` prints it.

func fastapiRepo(t *testing.T) string {
	t.Helper()
	return writeAppTree(t, map[string]string{
		"pyproject.toml": "[project]\nname = \"api\"\nversion = \"0.1.0\"\ndependencies = [\"fastapi\", \"uvicorn\"]\n",
		"main.py":        "from fastapi import FastAPI\napp = FastAPI()\n",
	})
}

func TestDetectApp_NoDockerfileBuildsFromTheStackTemplate(t *testing.T) {
	root := fastapiRepo(t)
	if !hasAppToAdopt(root) {
		t.Fatal("a FastAPI app with no Dockerfile is not adoptable by --kind app")
	}
	det, err := detectApp(root, "api", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(det.spec.Workloads) != 1 {
		t.Fatalf("workloads = %+v, want one", det.spec.Workloads)
	}
	w := det.spec.Workloads[0]
	if w.Build == nil || w.Build.Stack != "fastapi" || w.Build.Dockerfile != "" || w.Port != 8000 || !w.Expose {
		t.Errorf("workload = %+v build %+v, want stack fastapi on :8000, exposed", w, w.Build)
	}
	if len(det.dockerignoreMissing) != 0 {
		t.Errorf("a stack build brings its own .dockerignore, yet the summary asks for %v", det.dockerignoreMissing)
	}
	files, err := generator.RenderAppScaffold(det.spec, "")
	if err != nil {
		t.Fatal(err)
	}
	var workloads string
	for _, f := range files {
		if f.Path == "deploy/kcl/workloads.k" {
			workloads = string(f.Content)
		}
	}
	if !strings.Contains(workloads, `forge.DockerBuild {stack = "fastapi", context = "."}`) {
		t.Errorf("workloads.k does not declare the stack build:\n%s", workloads)
	}
	if _, err := os.Stat(filepath.Join(root, "Dockerfile")); err == nil {
		t.Error("detection wrote a Dockerfile into the repository")
	}
}

func TestDetectApp_WriteDockerfile(t *testing.T) {
	root := fastapiRepo(t)
	det, err := detectApp(root, "api", false, withWriteDockerfile(true, false))
	if err != nil {
		t.Fatal(err)
	}
	if b := det.spec.Workloads[0].Build; b.Stack != "" || b.Dockerfile != "Dockerfile" {
		t.Errorf("build = %+v, want the written Dockerfile declared as the app's own", b)
	}
	body, err := os.ReadFile(filepath.Join(root, "Dockerfile"))
	if err != nil || !bytes.Contains(body, []byte("uvicorn")) {
		t.Errorf("Dockerfile = %q (%v), want forge's FastAPI template", body, err)
	}
	if _, err := os.Stat(filepath.Join(root, ".dockerignore")); err != nil {
		t.Errorf("no .dockerignore written: %v", err)
	}
}

func TestResolveStackDockerfile(t *testing.T) {
	project := t.TempDir()
	api := filepath.Join(project, "api")
	if err := os.MkdirAll(api, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"pyproject.toml": "[project]\nname = \"api\"\nversion = \"0.1.0\"\ndependencies = [\"fastapi\"]\n",
		"main.py":        "from fastapi import FastAPI\napp = FastAPI()\n",
		".dockerignore":  "local-data/\n",
	} {
		if err := os.WriteFile(filepath.Join(api, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d := &DockerBuild{Stack: "fastapi", Context: "api"}
	if err := resolveStackDockerfile(project, "api", d); err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(project, ".forge", "dockerfiles", "api.Dockerfile"); d.DockerfilePath != want || serviceDockerfile(d) != want {
		t.Errorf("DockerfilePath = %q, want %q", d.DockerfilePath, want)
	}
	ignore, err := os.ReadFile(d.DockerfilePath + ".dockerignore")
	if err != nil || !bytes.HasPrefix(ignore, []byte("local-data/\n")) || !bytes.Contains(ignore, []byte("secrets/")) {
		t.Errorf(".dockerignore = %q (%v), want the context's own first, then forge's", ignore, err)
	}
	if _, err := os.Stat(filepath.Join(api, "Dockerfile")); err == nil {
		t.Error("a stack build wrote a Dockerfile into the repository")
	}
	wrong := &DockerBuild{Stack: "django", Context: "api"}
	if err := resolveStackDockerfile(project, "api", wrong); err == nil || !strings.Contains(err.Error(), `not "django"`) {
		t.Errorf("a context that reads as FastAPI built as django: %v", err)
	}
}

func TestProjectDetect_Dockerfile(t *testing.T) {
	root := fastapiRepo(t)
	var out bytes.Buffer
	cmd := newProjectDetectCmd()
	cmd.SetOut(&out)
	cmd.SetArgs([]string{root, "--dockerfile"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "forge's fastapi Dockerfile (port 8000)") || !strings.Contains(out.String(), "EXPOSE 8000") {
		t.Errorf("--dockerfile printed:\n%s", out.String())
	}
	out.Reset()
	cmd = newProjectDetectCmd()
	cmd.SetOut(&out)
	cmd.SetArgs([]string{root, "--write-dockerfile"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "Dockerfile")); err != nil {
		t.Errorf("--write-dockerfile wrote no Dockerfile: %v\n%s", err, out.String())
	}
}
