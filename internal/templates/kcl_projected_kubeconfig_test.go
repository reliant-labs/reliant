package templates

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"k8s.io/client-go/tools/clientcmd"
)

// The kubeconfig a projected KubeconfigSecret renders, loaded the way a pod
// loads it: from the directory the volume mounts, beside the token and CA
// files it names by relative path.
func TestKCLModule_ProjectedKubeconfigLoadsFromItsMount(t *testing.T) {
	if testing.Short() {
		t.Skip("renders KCL; runs in task test")
	}
	t.Parallel()
	requireKCLRender(t)
	out, err := runKCL(t, filepath.Join(kclModuleRoot(t), "tests", "positive_kubeconfig_projected.k"))
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	var doc struct {
		Output struct {
			Manifests []struct {
				Kind     string                `json:"kind"`
				Metadata struct{ Name string } `json:"metadata"`
				Data     map[string]string     `json:"data"`
			} `json:"manifests"`
		} `json:"output"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("decode render: %v", err)
	}
	mount := t.TempDir()
	for _, m := range doc.Output.Manifests {
		if m.Kind == "ConfigMap" && m.Metadata.Name == "hub-kubeconfig" {
			writeFile(t, filepath.Join(mount, "kubeconfig"), m.Data["kubeconfig"])
		}
	}
	writeFile(t, filepath.Join(mount, "token"), "pod-token")
	writeFile(t, filepath.Join(mount, "ca.crt"), "cluster-ca")

	// ExplicitPath is how a reader names the file; relative references in it
	// resolve against its directory.
	rules := &clientcmd.ClientConfigLoadingRules{ExplicitPath: filepath.Join(mount, "kubeconfig")}
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{CurrentContext: "hub"}).ClientConfig()
	if err != nil {
		t.Fatalf("load the rendered kubeconfig: %v", err)
	}
	if cfg.Host != "https://kubernetes.default.svc" {
		t.Errorf("host = %q", cfg.Host)
	}
	if want := filepath.Join(mount, "token"); cfg.BearerTokenFile != want {
		t.Errorf("token file = %q, want %q (client-go rereads it as the kubelet rotates it)", cfg.BearerTokenFile, want)
	}
	if want := filepath.Join(mount, "ca.crt"); cfg.CAFile != want {
		t.Errorf("CA file = %q, want %q", cfg.CAFile, want)
	}
}
