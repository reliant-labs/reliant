package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cluster"
	"github.com/reliant-labs/forge/pkg/release"
)

type planOwners []string

func (p planOwners) NamespaceObjects(context.Context, string, string) ([]map[string]any, error) {
	out := make([]map[string]any, len(p))
	for i, d := range p {
		if err := json.Unmarshal([]byte(d), &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// In secret_checks = "declared" the plan's presence answers come from owners:
// proven is present, not written by the owner is missing, and anything else is
// left out as unverifiable.
func TestOwnerKeyGetterPresence(t *testing.T) {
	ready := func(name, key string) string {
		return `{"apiVersion":"external-secrets.io/v1","kind":"ExternalSecret","metadata":{"name":"` + name + `","generation":1},
			"spec":{"data":[{"secretKey":"` + key + `"}]},"status":{"syncedResourceVersion":"1-a","conditions":[{"type":"Ready","status":"True"}]}}`
	}
	at := []secretLocation{{Context: "prod", Namespace: "app"}}
	checks := []secretCheck{
		{Name: "ok", AnyOf: at, Keys: []string{"token"}},
		{Name: "short", AnyOf: at, Keys: []string{"token"}},
		{Name: "unknown", AnyOf: at},
	}
	got := clusterSecretPresence(context.Background(), checks,
		newOwnerKeyGetter(planOwners{ready("ok", "token"), ready("short", "other")}, checks))
	if present, ok := got["ok"]; !ok || !present {
		t.Errorf("ok: %v", got)
	}
	if present, ok := got["short"]; !ok || present {
		t.Errorf("short: %v", got)
	}
	if _, ok := got["unknown"]; ok {
		t.Errorf("unknown must be unverifiable: %v", got)
	}
}

type locatedPlanOwners map[secretLocation]planOwners

func (p locatedPlanOwners) NamespaceObjects(ctx context.Context, kctx, namespace string) ([]map[string]any, error) {
	return p[secretLocation{Context: kctx, Namespace: namespace}].NamespaceObjects(ctx, kctx, namespace)
}

func TestOwnerKeyGetterLocationRequirements(t *testing.T) {
	for _, crossCluster := range []bool{false, true} {
		a := secretLocation{Context: "prod", Namespace: "a"}
		b := secretLocation{Context: "prod", Namespace: "b"}
		if crossCluster {
			b = secretLocation{Context: "other", Namespace: "a"}
		}
		checks := []secretCheck{
			{Name: "shared", AnyOf: []secretLocation{a}, Keys: []string{"token"}},
			{Name: "shared", AnyOf: []secretLocation{b}, Keys: []string{"password"}},
		}
		pod := func(key string) planOwners {
			return planOwners{`{"kind":"Pod","spec":{"containers":[{"env":[{"valueFrom":{"secretKeyRef":{"name":"shared","key":"` + key + `"}}}]}]},"status":{"conditions":[{"type":"Ready","status":"True"}]}}`}
		}
		owners := locatedPlanOwners{a: pod("token"), b: pod("password")}
		getter := newOwnerKeyGetter(owners, checks)
		got := clusterSecretPresence(context.Background(), checks, getter)
		if present, ok := got["shared"]; !ok || !present {
			t.Errorf("crossCluster=%v: satisfied locations = %v", crossCluster, got)
		}

		// A Ready owner proves token missing in A. B's unverified
		// password requirement must not mask A's definite miss.
		owners[a] = planOwners{`{"apiVersion":"external-secrets.io/v1","kind":"ExternalSecret","metadata":{"name":"shared","generation":1},
			"spec":{"data":[{"secretKey":"other"}]},"status":{"syncedResourceVersion":"1-a","conditions":[{"type":"Ready","status":"True"}]}}`}
		// B is unverified, independently of A's definite missing key.
		delete(owners, b)
		getter = newOwnerKeyGetter(owners, checks)
		got = clusterSecretPresence(context.Background(), checks, getter)
		if present, ok := got["shared"]; !ok || present {
			t.Errorf("crossCluster=%v: missing location must prevail = %v", crossCluster, got)
		}

		// Expand every alternative of an AnyOf requirement too.
		checks = []secretCheck{{Name: "shared", AnyOf: []secretLocation{a, b}, Keys: []string{"password"}}}
		owners[b] = pod("password")
		got = clusterSecretPresence(context.Background(), checks, newOwnerKeyGetter(owners, checks))
		if present, ok := got["shared"]; !ok || !present {
			t.Errorf("crossCluster=%v: AnyOf satisfied in B = %v", crossCluster, got)
		}
	}
}

func TestPinnedStoreReadsTemplateOverride(t *testing.T) {
	entities := &KCLEntities{}
	for i, template := range []string{"first-{{ .token }}", "second-{{ .token }}"} {
		name := []string{"first", "second"}[i]
		entities.RequiredSecrets = append(entities.RequiredSecrets, ExternalSecretEntity{
			Name: name, Namespace: "app", Keys: []string{"token"}, ValueGroup: "credentials",
			Source: &StoreSourceEntity{
				RenderedStoreSource: release.RenderedStoreSource{
					Store: release.RenderedStore{Type: "openbao"},
					Data:  map[string]string{"token": "A", "unchanged": "A"}, Pin: map[string]int{"A": 2},
				},
				CreationPolicy: "Merge", Templates: map[string]string{"token": template},
			},
		})
	}
	required := requiredSecretsForPreflight(entities)
	for _, rs := range required {
		if _, ok := rs.StoreReads["token"]; ok || rs.StoreReads["unchanged"] != "openbao//A@2" {
			t.Errorf("only unchanged keys can prove equality: %v", rs.StoreReads)
		}
	}
	result, err := cluster.PreflightReport(context.Background(), cluster.PreflightOpts{
		Context: "prod", Owners: planOwners{}, RequiredSecrets: required,
		RequiredSecretContexts: []string{"prod"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(result.SecretWarnings, "\n"), `value-group "credentials": not verified for key(s) token`) {
		t.Errorf("template override must leave equality unverified: %v", result.SecretWarnings)
	}
}

func TestPinnedStoreReads(t *testing.T) {
	got := pinnedStoreReads(&StoreSourceEntity{RenderedStoreSource: release.RenderedStoreSource{
		Store: release.RenderedStore{Type: "openbao"},
		Data:  map[string]string{"pinned": "A", "floating": "B"},
		Pin:   map[string]int{"A": 2},
	}})
	if len(got) != 1 || got["pinned"] != "openbao//A@2" {
		t.Errorf("reads = %v", got)
	}
}

// The pre-record preflight of a real deploy may probe image pulls; a preview's
// may not.
func TestPreflightBeforeRecordProbesPullsOnlyForARealDeploy(t *testing.T) {
	real := runPromoteClientDeploy
	t.Cleanup(func() { runPromoteClientDeploy = real })
	var probed bool
	runPromoteClientDeploy = func(_ context.Context, _ string, o deployOptions) error {
		probed = o.probePulls
		return nil
	}
	preview := cluster.WithWritesFenced(context.Background(), "--plan writes nothing to any cluster")
	for _, tc := range []struct {
		name       string
		ctx        context.Context
		nonBinding bool
		want       bool
	}{
		{"real deploy", context.Background(), false, true},
		{"plan only", context.Background(), true, false},
		{"fenced preview", preview, false, false},
	} {
		if _, err := preflightBeforeRecord(tc.ctx, "prod", "v1", envLedger{}, promoteFollowOptions{}, tc.nonBinding); err != nil {
			t.Fatal(err)
		}
		if probed != tc.want {
			t.Errorf("%s: probePulls = %v, want %v", tc.name, probed, tc.want)
		}
	}
}
