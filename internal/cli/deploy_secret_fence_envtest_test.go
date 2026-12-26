//go:build !windows

// envtest's process package does not compile for windows (controller-runtime
// bug), so the whole file is excluded there, as in
// internal/cluster/eso_vap_envtest_test.go.

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/reliant-labs/forge/internal/cluster"
	"github.com/reliant-labs/forge/internal/kclplugin"
)

const (
	fenceContext = "envtest-prod"
	fenceNS      = "acme-prod"
)

// deployerRBAC is everything a declared-mode deploy needs: on Secrets, create
// and update, and no get, list or patch.
const deployerRBAC = `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: deployer}
rules:
  - apiGroups: [""]
    resources: [namespaces, configmaps, services, serviceaccounts, pods, events]
    verbs: ["*"]
  - apiGroups: [apps, batch, policy, autoscaling, networking.k8s.io, rbac.authorization.k8s.io, apiextensions.k8s.io, external-secrets.io, cert-manager.io, postgresql.cnpg.io]
    resources: ["*"]
    verbs: ["*"]
  - apiGroups: [""]
    resources: [secrets]
    verbs: [create, update]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: deployer}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: deployer}
subjects: [{kind: User, apiGroup: rbac.authorization.k8s.io, name: deployer}]
`

// secretFenceProject is an env forge applies: a Deployment reading a rendered
// Secret, an empty seed Secret and, when extraKey is set, a key of a
// hand-made Secret nothing vouches for.
func secretFenceProject(t *testing.T, value, extraKey string) string {
	t.Helper()
	env := `{name = "TOKEN", valueFrom = {secretKeyRef = {name = "app", key = "token"}}}`
	if extraKey != "" {
		env += fmt.Sprintf(`, {name = "EXTRA", valueFrom = {secretKeyRef = {name = "hand-made", key = %q}}}`, extraKey)
	}
	return workloadURLProject(t, "prod", fmt.Sprintf(`    project = "acme"
    env = "prod"
    applier = "forge"
    secret_checks = "declared"
    cluster_target = forge.ClusterTarget {cluster = %[1]q, namespace = %[2]q}
    manifests = [forge.Manifests {name = "app", objects = [
        {apiVersion = "v1", kind = "Namespace", metadata = {name = %[2]q}}
        {apiVersion = "v1", kind = "Secret", metadata = {name = "app", namespace = %[2]q}, stringData = {token = %[3]q}}
        {apiVersion = "v1", kind = "Secret", metadata = {name = "seed", namespace = %[2]q}}
        {apiVersion = "apps/v1", kind = "Deployment", metadata = {name = "api", namespace = %[2]q}, spec = {
            selector = {matchLabels = {app = "api"}}
            template = {metadata = {labels = {app = "api"}}, spec = {containers = [
                {name = "api", image = "localhost:5000/acme/api:v1", env = [%[4]s]}
            ]}}
        }}
    ]}]`, fenceContext, fenceNS, value, env))
}

func TestRunDeploy_DeclaredSecretChecksNeedNoSecretRead(t *testing.T) {
	if testing.Short() {
		t.Skip("starts kube-apiserver and etcd, evaluates KCL and runs the deploy; runs in task test")
	}
	assets := os.Getenv("KUBEBUILDER_ASSETS")
	if assets == "" {
		t.Skip("KUBEBUILDER_ASSETS not set (`setup-envtest use`); the unit tests pin the fence and the writes")
	}
	// envtest's own kubectl, ahead of the suite's tripwire: it only ever sees
	// the temporary kubeconfig written below.
	if _, err := os.Stat(filepath.Join(assets, "kubectl")); err != nil {
		t.Skip("no kubectl beside the envtest binaries")
	}
	t.Setenv("PATH", assets+string(os.PathListSeparator)+os.Getenv("PATH"))
	env := &envtest.Environment{BinaryAssetsDirectory: assets}
	admin, err := env.Start()
	if err != nil {
		t.Fatalf("start envtest: %v", err)
	}
	t.Cleanup(func() { _ = env.Stop() })
	deployer, err := env.AddUser(envtest.User{Name: "deployer"}, nil)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	kubeconfig := func(name string, ca, cert, key []byte) string {
		kc := clientcmdapi.NewConfig()
		kc.Clusters["envtest"] = &clientcmdapi.Cluster{Server: admin.Host, CertificateAuthorityData: ca}
		kc.AuthInfos[name] = &clientcmdapi.AuthInfo{ClientCertificateData: cert, ClientKeyData: key}
		kc.Contexts[fenceContext] = &clientcmdapi.Context{Cluster: "envtest", AuthInfo: name}
		kc.CurrentContext = fenceContext
		path := filepath.Join(dir, name+".kubeconfig")
		if err := clientcmd.WriteToFile(*kc, path); err != nil {
			t.Fatal(err)
		}
		return path
	}
	adminPath := kubeconfig("admin", admin.CAData, admin.CertData, admin.KeyData)
	dc := deployer.Config()
	deployerPath := kubeconfig("deployer", dc.CAData, dc.CertData, dc.KeyData)

	kubectl := func(stdin string, args ...string) string {
		t.Helper()
		cmd := exec.Command("kubectl", append([]string{"--kubeconfig", adminPath}, args...)...)
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("kubectl %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	kubectl(deployerRBAC, "apply", "-f", "-")
	t.Setenv("KUBECONFIG", deployerPath)
	for _, verb := range []string{"get", "list", "patch"} {
		out, _ := exec.Command("kubectl", "auth", "can-i", verb, "secrets", "-n", fenceNS).CombinedOutput()
		if strings.TrimSpace(string(out)) != "no" {
			t.Fatalf("the deployer can %s secrets: %s", verb, out)
		}
	}

	kclplugin.Register()
	useLedgerHome(t, t.TempDir())
	deploy := func(value, extraKey string) (string, error) {
		t.Helper()
		project := secretFenceProject(t, value, extraKey)
		t.Chdir(project)
		writeProjectName(t, project, "acme")
		var err error
		out := captureStdout(t, func() {
			err = runDeploy(context.Background(), "prod", deployOptions{
				imageTag: "v1", rollout: cluster.RolloutPolicy{Mode: cluster.RolloutSkip},
			})
		})
		return out, err
	}
	secret := func(name, path string) string {
		t.Helper()
		return kubectl("", "get", "secret", name, "-n", fenceNS, "-o", "jsonpath="+path)
	}

	if out, err := deploy("first", ""); err != nil {
		t.Fatalf("first deploy: %v\n%s", err, out)
	}
	if got := secret("app", "{.data.token}"); got != "Zmlyc3Q=" {
		t.Fatalf("token = %q after the first deploy", got)
	}

	// The seed is filled by something else; the second deploy must leave it,
	// and must update the Secret the declaration does carry.
	kubectl("", "patch", "secret", "seed", "-n", fenceNS, "--type=merge", "-p", `{"stringData":{"k":"filled"}}`)
	if out, err := deploy("second", ""); err != nil {
		t.Fatalf("second deploy: %v\n%s", err, out)
	}
	if got := secret("app", "{.data.token}"); got != "c2Vjb25k" {
		t.Errorf("token = %q after the second deploy", got)
	}
	if got := secret("seed", "{.data.k}"); got != "ZmlsbGVk" {
		t.Errorf("seed = %q: the deploy rewrote a Secret it declares empty", got)
	}
	if got := secret("app", "{.metadata.annotations}"); strings.Contains(got, "last-applied") {
		t.Errorf("annotations = %s", got)
	}

	// A new reference nothing can prove is refused before anything is written.
	kubectl("apiVersion: v1\nkind: Secret\nmetadata: {name: hand-made, namespace: "+fenceNS+"}\nstringData: {k: v}\n", "apply", "--server-side", "-f", "-")
	_, err = deploy("third", "k")
	if err == nil || !strings.Contains(err.Error(), "first to reference") {
		t.Fatalf("err = %v, want the unproven new reference refused", err)
	}
	if got := secret("app", "{.data.token}"); got != "c2Vjb25k" {
		t.Errorf("token = %q: a refused deploy wrote", got)
	}
	if errors.Is(err, cluster.ErrSecretReadFenced) {
		t.Errorf("a preflight refusal, not the fence: %v", err)
	}
}
