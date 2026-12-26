// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/logging"
)

const (
	// driveSettingInterval is how often a connection reads whether its
	// machine's owner allows sudo, and so how soon switching it reaches the
	// daemon.
	driveSettingInterval = time.Minute
	// maxReportedDrives and maxDriveText bound what a daemon can have stored.
	maxReportedDrives = 128
	maxDriveText      = 128
)

// machineDriveState is one connection's: when the owner's setting was last
// read, and which reading of the drives was last stored. Only the inbound
// state worker touches it.
type machineDriveState struct {
	settingReadAt  time.Time
	storedReadAtMs int64
}

// syncMachineDrives stores the drives' wear and health when hb carries a new
// reading, and keeps the owner's sudo setting fresh for the gateway's
// heartbeat, which tells the daemon (newServerHeartbeat). A setting that
// cannot be read is not said, and the daemon then uses no sudo: the owner may
// have switched it off since.
func (s *Service) syncMachineDrives(ctx context.Context, conn *daemonConnection, hb *reliantv1.DaemonHeartbeat, now time.Time) {
	if s.deps.Drives == nil || hb == nil || conn.userID == "" {
		return
	}
	st := &conn.machineDrives
	if st.settingReadAt.IsZero() || now.Sub(st.settingReadAt) >= driveSettingInterval {
		st.settingReadAt = now
		kept, err := s.deps.Drives.GetMachineDrives(ctx, conn.userID, conn.daemonID)
		if err != nil {
			conn.readDrivesWithSudo.Store(nil)
			logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Failed to read a machine's drive setting", "error", err, "daemonID", conn.daemonID)
		} else {
			conn.readDrivesWithSudo.Store(&kept.SudoAllowed)
		}
	}

	rep := hb.GetDrives()
	if rep == nil || rep.GetReadAtMs() == st.storedReadAtMs {
		return
	}
	raw, err := protojson.Marshal(boundedDrives(rep))
	if err == nil {
		err = s.deps.Drives.RecordMachineDrives(ctx, conn.userID, conn.daemonID, string(raw))
	}
	if err != nil {
		// Not marked stored: the next heartbeat carries it again.
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Failed to record a machine's drives", "error", err, "daemonID", conn.daemonID)
		return
	}
	st.storedReadAtMs = rep.GetReadAtMs()
}

// boundedDrives is rep without what no machine reports.
func boundedDrives(rep *reliantv1.DriveReport) *reliantv1.DriveReport {
	out := &reliantv1.DriveReport{ReadAtMs: rep.ReadAtMs, SudoAllowed: rep.SudoAllowed, LastTrimAtMs: rep.LastTrimAtMs}
	for _, d := range rep.GetDrives() {
		if len(out.Drives) == maxReportedDrives {
			break
		}
		if d.GetName() != "" && len(d.GetName()) <= maxDriveText && len(d.GetModel()) <= maxDriveText {
			out.Drives = append(out.Drives, d)
		}
	}
	return out
}
