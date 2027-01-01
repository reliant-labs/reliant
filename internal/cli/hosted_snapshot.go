package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
)

const procDeployCapabilities = deploytarget.ProcDeployCapabilities

// requireSnapshotCapabilities is deliberately live and fail-closed. Older
// servers silently discard unknown JSON fields; a successful legacy RPC is not
// evidence that a snapshot intent/seal was stored.
func requireSnapshotCapabilities(ctx context.Context, client cloudCaller) error {
	var caps struct {
		Schemas []string `json:"snapshotSchemaVersions"`
		Seals   bool     `json:"immutableSnapshotSeals"`
		Frozen  bool     `json:"frozenPromotionBundles"`
	}
	if err := client.Call(ctx, procDeployCapabilities, map[string]any{}, &caps); err != nil {
		return fmt.Errorf("snapshot server capability required: %w", err)
	}
	supported := false
	for _, schema := range caps.Schemas {
		supported = supported || schema == release.SnapshotSchema
	}
	if !supported || !caps.Seals || !caps.Frozen {
		return release.RefuseUnlessRollback(fmt.Errorf("server does not support %s with immutable seals and frozen promotion bundles; upgrade the control plane", release.SnapshotSchema))
	}
	return nil
}

// snapshotFeatureEvidenceSeal is the control plane's snapshot feature for an
// evidence seal: a snapshot recorded on a bundle of a release cut WITHOUT
// snapshot intents, which the promotion shipping that bundle freezes
// (GetDeployCapabilitiesResponse.snapshot_features; control-plane
// deploy.SnapshotFeatureEvidenceSeal).
const snapshotFeatureEvidenceSeal = "evidence-seal"

// snapshotFeatureEvidenceSealServiceCatalog is the control plane accepting an
// evidence snapshot whose assets include the service catalog
// (release.BundleServiceCatalogPath). A control plane advertises it beside
// evidence-seal once it pins a forge whose release.Snapshot.Validate admits
// that asset. Without it, an env whose bundle carries a catalog is not sealed:
// sealing must never cost it the catalog (the RPC explorer's routes).
const snapshotFeatureEvidenceSealServiceCatalog = "evidence-seal-service-catalog"

// snapshotFeatureSealedBundleLookup is the control plane serving GetBundle's
// sealed_release_version selector: the one bundle sealed for (env, release),
// from its seal table. A snapshot promote resolves the bundle it ships that
// way (runSnapshotPromote).
const snapshotFeatureSealedBundleLookup = "sealed-bundle-lookup"

// requireSealedBundleLookup is fail-closed, like requireSnapshotCapabilities:
// a control plane that predates the selector ignores the unknown field and
// would answer with some other bundle, or none, so a promote never asks one.
func requireSealedBundleLookup(ctx context.Context, client cloudCaller) error {
	var caps struct {
		Features []string `json:"snapshotFeatures"`
	}
	if err := client.Call(ctx, procDeployCapabilities, map[string]any{}, &caps); err != nil {
		return fmt.Errorf("snapshot server capability required: %w", err)
	}
	if !slices.Contains(caps.Features, snapshotFeatureSealedBundleLookup) {
		return fmt.Errorf("the control plane cannot look up a release's sealed bundle (snapshot feature %q), "+
			"which promoting a snapshot release needs: upgrade the control plane", snapshotFeatureSealedBundleLookup)
	}
	return nil
}

// evidenceSealFeatures is what a control plane takes of an evidence seal.
type evidenceSealFeatures struct {
	// Seal: every capability requireSnapshotCapabilities demands, plus
	// evidence-seal.
	Seal bool
	// ServiceCatalog: evidence-seal-service-catalog, beside Seal.
	ServiceCatalog bool
}

// evidenceSealSupported reads what the control plane takes of an evidence
// seal. Unlike requireSnapshotCapabilities it is not fail-closed on the
// deploy: no Seal (or an error) means the env deploy writes its legacy bundle,
// exactly as before the feature existed. An older control plane routes a
// snapshot on an intent-less release down its intent path and refuses it,
// which is why nothing is sealed unless it says so. It is read on every
// deploy, never cached: an operator can withdraw the feature at any time.
func evidenceSealSupported(ctx context.Context, client cloudCaller) (evidenceSealFeatures, error) {
	var caps struct {
		Schemas  []string `json:"snapshotSchemaVersions"`
		Seals    bool     `json:"immutableSnapshotSeals"`
		Frozen   bool     `json:"frozenPromotionBundles"`
		Features []string `json:"snapshotFeatures"`
	}
	if err := client.Call(ctx, procDeployCapabilities, map[string]any{}, &caps); err != nil {
		return evidenceSealFeatures{}, err
	}
	schema, evidence, catalog := false, false, false
	for _, s := range caps.Schemas {
		schema = schema || s == release.SnapshotSchema
	}
	for _, f := range caps.Features {
		evidence = evidence || f == snapshotFeatureEvidenceSeal
		catalog = catalog || f == snapshotFeatureEvidenceSealServiceCatalog
	}
	seal := schema && caps.Seals && caps.Frozen && evidence
	return evidenceSealFeatures{Seal: seal, ServiceCatalog: seal && catalog}, nil
}

func snapshotReleaseFromJSON(raw json.RawMessage, version string) (release.Release, error) {
	var r release.Release
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&r); err != nil {
		return r, fmt.Errorf("snapshot release: %w", err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return r, fmt.Errorf("snapshot release trailing data")
	}
	if r.Version != version {
		return r, fmt.Errorf("snapshot release version does not match envelope")
	}
	if len(r.Catalog) == 0 || len(r.SnapshotIntents) == 0 {
		return r, fmt.Errorf("snapshot release missing catalog or intents")
	}
	if err := r.Validate(); err != nil {
		return r, err
	}
	return r, nil
}
