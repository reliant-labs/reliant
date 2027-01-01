package forgequery

import (
	"bytes"
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/reliant-labs/forge/pkg/deploy"
)

// The Job's identity may only create Secrets, so that is all it does: an
// existing password is neither read nor replaced, and never printed.
func TestEnsureReaderOnlyCreates(t *testing.T) {
	existing := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "app-forge-ro", Namespace: "shop-prod"}, Data: map[string][]byte{"password": []byte("kept")}}
	cs := fake.NewClientset(existing)
	var out bytes.Buffer
	dc := deploy.Context{Namespace: "shop-prod", Env: "prod", PartOf: "shop"}
	if err := EnsureReader(context.Background(), cs, dc, []string{"app", "ledger"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, a := range cs.Actions() {
		if a.GetVerb() != "create" {
			t.Errorf("%s %s: the only verb granted is create", a.GetVerb(), a.GetResource().Resource)
		}
	}
	kept, err := cs.CoreV1().Secrets("shop-prod").Get(context.Background(), "app-forge-ro", metav1.GetOptions{})
	if err != nil || string(kept.Data["password"]) != "kept" {
		t.Errorf("existing Secret changed: %v %v", kept.Data, err)
	}
	made, err := cs.CoreV1().Secrets("shop-prod").Get(context.Background(), "ledger-forge-ro", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	password := made.StringData["password"]
	if made.Type != corev1.SecretTypeBasicAuth || made.StringData["username"] != "forge_ro" || len(password) != 48 || made.Labels["cnpg.io/reload"] != "true" {
		t.Errorf("created %+v", made)
	}
	if strings.Contains(out.String(), password) || strings.Contains(out.String(), "kept") {
		t.Errorf("a password was printed: %s", out.String())
	}
}
