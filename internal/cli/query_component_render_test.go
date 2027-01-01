package cli

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/reliant-labs/forge/internal/forgequery"
	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/pkg/deploy"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// queryComponentMain declares the forge query component beside one CNPG
// database and one external database named in OpenBao.
const queryComponentMain = `
import forge

_prod = forge.ClusterTarget {cluster = "gke-prod", namespace = "shop-prod"}

output = forge.render(forge.Bundle {
    project = "shop"
    env = "prod"
    cluster_target = _prod
    openbao = forge.OpenBao {}
    databases = [forge.ManagedDatabase {name = "app", spec = {engine = "postgres", instances = 2, storageGiB = 10}}]
    external_databases = [forge.ExternalDatabase {
        name = "ledger", host = "ledger.abc.eu-west-1.rds.amazonaws.com", database = "ledger_prod"
        username = "ledger_ro", sslmode = "verify-full", ca_configmap = "rds-ca", ca_key = "ca.pem"
        credential = forge.StoreCredential {store = forge.OpenBaoStore {}, password = "LEDGER_RO_PASSWORD", pin = 1}
    }]
    data_access = forge.DataAccess {
        db_query = "audited"
        component = forge.QueryComponent {
            image = "registry.example/forge-query@sha256:0000000000000000000000000000000000000000000000000000000000000000"
            members = {
                ana = forge.KubeSubject {kind = "User", name = "ana@acme.test"}
                triage = forge.KubeSubject {kind = "ServiceAccount", name = "triage", namespace = "bots"}
            }
        }
    }
})
`

func renderQueryComponent(t *testing.T, main string) (string, error) {
	t.Helper()
	testkit.Slow(t, "renders KCL")
	dir := t.TempDir()
	files := map[string]string{
		"kcl.mod": "[package]\nname = \"query\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n",
		"main.k":  main,
	}
	for f, c := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	kclplugin.Register()
	out, err := kclrender.Run(dir, dir, nil)
	return string(out), err
}

type queryManifest struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
	} `json:"metadata"`
	Rules []struct {
		APIGroups     []string `json:"apiGroups"`
		Resources     []string `json:"resources"`
		ResourceNames []string `json:"resourceNames"`
		Verbs         []string `json:"verbs"`
	} `json:"rules"`
	Subjects []struct {
		Kind      string `json:"kind"`
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
	} `json:"subjects"`
	RoleRef struct {
		Name string `json:"name"`
	} `json:"roleRef"`
	Data map[string]string `json:"data"`
	raw  string
}

func queryObjects(t *testing.T, out string) map[string]queryManifest {
	t.Helper()
	var doc struct {
		Output struct {
			Manifests []json.RawMessage `json:"manifests"`
		} `json:"output"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("render output: %v", err)
	}
	objs := map[string]queryManifest{}
	for _, raw := range doc.Output.Manifests {
		var o queryManifest
		if err := json.Unmarshal(raw, &o); err != nil {
			t.Fatal(err)
		}
		o.raw = string(raw)
		objs[o.Kind+"/"+o.Metadata.Name] = o
	}
	return objs
}

func TestQueryComponentRenders(t *testing.T) {
	out, err := renderQueryComponent(t, queryComponentMain)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	objs := queryObjects(t, out)

	// The server accepts the configuration forge renders for it, and the
	// databases are reached as declared.
	cm, ok := objs["ConfigMap/forge-query"]
	if !ok {
		t.Fatalf("no configuration among %d objects", len(objs))
	}
	file := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(file, []byte(cm.Data["config.json"]), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := forgequery.LoadConfig(file)
	if err != nil {
		t.Fatalf("forge-query refuses what forge renders: %v", err)
	}
	if cfg.Project != "shop" || cfg.Env != "prod" || cfg.Policy != "audited" || cfg.Members["ana"].Name != "ana@acme.test" || len(cfg.Databases) != 2 {
		t.Errorf("config %+v", cfg)
	}
	app, ledger := cfg.Databases[0], cfg.Databases[1]
	if app.Host != "app-ro.shop-prod.svc" || app.Username != "forge_ro" || app.SSLMode != "verify-full" || app.Replica != "ro" || app.Database != "app" {
		t.Errorf("managed database %+v", app)
	}
	if ledger.Host != "ledger.abc.eu-west-1.rds.amazonaws.com" || ledger.Port != 5432 || ledger.PasswordFile != "/var/run/forge-query/db/ledger/password" || ledger.CAFile == "" {
		t.Errorf("external database %+v", ledger)
	}

	// The credential is synced by ESO into the Secret only the component
	// mounts, and no database Secret value or other key is in its pod.
	es, ok := objs["ExternalSecret/ledger-db-credential"]
	if !ok || es.Metadata.Namespace != "shop-prod" || !strings.Contains(es.raw, "LEDGER_RO_PASSWORD") {
		t.Errorf("no ExternalSecret for the stored credential: %s", es.raw)
	}
	deployment := objs["Deployment/forge-query"].raw
	for _, want := range []string{`"app-forge-ro"`, `"app-ca"`, `"ledger-db-credential"`, `"rds-ca"`, `"ca.crt"`} {
		if !strings.Contains(deployment, want) {
			t.Errorf("deployment does not mount %s", want)
		}
	}
	if strings.Contains(deployment, "ca.key") {
		t.Error("the CA's private key is mounted")
	}

	// Each member may mint a token for their own ServiceAccount and reach the
	// component, nothing else, and that ServiceAccount may dbquery this env.
	proxy := objs["Role/dbquery-ana"]
	if len(proxy.Rules) != 2 ||
		!slices.Equal(proxy.Rules[0].Resources, []string{"serviceaccounts/token"}) || !slices.Equal(proxy.Rules[0].ResourceNames, []string{"dbquery-ana"}) ||
		!slices.Equal(proxy.Rules[1].Resources, []string{"services/proxy"}) || !slices.Equal(proxy.Rules[1].ResourceNames, []string{"https:forge-query:8443"}) {
		t.Errorf("member role %s", proxy.raw)
	}
	if b := objs["RoleBinding/dbquery-ana"]; len(b.Subjects) != 1 || b.Subjects[0].Name != "ana@acme.test" {
		t.Errorf("member binding %s", b.raw)
	}
	access := objs["Role/forge-query-members"]
	if len(access.Rules) != 1 || !slices.Equal(access.Rules[0].Verbs, []string{"dbquery"}) || !slices.Equal(access.Rules[0].ResourceNames, []string{"prod"}) ||
		!slices.Equal(access.Rules[0].APIGroups, []string{"query.forge.dev"}) {
		t.Errorf("access role %s", access.raw)
	}
	if b := objs["RoleBinding/forge-query-members"]; len(b.Subjects) != 2 || b.Subjects[0].Kind != "ServiceAccount" || b.Subjects[0].Name != "dbquery-ana" {
		t.Errorf("access binding %s", b.raw)
	}
	for key, o := range objs {
		for _, r := range o.Rules {
			// The one grant on Secrets: the Job that makes the reader
			// password may create, and do nothing else.
			createOnly := key == "Role/forge-query-ensure-reader" && slices.Equal(r.Verbs, []string{"create"})
			if (slices.Contains(r.Resources, "secrets") && !createOnly) || slices.Contains(r.Resources, "pods/portforward") {
				t.Errorf("%s grants %v %v", key, r.Verbs, r.Resources)
			}
		}
	}
	if b := objs["ClusterRoleBinding/forge-query-shop-prod"]; b.RoleRef.Name != "system:auth-delegator" {
		t.Errorf("review binding %s", b.raw)
	}

	// The recorded shape says where it runs; the routes are unchanged.
	e, err := parseKCLEntities([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	c := e.DataAccess.Component
	if c == nil || c.Cluster != "gke-prod" || c.Namespace != "shop-prod" || c.Service != "forge-query" {
		t.Errorf("recorded component %+v", c)
	}
	if x := shapeExternalDatabasesOf(e); len(x) != 0 {
		t.Errorf("a database with no Service has no route a control plane can dial: %+v", x)
	}
}

// Every ManagedDatabase the component serves gets the create-only reader
// provisioning, one with a declared owner and roles included, and a password
// already there stays.
func TestQueryComponentProvisionsEveryManagedDatabaseReader(t *testing.T) {
	const old = `databases = [forge.ManagedDatabase {name = "app", spec = {engine = "postgres", instances = 2, storageGiB = 10}}]`
	if !strings.Contains(queryComponentMain, old) {
		t.Fatalf("fixture lost %q", old)
	}
	out, err := renderQueryComponent(t, strings.Replace(queryComponentMain, old, `databases = [
        forge.ManagedDatabase {name = "app", spec = {engine = "postgres", instances = 2, storageGiB = 10}}
        forge.ManagedDatabase {
            name = "orders"
            owner = forge.DatabaseOwner {role = "orders", credential = forge.StoreCredential {store = forge.OpenBaoStore {}, password = "ORDERS_DB_PASSWORD"}}
            roles = [forge.DatabaseRole {name = "reporting", credential = forge.StoreCredential {store = forge.OpenBaoStore {}, password = "REPORTING_DB_PASSWORD"}}]
        }
    ]`, 1))
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	objs := queryObjects(t, out)
	for _, want := range []string{"ExternalSecret/orders-app", "ExternalSecret/orders-role-reporting"} {
		if _, ok := objs[want]; !ok {
			t.Errorf("no %s", want)
		}
	}

	var args []string
	for key, o := range objs {
		if !strings.HasPrefix(key, "Job/forge-query-ensure-reader-") {
			continue
		}
		var job struct {
			Spec struct {
				Template struct {
					Spec struct {
						Containers []struct {
							Args []string `json:"args"`
						} `json:"containers"`
					} `json:"spec"`
				} `json:"template"`
			} `json:"spec"`
		}
		if err := json.Unmarshal([]byte(o.raw), &job); err != nil || len(job.Spec.Template.Spec.Containers) != 1 {
			t.Fatalf("ensure-reader Job: %v %s", err, o.raw)
		}
		args = job.Spec.Template.Spec.Containers[0].Args
	}
	want := []string{"ensure-reader", "--namespace", "shop-prod", "--env", "prod", "--part-of", "shop", "app", "orders"}
	if !slices.Equal(args, want) {
		t.Fatalf("ensure-reader args = %v, want %v", args, want)
	}
	if policy := objs["ValidatingAdmissionPolicy/forge-query-ensure-reader-shop-prod"].raw; !strings.Contains(policy, "['app-forge-ro', 'orders-forge-ro']") {
		t.Errorf("admission policy %s", policy)
	}

	// What that Job runs, where one database already has its password.
	cs := fake.NewClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "orders-forge-ro", Namespace: "shop-prod"},
		Data:       map[string][]byte{"password": []byte("kept")},
	})
	dc := deploy.Context{Namespace: "shop-prod", Env: "prod", PartOf: "shop"}
	if err := forgequery.EnsureReader(context.Background(), cs, dc, args[7:], io.Discard); err != nil {
		t.Fatal(err)
	}
	secrets := cs.CoreV1().Secrets("shop-prod")
	kept, err := secrets.Get(context.Background(), "orders-forge-ro", metav1.GetOptions{})
	if err != nil || string(kept.Data["password"]) != "kept" {
		t.Errorf("existing reader password changed: %v", err)
	}
	made, err := secrets.Get(context.Background(), "app-forge-ro", metav1.GetOptions{})
	if err != nil || made.StringData["username"] != "forge_ro" || made.StringData["password"] == "" {
		t.Errorf("no reader password for app: %v", err)
	}
}

func TestQueryComponentRefusals(t *testing.T) {
	for name, tc := range map[string]struct{ old, new, want string }{
		"nobody may query": {
			old:  "            members = {\n                ana = forge.KubeSubject {kind = \"User\", name = \"ana@acme.test\"}\n                triage = forge.KubeSubject {kind = \"ServiceAccount\", name = \"triage\", namespace = \"bots\"}\n            }\n",
			want: "lets nobody query",
		},
		"port_forward beside the component": {
			old: `username = "ledger_ro", `, new: `username = "ledger_ro", query_via = "port_forward", `,
			want: "beside data_access.component",
		},
		"members beside a control plane": {
			old: "    openbao = forge.OpenBao {}\n", new: "    openbao = forge.OpenBao {}\n    control_plane = forge.ControlPlane {}\n",
			want: "for an env with no control_plane",
		},
		"two namespaces": {
			old: `name = "ledger", `, new: `name = "ledger", namespace = "elsewhere", `,
			want: "one namespace",
		},
		"a Secret and a credential": {
			old: `username = "ledger_ro", `, new: `username = "ledger_ro", password_secret = "x", `,
			want: "exactly one of password_secret",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(queryComponentMain, tc.old) {
				t.Fatalf("fixture lost %q", tc.old)
			}
			_, err := renderQueryComponent(t, strings.Replace(queryComponentMain, tc.old, tc.new, 1))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("want a refusal naming %q, got %v", tc.want, err)
			}
		})
	}
}

// What decides is whether the env names an image, never which. Without a
// control plane an unnamed one is the release's pin. Beside a control plane,
// which does not call the component yet, an unnamed one is refused and any
// named one keeps rendering, the pin included: a release's pin refuses no env
// that rendered before it.
func TestQueryComponentImage(t *testing.T) {
	const (
		ownImage = `"registry.example/forge-query@sha256:0000000000000000000000000000000000000000000000000000000000000000"`
		pinImage = "forge.FORGE_QUERY_IMAGE"
		members  = "            members = {\n                ana = forge.KubeSubject {kind = \"User\", name = \"ana@acme.test\"}\n                triage = forge.KubeSubject {kind = \"ServiceAccount\", name = \"triage\", namespace = \"bots\"}\n            }\n"
		bao      = "    openbao = forge.OpenBao {}\n"
	)
	for _, s := range []string{"            image = " + ownImage + "\n", members, bao} {
		if !strings.Contains(queryComponentMain, s) {
			t.Fatalf("fixture lost %q", s)
		}
	}
	const besideControlPlane = "asks the control plane, which does not call the component yet"
	for _, tc := range []struct {
		name, image  string
		controlPlane bool
		refused      []string
		warns        bool
	}{
		{name: "none named, control plane", controlPlane: true, refused: []string{besideControlPlane, "naming its image: image = "}},
		{name: "the pin named, control plane", image: pinImage, controlPlane: true, warns: true},
		{name: "another named, control plane", image: ownImage, controlPlane: true, warns: true},
		{name: "none named"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			line := ""
			if tc.image != "" {
				line = "            image = " + tc.image + "\n"
			}
			main := strings.Replace(queryComponentMain, "            image = "+ownImage+"\n", line, 1)
			if tc.controlPlane {
				main = strings.Replace(main, bao, bao+"    control_plane = forge.ControlPlane {}\n", 1)
				main = strings.Replace(main, members, "            delegates = [forge.KubeSubject {kind = \"User\", name = \"cp\"}]\n", 1)
			}
			want := tc.image
			if want == "" {
				want = pinImage
			}
			out, err := renderQueryComponent(t, main+"\nwant_image = "+want+"\n")
			if len(tc.refused) > 0 {
				for _, w := range tc.refused {
					if err == nil || !strings.Contains(err.Error(), w) {
						t.Errorf("want a refusal saying %q, got %v", w, err)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("render: %v", err)
			}
			var doc struct {
				WantImage string `json:"want_image"`
			}
			if err := json.Unmarshal([]byte(out), &doc); err != nil {
				t.Fatal(err)
			}
			var d struct {
				Spec struct{ Template corev1.PodTemplateSpec } `json:"spec"`
			}
			if err := json.Unmarshal([]byte(queryObjects(t, out)["Deployment/forge-query"].raw), &d); err != nil || len(d.Spec.Template.Spec.Containers) != 1 {
				t.Fatalf("no forge-query Deployment: %v", err)
			}
			if got := d.Spec.Template.Spec.Containers[0].Image; doc.WantImage == "" || got != doc.WantImage {
				t.Errorf("runs %q, want %q", got, doc.WantImage)
			}
			e, err := parseKCLEntities([]byte(out))
			if err != nil {
				t.Fatal(err)
			}
			w := strings.Join(componentImageWarnings(e), "\n")
			if strings.Contains(w, besideControlPlane) != tc.warns || !tc.warns && w != "" {
				t.Errorf("warned %q, want a warning: %v", w, tc.warns)
			}
		})
	}
}
