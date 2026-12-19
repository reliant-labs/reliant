package testhost

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// barePull matches a test running `docker pull` (or `docker image pull`)
// itself.
var barePull = regexp.MustCompile(`"docker",\s*(?:"image",\s*)?"pull"`)

// TestNoBareImagePullsInTests keeps every image pull in forge's tests on the
// one retrying puller. A bare `docker pull` makes one attempt, and on the
// loaded gate host one attempt loses to a concurrent pull of the same layers
// (a lost lease, a lost layer, a lost blob: control-plane#5203, #5237, #5301).
func TestNoBareImagePullsInTests(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("module root %s: %v", root, err)
	}
	var found []string
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "testdata", "vendor", ".forge", ".tools":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		// The puller's own package names the pull it wraps.
		if barePull.Match(src) && filepath.ToSlash(filepath.Dir(rel)) != "internal/testhost" {
			found = append(found, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(found)
	if len(found) > 0 {
		t.Errorf("these tests pull an image with a bare `docker pull`:\n\n  %s\n\n"+
			"Pull it with internal/testhost's retries:\n"+
			"  testhost.RequireImages(t, ref)                       // once per test process\n"+
			"  err := testhost.PullDockerImage(ctx, ref)            // now, keeping your own skip-or-fail rule\n"+
			"A bare pull makes one attempt, which a concurrent pull on a loaded host can lose.",
			strings.Join(found, "\n  "))
	}
}

func TestBarePullMatchesOnlyAPull(t *testing.T) {
	for src, want := range map[string]bool{
		`exec.Command("docker", "pull", img)`:                      true,
		`h.run("docker", "pull", ref)`:                             true,
		`exec.CommandContext(ctx, "docker", "image", "pull", ref)`: true,
		`exec.Command("docker", "image", "inspect", img)`:          false,
		`exec.Command("docker", "run", "--pull=never", img)`:       false,
		`exec.Command("helm", "pull", "oci://"+ref)`:               false,
	} {
		if got := barePull.MatchString(src); got != want {
			t.Errorf("barePull.MatchString(%q) = %v, want %v", src, got, want)
		}
	}
}
