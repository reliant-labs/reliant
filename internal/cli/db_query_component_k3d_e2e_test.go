//go:build e2e

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/k3dkmsg"
	"github.com/reliant-labs/forge/internal/testdocker"
	"github.com/reliant-labs/forge/internal/testhost"
)

const (
	queryK3dOwner  = "cli-k3d-forge-query"
	queryK3dPrefix = "ffq"
	queryK3dPGImg  = "postgres:16-alpine"
)

// queryK3dDatabase is a Postgres of the user's own, outside the component's
// namespace, holding one table and a role that may only read it.
const queryK3dDatabase = `
apiVersion: v1
kind: Namespace
metadata: {name: db}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: init, namespace: db}
data:
  init.sql: |
    CREATE TABLE entries (id int PRIMARY KEY, note text);
    INSERT INTO entries VALUES (1, 'rent');
    CREATE ROLE ledger_ro LOGIN PASSWORD 'ro-pass';
    GRANT SELECT ON entries TO ledger_ro;
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: pg, namespace: db}
spec:
  selector: {matchLabels: {app: pg}}
  template:
    metadata: {labels: {app: pg}}
    spec:
      containers:
      - name: pg
        image: ` + queryK3dPGImg + `
        env: [{name: POSTGRES_PASSWORD, value: test-only}]
        readinessProbe: {exec: {command: [pg_isready, -h, 127.0.0.1]}, periodSeconds: 2}
        volumeMounts: [{name: init, mountPath: /docker-entrypoint-initdb.d}]
      volumes: [{name: init, configMap: {name: init}}]
---
apiVersion: v1
kind: Service
metadata: {name: pg, namespace: db}
spec:
  selector: {app: pg}
  ports: [{port: 5432}]
`

func queryK3dMain(kctx, image string) string {
	return `
import forge

_prod = forge.ClusterTarget {cluster = "` + kctx + `", namespace = "shop-prod"}

output = forge.render(forge.Bundle {
    project = "shop"
    env = "prod"
    cluster_target = _prod
    databases = [forge.ManagedDatabase {name = "app", spec = {engine = "postgres", instances = 1, storageGiB = 1}}]
    external_databases = [forge.ExternalDatabase {
        name = "ledger", host = "pg.db.svc", database = "postgres", username = "ledger_ro"
        password_secret = "ledger-ro", sslmode = "disable"
    }]
    data_access = forge.DataAccess {
        component = forge.QueryComponent {
            image = "` + image + `"
            members = {tester = forge.KubeSubject {kind = "ServiceAccount", name = "tester", namespace = "bots"}}
        }
    }
})
`
}

// The whole path on a real cluster: forge's render applied, a member who holds
// nothing but what forge granted runs `forge db query`, and reaches the
// database without reading a Secret or opening a port-forward.
func TestE2ENightlyDBQueryThroughTheQueryComponent(t *testing.T) {
	if testing.Short() {
		t.Skip("creates a real k3d cluster")
	}
	requireTool(t, "k3d", "kubectl", "docker", "go")
	requireK3dImages(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	t.Cleanup(cancel)
	testdocker.ReapStaleK3d(t, queryK3dOwner, queryK3dPrefix)

	name := fmt.Sprintf("%s-%d", queryK3dPrefix, time.Now().UnixNano()%1_000_000_000)
	kctx := "k3d-" + name
	image := "forge-query:" + name
	kubeconfig := filepath.Join(t.TempDir(), "admin.kubeconfig")
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 5*time.Minute)
		defer done()
		_ = withKubeconfigLock(func() error {
			out, err := exec.CommandContext(cleanup, "k3d", "cluster", "delete", name).CombinedOutput()
			t.Logf("cleanup: k3d cluster delete %s: err=%v\n%s", name, err, out)
			return err
		})
		_ = exec.CommandContext(cleanup, "docker", "rmi", image).Run()
	})

	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	build := exec.CommandContext(ctx, filepath.Join(root, "scripts", "build-query-image.sh"), "--load", image)
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the forge-query image: %v\n%s", err, out)
	}
	if err := testhost.PullDockerImage(ctx, queryK3dPGImg); err != nil {
		t.Skipf("host: cannot pull %s: %v", queryK3dPGImg, err)
	}

	createArgs, err := k3dkmsg.AddArgs(append([]string{"cluster", "create", name, "--no-lb", "--wait", "--timeout", "150s",
		"--k3s-arg", "--disable=metrics-server@server:*",
		"--kubeconfig-update-default=false", "--kubeconfig-switch-context=false"}, testdocker.K3dRuntimeLabels(queryK3dOwner)...))
	if err == nil {
		err = exec.CommandContext(ctx, "k3d", createArgs...).Run()
	}
	if err == nil {
		err = exec.CommandContext(ctx, "k3d", "kubeconfig", "write", name, "--output", kubeconfig,
			"--overwrite", "--kubeconfig-switch-context=false").Run()
	}
	if err != nil {
		if e2eToolsRequired() {
			t.Fatalf("a k3d cluster did not come up: %v", err)
		}
		t.Skipf("skipped: a k3d cluster did not come up (%v); see internal/k3dkmsg", err)
	}
	// A single-platform archive, then a check that the node holds it: k3d's
	// import of an image by name can exit 0 having imported nothing on a
	// docker that uses the containerd image store (see rayE2EImageArchive).
	archive := filepath.Join(t.TempDir(), "images.tar")
	runCluster(ctx, t, nil, "docker", "save", "--platform", "linux/"+runtime.GOARCH, "-o", archive, image, queryK3dPGImg)
	runCluster(ctx, t, nil, "k3d", "image", "import", "-c", name, archive)
	if out, err := exec.CommandContext(ctx, "docker", "exec", kctx+"-server-0", "crictl", "inspecti", image).CombinedOutput(); err != nil {
		t.Fatalf("k3d imported no %s: %v\n%s", image, err, out)
	}

	kubectlWith := func(config, stdin string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "kubectl", append([]string{"--kubeconfig", config, "--context", kctx}, args...)...)
		if stdin != "" {
			cmd.Stdin = strings.NewReader(stdin)
		}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	kubectl := func(stdin string, args ...string) string {
		t.Helper()
		out, err := kubectlWith(kubeconfig, stdin, args...)
		if err != nil {
			t.Fatalf("kubectl %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return out
	}

	// Registered after the cluster's cleanup, so it runs first.
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		for _, args := range [][]string{
			{"get", "pods,jobs,replicasets", "-A", "-o", "wide"},
			{"describe", "pods", "-n", "shop-prod", "-l", "app.kubernetes.io/name=forge-query"},
			{"logs", "-n", "shop-prod", "-l", "app.kubernetes.io/name=forge-query", "--tail=40", "--all-containers", "--prefix"},
			{"get", "events", "-n", "shop-prod", "--sort-by=.lastTimestamp"},
		} {
			out, err := kubectlWith(kubeconfig, "", args...)
			if len(out) > 6000 {
				out = out[len(out)-6000:]
			}
			t.Logf("kubectl %s (%v):\n%s", strings.Join(args, " "), err, out)
		}
	})

	// forge's render of the env, applied as a deploy would order it: the
	// namespace first, then the component's own objects.
	rendered, err := renderQueryComponent(t, queryK3dMain(kctx, image))
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	var doc struct {
		Output struct {
			Manifests []map[string]any `json:"manifests"`
		} `json:"output"`
	}
	if err := json.Unmarshal([]byte(rendered), &doc); err != nil {
		t.Fatal(err)
	}
	var namespaces, objects []map[string]any
	for _, m := range doc.Output.Manifests {
		meta, _ := m["metadata"].(map[string]any)
		labels, _ := meta["labels"].(map[string]any)
		switch {
		case m["kind"] == "Namespace":
			namespaces = append(namespaces, m)
		case labels["forge.dev/component"] == "forge-query" || labels["forge.dev/component"] == "forge-query-ensure-reader":
			objects = append(objects, m)
		}
	}
	apply := func(items []map[string]any) {
		t.Helper()
		list, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": items})
		if err != nil {
			t.Fatal(err)
		}
		kubectl(string(list), "apply", "-f", "-")
	}
	apply(namespaces)
	kubectl(queryK3dDatabase, "apply", "-f", "-")
	kubectl("", "create", "secret", "generic", "ledger-ro", "-n", "shop-prod", "--from-literal=password=ro-pass")
	apply(objects)
	kubectl("", "rollout", "status", "deployment/pg", "-n", "db", "--timeout=240s")
	kubectl("", "rollout", "status", "deployment/forge-query", "-n", "shop-prod", "--timeout=180s")
	// The reader Secret of the ManagedDatabase, made by the Job under its
	// create-only identity and past its admission policy.
	kubectl("", "wait", "--for=condition=complete", "job", "-l", "forge.dev/job-name=forge-query-ensure-reader", "-n", "shop-prod", "--timeout=180s")

	// The member: a bot whose only rights in this cluster are the ones forge
	// rendered for it.
	kubectl("", "create", "namespace", "bots")
	kubectl("", "create", "serviceaccount", "tester", "-n", "bots")
	token := strings.TrimSpace(kubectl("", "create", "token", "tester", "-n", "bots"))
	server := strings.TrimSpace(kubectl("", "config", "view", "--minify", "-o", "jsonpath={.clusters[0].cluster.server}"))
	ca := strings.TrimSpace(kubectl("", "config", "view", "--minify", "--raw", "-o", "jsonpath={.clusters[0].cluster.certificate-authority-data}"))
	member := filepath.Join(t.TempDir(), "member.kubeconfig")
	if err := os.WriteFile(member, []byte(fmt.Sprintf(`apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: %q, certificate-authority-data: %q}}]
users: [{name: u, user: {token: %q}}]
contexts: [{name: %q, context: {cluster: c, user: u}}]
current-context: %q
`, server, ca, token, kctx, kctx)), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, never := range [][]string{
		{"get", "secrets", "-n", "shop-prod"},
		{"create", "pods/portforward", "-n", "shop-prod"},
		{"create", "pods/exec", "-n", "shop-prod"},
		{"create", "services/proxy", "-n", "shop-prod"},
		{"create", "serviceaccounts/token", "-n", "shop-prod"},
	} {
		if out, _ := kubectlWith(member, "", append([]string{"auth", "can-i"}, never...)...); !strings.HasSuffix(strings.TrimSpace(out), "no") {
			t.Errorf("the member can %v: %s", never, out)
		}
	}

	t.Setenv("KUBECONFIG", member)
	withKCLFixture(t, rendered)
	const sql = "select id, note from entries"
	var out string
	// A new Role takes a moment to be authorized against.
	mlWaitFor(ctx, t, 2*time.Minute, "the member to be answered", func() (string, bool) {
		out, err = runDBQueryCmd(t, "prod", sql, "--database", "ledger", "--confirm-env", "prod", "--reason", "e2e", "--json")
		return fmt.Sprint(out, err), err == nil
	})
	var res struct {
		Scope dbQueryScope  `json:"scope"`
		Rows  [][]any       `json:"rows"`
		Audit *dbQueryAudit `json:"audit"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if res.Scope.Transport != "query-component" || len(res.Rows) != 1 || res.Rows[0][1] != "rent" || res.Audit == nil {
		t.Fatalf("result %s", out)
	}
	logs := kubectl("", "logs", "deployment/forge-query", "-n", "shop-prod")
	for _, want := range []string{res.Audit.ID, `"phase":"start"`, `"phase":"end"`,
		`"caller":"system:serviceaccount:shop-prod:dbquery-tester"`, `"name":"tester"`, `"reason":"e2e"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("the audit log lacks %s:\n%s", want, logs)
		}
	}

	// The component, not the CLI, refuses.
	if _, err := runDBQueryCmd(t, "prod", sql, "--database", "ledger"); exitCodeForError(err) != exitWrong {
		t.Errorf("unconfirmed: %v", err)
	}
	// An identity that is no member is told so, cluster-admin or not.
	t.Setenv("KUBECONFIG", kubeconfig)
	_, err = runDBQueryCmd(t, "prod", sql, "--database", "ledger", "--confirm-env", "prod", "--reason", "e2e")
	if err == nil || !strings.Contains(err.Error(), "no member of data_access.component") {
		t.Errorf("a non-member: %v", err)
	}
}
