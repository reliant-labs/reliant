// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonstate"
)

// The outbox changes its files after it released its lock, in order: a drain
// counts the running calls whatever the disk does.
func TestTheOutboxChangesFilesWithoutItsLock(t *testing.T) {
	o := &resultOutbox{}
	writing, release := make(chan struct{}), make(chan struct{})
	var order []int
	hung := make(chan struct{})
	go func() {
		defer close(hung)
		o.mu.Lock()
		o.later(func() { close(writing); <-release; order = append(order, 1) })
		o.unlock()
	}()
	testkit.Receive(t, "the file change", writing)

	counted := make(chan int, 1)
	go func() { o.start("req-1"); counted <- o.runningCount() }()
	require.Equal(t, 1, testkit.Receive(t, "the running calls", counted))

	o.mu.Lock()
	o.later(func() { order = append(order, 2) })
	o.mu.Unlock()
	changed := make(chan struct{})
	go func() { defer close(changed); o.changeFiles() }()
	close(release)
	testkit.Receive(t, "the hung change", hung)
	testkit.Receive(t, "the later change", changed)
	require.Equal(t, []int{1, 2}, order)
}

// A status is not waited for longer than upgradeRecordWait, and once the disk
// is back the newest one is what the record says.
func TestAHungStatusRecordIsNotWaitedFor(t *testing.T) {
	wait := upgradeRecordWait
	upgradeRecordWait = 20 * time.Millisecond
	t.Cleanup(func() { upgradeRecordWait = wait })
	d := newSelfUpdatingDaemon(t, &fakeSelfUpdate{}).d
	writing, release, wrote := make(chan struct{}, 3), make(chan struct{}), make(chan string, 3)
	d.upgrade.record = func(up *daemonstate.Upgrade) { writing <- struct{}{}; <-release; wrote <- up.TargetVersion }
	publish := func(versions ...string) <-chan struct{} {
		published := make(chan struct{})
		go func() {
			defer close(published)
			for _, version := range versions {
				d.publishSelf(reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED, version, "", 0)
			}
		}()
		return published
	}
	first := publish("1")
	testkit.Receive(t, "the first write", writing)
	testkit.Receive(t, "the first status", first)
	testkit.Receive(t, "the later statuses", publish("2", "3"))
	close(release)
	require.Equal(t, "1", testkit.Receive(t, "the first record", wrote))
	require.Equal(t, "3", testkit.Receive(t, "the newest record", wrote))
}
