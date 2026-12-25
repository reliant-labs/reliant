// Copyright (c) 2026 Reliant Labs

package daemon_registry

import (
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
)

// A daemon draining for a restart is still ACTIVE — its stream is attached —
// and says so in DaemonInfo.upgrade with its deadline, so a client tells a
// restart from a lost machine (ovh-build-1, 2026-12-10).
func TestDaemonToProto_RestartLeavesStatusAlone(t *testing.T) {
	deadline := time.Date(2026, 12, 10, 20, 44, 51, 0, time.UTC)
	d := &db.Daemon{ID: "d-1", UserID: "u-1"}
	att := &db.DaemonAttachment{DaemonID: "d-1", UserID: "u-1", Upgrade: db.DaemonUpgrade{
		State: "updating", Deadline: deadline, Detail: "restarting at its owner's request",
	}}

	got := daemonToProto(d, att)
	if got.GetStatus() != reliantv1.DaemonStatus_DAEMON_STATUS_ACTIVE {
		t.Errorf("status = %v, want ACTIVE", got.GetStatus())
	}
	want := &reliantv1.DaemonUpgradeStatus{
		State:          reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_UPDATING,
		DeadlineUnixMs: deadline.UnixMilli(),
		Detail:         "restarting at its owner's request",
	}
	if !proto.Equal(got.GetUpgrade(), want) {
		t.Errorf("upgrade = %v, want %v", got.GetUpgrade(), want)
	}
}

// No restart, a state this build cannot name, and a detached daemon all read
// as no upgrade.
func TestDaemonToProto_NoRestart(t *testing.T) {
	d := &db.Daemon{ID: "d-1", UserID: "u-1"}
	for name, att := range map[string]*db.DaemonAttachment{
		"none":     {DaemonID: "d-1", UserID: "u-1"},
		"unknown":  {DaemonID: "d-1", UserID: "u-1", Upgrade: db.DaemonUpgrade{State: "teleporting"}},
		"detached": nil,
	} {
		if got := daemonToProto(d, att).GetUpgrade(); got != nil {
			t.Errorf("%s: upgrade = %v, want nil", name, got)
		}
	}
}
