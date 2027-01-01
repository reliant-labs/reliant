package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// withPrivateChange puts the test in a checkout whose changes.yaml declares a
// private change.
func withPrivateChange(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "changes.yaml"), []byte(privateChangesYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	return dir
}

// wellKnownRefusal is the refusal projecting an env's well-known files raises.
func wellKnownRefusal(t *testing.T) error {
	t.Helper()
	return requireSnapshotResourceFeatures(t.Context(), &fakeDSOTCaller{replies: map[string]any{procDeployCapabilities: map[string]any{}}},
		[]release.SnapshotResource{linkedSnapshotResource()})
}

// earlierOutcomes are what is met before a declaration can be checked: a
// refusal a rollback goes on past, or a projection that fails.
func earlierOutcomes(t *testing.T) []struct {
	name, connected string
	projection      error
} {
	t.Helper()
	return []struct {
		name, connected string
		projection      error
	}{
		{"an unconnected cluster", "gone", nil},
		{"well-known files", "", wellKnownRefusal(t)},
		{"a failed projection", "", errors.New("the env does not render")},
	}
}

// declaresPrivately points the projection at a shape with a private change, or
// at its failure.
func declaresPrivately(t *testing.T, plane *declarationPlane, failure error) {
	t.Helper()
	shape := releaseShape("api", release.UnitApplierForge)
	shape.Changes = map[string]release.ShapeChange{"ranker": privateRanker()}
	withDeclarationPlane(t, plane, shape, commitOf("f"))
	if failure != nil {
		projectEnvShapeFn = func(context.Context, io.Writer, string) (envShapeDoc, error) {
			return envShapeDoc{}, failure
		}
	}
}

// v1 ran in the env, so deploying it again is a rollback; v3 is new.
var rollbackAndNew = []struct{ name, version string }{{"rollback", "v1"}, {"new release", "v3"}}

func wantPrivateRefusal(t *testing.T, err error, out string) {
	t.Helper()
	if !errors.Is(err, release.ErrRefused) || !strings.Contains(err.Error(), "private changes (ranker)") {
		t.Fatalf("got %v, want the private-change refusal\n%s", err, out)
	}
}

func TestPromotionChecksPrivateChangesBeforeWhatARollbackPasses(t *testing.T) {
	for _, earlier := range earlierOutcomes(t) {
		for _, run := range rollbackAndNew {
			t.Run(earlier.name+"/"+run.name, func(t *testing.T) {
				withPrivateChange(t)
				deploy, store := hostedPromoteFixture(t, "v1", "v2")
				plane := judgesNothing()
				declaresPrivately(t, plane, earlier.projection)
				before := deploy.callCount(procPromote)

				out, err := runHostedPromote(t, store, run.version, promoteOptions{
					Ledger: envLedger{Bindings: store, Releases: store, Hosted: true, Rendered: prodBoundTo(earlier.connected)},
				})
				wantPrivateRefusal(t, err, out)
				if n := deploy.callCount(procPromote) - before; n != 0 {
					t.Errorf("%d promotion(s) recorded", n)
				}
			})
		}
	}
}

func TestBuildDeclarationChecksPrivateChangesBeforeWhatARollbackPasses(t *testing.T) {
	for _, earlier := range earlierOutcomes(t) {
		for _, run := range rollbackAndNew {
			t.Run(earlier.name+"/"+run.name, func(t *testing.T) {
				withPrivateChange(t)
				plane := judgesNothing()
				declaresPrivately(t, plane, earlier.projection)
				prevLedger, prevRender := bundleLedgerFor, renderKCLForDeclaration
				t.Cleanup(func() { bundleLedgerFor, renderKCLForDeclaration = prevLedger, prevRender })
				bundleLedgerFor = func(context.Context, string, string) (envLedger, error) {
					return envLedger{Bindings: ranHistory{version: "v1"}, Releases: hostedReleasesStub{}, Hosted: true}, nil
				}
				renderKCLForDeclaration = func(context.Context, string, string) (*KCLEntities, error) {
					return prodBoundTo(earlier.connected), nil
				}

				var err error
				out := captureStdout(t, func() {
					err = recordDeclarationBeforeBuild(t.Context(), buildOptions{env: "prod", release: run.version}, true, false)
				})
				wantPrivateRefusal(t, err, out)
				if n := plane.count(procEnsureEnv); n != 0 {
					t.Errorf("%d declaration(s) sent", n)
				}
			})
		}
	}
}

// The bundle write meets no cluster binding: only the projection comes first.
func TestBundleWriteChecksPrivateChangesBeforeSkippingAnUnprojectedEnv(t *testing.T) {
	for _, earlier := range earlierOutcomes(t) {
		if earlier.projection == nil {
			continue
		}
		for _, run := range rollbackAndNew {
			t.Run(earlier.name+"/"+run.name, func(t *testing.T) {
				dir := withPrivateChange(t)
				declaresPrivately(t, judgesNothing(), earlier.projection)
				withUnfilteredLedger(t, release.BundleDocFeatures())

				var out strings.Builder
				_, err := writeEnvBundle(t.Context(), dir, "prod",
					bundleBuildInputs{Release: run.version, Now: bundleTestNow, Pushed: true, errOut: &out})
				wantPrivateRefusal(t, err, out.String())
			})
		}
	}
}

// withUnfilteredLedger is a hosted ledger that ran v1, on a control plane that
// advertises features.
func withUnfilteredLedger(t *testing.T, features []string) {
	t.Helper()
	prevLedger, prevRecorder, prevRender := bundleLedgerFor, bundleRecorderForEnv, renderKCLForDeclaration
	t.Cleanup(func() {
		bundleLedgerFor, bundleRecorderForEnv, renderKCLForDeclaration = prevLedger, prevRecorder, prevRender
	})
	bundleLedgerFor = func(context.Context, string, string) (envLedger, error) {
		return envLedger{Bindings: ranHistory{version: "v1"}, Releases: hostedReleasesStub{}, Hosted: true}, nil
	}
	bundleRecorderForEnv = func(context.Context, string, string, envLedger) (bundleRecorder, error) {
		return hostedRecordStoreFor(&fakeDSOTCaller{replies: map[string]any{procDeployCapabilities: map[string]any{"bundleDocumentFeatures": features}}}, "p"), nil
	}
	renderKCLForDeclaration = func(context.Context, string, string) (*KCLEntities, error) { return prodBoundTo(""), nil }
}

// Only a control plane that answers stops anything here: one that filters
// private changes, or cannot be reached, leaves the outcome as it was.
func TestAPrivateChangeAddsNoRefusalWhereTheControlPlaneFiltersOrIsUnreachable(t *testing.T) {
	filters := append(release.BundleDocFeatures(), release.CapabilityFiltersPrivateChanges)
	failed := errors.New("the env does not render")
	declare := func(t *testing.T) (string, error) {
		var err error
		out := captureStdout(t, func() {
			_, err = declareForPromotion(t.Context(), "prod", "v3",
				envLedger{Hosted: true, Rendered: prodBoundTo(""), Bindings: ranHistory{version: "v1"}, Releases: hostedReleasesStub{}}, nil)
		})
		return out, err
	}
	write := func(t *testing.T, dir string, features []string) (bundleWriteOutcome, error) {
		withUnfilteredLedger(t, features)
		return writeEnvBundle(t.Context(), dir, "prod",
			bundleBuildInputs{Release: "v3", Now: bundleTestNow, Pushed: true, errOut: io.Discard})
	}

	t.Run("filters", func(t *testing.T) {
		dir := withPrivateChange(t)
		plane := judgesNothing()
		plane.features = filters
		declaresPrivately(t, plane, failed)
		if out, err := declare(t); err != nil || !strings.Contains(out, "declaration was not recorded") {
			t.Errorf("promotion = %v, want only the warning\n%s", err, out)
		}
		if got, err := write(t, dir, filters); err != nil || !got.Skipped {
			t.Errorf("bundle write = %+v, %v, want a skipped bundle", got, err)
		}
	})
	t.Run("unreachable", func(t *testing.T) {
		withPrivateChange(t)
		declaresPrivately(t, judgesNothing(), failed)
		withUnreachablePlane(t)
		if out, err := declare(t); err != nil || !strings.Contains(out, "declaration was not recorded") {
			t.Errorf("promotion = %v, want only the warning\n%s", err, out)
		}
	})
}
