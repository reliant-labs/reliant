// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/logging"
)

// Soak: an auto-updating daemon does not install a release the moment it is
// staged. Each machine waits delay = hash(machine, version) mod window after
// it first saw the release, so a pool of self-hosted daemons upgrades spread
// across the window, not in the same minute. A security or emergency
// RestartRequested skips it (the channel manifest carries no urgency); window
// 0 (RELIANT_DAEMON_AUTO_UPDATE_SOAK=0) is no soak.

const soakDirName = "soak"

// soakDelay is how long after first seeing version the machine id waits.
func soakDelay(id, version string, window time.Duration) time.Duration {
	if window <= 0 {
		return 0
	}
	sum := sha256.Sum256([]byte(id + "\x00" + version))
	return time.Duration(binary.BigEndian.Uint64(sum[:8]) % uint64(window))
}

// soakUntil is the earliest install time of version: first seen plus this
// machine's delay. The first-seen time is kept in the data directory, so a
// restart does not start the clock over.
func (d *daemonClient) soakUntil(version string) time.Time {
	u := &d.upgrade
	window := d.host.AutoUpdateSoak
	if window <= 0 {
		return time.Time{}
	}
	u.mu.Lock()
	seen, ok := u.firstSeen[version]
	u.mu.Unlock()
	if !ok {
		// Not under the lock: a handoff needs it, and a disk can hang.
		seen = u.clock()
		path := d.firstSeenPath(version)
		if raw, err := os.ReadFile(path); err == nil { //nolint:gosec // the daemon's own data directory
			if ns, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64); err == nil {
				seen = time.Unix(0, ns)
			}
		} else if path != "" {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
				err = os.WriteFile(path, []byte(strconv.FormatInt(seen.UnixNano(), 10)), 0o600)
				if err != nil {
					logging.Warn(logPrefix+" Could not record when the release was first seen; a restart starts its soak over", "error", err)
				}
			}
		}
		u.mu.Lock()
		if u.firstSeen == nil {
			u.firstSeen = map[string]time.Time{}
		}
		u.firstSeen[version] = seen
		u.mu.Unlock()
	}
	id := d.currentDaemonID()
	if id == "" {
		id = d.hostname
	}
	return seen.Add(soakDelay(id, version, window))
}

func (d *daemonClient) firstSeenPath(version string) string {
	if d.bootCfg.DataDir == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(version))
	return filepath.Join(d.bootCfg.DataDir, soakDirName, hex.EncodeToString(sum[:8]))
}

// soaking reports whether the staged release must still wait: not past its
// soak time, and not a security or emergency one.
func (u *upgradeDrain) soaking() bool {
	u.mu.Lock()
	until, urgency := u.soakEnd, reliantv1.RestartUrgency_RESTART_URGENCY_UNSPECIFIED
	if u.self != nil {
		urgency = u.self.urgency
	}
	u.mu.Unlock()
	return urgency < reliantv1.RestartUrgency_RESTART_URGENCY_SECURITY && u.clock().Before(until)
}

// planSoak sets the staged release's soak and logs its install time once.
// While a release is pending (until clearPending), the soak only ever moves
// earlier: a release staged in place of an older one this run already
// planned waits no longer than that one did, and planning it again (after a
// declined drain, say) keeps that earlier time rather than its own. The
// machine's turn in the spread has come (or is coming) whichever release it
// installs, and a channel that ships faster than the soak window would
// otherwise reset the wait forever.
func (d *daemonClient) planSoak(version string) time.Time {
	u := &d.upgrade
	until := d.soakUntil(version)
	u.mu.Lock()
	if u.soakLogged != "" && u.soakEnd.Before(until) {
		until = u.soakEnd
	}
	u.soakEnd = until
	first := u.soakLogged != version
	u.soakLogged = version
	u.mu.Unlock()
	if first && !until.IsZero() {
		logging.Info(logPrefix+" Auto-update soak: this machine installs the release no earlier than the time shown, at a quiet moment",
			"version", version, "install_after", until.Format(time.RFC3339), "window", d.host.AutoUpdateSoak.String())
	}
	return until
}
