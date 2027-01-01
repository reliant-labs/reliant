package cli

import (
	"strings"
	"testing"
)

// --dry-run prints the rules of every Role and ClusterRole the render
// declares on the cluster, and who applies each.
func TestDeclaredRolesOf(t *testing.T) {
	stream := "# cluster: k\n# unit: base\napiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata:\n  name: forge-ml-remediation-observe\n  labels: {forge.dev/unit: base}\n" +
		"rules:\n- apiGroups: [\"\"]\n  resources: [nodes, pods]\n  verbs: [get, list, watch]\n---\n" +
		"# cluster: k\napiVersion: rbac.authorization.k8s.io/v1\nkind: Role\nmetadata:\n  name: forge-ml-remediator\n  namespace: forge-ml-remediation\n" +
		"rules:\n- apiGroups: [coordination.k8s.io]\n  resources: [leases]\n  resourceNames: [forge-ml-remediator]\n  verbs: [get, update]\n---\n" +
		"# cluster: other\napiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata:\n  name: elsewhere\nrules: []\n"
	roles, err := declaredRolesOf(stream, "k", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(roles) != 2 || roles[0].Kind != "ClusterRole" || roles[1].Namespace != "forge-ml-remediation" {
		t.Fatalf("roles = %+v", roles)
	}
	var b strings.Builder
	writeDeclaredRoles(&b, roles)
	for _, want := range []string{
		"ClusterRole forge-ml-remediation-observe",
		"get,list,watch: core/nodes core/pods",
		"Role forge-ml-remediation/forge-ml-remediator",
		"get,update: coordination.k8s.io/leases (only forge-ml-remediator)",
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, b.String())
		}
	}
	if strings.Contains(b.String(), "elsewhere") {
		t.Error("a role on another cluster was printed")
	}
	var empty strings.Builder
	writeDeclaredRoles(&empty, nil)
	if empty.Len() != 0 {
		t.Error("no roles printed a header")
	}
}
