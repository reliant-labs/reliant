//go:build integration

package storage

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/testdocker"
	"github.com/reliant-labs/forge/internal/testhost"
)

// TestMaintenanceMountsSurviveRegistryRemoval is H1 against a real Docker
// daemon. The registry is created the way k3d creates one — /var/lib/registry
// is an ANONYMOUS volume — and a --rm helper is started with the mounts
// RegistryGC uses. The registry container is then removed while the helper
// runs, which is the window in which `--rm --volumes-from` used to delete the
// image store when the helper exited.
func TestMaintenanceMountsSurviveRegistryRemoval(t *testing.T) {
	ctx := context.Background()
	name := fmt.Sprintf("k3d-forge-storage-volume-test-%d", time.Now().UnixNano())
	helper := name + "-forge-retention"
	// The gate host's daemon is shared: touch only this test's objects.
	scope := newDockerScope(t, name)
	run := func(args ...string) string { t.Helper(); return scope.Must(ctx, args...) }
	if err := testhost.PullDockerImage(ctx, "registry:2"); err != nil {
		t.Fatalf("pull registry:2: %v", err)
	}
	labels := testdocker.Labels("storage-registry-volume")
	run(append(append([]string{"run", "-d", "--name", name}, labels...), "registry:2")...)
	t.Cleanup(func() { _, _ = scope.Docker(context.Background(), "rm", "-f", helper, name) })
	r := Runner{Policy: DefaultPolicy(), Command: scope.Command(Exec)}
	info, err := r.inspect(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	var volume string
	for _, m := range info.Mounts {
		if m.Type == "volume" && m.Destination == "/var/lib/registry" {
			volume = m.Name
		}
	}
	if volume == "" {
		t.Fatalf("registry:2 has no /var/lib/registry volume: %+v", info.Mounts)
	}
	scope.Own(volume) // anonymous: Docker named it for this test's registry
	t.Cleanup(func() { _, _ = scope.Docker(context.Background(), "volume", "rm", volume) })
	mounts, err := maintenanceMounts(info)
	if err != nil {
		t.Fatal(err)
	}
	run(append(append(append([]string{"run", "-d", "--rm", "--pull=never", "--name", helper}, labels...), mounts...), info.Image)...)
	since := time.Now()
	helperGone := scope.Watch(ctx, since, "container="+helper, "destroy")
	volumeGone := scope.Watch(ctx, since, "volume="+volume, "destroy")
	// The registry goes away mid-pass; the helper is now the volume's only user.
	run("rm", "-f", name)
	run("stop", helper)
	var removed time.Time
	select {
	case removed = <-helperGone: // --rm has finished removing the helper
	case <-time.After(2 * time.Minute):
		t.Fatalf("the --rm helper %s was not removed after it stopped", helper)
	}
	if _, err := scope.Docker(ctx, "volume", "inspect", volume); err == nil {
		return
	}
	// The volume is gone, and only the order says who removed it. --rm
	// removes a container's volumes BEFORE the daemon reports the container
	// destroyed (moby daemon/delete.go: removeMountPoints, then the destroy
	// event). Once the helper is gone the volume is a dangling anonymous one,
	// which any `docker volume prune` on the shared daemon takes — the host's
	// disk janitor runs one every few minutes.
	select {
	case destroyed := <-volumeGone:
		if destroyed.Before(removed) {
			t.Fatalf("the registry's data volume %s was removed with the --rm helper", volume)
		}
		t.Logf("volume %s survived the helper's --rm, and something else on the shared daemon pruned it %v later", volume, destroyed.Sub(removed))
	case <-time.After(30 * time.Second):
		t.Fatalf("the registry's data volume %s is gone, and the daemon reported no destroy event for it", volume)
	}
}
