package deploy

import (
	"fmt"
	"slices"
	"sort"

	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

// AdminPortRoutes finds every object in manifests that routes traffic to an
// internal admin listener: a Gateway API route (HTTPRoute, GRPCRoute,
// TLSRoute, TCPRoute) whose backendRef names one of services on adminPort, or
// an Ingress whose backend names one of them on adminPort or on the port named
// v1alpha1.AdminPortName. services are the Services that carry an admin port
// (the workloads of an env that enables admin actions); a backend naming any
// other Service is not judged, since only these Services have the port.
//
// It returns one line per offending object ("HTTPRoute acme/admin → api:9444"),
// sorted; empty when nothing routes the port. forge's render refuses a declared
// route on its own (kcl/lib/gateway.k); this catches the ones it cannot see,
// such as raw forge.Manifests, and lets a control plane hold a bundle to the
// same rule.
func AdminPortRoutes(manifests []map[string]any, adminPort int, services []string) []string {
	if adminPort <= 0 || len(services) == 0 {
		return nil
	}
	var out []string
	for _, m := range manifests {
		kind, _ := m["kind"].(string)
		meta, _ := m["metadata"].(map[string]any)
		name, _ := meta["name"].(string)
		ns, _ := meta["namespace"].(string)
		where := kind + " " + name
		if ns != "" {
			where = kind + " " + ns + "/" + name
		}
		for _, b := range routeBackends(kind, m) {
			if !slices.Contains(services, b.service) {
				continue
			}
			if b.port == adminPort || b.portName == v1alpha1.AdminPortName {
				port := b.portName
				if port == "" {
					port = fmt.Sprint(b.port)
				}
				out = append(out, fmt.Sprintf("%s → %s:%s", where, b.service, port))
			}
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// routeBackend is one Service backend a route object sends traffic to.
type routeBackend struct {
	service  string
	port     int
	portName string
}

// routeBackends reads the Service backends of a route object of kind.
func routeBackends(kind string, m map[string]any) []routeBackend {
	spec, _ := m["spec"].(map[string]any)
	var out []routeBackend
	switch kind {
	case "HTTPRoute", "GRPCRoute", "TLSRoute", "TCPRoute", "UDPRoute":
		for _, r := range anyList(spec["rules"]) {
			rule, _ := r.(map[string]any)
			for _, ref := range anyList(rule["backendRefs"]) {
				br, _ := ref.(map[string]any)
				if k, _ := br["kind"].(string); k != "" && k != "Service" {
					continue
				}
				svc, _ := br["name"].(string)
				out = append(out, routeBackend{service: svc, port: anyInt(br["port"])})
			}
		}
	case "Ingress":
		add := func(backend any) {
			b, _ := backend.(map[string]any)
			s, _ := b["service"].(map[string]any)
			if s == nil {
				return
			}
			svc, _ := s["name"].(string)
			p, _ := s["port"].(map[string]any)
			portName, _ := p["name"].(string)
			out = append(out, routeBackend{service: svc, port: anyInt(p["number"]), portName: portName})
		}
		add(spec["defaultBackend"])
		for _, r := range anyList(spec["rules"]) {
			rule, _ := r.(map[string]any)
			h, _ := rule["http"].(map[string]any)
			for _, p := range anyList(h["paths"]) {
				path, _ := p.(map[string]any)
				add(path["backend"])
			}
		}
	}
	return out
}

func anyList(v any) []any {
	l, _ := v.([]any)
	return l
}

func anyInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	}
	return 0
}
