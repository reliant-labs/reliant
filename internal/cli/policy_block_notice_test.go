package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/credentials"
	"github.com/reliant-labs/forge/pkg/release"
)

// policyOf is the default delivery policy changed by edit, as the render
// resolves a declared block.
func policyOf(edit func(*release.ShapeDeliveryPolicy)) *release.ShapeDeliveryPolicy {
	p := release.DefaultDeliveryPolicy()
	if edit != nil {
		edit(&p)
	}
	return &p
}

// TestRenderWarnsOfAPolicyBlockItDoesNotRecord: `forge env render`'s notes say
// so for a block with only defaults, and nothing for any other env.
func TestRenderWarnsOfAPolicyBlockItDoesNotRecord(t *testing.T) {
	dora := func(p *release.ShapeDeliveryPolicy) {
		p.Dora = &release.ShapeDoraPolicy{CountAsFailure: []string{"rollback"}, FailureWindow: "24h"}
	}
	for name, tc := range map[string]struct {
		e    *KCLEntities
		warn bool
	}{
		"only defaults":    {&KCLEntities{ControlPlane: &ControlPlaneEntity{}, DeliveryPolicy: policyOf(nil)}, true},
		"no block":         {&KCLEntities{ControlPlane: &ControlPlaneEntity{}}, false},
		"scaffolded block": {&KCLEntities{ControlPlane: &ControlPlaneEntity{}, DeliveryPolicy: policyOf(dora)}, false},
		"no control plane": {&KCLEntities{DeliveryPolicy: policyOf(nil)}, false},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			writeDeclarationRenderNotices(&out, "prod", tc.e)
			got := out.String()
			if !tc.warn {
				if strings.Contains(got, "delivery_policy block") {
					t.Fatalf("warned: %s", got)
				}
				return
			}
			for _, want := range []string{"Warning: env prod's delivery_policy block", "does not record", "only audits", `warn_severity = "medium"`} {
				if strings.Count(got, want) != 1 {
					t.Errorf("want %q once in: %s", want, got)
				}
			}
		})
	}
}

// TestDeployWarnsOfAPolicyBlockItDoesNotRecord: a deploy says it once, and goes
// on. A release whose bundle sealed a policy is not warned about the
// checkout's block.
func TestDeployWarnsOfAPolicyBlockItDoesNotRecord(t *testing.T) {
	sealed := releaseShape("api", release.UnitApplierHub)
	sealed.DeliveryPolicy = policyOf(func(p *release.ShapeDeliveryPolicy) { p.VulnGate.WarnSeverity = "medium" })
	for name, tc := range map[string]struct {
		shape release.Shape
		block *release.ShapeDeliveryPolicy
		warn  int
	}{
		"only defaults":              {releaseShape("api", release.UnitApplierHub), policyOf(nil), 1},
		"no block":                   {releaseShape("api", release.UnitApplierHub), nil, 0},
		"the release sealed a block": {sealed, policyOf(nil), 0},
	} {
		t.Run(name, func(t *testing.T) {
			plane := newDeclarationPlane()
			withDeclarationPlane(t, plane, tc.shape, commitOf("a"))
			noteBundleRecorded(t, "v1.0.0", plane.recordBundle(t, "v1.0.0", tc.shape, release.Provenance{Commit: commitOf("a")}))
			e := prodBoundTo("")
			e.DeliveryPolicy = tc.block
			var err error
			out := captureStdout(t, func() {
				_, err = declareForPromotion(context.Background(), "prod", "v1.0.0", envLedger{Hosted: true, Rendered: e}, nil)
			})
			if err != nil {
				t.Fatalf("the deploy was stopped: %v", err)
			}
			if n := strings.Count(out, "delivery_policy block"); n != tc.warn {
				t.Errorf("warned %d time(s), want %d:\n%s", n, tc.warn, out)
			}
			if _, ok := plane.declared(t); !ok {
				t.Error("nothing was declared")
			}
		})
	}
}

// TestDeployJSONWithAnUnrecordedPolicyBlock: `forge env deploy prod v2 --json`
// against a control plane. The warning goes to stderr, and stdout is the one
// document.
func TestDeployJSONWithAnUnrecordedPolicyBlock(t *testing.T) {
	if testing.Short() {
		t.Skip("drives the deploy path end to end; skipped in -short")
	}
	path := isolatedCredentials(t)
	t.Setenv(cloud.DefaultTokenEnv, "")
	t.Setenv("FORGE_CREDENTIAL_HELPER", "")
	fake := newFakeDeployService(map[string]string{"prod": "env-prod-uuid"})
	stubHostedBundleRegistry(t, fake)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/controlplane.v1.DeployService/ResolveHostedProject" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"orgId": "acme", "projectId": "project-acme", "name": "deployall"})
			return
		}
		fake.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	store := hostedLedger(cloud.NewClient(cloud.Endpoint{Env: "prod", URL: srv.URL, TokenEnv: "T"}, cloud.Credential{Token: "rlat_test"}),
		srv.URL, "deployall", deploytarget.HostedEnvPersistent).Bindings.(*hostedStore)
	r := ociRelease("v2", map[string]string{deployTestImage: sha("1")})
	r.SetProvenance(deployTestProvenance())
	if _, err := store.Cut(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if err := credentials.Store(path, srv.URL, cloud.HumanClientID, credentials.Credential{Kind: "human", Token: "human"}); err != nil {
		t.Fatal(err)
	}
	dir := deployAllProject(t)
	t.Chdir(dir)
	// Declared, so its ledger is the control plane; the render is the fixture's.
	mainK := filepath.Join(dir, "deploy", "kcl", "prod", "main.k")
	if err := os.MkdirAll(filepath.Dir(mainK), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mainK, []byte("import forge\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	block, err := json.Marshal(policyOf(nil))
	if err != nil {
		t.Fatal(err)
	}
	stubDeployCheckout(t, deployTestProvenance(), strings.Replace(deployTestEnvRender, `"output":{`,
		`"output":{"control_plane":{"type":"control_plane","endpoint":"`+srv.URL+`"},"delivery_policy":`+string(block)+`,`, 1))
	plane := newDeclarationPlane()
	withDeclarationPlane(t, plane, releaseShape("api", release.UnitApplierForge), commitOf("a"))
	withProjectName(t, "deployall")
	old := runPromoteClientDeploy
	runPromoteClientDeploy = func(context.Context, string, deployOptions) error { return nil }
	t.Cleanup(func() { runPromoteClientDeploy = old })

	f := deployCmdFlags{jsonOut: true}
	f.promote.version, f.promote.yes, f.promote.run.None = "v2", true, true
	stdout, stderr := captureStdoutAndStderr(t, func() { err = dispatchDeployCmd(context.Background(), "prod", f) })
	if err != nil {
		t.Fatalf("deploy: %v\nstderr:\n%s", err, stderr)
	}
	requireOneJSONDocument(t, stdout)
	if n := strings.Count(stderr, "delivery_policy block"); n != 1 {
		t.Errorf("stderr has the warning %d time(s), want 1:\n%s", n, stderr)
	}
}
