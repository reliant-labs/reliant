package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/pkg/alerting"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/testkit"
)

func TestComposeSealRunbookURLs(t *testing.T) {
	testkit.Slow(t, "execs git to capture composition provenance")
	t.Setenv(cloud.ConsoleURLEnv, "")
	dir := t.TempDir()
	initGitRepo(t, dir, map[string]string{
		"forge.yaml":             "name: shop\nmonitoring:\n  console_url: https://console.example.com/\n",
		"deploy/kcl/prod/main.k": "output = {manifests = []}\n",
	})
	t.Chdir(dir)
	previousRender, previousRecorder := renderKCLRawHook, bundleRecorderForEnv
	t.Cleanup(func() { renderKCLRawHook, bundleRecorderForEnv = previousRender, previousRecorder })
	renderKCLRawHook = func(context.Context, string, string, ...string) ([]byte, error) {
		return []byte(`{"output":{"control_plane":{"endpoint":"https://api.example.com"},"observability":{"enabled":true,"alerts":{"rules":[{"alert":"OrdersBacklog","expr":"SELECT 1 AS value","enabled":true,"labels":{"severity":"warning"}},{"alert":"OwnPage","expr":"SELECT 1 AS value","enabled":true,"labels":{"severity":"warning"},"annotations":{"runbook_url":"https://wiki/own"}}]}}}}`), nil
	}
	source := release.Source{Repo: "github.com/acme/shop", Commit: gitOut(t, dir, "rev-parse", "HEAD")}
	artifact := release.SnapshotArtifact{Kind: release.KindOCI, Location: "registry.test/shop", Content: "sha256:" + strings.Repeat("a", 64), Platforms: []string{"linux/amd64"}, Origin: release.ArtifactOrigin{Release: "v1", Source: &source}}
	id, err := release.ArtifactIdentity(artifact)
	if err != nil {
		t.Fatal(err)
	}
	key := release.ConsumerKey{Workload: "build"}
	candidate := release.Snapshot{
		Schema: release.SnapshotSchema, Project: "shop", Environment: "prod", Source: source,
		PolicyDigest: compositionPolicyDigest(), Artifacts: map[release.ArtifactID]release.SnapshotArtifact{id: artifact},
		Consumers: []release.Consumer{{Key: key, DependenciesDeclared: true, Slots: []string{"build-only"}}},
		Selected:  []release.ConsumerKey{key}, Closure: []release.ConsumerKey{key},
		Bindings:  []release.ConsumerBinding{{Consumer: key, Slot: "build-only", Artifact: id}},
		Decisions: []release.CompositionDecision{{Consumer: key, Action: "build", Reason: "bootstrap"}},
	}
	for _, servesView := range []bool{false, true} {
		name := "without runbook view"
		if servesView {
			name = "with runbook view"
		}
		t.Run(name, func(t *testing.T) {
			features := release.BundleDocFeatures()
			if servesView {
				features = append(features, release.CapabilityServesRunbookView)
			}
			caller := &fakeDSOTCaller{replies: map[string]any{procDeployCapabilities: map[string]any{"bundleDocumentFeatures": features}}}
			bundleRecorderForEnv = func(context.Context, string, string, envLedger) (bundleRecorder, error) {
				return hostedRecordStoreFor(caller, "shop"), nil
			}
			entities := &KCLEntities{}
			opts := buildOptions{env: "prod", release: "v1", composition: &compositionRun{Ledger: envLedger{Hosted: true}, Selected: candidate.Selected, Entities: entities}}
			seal, err := composeSeal(context.Background(), &config.ProjectConfig{Name: "shop"}, entities, opts, candidate, bundleTestNow)
			if err != nil {
				t.Fatal(err)
			}
			alerts := seal.built.Doc.Shape.Alerts
			if len(alerts) != 2 {
				t.Fatalf("sealed alerts = %+v, want two rules", alerts)
			}
			for _, a := range alerts {
				want := ""
				if a.Alert == "OwnPage" {
					want = "https://wiki/own"
				} else if servesView {
					want = "https://console.example.com/forge/p/shop/observability/runbooks?alert=OrdersBacklog&env=prod"
				}
				if got := a.Annotations[alerting.AnnotationRunbookURL]; got != want {
					t.Errorf("%s runbook_url = %q, want %q", a.Alert, got, want)
				}
			}
		})
	}
}
