package release

import (
	"errors"
	"strings"
	"testing"
)

const bundlePage = "---\nname: alerts/error-rate\ndescription: Over 5% of requests failed.\nkind: alert\nbinds:\n  alerts: [error-rate]\n---\n\n# Error rate\n"

const bundleIndex = `{"version":"forge.runbooks/v1","pages":[
 {"name":"alerts/error-rate","file":"runbooks/alerts/error-rate_gen.md","path":"docs/runbooks/alerts/error-rate_gen.md","generated":true},
 {"name":"runbook","file":"runbooks/runbook.md","path":"docs/runbook.md","legacy":true}]}`

const legacyBundlePage = "---\nname: runbook\ndescription: The project's runbook (docs/runbook.md, written before docs/runbooks/)\nkind: page\n---\n\n# Runbook\n"

// runbooks/ rides the layer as data, nested by the page's name, and every
// file is a snapshot asset like the dashboards.
func TestValidateManifestsLayerAcceptsRunbooks(t *testing.T) {
	layer := buildLayer(t,
		layerEntry{Name: "manifests/hub/000-ns.yaml", Body: manifestYAML("Namespace", "app")},
		dir("runbooks/"), dir("runbooks/alerts/"),
		layerEntry{Name: "runbooks/alerts/error-rate_gen.md", Body: bundlePage},
		layerEntry{Name: "runbooks/runbook.md", Body: legacyBundlePage},
		layerEntry{Name: BundleRunbooksIndexPath, Body: bundleIndex})
	sum, err := validate(t, layer)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"runbooks/alerts/error-rate_gen.md", "runbooks/index.json", "runbooks/runbook.md"}
	if strings.Join(sum.Artifacts, ",") != strings.Join(want, ",") {
		t.Errorf("artifacts = %v, want %v", sum.Artifacts, want)
	}
	assets, err := ReadSnapshotAssets(layer)
	if err != nil {
		t.Fatal(err)
	}
	if len(assets) != 3 {
		t.Fatalf("snapshot assets = %d, want the 3 runbook files", len(assets))
	}
	for _, a := range assets {
		if !snapshotAssetPath(a.Path) {
			t.Errorf("a snapshot refuses the runbook asset %s", a.Path)
		}
	}
}

// The gate does not trust the producer: each refusal names the file.
func TestValidateManifestsLayerRefusesBadRunbooks(t *testing.T) {
	for name, tc := range map[string]struct {
		entry layerEntry
		want  string
	}{
		"a page that does not parse":  {layerEntry{Name: "runbooks/notes.md", Body: "# no frontmatter\n"}, "no frontmatter"},
		"a page named for another":    {layerEntry{Name: "runbooks/alerts/other.md", Body: bundlePage}, `its file says "alerts/other"`},
		"a page claiming its review":  {layerEntry{Name: "runbooks/x.md", Body: "---\nname: x\ndescription: d\nreviewed: true\n---\n"}, "reviewed"},
		"not markdown":                {layerEntry{Name: "runbooks/x.txt", Body: "x"}, "runbooks/<name>.md"},
		"an index that is not one":    {layerEntry{Name: BundleRunbooksIndexPath, Body: `{"version":"v0","pages":[]}`}, "version"},
		"an index escaping the repo":  {layerEntry{Name: BundleRunbooksIndexPath, Body: `{"version":"forge.runbooks/v1","pages":[{"name":"x","file":"runbooks/x.md","path":"../etc/x.md"}]}`}, "disagree"},
		"an uppercase page file name": {layerEntry{Name: "runbooks/X.md", Body: "---\nname: X\ndescription: d\n---\n"}, "not a runbook page path"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := validate(t, buildLayer(t,
				layerEntry{Name: "manifests/hub/000-ns.yaml", Body: manifestYAML("Namespace", "app")}, tc.entry))
			var le *ManifestsLayerError
			if !errors.As(err, &le) {
				t.Fatalf("err = %v, want a layer error", err)
			}
			if len(le.Violations) != 1 || le.Violations[0].File != tc.entry.Name || !strings.Contains(le.Violations[0].Reason, tc.want) {
				t.Errorf("violations = %v, want one on %s saying %q", le.Violations, tc.entry.Name, tc.want)
			}
		})
	}
}

func TestBundleRunbookPath(t *testing.T) {
	if got := BundleRunbookPath("alerts/error-rate", true); got != "runbooks/alerts/error-rate_gen.md" {
		t.Errorf("generated = %s", got)
	}
	if got := BundleRunbookPath("services/orders", false); got != "runbooks/services/orders.md" {
		t.Errorf("owned = %s", got)
	}
	for _, p := range []string{"runbooks/alerts/error-rate_gen.md", "runbooks/services/orders.md"} {
		if n := runbookNameOfPath(p); n == "" || BundleRunbookPath(n, strings.HasSuffix(p, "_gen.md")) != p {
			t.Errorf("%s does not round-trip (name %q)", p, n)
		}
	}
}
