package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/adminserve"
	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/serverkit"
)

// renderAdminEnv renders an env enabling admin actions (or not) with one
// forge-built cluster service, plus the given raw forge.Manifests, through the
// seam every render goes through, and returns parseKCLEntities' result.
func renderAdminEnv(t *testing.T, enabled bool, manifests string) (*KCLEntities, error) {
	t.Helper()
	if testing.Short() {
		t.Skip("-short: renders KCL; runs in task test")
	}
	dir := t.TempDir()
	on := "False"
	if enabled {
		on = "True"
	}
	files := map[string]string{
		"kcl.mod": "[package]\nname = \"adminlistener\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n",
		"main.k": `import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev", connected_cluster = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    admin_actions = forge.AdminActions {enabled = ` + on + `}
    workloads = [fw.Workload {
        name = "api", image = "ghcr.io/acme/api", build = forge.GoBuild {cmd = "./cmd/demo"}, args = ["server"]
        ports = [fw.Port {name = "http", port = 8080, expose = True}]
        runtime = forge.OnCluster {target = _k3d}
    }]
    manifests = [forge.Manifests {objects = [` + manifests + `]}]
})
`,
	}
	for f, c := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	kclplugin.Register()
	// The binding forge derives from a project whose `server` process
	// serves an admin action: api runs it, so it carries the admin port.
	serves := adminserve.BindingDArg(adminserve.Binding{Binary: "demo", Commands: [][]string{{"server"}}})
	out, err := kclrender.Run(dir, dir, []string{serves})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	return parseKCLEntities(out)
}

const rawAdminIngress = `{
    apiVersion = "networking.k8s.io/v1", kind = "Ingress", metadata = {name = "backdoor", namespace = "demo-dev"}
    spec = {rules = [{http = {paths = [{path = "/", pathType = "Prefix", backend = {service = {name = "api", port = {name = "forge-admin"}}}}]}}]}
}`

// §8 case 9: a raw forge.Manifests Ingress routing the admin port — which the
// KCL route check never sees — is refused at render, naming the object; the
// same Ingress on the workload's own port, or in an env that does not enable
// admin actions (no admin port exists), renders.
func TestRender_RefusesRawRouteToAdminPort(t *testing.T) {
	_, err := renderAdminEnv(t, true, rawAdminIngress)
	if err == nil || !errors.Is(err, v1alpha1.ErrAdminPortRouted) || !strings.Contains(err.Error(), "Ingress demo-dev/backdoor → api:forge-admin") {
		t.Fatalf("err = %v, want the admin-port refusal naming the Ingress", err)
	}
	if _, err := renderAdminEnv(t, true, strings.Replace(rawAdminIngress, `{name = "forge-admin"}`, `{number = 8080}`, 1)); err != nil {
		t.Fatalf("an Ingress to the workload's own port: %v", err)
	}
	e, err := renderAdminEnv(t, false, rawAdminIngress)
	if err != nil {
		t.Fatalf("admin actions off: %v", err)
	}
	if e.AdminActions != nil {
		t.Fatal("a disabled env recorded admin actions")
	}
}

// The render and the app agree on the admin listener's contract: every
// FORGE_ADMIN_* variable the render sets is one serverkit.AdminConfigFromEnv
// reads, and the managed secrets and Secret keys are pkg/release's names, the
// ones a control plane writes. Read off the render-contract goldens.
func TestAdminRenderMatchesServerkitAndRelease(t *testing.T) {
	read := func(name string) map[string]any {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("testdata", "render_contract", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		return doc["output"].(map[string]any)
	}
	apiEnv := func(out map[string]any) map[string]map[string]any {
		for _, w := range out["workloads"].([]any) {
			wl := w.(map[string]any)
			if wl["name"] != "api" {
				continue
			}
			env := map[string]map[string]any{}
			for _, e := range wl["spec"].(map[string]any)["env"].([]any) {
				ev := e.(map[string]any)
				env[ev["name"].(string)] = ev
			}
			return env
		}
		t.Fatal("no api workload")
		return nil
	}
	read2 := map[string]bool{
		serverkit.EnvAdminAddr: true, serverkit.EnvAdminActionsDisabled: true, serverkit.EnvAdminImpersonation: true,
		serverkit.EnvAdminJWKS: true, serverkit.EnvAdminJWKSFile: true, serverkit.EnvAdminIssuer: true,
		serverkit.EnvAdminIssuerFile: true, serverkit.EnvAdminAudience: true, serverkit.EnvAdminAudienceFile: true,
	}
	cluster, hosted := apiEnv(read("admin-actions-cluster")), apiEnv(read("admin-actions-hosted"))
	for _, env := range []map[string]map[string]any{cluster, hosted} {
		for name := range env {
			if strings.HasPrefix(name, "FORGE_ADMIN_") && !read2[name] {
				t.Errorf("the render sets %s, which serverkit.AdminConfigFromEnv never reads", name)
			}
		}
		if env[serverkit.EnvAdminAddr]["value"] != ":9444" {
			t.Errorf("%s = %v", serverkit.EnvAdminAddr, env[serverkit.EnvAdminAddr])
		}
	}
	for envName, managed := range map[string]string{
		serverkit.EnvAdminJWKS:     release.AdminJWKSManagedSecret,
		serverkit.EnvAdminIssuer:   release.AdminIssuerManagedSecret,
		serverkit.EnvAdminAudience: release.AdminAudienceManagedSecret,
	} {
		ms, _ := hosted[envName]["managedSecret"].(map[string]any)
		if ms["name"] != managed || ms["optional"] != true {
			t.Errorf("hosted %s = %v, want the optional managed secret %s", envName, hosted[envName], managed)
		}
	}
	for envName, key := range map[string]string{
		serverkit.EnvAdminJWKSFile:     release.AdminJWKSKey,
		serverkit.EnvAdminIssuerFile:   release.AdminIssuerKey,
		serverkit.EnvAdminAudienceFile: release.AdminAudienceKey,
	} {
		if v, _ := cluster[envName]["value"].(string); filepath.Base(v) != key {
			t.Errorf("cluster %s = %q, want a file named %s", envName, v, key)
		}
	}
	var keys []string
	for _, s := range read("admin-actions-cluster")["control_plane_secrets"].([]any) {
		cps := s.(map[string]any)
		if cps["kind"] != release.ControlPlaneSecretAdminJWKS {
			continue
		}
		if cps["name"] != release.AdminJWKSSecretName {
			t.Errorf("admin_jwks Secret named %v, want %s", cps["name"], release.AdminJWKSSecretName)
		}
		for _, k := range cps["keys"].([]any) {
			keys = append(keys, k.(string))
		}
	}
	if want := []string{release.AdminAudienceKey, release.AdminIssuerKey, release.AdminJWKSKey}; !reflect.DeepEqual(keys, want) {
		t.Errorf("admin_jwks keys = %v, want %v", keys, want)
	}
}
