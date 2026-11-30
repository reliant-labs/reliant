package cluster

import (
	"errors"
	"fmt"

	deployv1alpha1 "github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

// selfManagedDatabaseRefusals says why each optional ManagedDatabase feature
// cannot be applied on a cluster you run. KCL accepts every one of them, so a
// declaration can move between bindings; this is where a cluster deploy
// refuses what it would otherwise drop without a word.
//
// Two are hosted-only by design: forge renders no backups and runs no
// controller on a cluster you run. Two are not rendered by forge YET; the
// release that renders the CloudNativePG Pooler or the synchronous stanza
// removes its line here.
var selfManagedDatabaseRefusals = map[deployv1alpha1.DatabaseFeature]string{
	deployv1alpha1.DatabaseFeatureBackupRetention: "backup.retentionDays applies to Reliant hosting; on a cluster you run, forge renders no backups. " +
		"Remove `backup` from this env's declaration, or bind the database to forge.OnHosted {}",
	deployv1alpha1.DatabaseFeatureStorageAutogrow: "storageAutogrow applies to Reliant hosting; on a cluster you run, forge runs no controller that could grow the volume. " +
		"Remove `storageAutogrow` and size storageGiB yourself, or bind the database to forge.OnHosted {}",
	deployv1alpha1.DatabaseFeaturePooler: "pooler is not rendered on a cluster you run by this forge release (no CloudNativePG Pooler would be created). " +
		"Remove `pooler` until a forge release renders it, or bind the database to forge.OnHosted {}",
	deployv1alpha1.DatabaseFeatureSynchronous: "synchronous is not rendered on a cluster you run by this forge release (the database would commit asynchronously). " +
		"Remove `synchronous` until a forge release renders it, or bind the database to forge.OnHosted {}",
}

// refuseSelfManagedDatabaseFeatures refuses each optional feature of a
// cluster-bound ManagedDatabase record that a cluster you run cannot apply.
func refuseSelfManagedDatabaseFeatures(name string, spec deployv1alpha1.ManagedDatabaseSpec) error {
	var errs []error
	for _, f := range spec.Features() {
		why, refused := selfManagedDatabaseRefusals[f]
		if !refused {
			continue
		}
		errs = append(errs, fmt.Errorf("managed database %q: %s", name, why))
	}
	return errors.Join(errs...)
}

// refusePooledDatabaseRefs refuses a cluster-bound workload's pooled
// databaseRef. The pooled credential Secret (<db>-pooler-app) is composed by
// the hosted platform; forge does not compose it on a cluster you run, so the
// variable would read a Secret that never exists and the pod would never
// start.
func refusePooledDatabaseRefs(w deployv1alpha1.Workload) error {
	var errs []error
	for _, e := range w.Spec.Env {
		if e.DatabaseRef != nil && e.DatabaseRef.Pooled {
			errs = append(errs, fmt.Errorf("workload %q env var %s: a pooled databaseRef needs Reliant hosting for now (forge does not compose the pooler's credential on a cluster you run); "+
				"drop `pooled`, or bind the workload and database %q to forge.OnHosted {}", w.Name, e.Name, e.DatabaseRef.Name))
		}
	}
	return errors.Join(errs...)
}
