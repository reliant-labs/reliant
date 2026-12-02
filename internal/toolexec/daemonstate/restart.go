// Copyright (c) 2026 Reliant Labs
package daemonstate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// The owner's restart request: how `reliant daemon restart` asks the daemon
// running on this machine to restart, the CLI's half and the daemon's half of
// one contract.
//
//  1. The CLI writes a RestartRequest to RestartRequestFile in the daemon's
//     data directory, then sends the daemon RestartSignal.
//  2. The daemon takes the request (TakeRestartRequest reads and removes it),
//     drains — it refuses new tool calls and lets the running ones finish,
//     for at most its own limit of 10 minutes — and exits with
//     UpgradeExitCode, so its supervisor starts it again, on whatever binary
//     is installed by then.
//  3. The daemon acknowledges by recording the request's ID in the runtime
//     record (Upgrade.RequestID), which the CLI watches for progress.
//
// A daemon advertises that it understands this in the runtime record
// (State.RestartRequests); the CLI signals no daemon that does not. A bare
// RestartSignal with no request (`kill -USR2 <pid>`, `systemctl kill -s USR2
// reliant-daemon`) is a drained restart with the daemon's own limit.

// RestartRequestFile is the request's basename inside the daemon's data dir.
const RestartRequestFile = "restart-request.json"

// restartRequestMaxAge is how old a request may be and still be acted on. The
// CLI signals within milliseconds of writing it; an older one was left by a
// CLI that never signalled, and is not the request a later signal carries.
const restartRequestMaxAge = time.Minute

// RestartRequest is what `reliant daemon restart` asks of the daemon. Fields
// may be added; none is renamed or removed within v1 (a daemon of another
// release reads it).
type RestartRequest struct {
	// ID names the request; the daemon echoes it in Upgrade.RequestID.
	ID string `json:"id"`
	// Drain lets the running tool calls and commands finish first. Without
	// it the daemon exits at once, interrupting them, as a stop would.
	Drain bool `json:"drain"`
	// TimeoutMs bounds the drain; 0 is the daemon's own limit, which also
	// caps any longer value.
	TimeoutMs int64 `json:"timeout_ms,omitempty"`
	// RequestedAt is when the CLI wrote the request.
	RequestedAt time.Time `json:"requested_at"`
}

// RestartRequestPath returns the request's location inside dataDir.
func RestartRequestPath(dataDir string) string {
	return filepath.Join(dataDir, RestartRequestFile)
}

// WriteRestartRequest replaces dataDir's request atomically, so the daemon
// never reads half of one.
func WriteRestartRequest(dataDir string, r RestartRequest) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dataDir, RestartRequestFile+".*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	// Readable by the daemon when the owner ran the command as another
	// user (sudo); it carries nothing secret.
	if err := os.Chmod(tmpName, 0o644); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, RestartRequestPath(dataDir)); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// RemoveRestartRequest removes dataDir's request, if any: the CLI's undo when
// it could not deliver the signal.
func RemoveRestartRequest(dataDir string) error {
	if err := os.Remove(RestartRequestPath(dataDir)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// TakeRestartRequest reads and removes dataDir's request, as of now. ok is
// false when there is none, or only a stale one (removed too): the signal then
// came without a request.
func TakeRestartRequest(dataDir string, now time.Time) (req RestartRequest, ok bool, err error) {
	path := RestartRequestPath(dataDir)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return RestartRequest{}, false, nil
		}
		return RestartRequest{}, false, err
	}
	if rmErr := os.Remove(path); rmErr != nil && !os.IsNotExist(rmErr) {
		return RestartRequest{}, false, rmErr
	}
	if err := json.Unmarshal(data, &req); err != nil {
		return RestartRequest{}, false, fmt.Errorf("parsing %s: %w", path, err)
	}
	if req.RequestedAt.IsZero() || now.Sub(req.RequestedAt) > restartRequestMaxAge {
		return RestartRequest{}, false, nil
	}
	return req, true, nil
}
