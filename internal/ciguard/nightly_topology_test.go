package ciguard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	yaml "gopkg.in/yaml.v3"
)

func TestNightlyTopologyAfterConsumerCanaryRemoval(t *testing.T) {
	root := filepath.Join("..", "..")
	path := filepath.Join(root, ".github", "workflows", "nightly.yml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Needs []string `yaml:"needs"`
			Uses  string   `yaml:"uses"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	report, ok := wf.Jobs["report"]
	if !ok || len(report.Needs) == 0 {
		t.Fatal("nightly.yml must have a report job with dependencies")
	}
	for name, job := range wf.Jobs {
		if name == "consumer-canary" || strings.Contains(job.Uses, "consumer-canary") {
			t.Errorf("nightly job %q references the removed consumer canary: %q", name, job.Uses)
		}
		for _, dependency := range job.Needs {
			if dependency == "consumer-canary" {
				t.Errorf("nightly job %q still depends on the removed consumer canary", name)
			}
			if _, ok := wf.Jobs[dependency]; !ok {
				t.Errorf("nightly job %q depends on missing job %q", name, dependency)
			}
		}
		if strings.HasPrefix(job.Uses, "./") {
			if info, err := os.Stat(filepath.Join(root, job.Uses)); err != nil {
				t.Errorf("nightly job %q references missing local reusable workflow %q: %v", name, job.Uses, err)
			} else if info.IsDir() {
				t.Errorf("nightly job %q references a directory instead of a reusable workflow: %q", name, job.Uses)
			}
		}
	}
}
