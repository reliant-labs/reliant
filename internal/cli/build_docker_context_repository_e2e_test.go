//go:build e2e

package cli

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/config"
)

// The image is what matters, not the matcher: build a repository-root context
// with docker and read back what the image holds.
func TestE2EBuildContextAtTheRepositoryRootKeepsSecretsOutOfTheImage(t *testing.T) {
	requireDockerDaemon(t)
	repo := filepath.Join(t.TempDir(), "repo")
	project := filepath.Join(repo, "platform")
	initGitRepo(t, repo, map[string]string{
		"platform/forge.yaml": "name: shop\n",
		"platform/Dockerfile": "FROM scratch\nCOPY . /src\n",
		"server/main.c":       "int main(void) { return 0; }\n",
		".dockerignore":       "**/.env*\n**/.forge\n**/.git\n",
	})
	writeInput(t, repo, ".env", "TOKEN=secret\n")
	writeInput(t, repo, "platform/.env.local", "TOKEN=secret\n")
	writeInput(t, repo, "platform/.forge/state/build-prod.json", "{}")
	t.Chdir(project)

	image := fmt.Sprintf("forge-e2e-context-%d", time.Now().UnixNano())
	container := image + "-read"
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", container).Run()
		_ = exec.Command("docker", "rmi", "-f", image+":t1", image+":latest").Run()
	})
	res := buildServiceDocker(context.Background(), &config.ProjectConfig{Name: "shop"}, "server", image,
		&DockerBuild{Dockerfile: "Dockerfile", Context: ".."}, buildOptions{}, "", "t1")
	if res.err != nil {
		t.Fatalf("build: %v", res.err)
	}

	if out, err := exec.Command("docker", "create", "--name", container, image+":t1", "/none").CombinedOutput(); err != nil {
		t.Fatalf("docker create: %v\n%s", err, out)
	}
	export := exec.Command("docker", "export", container)
	stdout, err := export.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	export.Stderr = os.Stderr
	if err := export.Start(); err != nil {
		t.Fatal(err)
	}
	var held []string
	for archive := tar.NewReader(stdout); ; {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(header.Name, "src/") {
			held = append(held, header.Name)
		}
	}
	if err := export.Wait(); err != nil {
		t.Fatalf("docker export: %v", err)
	}
	if !slices.Contains(held, "src/server/main.c") {
		t.Fatalf("the image does not hold the code outside the project: %v", held)
	}
	for _, path := range held {
		if strings.Contains(path, ".env") || strings.Contains(path, ".forge") || strings.Contains(path, ".git/") {
			t.Errorf("the image holds %s", path)
		}
	}
}
