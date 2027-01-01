//go:build !windows

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/reliant-labs/forge/internal/forgequery"
	"github.com/reliant-labs/forge/pkg/controller/controllertest"
	"github.com/reliant-labs/forge/pkg/deploy"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// The rendered objects, on a real API server: the Job's identity can create
// the reader Secrets forge declares and nothing else, and cannot read them.
func TestEnvtest_EnsureReaderIsPinned(t *testing.T) {
	if testing.Short() {
		t.Skip("starts kube-apiserver and etcd; runs in task test")
	}
	testkit.Slow(t, "starts kube-apiserver and etcd and renders forge's KCL")
	out, err := renderQueryComponent(t, queryComponentMain)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	var doc struct {
		Output struct {
			Manifests []map[string]any `json:"manifests"`
		} `json:"output"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}

	env := controllertest.New(t)
	cfg, err := env.Start()
	if err != nil {
		t.Fatalf("envtest start: %v", err)
	}
	t.Cleanup(func() { _ = env.Stop() })
	ctx := context.Background()
	admin := kubernetes.NewForConfigOrDie(cfg)
	cl, err := client.New(cfg, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "shop-prod"}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}

	var job map[string]any
	for _, m := range doc.Output.Manifests {
		u := &unstructured.Unstructured{Object: m}
		if u.GetLabels()["forge.dev/component"] != "forge-query-ensure-reader" {
			continue
		}
		if u.GetKind() == "Job" {
			job = m
		}
		if err := cl.Create(ctx, u); err != nil {
			t.Fatalf("create %s %s: %v", u.GetKind(), u.GetName(), err)
		}
	}
	if job == nil {
		t.Fatal("no ensure-reader Job rendered")
	}
	spec, _ := json.Marshal(job["spec"])
	// The managed database needs a Secret made; the external one does not.
	if !strings.Contains(string(spec), `"--part-of","shop","app"]`) {
		t.Errorf("job arguments: %s", spec)
	}

	as := rest.CopyConfig(cfg)
	as.Impersonate = rest.ImpersonationConfig{
		UserName: "system:serviceaccount:shop-prod:forge-query-ensure-reader",
		Groups:   []string{"system:serviceaccounts", "system:serviceaccounts:shop-prod", "system:authenticated"},
	}
	reader := kubernetes.NewForConfigOrDie(as)
	secret := func(name string, kind corev1.SecretType) *corev1.Secret {
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "shop-prod"}, Type: kind,
			StringData: map[string]string{"username": "forge_ro", "password": "x"},
		}
	}
	dryRun := metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}}
	// The API server starts enforcing a new policy a moment after it is made.
	testkit.Eventually(t, "another name to be refused", func() bool {
		_, err := reader.CoreV1().Secrets("shop-prod").Create(ctx, secret("app-app", corev1.SecretTypeBasicAuth), dryRun)
		return apierrors.IsForbidden(err) && strings.Contains(err.Error(), "may only create")
	}, testkit.Within(30*time.Second))
	if _, err := reader.CoreV1().Secrets("shop-prod").Create(ctx, secret("app-forge-ro", corev1.SecretTypeOpaque), dryRun); !apierrors.IsForbidden(err) {
		t.Errorf("an Opaque Secret under the pinned name: %v", err)
	}

	var said bytes.Buffer
	dc := deploy.Context{Namespace: "shop-prod", Env: "prod", PartOf: "shop"}
	for range 2 {
		if err := forgequery.EnsureReader(ctx, reader, dc, []string{"app"}, &said); err != nil {
			t.Fatalf("ensure-reader under its own identity: %v", err)
		}
	}
	if !strings.Contains(said.String(), "created for role forge_ro") || !strings.Contains(said.String(), "left as it is") {
		t.Errorf("output: %s", said.String())
	}
	made, err := admin.CoreV1().Secrets("shop-prod").Get(ctx, "app-forge-ro", metav1.GetOptions{})
	if err != nil || made.Type != corev1.SecretTypeBasicAuth || len(made.Data["password"]) != 48 {
		t.Errorf("secret = %v %v", made.Type, err)
	}
	if _, err := reader.CoreV1().Secrets("shop-prod").Get(ctx, "app-forge-ro", metav1.GetOptions{}); !apierrors.IsForbidden(err) {
		t.Errorf("the identity can read what it made: %v", err)
	}
}
