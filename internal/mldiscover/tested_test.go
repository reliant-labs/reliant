package mldiscover

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// pinLine is how a skill's template and its KCL fixture write a tested
// chart's forge.HelmChart identity.
func pinLine(c TestedChart) string {
	src := `oci = "` + c.OCI + `"`
	if c.Repo != "" {
		src = `repo = "` + c.Repo + `", chart = "` + c.Chart + `"`
	}
	return `name = "` + c.Name + `", ` + src + `, version = "` + c.Version + `", namespace = "` + c.Namespace + `"`
}

// The deploy/training and deploy/ray skills' templates, and the KCL tests
// that render them (kcl/tests/positive_ml_training_template.k,
// positive_ml_ray_template.k), pin exactly the tested charts they use: a
// version or values bump here moves them, or this fails.
func TestSkillsPinTheTestedCharts(t *testing.T) {
	skill := func(name string) string {
		return filepath.Join("..", "templates", "project", "skills", "forge", "deploy", name, "SKILL.md")
	}
	fixture := func(name string) string { return filepath.Join("..", "..", "kcl", "tests", name) }
	training := []string{KindKueue, KindKubeflowTrainer}
	ray := []string{KindKueue, KindKubeRay}
	for path, kinds := range map[string][]string{
		skill("training"): training, fixture("positive_ml_training_template.k"): training,
		skill("ray"): ray, fixture("positive_ml_ray_template.k"): ray,
	} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		for _, kind := range kinds {
			c, ok := TestedChartFor(kind)
			if !ok {
				t.Fatalf("no tested %s chart", kind)
			}
			if want := pinLine(c); !strings.Contains(src, want) {
				t.Errorf("%s does not pin the tested %s chart: want %s", path, c.Kind, want)
			}
			for _, line := range strings.Split(c.Values, "\n") {
				if line = strings.TrimSpace(line); line != "" && !strings.Contains(src, strings.TrimSuffix(strings.TrimPrefix(line, "values = "), "}}}")) {
					t.Errorf("%s does not carry the tested %s values line %q", path, c.Kind, line)
				}
			}
		}
	}
	for _, c := range TestedCharts {
		if (c.OCI == "") == (c.Repo == "") || (c.Repo != "") != (c.Chart != "") {
			t.Errorf("tested %s chart: set exactly one of OCI and Repo (with Chart): %+v", c.Kind, c)
		}
	}
	if _, ok := TestedChartFor(KindKueue); !ok {
		t.Error("no tested Kueue chart")
	}
	if _, ok := TestedChartFor("nope"); ok {
		t.Error("an unknown kind has a tested chart")
	}
}
