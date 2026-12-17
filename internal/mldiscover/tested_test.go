package mldiscover

import (
	"fmt"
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

// metricsLines is how a skill and its KCL fixture write a tested chart's
// forge.Telemetry selector and scrape.
func metricsLines(m TestedMetrics) []string {
	out := []string{fmt.Sprintf("forge.MetricsScrape {port = %d, allow = %q}", m.Port, m.Allow)}
	for k, v := range m.Selector {
		out = append(out, fmt.Sprintf("%q = %q", k, v))
	}
	return out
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
			if m := c.Metrics; m != nil {
				for _, want := range metricsLines(*m) {
					if !strings.Contains(src, want) {
						t.Errorf("%s does not scrape the tested %s metrics: want %s", path, c.Kind, want)
					}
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

// No resource is in two add-ons' inventories, so the union of any add-ons'
// objects declares each resource once, as the inventory requires; and an
// add-on brings only add-ons that have a row.
func TestTestedInventoryDeclaresEachResourceOnce(t *testing.T) {
	seen := map[string]string{}
	for _, a := range TestedInventory {
		for _, o := range a.Objects {
			if other, ok := seen[o.Resource]; ok {
				t.Errorf("%s and %s both declare %s", other, a.Kind, o.Resource)
			}
			seen[o.Resource] = a.Kind
			if o.Mode != "watch" && o.Mode != "pull" {
				t.Errorf("%s %s: mode %q", a.Kind, o.Resource, o.Mode)
			}
		}
		for _, b := range a.Brings {
			if _, ok := TestedInventoryFor(b); !ok {
				t.Errorf("%s brings %s, which has no inventory row", a.Kind, b)
			}
		}
	}
	var got []string
	for _, o := range InventoryObjectsFor(KindKubeflowTrainer) {
		got = append(got, o.Resource)
	}
	if strings.Join(got, ",") != "jobsets,jobs,pods,trainjobs" {
		t.Errorf("Kubeflow Trainer's objects = %v, want JobSet's then its own", got)
	}
}
