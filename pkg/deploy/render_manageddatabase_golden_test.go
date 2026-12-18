package deploy

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

// TestGoldenManagedDatabase pins RenderManagedDatabase's complete output
// with and without a platform placement, so any change to the Cluster is a
// reviewed diff. "managed_database" is what forge's own cluster path renders
// (it passes no placement); "managed_database_placement" is the hosted shape
// with every placement field set. "managed_database_backup" is a target with
// an object store and its own retention, and a database that declares no
// backup block; "managed_database_backup_retention" is the same target with a
// database that declares backup.retentionDays, which wins.
// Regenerate with: go test ./pkg/deploy -run TestGoldenManagedDatabase -update
func TestGoldenManagedDatabase(t *testing.T) {
	placed := goldenCtx
	placed.DatabasePlacement = &DatabasePlacement{
		NodeSelector: map[string]string{"cloud.google.com/gke-nodepool": "default-pool"},
		Tolerations: []v1alpha1.Toleration{{
			Key: "reliant.dev/data", Operator: v1alpha1.TolerationOpExists, Effect: v1alpha1.TaintNoSchedule,
		}},
		ZoneSpread:         true,
		StorageClass:       "standard-rwo",
		ResizeInUseVolumes: true,
	}
	backedUp := goldenCtx
	backedUp.DatabaseBackup = &DatabaseBackup{Bucket: "gs://forge-db-backups/org-demo/prod", RetentionPolicy: "7d"}
	spec := v1alpha1.ManagedDatabaseSpec{Instances: 3, StorageGiB: 10}
	retained := spec
	retained.Backup = &v1alpha1.DatabaseBackupSpec{RetentionDays: 14}
	for _, c := range []struct {
		golden string
		spec   v1alpha1.ManagedDatabaseSpec
		ctx    Context
	}{
		{"managed_database", spec, goldenCtx},
		{"managed_database_placement", spec, placed},
		{"managed_database_backup", spec, backedUp},
		{"managed_database_backup_retention", retained, backedUp},
	} {
		t.Run(c.golden, func(t *testing.T) {
			objs, err := RenderManagedDatabase("orders", c.spec, c.ctx)
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			for _, o := range objs {
				b, err := yaml.Marshal(o.Object)
				if err != nil {
					t.Fatal(err)
				}
				buf.WriteString("---\n")
				buf.Write(b)
			}
			path := filepath.Join("testdata", c.golden+".golden.yaml")
			if *updateGolden {
				if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (regenerate with -update)", err)
			}
			if !bytes.Equal(want, buf.Bytes()) {
				t.Errorf("%s differs from the render (-update to accept):\n--- got\n%s", path, buf.String())
			}
		})
	}
}

// TestGoldenManagedDatabaseRestore pins a copy restored under a new name to a
// point in time: "orders-pit" restored from "orders". Its recovery bootstrap
// names the SOURCE's database and owner (orders, orders_app), which is what
// the credential CNPG publishes as orders-pit-app carries.
// Regenerate with: go test ./pkg/deploy -run TestGoldenManagedDatabaseRestore -update
func TestGoldenManagedDatabaseRestore(t *testing.T) {
	backedUp := goldenCtx
	backedUp.DatabaseBackup = &DatabaseBackup{Bucket: "gs://forge-db-backups/org-demo/prod", RetentionPolicy: "7d"}
	spec := v1alpha1.ManagedDatabaseSpec{Restore: &v1alpha1.DatabaseRestore{
		SourceDatabase: "orders",
		PointInTime:    "2026-12-15T16:33:30Z",
	}}
	objs, err := RenderManagedDatabase("orders-pit", spec, backedUp)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	for _, o := range objs {
		b, err := yaml.Marshal(o.Object)
		if err != nil {
			t.Fatal(err)
		}
		buf.WriteString("---\n")
		buf.Write(b)
	}
	path := filepath.Join("testdata", "managed_database_restore.golden.yaml")
	if *updateGolden {
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (regenerate with -update)", err)
	}
	if !bytes.Equal(want, buf.Bytes()) {
		t.Errorf("%s differs from the render (-update to accept):\n--- got\n%s", path, buf.String())
	}
}

// TestGoldenManagedDatabaseSynchronous pins the Cluster of a database that
// declares synchronous replication, on the cluster path's Context (no
// placement): spec.postgresql.synchronous is the only difference from
// "managed_database", which is what a database that declares nothing renders.
// Regenerate with: go test ./pkg/deploy -run TestGoldenManagedDatabaseSynchronous -update
func TestGoldenManagedDatabaseSynchronous(t *testing.T) {
	spec := v1alpha1.ManagedDatabaseSpec{Instances: 3, StorageGiB: 10, Synchronous: &v1alpha1.DatabaseSynchronous{}}
	objs, err := RenderManagedDatabase("orders", spec, goldenCtx)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	for _, o := range objs {
		b, err := yaml.Marshal(o.Object)
		if err != nil {
			t.Fatal(err)
		}
		buf.WriteString("---\n")
		buf.Write(b)
	}
	path := filepath.Join("testdata", "managed_database_synchronous.golden.yaml")
	if *updateGolden {
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (regenerate with -update)", err)
	}
	if !bytes.Equal(want, buf.Bytes()) {
		t.Errorf("%s differs from the render (-update to accept):\n--- got\n%s", path, buf.String())
	}
}
