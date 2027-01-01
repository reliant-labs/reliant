package cluster

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/reliant-labs/forge/pkg/deploy"
	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// Replay the actual apply payloads without pruning: even an unstamped Role
// must lose its broad config read on both full and targeted deploys.
func TestApply_ConfigReadNamedEmptyRevokesPreviousRole(t *testing.T) {
	testkit.Slow(t, "drives a fake kubectl through shell subprocesses")
	for _, tc := range []struct {
		name       string
		kind       v1alpha1.WorkloadKind
		configRead *v1alpha1.ConfigRead
	}{
		{name: "worker", kind: v1alpha1.KindWorker},
		{name: "operator", kind: v1alpha1.KindOperator},
		{name: "worker-secret-only", kind: v1alpha1.KindWorker, configRead: &v1alpha1.ConfigRead{Scope: v1alpha1.ConfigReadNamed, Secrets: []string{"credentials"}}},
		{name: "worker-configmap-only", kind: v1alpha1.KindWorker, configRead: &v1alpha1.ConfigRead{Scope: v1alpha1.ConfigReadNamed, ConfigMaps: []string{"settings"}}},
	} {
		for _, targeted := range []bool{false, true} {
			name := tc.name
			if targeted {
				name += "-targeted"
			}
			t.Run(name, func(t *testing.T) {
				calls := fakeGateKubectl(t, jobCompletes, "reader")
				f := false
				w := v1alpha1.Workload{Spec: v1alpha1.WorkloadSpec{
					Kind: tc.kind, Image: "example.com/reader:v1", ConfigRead: tc.configRead,
				}}
				if tc.configRead == nil {
					w.Spec.ClusterRBAC = []v1alpha1.PolicyRule{{APIGroups: []string{"example.com"}, Resources: []string{"widgets"}, Verbs: []string{"list"}}}
				}
				w.Name = "reader"
				if tc.kind == v1alpha1.KindOperator {
					w.Spec.LeaderElection = &f
				}
				opts := gateOpts(RolloutWait)
				if targeted {
					opts.Targets = []string{w.Name}
				}
				apply := func() {
					t.Helper()
					objs, err := deploy.RenderWorkloads([]v1alpha1.Workload{w}, v1alpha1.ProfileFull, deploy.Context{Namespace: opts.Namespace, PartOf: "app"})
					if err != nil {
						t.Fatal(err)
					}
					var docs []string
					for _, obj := range objs {
						b, err := yaml.Marshal(obj.Object)
						if err != nil {
							t.Fatal(err)
						}
						docs = append(docs, string(b))
					}
					stream := strings.Join(docs, docDelimiter)
					if targeted {
						stream = SelectManifestsByGroup(stream, opts.Targets)
					}
					if err := applyRendered(context.Background(), opts, stream); err != nil {
						t.Fatal(err)
					}
				}
				// Model persisted Role state from non-dry-run apply requests. Missing
				// objects are deliberately retained, exactly as without pruning.
				var rules any
				consumed := 0
				replay := func() {
					t.Helper()
					got := calls()
					for _, c := range got[consumed:] {
						if !c.IsApply() || strings.Contains(c.Args, "--dry-run") {
							continue
						}
						for _, doc := range strings.Split(c.Stdin, docDelimiter) {
							var obj map[string]any
							if err := yaml.Unmarshal([]byte(doc), &obj); err != nil {
								t.Fatal(err)
							}
							if obj["kind"] == "Role" {
								rules = obj["rules"]
							}
						}
					}
					consumed = len(got)
				}
				apply()
				replay()
				initial := map[string]any{"apiGroups": []any{""}, "resources": []any{"configmaps", "secrets"}, "verbs": []any{"get", "list", "watch"}}
				if tc.configRead != nil {
					if len(tc.configRead.Secrets) > 0 {
						initial["resources"] = []any{"secrets"}
						initial["resourceNames"] = []any{"credentials"}
					} else {
						initial["resources"] = []any{"configmaps"}
						initial["resourceNames"] = []any{"settings"}
					}
				}
				if !reflect.DeepEqual(rules, []any{initial}) {
					t.Fatalf("initial applied Role rules = %v, want %v", rules, initial)
				}
				w.Spec.ConfigRead = &v1alpha1.ConfigRead{Scope: v1alpha1.ConfigReadNamed}
				apply()
				replay()
				if !reflect.DeepEqual(rules, []any{}) {
					t.Fatalf("persisted Role rules = %v, want explicit empty list revoking all config read", rules)
				}
			})
		}
	}
}
