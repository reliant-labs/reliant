package cluster

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/yaml"
)

// databaseRecords is one namespace with a ManagedDatabase beside a workload
// and one without, under an env NetworkPolicy.
const databaseRecords = `output:
  network_policy:
    egress_ports: [443, 5432]
    telemetry_namespace: ""
    ingress_namespace: ""
%OPERATOR%  manifests:
  - apiVersion: forge.dev/v1alpha1
    kind: ManagedDatabase
    metadata:
      name: store
      namespace: shop
      labels: {forge.dev/cluster: k3d-shop, app.kubernetes.io/name: store}
    spec: {}
  - apiVersion: forge.dev/v1alpha1
    kind: ManagedDatabase
    metadata:
      name: archive
      namespace: shop
      labels: {forge.dev/cluster: k3d-shop, app.kubernetes.io/name: archive}
    spec: {}
  - apiVersion: forge.dev/v1alpha1
    kind: Workload
    metadata:
      name: api
      namespace: shop
      labels: {app.kubernetes.io/name: api, app.kubernetes.io/part-of: shop, forge.dev/cluster: k3d-shop, forge.dev/env: dev}
    spec: {kind: service, image: "localhost:5050/shop:dev", ports: [{name: http, port: 8080}]}
  - apiVersion: forge.dev/v1alpha1
    kind: Workload
    metadata:
      name: search
      namespace: search
      labels: {app.kubernetes.io/name: search, app.kubernetes.io/part-of: shop, forge.dev/cluster: k3d-shop, forge.dev/env: dev}
    spec: {kind: worker, image: "localhost:5050/shop:dev"}
`

func databasePolicies(t *testing.T, operator string) map[string]*networkingv1.NetworkPolicy {
	t.Helper()
	got, err := ExtractManifests([]byte(strings.Replace(databaseRecords, "%OPERATOR%", operator, 1)))
	if err != nil {
		t.Fatalf("ExtractManifests: %v", err)
	}
	out := map[string]*networkingv1.NetworkPolicy{}
	for _, doc := range splitDocs(got) {
		m, ok := parseDoc(doc)
		if ok && m.Kind == "NetworkPolicy" && strings.HasPrefix(m.Metadata.Name, "allow-database-") {
			var policy networkingv1.NetworkPolicy
			if err := yaml.UnmarshalStrict([]byte(doc), &policy); err != nil {
				t.Fatalf("decode NetworkPolicy: %v", err)
			}
			out[policy.Namespace+"/"+policy.Name] = &policy
		}
	}
	return out
}

// Under default-deny, CloudNativePG's instance could not reach the API server
// (it sat in Init) and the operator could not reach the instance on 8000.
func TestExtractManifests_EnvNetworkPolicyAdmitsManagedDatabases(t *testing.T) {
	got := databasePolicies(t, "")
	var names []string
	for name := range got {
		names = append(names, name)
	}
	slices.Sort(names)
	want := []string{"shop/allow-database-apiserver", "shop/allow-database-operator"}
	if !slices.Equal(names, want) {
		t.Fatalf("database policies = %v, want %v (and none where there is no database)", names, want)
	}
	assertDatabasePolicyBoundaries(t, got, "cnpg-system")
}

// assertDatabasePolicyBoundaries checks these grants, not the union with the
// namespace's other policies (which may independently allow workload traffic).
func assertDatabasePolicyBoundaries(t *testing.T, policies map[string]*networkingv1.NetworkPolicy, operatorNamespace string) {
	t.Helper()
	for _, name := range []string{"allow-database-apiserver", "allow-database-operator"} {
		policy := policies["shop/"+name]
		if policy == nil {
			t.Fatalf("missing %s", name)
		}
		selector, err := metav1.LabelSelectorAsSelector(&policy.Spec.PodSelector)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name string
			pod  labels.Set
			want bool
		}{
			{"instance", labels.Set{"cnpg.io/cluster": "store"}, true},
			{"second database", labels.Set{"cnpg.io/cluster": "archive"}, true},
			{"pooler", labels.Set{"cnpg.io/cluster": "store", "cnpg.io/podRole": "pooler"}, true},
			{"workload", labels.Set{"app.kubernetes.io/name": "api"}, false},
			{"unlabelled", labels.Set{}, false},
			{"undeclared database", labels.Set{"cnpg.io/cluster": "other"}, false},
		} {
			if got := selector.Matches(tc.pod); got != tc.want {
				t.Errorf("%s selects %s = %v, want %v", name, tc.name, got, tc.want)
			}
		}
	}

	api := policies["shop/allow-database-apiserver"].Spec
	if !slices.Equal(api.PolicyTypes, []networkingv1.PolicyType{networkingv1.PolicyTypeEgress}) || len(api.Ingress) != 0 || len(api.Egress) != 1 {
		t.Fatalf("API policy must grant only one egress rule: %+v", api)
	}
	wantTo := []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "0.0.0.0/0"}}}
	if !reflect.DeepEqual(api.Egress[0].To, wantTo) {
		t.Errorf("API destinations = %+v, want IPv4-only IPBlock without exceptions", api.Egress[0].To)
	}
	assertDatabasePorts(t, api.Egress[0].Ports, 443, 6443)

	operator := policies["shop/allow-database-operator"].Spec
	if !slices.Equal(operator.PolicyTypes, []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}) || len(operator.Egress) != 0 || len(operator.Ingress) != 1 {
		t.Fatalf("operator policy must grant only one ingress rule: %+v", operator)
	}
	rule := operator.Ingress[0]
	assertDatabasePorts(t, rule.Ports, 8000, 5432)
	if len(rule.From) != 1 {
		t.Fatalf("operator namespace and pod selectors must share one peer: %+v", rule.From)
	}
	peer := rule.From[0]
	if peer.NamespaceSelector == nil || peer.PodSelector == nil || peer.IPBlock != nil {
		t.Fatalf("operator peer must combine namespace and pod selectors only: %+v", peer)
	}
	ns, err := metav1.LabelSelectorAsSelector(peer.NamespaceSelector)
	if err != nil {
		t.Fatal(err)
	}
	pod, err := metav1.LabelSelectorAsSelector(peer.PodSelector)
	if err != nil {
		t.Fatal(err)
	}
	for _, namespace := range []string{operatorNamespace, "shop", "other", ""} {
		for _, name := range []string{"cloudnative-pg", "api", ""} {
			got := ns.Matches(labels.Set{"kubernetes.io/metadata.name": namespace}) && pod.Matches(labels.Set{"app.kubernetes.io/name": name})
			want := namespace == operatorNamespace && name == "cloudnative-pg"
			if got != want {
				t.Errorf("operator peer matches namespace=%q pod=%q: %v, want %v", namespace, name, got, want)
			}
		}
	}
}

func assertDatabasePorts(t *testing.T, ports []networkingv1.NetworkPolicyPort, numbers ...int32) {
	t.Helper()
	tcp := corev1.ProtocolTCP
	var want []networkingv1.NetworkPolicyPort
	for _, number := range numbers {
		port := intstr.FromInt32(number)
		want = append(want, networkingv1.NetworkPolicyPort{Protocol: &tcp, Port: &port})
	}
	// Exact equality also rejects wildcard/named/ranged ports and UDP grants.
	if !reflect.DeepEqual(ports, want) {
		t.Errorf("ports = %+v, want exactly TCP %v (no other ports or protocols)", ports, numbers)
	}
}

// An operator installed elsewhere is named; an empty namespace declares there
// is none to admit, and the instance still has to reach the API server.
func TestExtractManifests_DatabaseOperatorNamespace(t *testing.T) {
	elsewhere := databasePolicies(t, "    database_operator_namespace: db-system\n")
	assertDatabasePolicyBoundaries(t, elsewhere, "db-system")
	got := databasePolicies(t, "    database_operator_namespace: \"\"\n")
	if _, ok := got["shop/allow-database-operator"]; ok || got["shop/allow-database-apiserver"] == nil {
		t.Errorf("database policies = %v, want only the API server's", got)
	}
}
