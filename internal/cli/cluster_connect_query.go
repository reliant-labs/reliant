package cli

// What a control plane needs on a connected cluster to query through the env's
// forge query component (forge.DataAccess.component): the verbs the component
// checks, the API server's proxy to that one Service, and a short-lived token
// of its own identity for the component's audience. All of it is named, and
// none of it reads a Secret or opens a port-forward.

import (
	"encoding/json"

	"github.com/reliant-labs/forge/internal/bundle"
	"github.com/reliant-labs/forge/pkg/queryapi"
)

// queryGrant is where the env's component runs on the cluster being connected.
type queryGrant struct {
	// Namespace is the component's; Env the object name its rules use.
	Namespace, Env string
}

// queryGrantOf finds the component in the env's render on kubeContext, or nil
// when the env runs none there.
func queryGrantOf(stream, kubeContext string) (*queryGrant, error) {
	objs, err := bundle.ParseRenderedStream(stream)
	if err != nil {
		return nil, err
	}
	for _, o := range objs {
		if o.Kind != "ConfigMap" || o.Name != queryapi.ServiceName || !hasString(o.Clusters, kubeContext) {
			continue
		}
		data, _ := o.Body["data"].(map[string]any)
		raw, _ := data["config.json"].(string)
		var cfg struct {
			Env string `json:"env"`
		}
		if json.Unmarshal([]byte(raw), &cfg) != nil || cfg.Env == "" {
			continue
		}
		return &queryGrant{Namespace: o.Namespace, Env: cfg.Env}, nil
	}
	return nil, nil
}

// queryGrantObjects are the grant's Roles for the component: none when the env
// runs no component on this cluster, so a re-run prunes them once it is gone.
func (r connectRBAC) queryGrantObjects() []rbacObject {
	if r.Query == nil {
		return nil
	}
	name := r.bindingName() + "-query"
	grant := func(namespace string, rules []ruleSpec) []rbacObject {
		return []rbacObject{
			r.object("Role", namespace, name, map[string]any{"rules": rulesBody(rules)}),
			r.object("RoleBinding", namespace, name, map[string]any{
				"roleRef":  map[string]any{"apiGroup": "rbac.authorization.k8s.io", "kind": "Role", "name": name},
				"subjects": r.subjectBody(),
			}),
		}
	}
	component := []ruleSpec{
		{Ref: resourceRef{Group: queryapi.APIGroup, Resource: queryapi.Resource}, Names: []string{r.Query.Env},
			Verbs: []string{queryapi.VerbQuery, queryapi.VerbOnBehalf}},
		{Ref: resourceRef{Resource: "services/proxy"}, Names: []string{"https:" + queryapi.ServiceName + ":8443"},
			Verbs: []string{"create", "get"}},
	}
	ownToken := ruleSpec{Ref: resourceRef{Resource: "serviceaccounts/token"}, Names: []string{r.tokenServiceAccount()},
		Verbs: []string{"create"}}
	if r.Query.Namespace == r.TokenNamespace {
		return grant(r.TokenNamespace, append(component, ownToken))
	}
	return append(grant(r.Query.Namespace, component), grant(r.TokenNamespace, []ruleSpec{ownToken})...)
}
