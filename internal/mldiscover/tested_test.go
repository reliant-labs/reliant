package mldiscover

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The deploy/training skill's template and the KCL test that renders it
// (kcl/tests/positive_ml_training_template.k) pin exactly the tested
// charts: a version bump here moves both, or this fails.
func TestTrainingSkillPinsTheTestedCharts(t *testing.T) {
	for _, path := range []string{
		filepath.Join("..", "templates", "project", "skills", "forge", "deploy", "training", "SKILL.md"),
		filepath.Join("..", "..", "kcl", "tests", "positive_ml_training_template.k"),
	} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		for _, c := range TestedCharts {
			want := `name = "` + c.Name + `", oci = "` + c.OCI + `", version = "` + c.Version + `", namespace = "` + c.Namespace + `"`
			if !strings.Contains(src, want) {
				t.Errorf("%s does not pin the tested %s chart: want %s", path, c.Kind, want)
			}
			for _, line := range strings.Split(c.Values, "\n") {
				if line = strings.TrimSpace(line); line != "" && !strings.Contains(src, strings.TrimSuffix(strings.TrimPrefix(line, "values = "), "}}}")) {
					t.Errorf("%s does not carry the tested %s values line %q", path, c.Kind, line)
				}
			}
		}
	}
	if _, ok := TestedChartFor(KindKueue); !ok {
		t.Error("no tested Kueue chart")
	}
	if _, ok := TestedChartFor("nope"); ok {
		t.Error("an unknown kind has a tested chart")
	}
}
