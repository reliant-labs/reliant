package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/internal/cluster"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// Bundle.helm_chart_order reaches the apply when it is "per_cluster". Unset
// and "declared" render the same bytes, without the key, so an env that never
// set it renders and is recorded as before.
func TestHelmChartOrder(t *testing.T) {
	testkit.Slow(t, "evaluates KCL four times")
	resetDevStackGlobals(t)
	render := func(line string) (*KCLEntities, []byte, error) {
		t.Helper()
		dir := t.TempDir()
		writeKCLFiles(t, dir, map[string]string{
			"forge.yaml":         "name: acme\n",
			"deploy/kcl/kcl.mod": "[package]\nname = \"acme\"\n",
			"deploy/kcl/prod/main.k": `import forge
import forge.workloads as fw

_hub = forge.ClusterTarget {cluster = "ctx-hub", namespace = "app"}
_daemon = forge.ClusterTarget {cluster = "ctx-daemon", namespace = "app"}
_chart = lambda name: str, target: forge.ClusterTarget -> forge.HelmChart {
    forge.HelmChart {name = name, repo = "https://charts.example.com", chart = name, version = "1.0.0", namespace = name, cluster = target}
}
output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _hub
    workloads = [fw.Workload {name = "api", image = "example.com/api:v1", runtime = forge.OnCluster {target = _hub}}]
    helm_charts = [_chart("a", _hub), _chart("b", _daemon)]
    ` + line + `
})
`,
		})
		out, err := evalProd(context.Background(), dir)
		if err != nil {
			return nil, nil, err
		}
		e, err := parseKCLEntities([]byte(out))
		return e, bytes.ReplaceAll([]byte(out), []byte(filepath.ToSlash(dir)), []byte("PROJECT")), err
	}
	unset, plain, err := render("")
	if err != nil {
		t.Fatal(err)
	}
	if _, declared, err := render(`helm_chart_order = "declared"`); err != nil || !bytes.Equal(declared, plain) {
		t.Errorf(`"declared" renders something else than an env that does not set it (%v)`, err)
	}
	if bytes.Contains(plain, []byte("helm_chart_order")) {
		t.Error("an env that does not set it renders the key")
	}
	perCluster, changed, err := render(`helm_chart_order = "per_cluster"`)
	if err != nil {
		t.Fatal(err)
	}
	var got, want map[string]map[string]any
	if err := json.Unmarshal(changed, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(plain, &want); err != nil {
		t.Fatal(err)
	}
	if got["output"]["helm_chart_order"] != cluster.ChartOrderPerCluster || len(got["output"]) != len(want["output"])+1 {
		t.Errorf("helm_chart_order = %v, %d keys; want per_cluster as the one new key of %d", got["output"]["helm_chart_order"], len(got["output"]), len(want["output"]))
	}
	if _, _, err := render(`helm_chart_order = "parallel"`); err == nil {
		t.Error("an unknown order renders")
	}
	for want, e := range map[string]*KCLEntities{"": unset, cluster.ChartOrderPerCluster: perCluster} {
		groups, err := buildDeployGroups("prod", e, "app")
		if err != nil {
			t.Fatal(err)
		}
		// A targeted deploy dispatches a part of the env, in the env's order.
		build := applyOptsBuilderFromContext(applyOptsContext{Env: "prod", FallbackNamespace: "app",
			Groups: groups, Entities: &KCLEntities{}, Topology: groups, TopologyEntities: e})
		opts := build(deploytarget.ServiceGroup{Cluster: "ctx-hub", Namespace: "app"})
		if opts.HelmChartOrder != want {
			t.Errorf("the apply gets the order %q, want %q", opts.HelmChartOrder, want)
		}
	}
}
