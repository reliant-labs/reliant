package cli

import (
	"slices"
	"strings"
	"testing"
)

const queryGrantStream = `# cluster: gke-prod
apiVersion: v1
kind: ConfigMap
metadata:
  name: forge-query
  namespace: shop-prod
data:
  config.json: '{"schema":"forge.query.config/v1","env":"prod"}'
`

// A connected cluster's identity gets exactly what querying through the
// component takes: the verbs on this env, the proxy to that Service and a
// token of its own. Nothing about Secrets or port-forwards.
func TestConnectGrantsTheQueryComponent(t *testing.T) {
	q, err := queryGrantOf(queryGrantStream, "gke-prod")
	if err != nil || q == nil || q.Namespace != "shop-prod" || q.Env != "prod" {
		t.Fatalf("component = %+v, %v", q, err)
	}
	if other, err := queryGrantOf(queryGrantStream, "gke-other"); err != nil || other != nil {
		t.Fatalf("a component on another cluster was granted: %+v, %v", other, err)
	}

	r := connectRBAC{ClusterName: "vke", Env: "prod", TokenNamespace: connectTokenNamespace, Plan: grantPlan{Empty: true}, Query: q}
	var got []string
	for _, o := range r.grantObjects() {
		got = append(got, o.ref())
		if o.Kind != "Role" {
			continue
		}
		text := o.yaml()
		for _, never := range []string{"secrets", "portforward", "pods"} {
			if strings.Contains(text, never) {
				t.Errorf("%s grants %s:\n%s", o.ref(), never, text)
			}
		}
		switch o.Namespace {
		case "shop-prod":
			for _, want := range []string{"query.forge.dev", "environments", "dbquery-onbehalf", "services/proxy", "https:forge-query:8443"} {
				if !strings.Contains(text, want) {
					t.Errorf("%s lacks %s:\n%s", o.ref(), want, text)
				}
			}
		case connectTokenNamespace:
			if !strings.Contains(text, "serviceaccounts/token") || !strings.Contains(text, r.tokenServiceAccount()) {
				t.Errorf("%s does not let the identity mint its own token:\n%s", o.ref(), text)
			}
		}
	}
	name := r.bindingName() + "-query"
	want := []string{
		"Role " + connectTokenNamespace + "/" + name, "Role shop-prod/" + name,
		"RoleBinding " + connectTokenNamespace + "/" + name, "RoleBinding shop-prod/" + name,
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("objects %v, want %v", got, want)
	}

	r.Query = nil
	if objs := r.grantObjects(); len(objs) != 0 {
		t.Errorf("an env with no component is granted %v", objs)
	}
}
