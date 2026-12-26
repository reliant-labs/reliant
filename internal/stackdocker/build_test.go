package stackdocker

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/testdocker"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// servePath is the path a fixture is probed on; a fixture is a tiny app
// that answers 200 there.
const servePath = "/"

// buildParallelism caps concurrent docker builds: each pulls a base image and
// installs dependencies, and the host has one daemon.
const buildParallelism = 3

// TestTemplatesBuildAndServe is the proof behind stackdetect's hosted
// templates: every fixture under testdata/<id>/ is a small real app; forge's
// Dockerfile for it must `docker build`, and the container must answer HTTP
// 200 on the port the image declares. A template is listed in
// stackdetect/hosted_templates.go only when its fixture passes here.
func TestTemplatesBuildAndServe(t *testing.T) {
	testkit.Slow(t, "docker build of every proven template fixture, then runs each container",
		testkit.Inputs("internal/stackdocker/**", "internal/stackdetect/*.go"))
	if out, err := exec.Command("docker", "info", "--format", "{{.ServerVersion}}").CombinedOutput(); err != nil {
		t.Skipf("docker is not available: %v: %s", err, strings.TrimSpace(string(out)))
	}
	fixtures, err := filepath.Glob(filepath.Join("testdata", "*"))
	if err != nil || len(fixtures) == 0 {
		t.Fatalf("no fixtures under testdata/: %v", err)
	}
	only := os.Getenv("STACKDOCKER_ONLY")
	sem := make(chan struct{}, buildParallelism)
	for _, fixture := range fixtures {
		id := filepath.Base(fixture)
		if st, err := os.Stat(fixture); err != nil || !st.IsDir() {
			continue
		}
		if only != "" && !strings.Contains(","+only+",", ","+id+",") {
			continue
		}
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			sem <- struct{}{}
			defer func() { <-sem }()
			buildAndServe(t, id, fixture)
		})
	}
}

func buildAndServe(t *testing.T, id, fixture string) {
	t.Helper()
	abs, err := filepath.Abs(fixture)
	if err != nil {
		t.Fatal(err)
	}
	units := templateUnits(t, abs)
	if len(units) != 1 || units[0].Build.Template != id {
		t.Fatalf("fixture %s must detect as exactly one %q template unit, got %+v", fixture, id, units)
	}
	r, err := Render(abs, units[0])
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	checkSound(t, r)

	work := t.TempDir()
	dockerfile := filepath.Join(work, "Dockerfile")
	if err := os.WriteFile(dockerfile, r.Dockerfile, 0o644); err != nil {
		t.Fatal(err)
	}
	// BuildKit reads <Dockerfile>.dockerignore beside the Dockerfile.
	if err := os.WriteFile(dockerfile+".dockerignore", r.Dockerignore, 0o644); err != nil {
		t.Fatal(err)
	}

	suffix := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano()%1_000_000)
	tag := "forge-stackdocker-test/" + id + ":" + suffix
	name := "forge-stackdocker-test-" + id + "-" + suffix
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", name).Run()
		_ = exec.Command("docker", "rmi", "-f", tag).Run()
	})

	start := time.Now()
	build := exec.Command("docker", "build", "--progress=plain", "-f", dockerfile, "-t", tag, abs)
	build.Env = append(os.Environ(), "DOCKER_BUILDKIT=1")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("docker build failed after %s: %v\n--- Dockerfile ---\n%s\n--- build output (tail) ---\n%s", time.Since(start).Round(time.Second), err, r.Dockerfile, tail(string(out), 60))
	}
	t.Logf("%s: docker build ok in %s", id, time.Since(start).Round(time.Second))

	if user, err := exec.Command("docker", "inspect", "--format", "{{.Config.User}}", tag).Output(); err != nil || strings.TrimSpace(string(user)) == "" || strings.TrimSpace(string(user)) == "root" {
		t.Errorf("image user = %q (%v): the image must run as a non-root user", strings.TrimSpace(string(user)), err)
	}

	port := fmt.Sprint(r.Port)
	args := []string{"run", "-d", "--name", name, "-p", "127.0.0.1::" + port}
	args = append(args, testdocker.Labels("stackdocker")...)
	args = append(args, tag)
	if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
		t.Fatalf("docker run: %v: %s", err, out)
	}
	hostPort := ""
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) && hostPort == "" {
		out, _ := exec.Command("docker", "port", name, port+"/tcp").Output()
		if _, p, ok := strings.Cut(strings.Split(strings.TrimSpace(string(out)), "\n")[0], ":"); ok {
			hostPort = p
		}
		time.Sleep(200 * time.Millisecond)
	}
	if hostPort == "" {
		t.Fatalf("container did not publish port %s\n%s", port, containerLogs(name))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	url := "http://127.0.0.1:" + hostPort + servePath
	var last string
	for ctx.Err() == nil {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				t.Logf("%s: GET %s = 200 after %s total", id, url, time.Since(start).Round(time.Second))
				return
			}
			last = resp.Status
		} else {
			last = err.Error()
		}
		if running, _ := exec.Command("docker", "inspect", "--format", "{{.State.Running}}", name).Output(); strings.TrimSpace(string(running)) != "true" {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("GET %s never answered 200 (last: %s)\n--- container logs ---\n%s", url, last, containerLogs(name))
}

func containerLogs(name string) string {
	out, _ := exec.Command("docker", "logs", "--tail", "40", name).CombinedOutput()
	return string(out)
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
