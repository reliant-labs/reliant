//go:build !windows

package cluster

// What each way of writing a Secret does to a last-applied-configuration
// annotation already on it, against a real kube-apiserver and the real kubectl.
// A client-side `kubectl apply` leaves the annotation, and on a Secret it is a
// second copy of every value.
//
// "A `forge env deploy` drops the annotation" and "server-side apply under kubectl's
// default field manager refreshes it" are both true: forge deploys as that
// default manager, but takes the annotation off first (secret_last_applied.go).

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
)

func lastAppliedSecret(value, annotations string) string {
	return "apiVersion: v1\nkind: Secret\nmetadata:\n  name: creds\n  namespace: " + ownershipNS +
		"\n  annotations: {" + annotations + "}\ndata: {k: " + base64.StdEncoding.EncodeToString([]byte(value)) + "}\n"
}

func TestSecretLastAppliedAnnotation_PerWritePath(t *testing.T) {
	e := startOwnershipEnvtest(t)
	const oldValue, newValue = "fake-old-value", "fake-new-value"
	const shared = fieldOwnershipAnnotation + ": " + fieldOwnershipShared

	kubectl := func(args ...string) func(string) {
		return func(m string) { e.kubectl(m, args...) }
	}
	deploy := func(m string) { e.forgeApply(m) }
	clientApply := kubectl("apply", "-f", "-")
	foreignApply := kubectl("apply", "--field-manager=someone", "-f", "-")

	for _, tc := range []struct {
		name        string
		seed        func(string) // the client-side apply that left the annotation
		annotations string
		write       func(string)
		want        string // the values in the annotation afterwards: "", "old" or "new"
	}{
		{"kubectl apply", clientApply, "", clientApply, "new"},
		{"kubectl apply --server-side", clientApply, "", kubectl("apply", "--server-side", "--force-conflicts", "-f", "-"), "new"},
		{"kubectl apply --server-side --field-manager", clientApply, "",
			kubectl("apply", "--server-side", "--force-conflicts", "--field-manager=mine", "-f", "-"), ""},
		{"kubectl replace", clientApply, "", kubectl("replace", "-f", "-"), ""},

		{"forge env deploy", clientApply, "", deploy, ""},
		{"forge env deploy, annotation left by another field manager", foreignApply, "", deploy, ""},
		{"forge env deploy, object opted out of field ownership", clientApply, shared, deploy, ""},
		{"ApplySecrets", clientApply, "", func(m string) {
			if err := ApplySecrets(context.Background(), e.kctx, ownershipNS, "forge", m); err != nil {
				t.Fatal(err)
			}
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e.kubectl("", "delete", "secret", "creds", "-n", ownershipNS, "--ignore-not-found")
			tc.seed(lastAppliedSecret(oldValue, tc.annotations))
			annotation := func() string {
				md := e.get("secret", "creds")["metadata"].(map[string]any)
				as, _ := md["annotations"].(map[string]any)
				a, _ := as[lastAppliedAnnotation].(string)
				return a
			}
			if annotation() == "" {
				t.Fatal("setup: the seed left no annotation")
			}
			tc.write(lastAppliedSecret(newValue, tc.annotations))

			got, a := "", annotation()
			switch {
			case strings.Contains(a, base64.StdEncoding.EncodeToString([]byte(newValue))):
				got = "new"
			case a != "":
				got = "old"
			}
			if got != tc.want {
				t.Errorf("the annotation holds %q values, want %q", got, tc.want)
			}
			data := e.get("secret", "creds")["data"].(map[string]any)
			if data["k"] != base64.StdEncoding.EncodeToString([]byte(newValue)) {
				t.Error("the write did not land")
			}
		})
	}
}
