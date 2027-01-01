package cli

// A SNAPSHOT PROMOTE RESOLVES THE BUNDLE IT SHIPS BY THE RELEASE'S SEAL:
// GetBundle{environmentId, sealedReleaseVersion}, served only by a control
// plane advertising the sealed-bundle-lookup snapshot feature. (It once asked
// DeployService/ListBundles, an RPC no control plane ever served.)

import (
	"context"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/pkg/release"
)

func sealedLookupCapabilities(features ...string) map[string]any {
	return map[string]any{
		"snapshotSchemaVersions": []string{release.SnapshotSchema},
		"immutableSnapshotSeals": true,
		"frozenPromotionBundles": true,
		"snapshotFeatures":       features,
	}
}

// sealedLookupLedger is a hosted ledger whose env id is already resolved.
func sealedLookupLedger(f *fakeDSOTCaller) envLedger {
	store := &hostedStore{client: f, project: "shop", envIDs: map[string]string{"prod": "env_prod"}}
	return envLedger{Releases: store, Bindings: store, Hosted: true}
}

func sealedLookupRelease() release.Release {
	return release.Release{Version: "v1", Project: "shop", SnapshotIntents: map[string]string{"prod": layerTestDigest("c")}}
}

func TestSnapshotPromoteRefusesAControlPlaneWithoutSealedBundleLookup(t *testing.T) {
	t.Parallel()
	f := &fakeDSOTCaller{replies: map[string]any{procDeployCapabilities: sealedLookupCapabilities(snapshotFeatureEvidenceSeal)}}
	err := runSnapshotPromote(context.Background(), "prod", sealedLookupRelease(), sealedLookupLedger(f), promoteOptions{DryRun: true})
	if err == nil {
		t.Fatal("a control plane that cannot look a seal up was asked anyway")
	}
	for _, want := range []string{snapshotFeatureSealedBundleLookup, "upgrade the control plane"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q does not say %q", err, want)
		}
	}
	for _, call := range f.calls {
		if call.Proc != procDeployCapabilities {
			t.Errorf("refused promote still called %s", call.Proc)
		}
	}
}

func TestSnapshotPromoteAsksForTheReleasesSeal(t *testing.T) {
	t.Parallel()
	built := layeredBundleFixture(t)
	packed := release.PackedSnapshot(*built.Doc.Snapshot)
	sealed := wireBundle{ID: "bnd_1", EnvironmentID: "env_prod", ReleaseVersion: "v1", Digest: built.Digest,
		LayeredSnapshot: &packed, LayeredSnapshotDigest: built.Doc.SnapshotDigest}
	r := sealedLookupRelease()
	r.Project = packed.Project

	for name, tc := range map[string]struct {
		reply   any
		err     error
		release release.Release
		want    string
	}{
		"no seal": {err: &cloud.Error{Code: cloud.CodeNotFound, Message: "no seal"}, release: r,
			want: "has no sealed snapshot for prod"},
		"a seal whose snapshot is not the release's intent": {reply: map[string]any{"bundle": sealed}, release: r,
			want: "is not the release's intent"},
		"another release's bundle": {reply: map[string]any{"bundle": func() wireBundle { w := sealed; w.ReleaseVersion = "v0"; return w }()},
			release: func() release.Release {
				x := r
				x.SnapshotIntents = map[string]string{"prod": built.Doc.SnapshotDigest}
				return x
			}(),
			want: `of release "v0"`},
		"another environment's bundle": {reply: map[string]any{"bundle": func() wireBundle { w := sealed; w.EnvironmentID = "env_staging"; return w }()},
			release: func() release.Release {
				x := r
				x.SnapshotIntents = map[string]string{"prod": built.Doc.SnapshotDigest}
				return x
			}(),
			want: `environment "env_staging"`},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeDSOTCaller{
				replies: map[string]any{procDeployCapabilities: sealedLookupCapabilities(snapshotFeatureSealedBundleLookup)},
				errs:    map[string]error{},
			}
			if tc.err != nil {
				f.errs[procGetBundle] = tc.err
			} else {
				f.replies[procGetBundle] = tc.reply
			}
			err := runSnapshotPromote(context.Background(), "prod", tc.release, sealedLookupLedger(f), promoteOptions{DryRun: true})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want an error saying %q, got %v", tc.want, err)
			}
			body := f.body(t, procGetBundle)
			wantFields(t, body, map[string]any{"environmentId": "env_prod", "sealedReleaseVersion": "v1"})
			for _, other := range []string{"bundleId", "digest", "limit"} {
				if _, present := body[other]; present {
					t.Errorf("the sealed lookup also sent %q: %v", other, body)
				}
			}
			for _, call := range f.calls {
				if strings.HasSuffix(call.Proc, "/ListBundles") {
					t.Error("ListBundles is not an RPC any control plane serves")
				}
			}
		})
	}
}
