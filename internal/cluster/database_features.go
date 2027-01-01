package cluster

import (
	"errors"
	"fmt"

	"github.com/reliant-labs/forge/pkg/deploy"
	deployv1alpha1 "github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

// selfManagedDatabaseRefusals says why each optional ManagedDatabase feature
// cannot be applied on a cluster you run. KCL accepts every one of them, so a
// declaration can move between bindings; this is where a cluster deploy
// refuses what it would otherwise drop without a word.
//
// Storage autogrow is hosted-only by design: forge runs no controller on a
// cluster you run. Backup retention needs a store to keep backups in, which the
// database declares for a cluster you run. Pooling and synchronous replication
// are rendered directly through CloudNativePG.
var selfManagedDatabaseRefusals = map[deployv1alpha1.DatabaseFeature]string{
	deployv1alpha1.DatabaseFeatureBackupRetention: "backup.retentionDays is how long backups are kept, and on a cluster you run this database declares no backup store, so none are taken. " +
		"Declare `backups = forge.DatabaseBackups {...}` on it, remove `backup` from this env's declaration, or bind the database to forge.OnHosted {}",
	deployv1alpha1.DatabaseFeatureStorageAutogrow: "storageAutogrow applies to Reliant Cloud; on a cluster you run, forge runs no controller that could grow the volume. " +
		"Remove `storageAutogrow` and size storageGiB yourself, or bind the database to forge.OnHosted {}",
	deployv1alpha1.DatabaseFeatureBranchFrom: "branchFrom applies to Reliant Cloud for now; on a cluster you run, forge does not yet copy another env's data. " +
		"Remove `branchFrom` (the database starts empty), or bind the database to forge.OnHosted {}",
	deployv1alpha1.DatabaseFeatureBranching: "branching applies to Reliant Cloud for now; on a cluster you run, forge keeps no masked base and grants no cross-env copy. " +
		"Remove `branching`, or bind the database to forge.OnHosted {}",
}

// refuseSelfManagedDatabaseFeatures refuses each optional feature of a
// cluster-bound ManagedDatabase record that a cluster you run cannot apply,
// given what the record declares about that cluster.
func refuseSelfManagedDatabaseFeatures(name string, spec deployv1alpha1.ManagedDatabaseSpec, settings deploy.DatabaseClusterSettings) error {
	var errs []error
	for _, f := range spec.Features() {
		why, refused := selfManagedDatabaseRefusals[f]
		if f == deployv1alpha1.DatabaseFeatureBackupRetention && settings.Backup != nil {
			refused = false
		}
		if !refused {
			continue
		}
		errs = append(errs, fmt.Errorf("managed database %q: %s", name, why))
	}
	return errors.Join(errs...)
}

// refusePooledDatabaseRefs refuses a cluster-bound workload's pooled
// databaseRef. The Pooler itself renders on a cluster you run, but its
// credential Secret (deploy.DatabasePoolerCredentialSecretName) is composed
// by the hosted platform: forge does not compose it here, so the variable
// would read a Secret that never exists and the pod would never start. The
// message says how to reach the pooler by hand meanwhile: its Service, with
// the database's own role and password.
func refusePooledDatabaseRefs(w deployv1alpha1.Workload) error {
	var errs []error
	for _, e := range w.Spec.Env {
		if e.DatabaseRef != nil && e.DatabaseRef.Pooled {
			db := e.DatabaseRef.Name
			errs = append(errs, fmt.Errorf("workload %q env var %s: a pooled databaseRef needs Reliant Cloud for now: on a cluster you run, forge renders the pooler "+
				"but does not compose its credential Secret %s. Drop `pooled` and reach the pooler yourself: host %s, port 5432, with the username, password "+
				"and dbname keys of databaseRef %q (Secret %s); or bind the workload and database to forge.OnHosted {}",
				w.Name, e.Name, deploy.DatabasePoolerCredentialSecretName(db), deploy.DatabasePoolerName(db), db, deploy.DatabaseCredentialSecretName(db)))
		}
	}
	return errors.Join(errs...)
}
