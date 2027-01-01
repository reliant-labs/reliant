package cluster

import (
	"context"
	"strings"
	"testing"
)

const (
	gizmoCRD = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: gizmos.example.com
spec:
  group: example.com
  scope: Namespaced
  names: {kind: Gizmo}`

	sprocketCRD = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: sprockets.example.com
spec:
  group: example.com
  scope: Namespaced
  names: {kind: Sprocket}`
)

// A chart that ships one CRD as a template and another in crds/: helm's
// --include-crds render returns both, the main render the templated one. Each
// must reach the deploy once, and the templated one with forge's labels.
func TestRenderSelectedCharts_EachCRDOnce(t *testing.T) {
	fakeHelmByChart(t,
		map[string]string{"gizmo": gizmoCRD + "\n---\napiVersion: v1\nkind: ServiceAccount\nmetadata:\n  name: gizmo"},
		map[string]string{"gizmo": sprocketCRD + "\n---\n" + gizmoCRD})

	spec := HelmChartSpec{Name: "gizmo", OCI: "oci://example/gizmo", Version: "1", Namespace: "gizmo-system", Owner: "test.dev",
		Manifests: "apiVersion: example.com/v1\nkind: Gizmo\nmetadata:\n  name: riding"}
	charts, err := renderSelectedCharts(context.Background(), []HelmChartSpec{spec})
	if err != nil {
		t.Fatalf("renderSelectedCharts: %v", err)
	}

	seen := map[string]int{}
	for _, stream := range chartStreams(charts) {
		for _, doc := range splitDocs(stream) {
			m, ok := parseDoc(doc)
			if !ok || m.Kind != "CustomResourceDefinition" {
				continue
			}
			seen[m.Metadata.Name]++
			if m.Metadata.Name == "gizmos.example.com" && len(m.Metadata.Labels) == 0 {
				t.Errorf("the copy of %s that stays carries none of forge's labels:\n%s", m.Metadata.Name, doc)
			}
		}
	}
	for _, name := range []string{"gizmos.example.com", "sprockets.example.com"} {
		if seen[name] != 1 {
			t.Errorf("%s rendered %d times, want once", name, seen[name])
		}
	}

	// Its CRD is now only in the chart's own manifests, and still decides
	// that this riding object is namespaced.
	if got := docNamespaces(t, charts[0].extra)["Gizmo/riding"]; got != "gizmo-system" {
		t.Errorf("riding Gizmo namespace = %q, want gizmo-system", got)
	}
}

func TestDropCRDsIn(t *testing.T) {
	both := gizmoCRD + docDelimiter + sprocketCRD
	for name, tc := range map[string]struct{ manifests, want string }{
		"no CRD in the manifests": {"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: gizmos.example.com", both},
		"one of them":             {gizmoCRD, sprocketCRD},
		"both":                    {both, ""},
	} {
		if got := dropCRDsIn(both, tc.manifests); strings.TrimSpace(got) != tc.want {
			t.Errorf("%s: got\n%s\nwant\n%s", name, got, tc.want)
		}
	}
}
