package deploy

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

func TestRenderManagedDatabaseScheduledBackup(t *testing.T) {
	ctx := backupCtx
	backup := *backupCtx.DatabaseBackup
	backup.Schedule = "0 0 2 * * *"
	backup.ServiceAccountAnnotations = map[string]string{"iam.gke.io/gcp-service-account": "db@acme.iam.gserviceaccount.com"}
	ctx.DatabaseBackup = &backup

	objs, err := RenderManagedDatabase("orders", v1alpha1.ManagedDatabaseSpec{}, ctx)
	if err != nil {
		t.Fatal(err)
	}
	all := objects(t, objs)
	scheduled, ok := all["ScheduledBackup/orders"]
	if !ok {
		t.Fatalf("a schedule rendered no ScheduledBackup: %v", objs)
	}
	for _, c := range []struct {
		path []any
		want any
	}{
		{[]any{"spec", "schedule"}, "0 0 2 * * *"},
		{[]any{"spec", "cluster", "name"}, "orders"},
		{[]any{"spec", "method"}, "plugin"},
		{[]any{"spec", "immediate"}, true},
	} {
		if got := get(scheduled, c.path...); got != c.want {
			t.Errorf("ScheduledBackup %v = %v, want %v", c.path, got, c.want)
		}
	}
	got := get(all["Cluster/orders"], "spec", "serviceAccountTemplate", "metadata", "annotations", "iam.gke.io/gcp-service-account")
	if got != "db@acme.iam.gserviceaccount.com" {
		t.Errorf("the instances' ServiceAccount annotation = %v", got)
	}
}

// A target that schedules base backups itself sets no Schedule, and gets no
// ScheduledBackup to race its own.
func TestRenderManagedDatabaseWithoutAScheduleRendersNone(t *testing.T) {
	objs, err := RenderManagedDatabase("orders", v1alpha1.ManagedDatabaseSpec{}, backupCtx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := objects(t, objs)["ScheduledBackup/orders"]; ok {
		t.Fatal("a target with no schedule rendered a ScheduledBackup")
	}
}

// A source that archives under a stream of its own is read from that stream.
func TestRenderManagedDatabaseRestoreReadsTheNamedStream(t *testing.T) {
	ctx := backupCtx
	backup := *backupCtx.DatabaseBackup
	backup.RestoreServerName = "orders-restored"
	backup.ServerName = "orders-restored-2"
	ctx.DatabaseBackup = &backup

	spec := v1alpha1.ManagedDatabaseSpec{Restore: &v1alpha1.DatabaseRestore{SourceDatabase: "orders"}}
	objs, err := RenderManagedDatabase("orders", spec, ctx)
	if err != nil {
		t.Fatal(err)
	}
	cluster := objects(t, objs)["Cluster/orders"]
	external, _ := get(cluster, "spec", "externalClusters").([]any)
	if len(external) != 1 {
		t.Fatalf("externalClusters = %v", external)
	}
	if got := get(external[0], "plugin", "parameters", "serverName"); got != "orders-restored" {
		t.Errorf("the restore reads stream %v, want orders-restored", got)
	}
}
