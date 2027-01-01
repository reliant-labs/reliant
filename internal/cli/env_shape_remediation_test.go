package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/pkg/release"
)

// forge.Remediation end to end: KCL -> render contract -> the env's shape.
// Each entry is, byte for byte, the policy.json of the ConfigMap the same
// render puts on that cluster, so a reader of either reads one policy.
func TestRemediationReachesTheShapeAsTheConfigMapCarriesIt(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: renders KCL; runs in task test")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "kcl.mod"), []byte("[package]\nname = \"remediation\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.k"), []byte(`import forge

_train = forge.ClusterTarget {cluster = "train-ctx", namespace = "forge-ml"}
_infer = forge.ClusterTarget {cluster = "infer-ctx", namespace = "forge-ml"}
_idle = forge.ClusterTarget {cluster = "idle-ctx", namespace = "forge-ml"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _train
    ml_stacks = [
        forge.MLStack {cluster = _train, remediation = forge.Remediation {
            namespaces = ["train", "research"]
            queues = ["h100"]
            rules = [
                forge.RemediationRule {on = "node_lost", do = ["replace", "resume"], after = "5m", approve = True}
                forge.RemediationRule {on = "loss_spike", do = ["rewind"], skip_data = True}
            ]
            max_actions_per_hour = 2
            max_cordoned = "1"
            signal_max_age = "1h30m"
            executor = False
        }}
        forge.MLStack {cluster = _infer, remediation = forge.Remediation {executor = False}}
        forge.MLStack {cluster = _idle, remediation = forge.Remediation {mode = "off"}}
    ]
})
`), 0o644); err != nil {
		t.Fatal(err)
	}
	kclplugin.Register()
	out, err := kclrender.Run(dir, dir, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	e, err := parseKCLEntities(out)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	s := release.Shape{Kind: release.EnvSelfManaged, Remediation: shapeRemediationOf(e)}
	if err := s.Validate(); err != nil {
		t.Fatalf("the rendered policies do not validate: %v", err)
	}

	var doc struct {
		Output json.RawMessage `json:"output"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Output) == 0 {
		doc.Output = out
	}
	var rendered struct {
		Manifests []struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name   string            `json:"name"`
				Labels map[string]string `json:"labels"`
			} `json:"metadata"`
			Data map[string]string `json:"data"`
		} `json:"manifests"`
	}
	if err := json.Unmarshal(doc.Output, &rendered); err != nil {
		t.Fatal(err)
	}
	configMaps := map[string]string{}
	for _, m := range rendered.Manifests {
		if m.Kind == "ConfigMap" && m.Metadata.Name == "forge-ml-remediation" {
			configMaps[m.Metadata.Labels["forge.dev/cluster"]] = m.Data["policy.json"]
		}
	}
	if len(configMaps) != 2 {
		t.Fatalf("the render has the policy ConfigMaps of %d clusters, want 2 (mode off renders none): %v", len(configMaps), configMaps)
	}

	var clusters []string
	for _, p := range s.Canonical().Remediation {
		clusters = append(clusters, p.Cluster)
		if p.Cluster == "idle-ctx" {
			if p.Mode != "off" {
				t.Errorf("idle-ctx is recorded with mode %q, want off", p.Mode)
			}
			continue
		}
		got, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != configMaps[p.Cluster] {
			t.Errorf("%s: the shape's policy is not the ConfigMap's:\n shape     %s\n ConfigMap %s", p.Cluster, got, configMaps[p.Cluster])
		}
	}
	if len(clusters) != 3 || clusters[0] != "idle-ctx" || clusters[1] != "infer-ctx" || clusters[2] != "train-ctx" {
		t.Errorf("clusters = %v, want idle-ctx, infer-ctx, train-ctx", clusters)
	}
}

// An env that declares no remediation projects none, so its shape encodes as
// it did before the field.
func TestShapeRemediationOfNothingDeclared(t *testing.T) {
	for name, e := range map[string]*KCLEntities{"no render": nil, "undeclared": {}} {
		if got := shapeRemediationOf(e); got != nil {
			t.Errorf("%s: %+v, want nil", name, got)
		}
	}
}
