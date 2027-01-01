package cli

// The rules of every Role and ClusterRole the env's render declares on the
// cluster, printed by `connect --dry-run` (docs/proposals/ml-remediation.md
// §4.4 and §7.2). The apply grant above them says what the HUB may write;
// these say what the render's own workloads will hold once it applies them,
// such as the ML remediation executor's observe and act roles. Granting the
// apply identity escalate and bind on those exact names is what lets the hub
// install them, so the owner reads them here before re-running connect.
// Output only: no flag changes.

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/bundle"
)

// declaredRole is one Role or ClusterRole of the render, and who applies it.
type declaredRole struct {
	Kind      string
	Namespace string
	Name      string
	// Hub is true when the hub converges it (its unit is hub-converged);
	// false when `forge env deploy` applies it with the owner's context.
	Hub   bool
	Rules []string
}

// declaredRolesOf reads the render stream's Roles and ClusterRoles on
// kubeContext, sorted by kind, namespace and name.
func declaredRolesOf(stream, kubeContext string, hubUnits []string) ([]declaredRole, error) {
	objs, err := bundle.ParseRenderedStream(stream)
	if err != nil {
		return nil, err
	}
	hub := map[string]bool{}
	for _, u := range hubUnits {
		hub[u] = true
	}
	var out []declaredRole
	for _, o := range objs {
		if (o.Kind != "Role" && o.Kind != "ClusterRole") || !hasString(o.Clusters, kubeContext) {
			continue
		}
		if g, _ := apiGroupOf(o.APIVersion); g != "rbac.authorization.k8s.io" {
			continue
		}
		r := declaredRole{Kind: o.Kind, Namespace: o.Namespace, Name: o.Name, Hub: hub[objectUnit(o.Body)]}
		rules, _ := o.Body["rules"].([]any)
		for _, raw := range rules {
			if m, ok := raw.(map[string]any); ok {
				r.Rules = append(r.Rules, formatDeclaredRule(m))
			}
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Kind != b.Kind {
			return a.Kind == "ClusterRole"
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.Name < b.Name
	})
	return out, nil
}

// formatDeclaredRule renders one rule as "verbs: group/resources [names]".
func formatDeclaredRule(m map[string]any) string {
	list := func(k string) []string {
		var s []string
		raw, _ := m[k].([]any)
		for _, v := range raw {
			if str, ok := v.(string); ok {
				s = append(s, str)
			}
		}
		return s
	}
	var res []string
	groups := list("apiGroups")
	for _, r := range list("resources") {
		for _, g := range groups {
			if g == "" {
				g = "core"
			}
			res = append(res, g+"/"+r)
		}
	}
	if urls := list("nonResourceURLs"); len(urls) > 0 {
		res = append(res, urls...)
	}
	line := strings.Join(list("verbs"), ",") + ": " + strings.Join(res, " ")
	if names := list("resourceNames"); len(names) > 0 {
		line += " (only " + strings.Join(names, ", ") + ")"
	}
	return line
}

// writeDeclaredRoles prints the declared roles' rules under the diff.
func writeDeclaredRoles(out io.Writer, roles []declaredRole) {
	if len(roles) == 0 {
		return
	}
	fmt.Fprintf(out, "\nRoles and ClusterRoles the env's render declares on this cluster (what its workloads will hold):\n")
	for _, r := range roles {
		who := "applied by the hub"
		if !r.Hub {
			who = "applied by `forge env deploy`"
		}
		where := r.Name
		if r.Namespace != "" {
			where = r.Namespace + "/" + r.Name
		}
		fmt.Fprintf(out, "  %s %s (%s)\n", r.Kind, where, who)
		if len(r.Rules) == 0 {
			fmt.Fprintf(out, "    (no rules)\n")
		}
		for _, rule := range r.Rules {
			fmt.Fprintf(out, "    - %s\n", rule)
		}
	}
}
