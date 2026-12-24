package deploy

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

// WorkloadSpec.ConfigRead scopes the config-read defaults of a workload's
// namespaced Role. These pin its three promises: unset (or Namespace) renders
// exactly what forge always rendered, Named renders only the objects named,
// and every other rule (declared RBAC, an operator's lease and CRD rules) is
// untouched.

func configReadFixtures() []v1alpha1.Workload {
	rule := v1alpha1.PolicyRule{APIGroups: []string{"example.com"}, Resources: []string{"widgets"}, Verbs: []string{"list", "watch"}}
	return []v1alpha1.Workload{
		wl("api", v1alpha1.WorkloadSpec{Kind: v1alpha1.KindService, NamespacedRBAC: []v1alpha1.PolicyRule{rule}}),
		wl("sweeper", v1alpha1.WorkloadSpec{Kind: v1alpha1.KindWorker, ClusterRBAC: []v1alpha1.PolicyRule{rule}}),
		wl("manager", v1alpha1.WorkloadSpec{Kind: v1alpha1.KindOperator, Group: "example.com", CRDs: []string{"Widget"}}),
		wl("seed", v1alpha1.WorkloadSpec{Kind: v1alpha1.KindJob, Args: []string{"x"}, NamespacedRBAC: []v1alpha1.PolicyRule{rule}}),
	}
}

func renderJSON(t *testing.T, ws ...v1alpha1.Workload) string {
	t.Helper()
	var out []string
	for _, o := range render(t, v1alpha1.ProfileFull, ws...) {
		b, err := json.Marshal(o.Object)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, string(b))
	}
	return strings.Join(out, "\n")
}

// Unset and an explicit Namespace scope render byte for byte the same, and
// that render is the namespace-wide defaults (the golden suite pins the rest
// of the unset output: operator, worker, scaffold).
func TestConfigReadNamespaceScopeRendersTheDefaultsUnchanged(t *testing.T) {
	defaults := map[string]any{"apiGroups": []any{""}, "resources": []any{"configmaps", "secrets"}, "verbs": []any{"get", "list", "watch"}}
	for _, w := range configReadFixtures() {
		unset := renderJSON(t, w)
		explicit := w.DeepCopy()
		explicit.Spec.ConfigRead = &v1alpha1.ConfigRead{Scope: v1alpha1.ConfigReadNamespace}
		if got := renderJSON(t, *explicit); got != unset {
			t.Errorf("%s: scope Namespace renders differently from unset:\n%s\nwant\n%s", w.Name, got, unset)
		}
		o := objects(t, render(t, v1alpha1.ProfileFull, w))
		if got := get(o["Role/"+w.Name+"-role"], "rules", 0); !reflect.DeepEqual(got, defaults) {
			t.Errorf("%s: first Role rule = %v, want the namespace-wide defaults %v", w.Name, got, defaults)
		}
	}
}

// Named grants the default verbs on exactly the objects it names, one rule
// per resource, and nothing on any other ConfigMap or Secret. An operator
// keeps its lease and its CRD rules.
func TestConfigReadNamedGrantsOnlyTheNamedObjects(t *testing.T) {
	w := wl("manager", v1alpha1.WorkloadSpec{
		Kind: v1alpha1.KindOperator, Group: "example.com", CRDs: []string{"Widget"},
		ConfigRead: &v1alpha1.ConfigRead{Scope: v1alpha1.ConfigReadNamed, Secrets: []string{"tls-b", "tls-a"}, ConfigMaps: []string{"settings"}},
	})
	o := objects(t, render(t, v1alpha1.ProfileFull, w))
	verbs := []any{"get", "list", "watch"}
	want := []any{
		map[string]any{"apiGroups": []any{""}, "resources": []any{"configmaps"}, "verbs": verbs, "resourceNames": []any{"settings"}},
		map[string]any{"apiGroups": []any{""}, "resources": []any{"secrets"}, "verbs": verbs, "resourceNames": []any{"tls-a", "tls-b"}},
		map[string]any{"apiGroups": []any{"coordination.k8s.io"}, "resources": []any{"leases"}, "verbs": []any{"get", "list", "watch", "create", "update", "patch", "delete"}},
	}
	if got := get(o["Role/manager-role"], "rules"); !reflect.DeepEqual(got, want) {
		t.Errorf("Role rules = %v\nwant %v", got, want)
	}
	// No rule anywhere reaches a ConfigMap or Secret without naming it.
	for k, obj := range o {
		if !strings.HasPrefix(k, "Role/") && !strings.HasPrefix(k, "ClusterRole/") {
			continue
		}
		for _, r := range asSlice(get(obj, "rules")) {
			for _, res := range asSlice(get(r, "resources")) {
				if (res == "secrets" || res == "configmaps") && len(asSlice(get(r, "resourceNames"))) == 0 {
					t.Errorf("%s grants %v on every %s", k, get(r, "verbs"), res)
				}
			}
		}
	}
	if got := get(o["ClusterRole/manager-acme-prod-clusterrole"], "rules", 0, "resources"); !reflect.DeepEqual(got, []any{"widgets"}) {
		t.Errorf("the operator's CRD rules changed: %v", got)
	}
	if get(podOf(o["Deployment/manager"]), "automountServiceAccountToken") != true {
		t.Error("the operator lost its token")
	}
}

// Named with nothing named drops the read: a workload keeps its declared
// rules, an operator with no namespaced rule left renders an empty Role to
// revoke old grants, and a workload with no other RBAC gets an empty Role but no token.
func TestConfigReadNamedNoneReadsNothing(t *testing.T) {
	none := &v1alpha1.ConfigRead{Scope: v1alpha1.ConfigReadNamed}
	declared := v1alpha1.PolicyRule{APIGroups: []string{"example.com"}, Resources: []string{"widgets"}, Verbs: []string{"list"}}

	o := objects(t, render(t, v1alpha1.ProfileFull, wl("sweeper", v1alpha1.WorkloadSpec{
		Kind: v1alpha1.KindWorker, NamespacedRBAC: []v1alpha1.PolicyRule{declared}, ConfigRead: none,
	})))
	if got := get(o["Role/sweeper-role"], "rules"); !reflect.DeepEqual(got, []any{map[string]any{"apiGroups": []any{"example.com"}, "resources": []any{"widgets"}, "verbs": []any{"list"}}}) {
		t.Errorf("sweeper Role rules = %v, want only its declared rule", got)
	}

	f := false
	o = objects(t, render(t, v1alpha1.ProfileFull, wl("manager", v1alpha1.WorkloadSpec{
		Kind: v1alpha1.KindOperator, Group: "example.com", CRDs: []string{"Widget"}, LeaderElection: &f, ConfigRead: none,
	})))
	want := []string{"ClusterRole/manager-acme-prod-clusterrole", "ClusterRoleBinding/manager-acme-prod-clusterrolebinding", "Deployment/manager", "Role/manager-role", "RoleBinding/manager-rolebinding", "ServiceAccount/manager"}
	if got := keysOf(o); !reflect.DeepEqual(got, want) {
		t.Errorf("operator with no namespaced rule: objects = %v\nwant %v", got, want)
	}
	if got := get(o["Role/manager-role"], "rules"); !reflect.DeepEqual(got, []any{}) {
		t.Errorf("operator Role rules = %v, want an explicit empty list", got)
	}

	for _, kind := range []v1alpha1.WorkloadKind{v1alpha1.KindService, v1alpha1.KindWorker, v1alpha1.KindJob} {
		o = objects(t, render(t, v1alpha1.ProfileFull, wl("api", v1alpha1.WorkloadSpec{Kind: kind, ConfigRead: none, Args: []string{"run"}})))
		if got := get(o["Role/api-role"], "rules"); !reflect.DeepEqual(got, []any{}) {
			t.Errorf("%s Role rules = %v, want an explicit empty list", kind, got)
		}
		if o["RoleBinding/api-rolebinding"] == nil {
			t.Errorf("%s is missing its RoleBinding", kind)
		}
		if get(o["ServiceAccount/api"], "automountServiceAccountToken") != false {
			t.Errorf("%s with no RBAC must not mount a service account token", kind)
		}
		controller := o["Deployment/api"]
		if kind == v1alpha1.KindJob {
			for key, obj := range o {
				if strings.HasPrefix(key, "Job/api-") {
					controller = obj
				}
			}
		}
		if get(podOf(controller), "automountServiceAccountToken") != false {
			t.Errorf("%s with no RBAC must not mount a pod token", kind)
		}
	}
}

// Naming an object is itself a grant: a workload with no other RBAC gets the
// Role, its binding and its token, so the read it asked for works.
func TestConfigReadNamesAloneGrantTheRead(t *testing.T) {
	o := objects(t, render(t, v1alpha1.ProfileFull, wl("api", v1alpha1.WorkloadSpec{
		Kind: v1alpha1.KindService, ConfigRead: &v1alpha1.ConfigRead{Scope: v1alpha1.ConfigReadNamed, Secrets: []string{"api-tls"}},
	})))
	if got := get(o["Role/api-role"], "rules"); !reflect.DeepEqual(got, []any{
		map[string]any{"apiGroups": []any{""}, "resources": []any{"secrets"}, "verbs": []any{"get", "list", "watch"}, "resourceNames": []any{"api-tls"}},
	}) {
		t.Errorf("Role rules = %v", got)
	}
	if o["RoleBinding/api-rolebinding"] == nil || get(podOf(o["Deployment/api"]), "automountServiceAccountToken") != true {
		t.Error("a named read needs its binding and token")
	}
}
