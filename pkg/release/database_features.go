package release

import (
	"errors"
	"fmt"
)

// The capabilities a control plane advertises beside the bundle features
// when it APPLIES an optional managed-database feature (the feature names are
// pkg/deploy/v1alpha1's DatabaseFeature values).
//
// Decoding a new ManagedDatabaseSpec field is a matter of the forge a control
// plane pins, which it gains on any pin bump; applying it is not. An older
// control plane's CRD prunes the unknown field and runs the database without
// it, with nothing saying so: no backups kept past the platform default, a
// volume that fills instead of growing, a pooled reference with no pooler, a
// "synchronous" database that commits asynchronously. So, like
// [CapabilityAutoscalesWorkloads], none of these is in [BundleDocFeatures]: a
// control plane adds each by hand, in the change that applies it. Until it
// does, forge refuses to deploy a declaration that uses the feature there
// ([BundleReader.CheckManagedDatabaseFeatures]).
const (
	// CapabilityAppliesDatabaseRetention: the control plane keeps a hosted
	// database's backups for its declared backup.retentionDays.
	CapabilityAppliesDatabaseRetention = "applies-database-retention"
	// CapabilityAutogrowsDatabaseStorage: the control plane grows a hosted
	// database's volumes up to its declared storageAutogrow.maxGiB.
	CapabilityAutogrowsDatabaseStorage = "autogrows-database-storage"
	// CapabilityPoolsDatabaseConnections: the control plane runs a hosted
	// database's declared pooler and resolves a pooled databaseRef to the
	// pooler's credential.
	CapabilityPoolsDatabaseConnections = "pools-database-connections"
	// CapabilityReplicatesDatabaseSynchronously: the control plane applies
	// a hosted database's declared synchronous replication.
	CapabilityReplicatesDatabaseSynchronously = "replicates-database-synchronously"
	// CapabilityBranchesDatabases: the control plane admits a hosted
	// database's branchFrom against the source's recorded branching, copies
	// the data across envs, and records a source's branching declaration.
	CapabilityBranchesDatabases = "branches-databases"
	// CapabilityMasksDatabaseBranches: the control plane keeps a masked base
	// of every hosted database whose branching offers the masked form,
	// rebuilt on its refreshEvery with forge/pkg/dbmask, and branches the
	// masked form from it.
	CapabilityMasksDatabaseBranches = "masks-database-branches"
)

// databaseFeatureCapabilities maps each optional managed-database feature
// (v1alpha1.DatabaseFeature, by value) to the capability that applies it.
// A test in internal/deploytarget holds it to v1alpha1.DatabaseFeatures.
var databaseFeatureCapabilities = map[string]string{
	"backup.retentionDays": CapabilityAppliesDatabaseRetention,
	"storageAutogrow":      CapabilityAutogrowsDatabaseStorage,
	"pooler":               CapabilityPoolsDatabaseConnections,
	"synchronous":          CapabilityReplicatesDatabaseSynchronously,
	"databaseRef.pooled":   CapabilityPoolsDatabaseConnections,
	"branchFrom":           CapabilityBranchesDatabases,
	"branchFrom.masked":    CapabilityMasksDatabaseBranches,
	"branching":            CapabilityBranchesDatabases,
	"branching.masked":     CapabilityMasksDatabaseBranches,
}

// ManagedDatabaseFeatureCapability is the capability a control plane
// advertises when it applies feature (a v1alpha1.DatabaseFeature value), or
// "" for a name this forge does not know.
func ManagedDatabaseFeatureCapability(feature string) string {
	return databaseFeatureCapabilities[feature]
}

// DatabaseFeatureUse is one declaration of an optional managed-database
// feature: Subject is who declares it, written for a person ("managed
// database \"orders\"", "workload \"api\" env var DATABASE_URL"), and Feature
// the v1alpha1.DatabaseFeature value.
type DatabaseFeatureUse struct {
	Subject string
	Feature string
}

// CheckManagedDatabaseFeatures refuses each use whose feature the reader
// does not apply (it does not advertise the feature's capability): the
// field would be pruned and the database run without it. One error per use,
// joined. A feature this forge does not know is refused too: nothing
// advertises it. No use, and the nil reader (this forge's own machine
// ledger), always pass. Callers run it before anything is written.
func (r *BundleReader) CheckManagedDatabaseFeatures(uses []DatabaseFeatureUse) error {
	if len(uses) == 0 || r == nil {
		return nil
	}
	var errs []error
	for _, u := range uses {
		capability := ManagedDatabaseFeatureCapability(u.Feature)
		if capability == "" {
			errs = append(errs, fmt.Errorf("%s declares %s, which this forge cannot gate on any control-plane capability; upgrade forge", u.Subject, u.Feature))
			continue
		}
		if r.Supports(capability) {
			continue
		}
		errs = append(errs, fmt.Errorf("%s declares %s, but this control plane does not apply it yet (it does not advertise %q). "+
			"forge refuses rather than let the field be silently dropped: remove it until the control plane is upgraded", u.Subject, u.Feature, capability))
	}
	return errors.Join(errs...)
}
