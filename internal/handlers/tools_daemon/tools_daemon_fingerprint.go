package tools_daemon

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
)

// fingerprintAttachmentStaleThreshold is how fresh another replica's
// attachment lease must be for its machine to count as connected: the
// registry's own threshold (daemon_registry.AttachmentStaleThreshold).
const fingerprintAttachmentStaleThreshold = 90 * time.Second

// machineFingerprintPattern is the shape internal/machinefingerprint emits:
// lowercase hex of an HMAC-SHA256. Anything else is ignored, never refused.
var machineFingerprintPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// daemonFingerprintLookup is the slice of Repository the fingerprint match
// needs: the owner's machines that reported a fingerprint, and whether one of
// them holds a fresh attachment lease on any gateway replica.
type daemonFingerprintLookup interface {
	ListDaemonsByMachineFingerprint(ctx context.Context, userID, fingerprint string) ([]*db.Daemon, error)
	IsDaemonIDAttached(ctx context.Context, daemonID string, staleThreshold time.Duration) (bool, error)
	ClaimOfflineDaemon(ctx context.Context, daemonID, userID, credentialOrg string, attachedAt time.Time, staleThreshold time.Duration) (bool, error)
}

// unboundRegistration is what an unbound registration that asserted no
// daemon id says about the machine it runs on.
type unboundRegistration struct {
	userID string
	// credentialOrg is the org the connecting credential acts in ("" for
	// none); a machine recorded in another org is never matched.
	credentialOrg string
	// fingerprint is the validated DaemonRegister.machine_fingerprint, ""
	// when the daemon sent none (a managed or containerized daemon, or one
	// that predates the field) or sent a malformed one.
	fingerprint   string
	hostname      string
	reservation   *machineReservation
	candidateOnly bool
}

// machineReservation fences cleanup to the lease this registration acquired.
type machineReservation struct {
	daemonID   string
	attachedAt time.Time
}

// validMachineFingerprint returns the fingerprint a registration sent when
// it has the expected shape, else "" (logged once per registration).
func validMachineFingerprint(ctx context.Context, userID, raw string) string {
	fp := strings.TrimSpace(raw)
	if fp == "" || machineFingerprintPattern.MatchString(fp) {
		return fp
	}
	logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Ignoring a malformed machine_fingerprint; matching falls back to the hostname",
		"userID", userID, "fingerprint", truncateForLog(fp))
	return ""
}

// resolveUnboundMachineID picks the daemon id for an unbound registration
// that asserted none — a daemon with no saved id: its first registration, a
// lost id file, or one started as another instance (another working
// directory) on a machine that already has a row.
//
//  1. Its machine fingerprint, when the owner has machines that reported the
//     same one. The fingerprint is then authoritative over the hostname:
//     - exactly one of them is offline: reuse it. This is the machine coming
//     back without its saved id, whatever its hostname says now (macOS
//     flips between *.lan and *.local).
//     - none is offline: every machine with this fingerprint is connected,
//     so this is a second daemon instance on the same machine and OS user
//     (several worktrees, or the CLI beside the desktop app). It gets a new
//     machine; reusing a connected one would supersede that daemon's live
//     stream, and the two would evict each other on every reconnect.
//     - several are offline: which one this daemon was cannot be told, so it
//     gets a new machine rather than a guess.
//  2. Otherwise the hostname fallback (resolveUnboundDaemonID), with the same
//     candidate restrictions. For a daemon sending a fingerprint, a row recorded
//     with a different fingerprint is another machine or OS user that shares
//     the hostname, and is skipped.
//  3. Otherwise a new id.
//
// Only the owner's own rows are ever candidates (both lookups are scoped by
// user), never a row reserved for a bound credential, and never one recorded
// in an org other than the credential's. A lookup failure degrades to the
// next step, as the hostname fallback's always has: a new machine row is
// recoverable, a refused connection is not.
//
// Known limit, shared with the hostname fallback: when the reused row's
// original instance later starts again with its saved id, both instances
// assert the same id. connectedHere reports this replica's own streams; other
// replicas are seen through their attachment leases.
func resolveUnboundMachineID(ctx context.Context, fpRepo daemonFingerprintLookup, hostRepo daemonHostnameLookup, reg unboundRegistration, connectedHere func(daemonID string) bool) string {
	hostRepo = filterHostnameRows(hostRepo, reg)
	fallback := func() string {
		id := resolveUnboundDaemonID(ctx, hostRepo, reg.userID, reg.hostname)
		if fpRepo == nil {
			return uuid.NewString()
		}
		return claimMachineID(ctx, fpRepo, reg, id)
	}
	if reg.fingerprint == "" || fpRepo == nil {
		return fallback()
	}
	rows, err := fpRepo.ListDaemonsByMachineFingerprint(ctx, reg.userID, reg.fingerprint)
	if err != nil {
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Failed to look up machines by fingerprint; falling back to the hostname",
			"error", err, "userID", reg.userID)
		return fallback()
	}
	var offline []*db.Daemon
	candidates := 0
	for _, d := range rows {
		if !authz.CanWriteMachine(ctx, reg.userID, d) || d.RequiresBoundToken {
			continue
		}
		if org := strings.TrimSpace(derefString(d.OrgID)); org != "" && org != reg.credentialOrg {
			continue
		}
		candidates++
		if !machineConnected(ctx, fpRepo, d.ID, connectedHere) {
			offline = append(offline, d)
		}
	}
	switch {
	case candidates == 0:
		return fallback()
	case len(offline) == 1:
		logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Reusing the offline machine with this machine fingerprint for an unbound PAT",
			"daemonID", offline[0].ID, "userID", reg.userID, "hostname", reg.hostname)
		return claimMachineID(ctx, fpRepo, reg, offline[0].ID)
	}
	id := uuid.NewString()
	logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Generated daemon_id for unbound PAT: its machine fingerprint names no single offline machine",
		"daemonID", id, "userID", reg.userID, "hostname", reg.hostname,
		"machinesWithFingerprint", candidates, "offline", len(offline))
	return id
}

// machineConnected reports whether daemonID holds a stream here or a fresh
// attachment lease on any replica. A lease that cannot be read counts as
// connected: not reusing a machine is the safe mistake.
func machineConnected(ctx context.Context, repo daemonFingerprintLookup, daemonID string, connectedHere func(string) bool) bool {
	if connectedHere != nil && connectedHere(daemonID) {
		return true
	}
	attached, err := repo.IsDaemonIDAttached(ctx, daemonID, fingerprintAttachmentStaleThreshold)
	if err != nil {
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Could not read a machine's attachment lease; treating it as connected",
			"error", err, "daemonID", daemonID)
		return true
	}
	return attached
}

// filterHostnameRows hides, from the hostname fallback, the rows recorded
// with a fingerprint other than fingerprint: another machine or OS user that
// happens to share the hostname.
func filterHostnameRows(repo daemonHostnameLookup, reg unboundRegistration) daemonHostnameLookup {
	if repo == nil {
		return repo
	}
	return fingerprintFilteredLookup{inner: repo, reg: reg}
}

type fingerprintFilteredLookup struct {
	inner daemonHostnameLookup
	reg   unboundRegistration
}

func claimMachineID(ctx context.Context, repo daemonFingerprintLookup, reg unboundRegistration, id string) string {
	if reg.candidateOnly {
		return id
	}
	attachedAt := leaseTime(time.Now())
	claimed, err := repo.ClaimOfflineDaemon(ctx, id, reg.userID, reg.credentialOrg, attachedAt, fingerprintAttachmentStaleThreshold)
	if err != nil {
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Could not claim an offline machine; generating a new id", "error", err, "daemonID", id)
	}
	if !claimed || err != nil {
		return uuid.NewString()
	}
	if reg.reservation != nil {
		*reg.reservation = machineReservation{daemonID: id, attachedAt: attachedAt}
	}
	return id
}

func (f fingerprintFilteredLookup) ListDaemonsByUserID(ctx context.Context, userID string) ([]*db.Daemon, error) {
	rows, err := f.inner.ListDaemonsByUserID(ctx, userID)
	if err != nil {
		return nil, err
	}
	kept := rows[:0:0]
	for _, d := range rows {
		if !authz.CanWriteMachine(ctx, f.reg.userID, d) || d.RequiresBoundToken {
			continue
		}
		if org := strings.TrimSpace(derefString(d.OrgID)); org != "" && org != f.reg.credentialOrg {
			continue
		}
		if f.reg.fingerprint != "" && d.MachineFingerprint != nil && *d.MachineFingerprint != "" && *d.MachineFingerprint != f.reg.fingerprint {
			continue
		}
		kept = append(kept, d)
	}
	return kept, nil
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// connectedOnThisReplica reports whether this gateway holds a stream for
// daemonID.
func (s *Service) connectedOnThisReplica(daemonID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.connections[daemonID]
	return ok
}
