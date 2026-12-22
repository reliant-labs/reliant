package cluster

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// poolersServed uses API discovery, not cluster-scoped CRD-object permissions.
// Discovery failures must never release a potentially reserved name.
func poolersServed(ctx context.Context, kctx string) (bool, error) {
	out, err := runChartJSON(ctx, kctx, []string{"api-resources", "--api-group=postgresql.cnpg.io", "-o", "name"}, nil)
	if err != nil {
		return false, fmt.Errorf("discover Pooler API: %w", err)
	}
	for _, name := range strings.Fields(string(out)) {
		if name == "poolers.postgresql.cnpg.io" {
			return true, nil
		}
	}
	return false, nil
}

// livePoolers is the optional, cluster-wide inventory used by post-rollout prune.
func livePoolers(ctx context.Context, kctx string) ([]liveChartObject, error) {
	served, err := poolersServed(ctx, kctx)
	if err != nil || !served {
		return nil, err
	}
	out, err := runChartJSON(ctx, kctx, []string{"get", "poolers.postgresql.cnpg.io", "-A", "-o", "json"}, nil)
	if err != nil {
		return nil, fmt.Errorf("list Poolers: %w", err)
	}
	var list struct {
		Items []liveChartObject `json:"items"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, fmt.Errorf("parse Poolers: %w", err)
	}
	return list.Items, nil
}

// A removed Pooler is pruned after a healthy rollout. Until it AND its
// controller-owned identities disappear, no apply may take those names over.
// This also protects leftovers while Kubernetes garbage collection is pending.
func guardLivePoolerNames(ctx context.Context, kctx, rendered string) error {
	// Forge Poolers use <database>-pooler-rw. Other names cannot take over
	// those identities and must not acquire CNPG or cross-namespace read needs.
	var candidates []ObjectRef
	seen := map[ObjectRef]bool{}
	for _, r := range ObjectRefsOf(rendered) {
		if r.Kind != "Deployment" && r.Kind != "Service" && r.Kind != "ServiceAccount" && r.Kind != "Cluster" {
			continue
		}
		if !strings.HasSuffix(r.Name, "-pooler-rw") {
			continue
		}
		r.Kind = ""
		if !seen[r] {
			seen[r] = true
			candidates = append(candidates, r)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	served, err := poolersServed(ctx, kctx)
	if err != nil {
		return err
	}
	for _, r := range candidates {
		if served {
			p, err := getChartObject(ctx, kctx, inventoryEntry{Kind: "Pooler", Group: "postgresql.cnpg.io", Namespace: r.Namespace, Name: r.Name})
			if err != nil {
				return err
			}
			if p != nil {
				return fmt.Errorf("name %s/%s is reserved by a live Pooler; remove pooling in a separate deploy and wait for its identities to disappear before reusing it", r.Namespace, r.Name)
			}
		}
		// Still check leftovers when the Pooler API is no longer served.
		for _, kind := range []string{"Service", "ServiceAccount", "Deployment"} {
			o, err := getChartObject(ctx, kctx, inventoryEntry{Kind: kind, Namespace: r.Namespace, Name: r.Name})
			if err != nil {
				return fmt.Errorf("read Pooler identity: %w", err)
			}
			if o == nil {
				continue
			}
			for _, raw := range o.Metadata.OwnerReferences {
				var ref struct{ APIVersion, Kind string }
				if err := json.Unmarshal(raw, &ref); err != nil {
					return err
				}
				if ref.Kind == "Pooler" && apiGroup(ref.APIVersion) == "postgresql.cnpg.io" {
					return fmt.Errorf("name %s/%s is still reserved by a Pooler-owned %s; wait for garbage collection before reusing it", o.Metadata.Namespace, o.Metadata.Name, o.Kind)
				}
			}
		}
	}
	return nil
}
