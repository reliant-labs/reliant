package envdoc

import (
	"fmt"
	"strings"
	"testing"
)

// An env document's analytics mode is a privacy ceiling: a value KCL would
// refuse must be refused here too, never read as the default, identified.
func TestAnalyticsModeIsHeldToTheSchemaChecks(t *testing.T) {
	for _, bad := range []string{
		`{mode: aggregated}`, `{mode: 1}`, `{mode: identified, properties: [error_code]}`, `{mode: "off", properties: [error_code]}`,
		`{mode: aggregate, properties: ["product.error_code"]}`, `{mode: aggregate, properties: ["has space"]}`,
		`{mode: aggregate, properties: [a, a]}`, `{mode: aggregate, properties: error_code}`,
	} {
		dir := t.TempDir()
		writeDoc(t, dir, "prod.yaml", monitoringOnly+"  analytics: "+bad+"\n")
		if _, _, err := Load(dir, "prod", Options{}); err == nil || !strings.Contains(err.Error(), "analytics") {
			t.Errorf("%s: Load err = %v, want an analytics refusal", bad, err)
		}
	}
	for _, good := range []string{`{mode: aggregate, properties: [error_code, "plan:tier"]}`, `{mode: "off"}`, `{mode: full}`, `{counts: []}`} {
		dir := t.TempDir()
		writeDoc(t, dir, "prod.yaml", monitoringOnly+"  analytics: "+good+"\n")
		if _, _, err := Load(dir, "prod", Options{}); err != nil {
			t.Errorf("%s: Load = %v", good, err)
		}
	}
}

// An "aggregate" document keeps every count's group_by and every funnel
// step's where key as well as its properties. The control plane refuses a
// ceiling keeping a key that does not start with a letter or digit, carries
// the `product.` prefix, or makes more than 200 in all, so the document is
// refused where it is declared; an "identified" one keeps every property and
// its dashboards may read any key.
func TestAnalyticsAggregateKeepsOnlyWhatThePlatformKeeps(t *testing.T) {
	counts := make([]string, 51)
	for i := range counts {
		counts[i] = fmt.Sprintf("{id: c%d, event: e, group_by: [g%d_0, g%d_1, g%d_2, g%d_3]}", i, i, i, i, i)
	}
	tooMany := "[" + strings.Join(counts, ", ") + "]"
	for name, bad := range map[string]string{
		"'_' group_by":      `{mode: aggregate, counts: [{id: c, event: e, group_by: [_variant]}]}`,
		"'.' where key":     `{mode: aggregate, funnels: [{id: f, steps: [a, b], step_filters: [{}, {where: {.source: ad}}]}]}`,
		"product. group_by": `{mode: aggregate, counts: [{id: c, event: e, group_by: [product.plan]}]}`,
		"204 kept":          `{mode: aggregate, counts: ` + tooMany + `}`,
	} {
		dir := t.TempDir()
		writeDoc(t, dir, "prod.yaml", monitoringOnly+"  analytics: "+bad+"\n")
		if _, _, err := Load(dir, "prod", Options{}); err == nil || !strings.Contains(err.Error(), "observability.analytics") {
			t.Errorf("%s: Load err = %v, want an analytics refusal", name, err)
		}
	}
	for _, good := range []string{
		`{mode: identified, counts: [{id: c, event: e, group_by: [_variant]}]}`,
		`{counts: ` + tooMany + `}`,
		`{mode: aggregate, properties: [plan], counts: [{id: c, event: e, group_by: [plan, utm.source]}], funnels: [{id: f, steps: [a, b], step_filters: [{}, {where: {variant: b}}]}]}`,
	} {
		dir := t.TempDir()
		writeDoc(t, dir, "prod.yaml", monitoringOnly+"  analytics: "+good+"\n")
		if _, _, err := Load(dir, "prod", Options{}); err != nil {
			t.Errorf("%s: Load = %v", good, err)
		}
	}
}
