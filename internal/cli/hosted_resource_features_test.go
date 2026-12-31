package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/bundle"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
)

type resourceFeatureClient struct {
	doc   string
	calls []string
}

func (c *resourceFeatureClient) Call(_ context.Context, proc string, _, out any) error {
	c.calls = append(c.calls, proc)
	return json.Unmarshal([]byte(c.doc), out)
}

func linkedSnapshotResource() release.SnapshotResource {
	return release.SnapshotResource{Key: release.ResourceKey{Group: "forge.dev", Kind: "StaticSite"}, Spec: []byte("apiVersion: forge.dev/v1alpha1\nkind: StaticSite\nspec:\n  wellKnown:\n    assetlinks.json: '[]'\n")}
}

func TestSnapshotResourceFeatures_FrozenStaticSiteRequiresServingSupport(t *testing.T) {
	for _, tc := range []struct {
		doc string
		ok  bool
	}{
		{`{}`, false},
		{`{"bundleDocumentFeatures":["static-site-well-known"]}`, false},
		{`{"resourceFeatures":["static-site-well-known"]}`, true},
	} {
		c := &resourceFeatureClient{doc: tc.doc}
		err := requireSnapshotResourceFeatures(context.Background(), c, []release.SnapshotResource{linkedSnapshotResource()})
		if (err == nil) != tc.ok {
			t.Fatalf("%s: %v", tc.doc, err)
		}
		if len(c.calls) != 1 || c.calls[0] != deploytarget.ProcDeployCapabilities {
			t.Fatalf("calls=%v", c.calls)
		}
	}
	c := &resourceFeatureClient{}
	if err := requireSnapshotResourceFeatures(context.Background(), c, nil); err != nil || len(c.calls) > 0 {
		t.Fatalf("empty legacy inventory: %v, %v", c.calls, err)
	}
}

// hostedWellKnownBundle is a hosted-only env whose one static site, "web",
// serves a bound site release and carries per-env well-known files in its spec:
// the record a hosted frontend with a mobile app's association files seals.
func hostedWellKnownBundle(t *testing.T) bundle.Bundle {
	t.Helper()
	src := release.Source{Repo: "github.com/acme/shop", Ref: "main", Commit: strings.Repeat("a", 40)}
	site := release.SnapshotArtifact{Kind: release.KindOCI, Location: "registry.test/shop/web/static.v1", Content: layerTestDigest("c"),
		Origin: release.ArtifactOrigin{Release: "v1", Source: &src}}
	id, err := release.ArtifactIdentity(site)
	if err != nil {
		t.Fatal(err)
	}
	web := release.ConsumerKey{Cluster: release.BundleHostedCluster, Workload: "web"}
	decl := release.Snapshot{
		Schema: release.SnapshotSchema, Project: "shop", Environment: "prod", Source: src, PolicyDigest: layerTestDigest("b"),
		Artifacts: map[release.ArtifactID]release.SnapshotArtifact{id: site},
		Consumers: []release.Consumer{{DependenciesDeclared: true, Key: web, Slots: []string{"frontend"}}},
		Selected:  []release.ConsumerKey{web}, Closure: []release.ConsumerKey{web},
		Bindings:  []release.ConsumerBinding{{Consumer: web, Slot: "frontend", Artifact: id}},
		Decisions: []release.CompositionDecision{{Consumer: web, Action: "build", Reason: "bootstrap"}},
	}
	in := bundle.BuildInput{
		Project: "shop", Env: "prod", Release: "v1",
		Provenance: release.Provenance{Repo: src.Repo, Commit: src.Commit, ForgeVersion: "test"},
		Shape:      bundle.ShapeInput{Kind: release.EnvPersistent, Clusters: []string{release.BundleHostedCluster}},
		CreatedAt:  time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	}
	in.Shape.Manifests = "# cluster: " + release.BundleHostedCluster + "\napiVersion: forge.dev/v1alpha1\nkind: StaticSite\nmetadata:\n  name: web\n  namespace: shop\n" +
		"  annotations:\n    forge.dev/release-owners: '[\"web\"]'\nspec:\n  releaseRepository: " + site.Location + "\n  liveDigest: " + site.Content +
		"\n  wellKnown:\n    assetlinks.json: '[]'\n---\n"
	s, err := bundle.SnapshotInventory(context.Background(), in, decl)
	if err != nil {
		t.Fatal(err)
	}
	in.Snapshot = &s
	built, err := bundle.Build(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return built
}

// A snapshot that freezes a static site's well-known files is not sealed by a
// control plane that does not serve them: the refusal comes before anything is
// recorded, and a server that names the resource feature seals it.
func TestRecordBundle_OldServerCannotSealWellKnown(t *testing.T) {
	built := hostedWellKnownBundle(t)
	manifests, _ := built.Layer(release.BundleManifestsLayer)
	var layers [][]byte
	layers = append(layers, manifests)
	if snapshotLayer, ok := built.Layer(release.BundleSnapshotLayer); ok {
		layers = append(layers, snapshotLayer)
	}
	if required, err := requiredSnapshotResourceFeatures(built.Doc.Snapshot.Resources); err != nil || len(required) != 1 {
		t.Fatalf("fixture: the sealed inventory must carry the well-known site: %v %v", required, err)
	}
	for name, caps := range map[string]map[string]any{
		"names nothing":                  {},
		"names it as a document feature": {"bundleDocumentFeatures": []string{release.ResourceFeatureStaticSiteWellKnown}},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeDSOTCaller{replies: map[string]any{procDeployCapabilities: mergeCaps(snapshotCapabilities, caps)}}
			_, err := recordLayered(t, f, built, layers...)
			if err == nil || !strings.Contains(err.Error(), "upgrade") {
				t.Fatalf("err = %v, want the upgrade refusal", err)
			}
			for _, c := range f.calls {
				if c.Proc == procRecordBundle {
					t.Fatalf("recorded a bundle before the capability was proven: %+v", f.calls)
				}
			}
		})
	}
	t.Run("a server that serves them seals it", func(t *testing.T) {
		f := &fakeDSOTCaller{replies: map[string]any{
			procDeployCapabilities: mergeCaps(snapshotCapabilities, map[string]any{"resourceFeatures": []string{release.ResourceFeatureStaticSiteWellKnown}}),
			procRecordBundle:       layeredBundleReply(built, release.PackedSnapshot(*built.Doc.Snapshot)),
		}}
		if _, err := recordLayered(t, f, built, layers...); err != nil {
			t.Fatalf("a server that serves the files refused the seal: %v", err)
		}
	})
}

func mergeCaps(base, extra map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}
