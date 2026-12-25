// Copyright (c) 2025 Reliant Labs
package tools_daemon

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// The fingerprint match decides which machine a daemon with no saved id is:
// on 2026-12-10 a laptop whose hostname flipped from seans-mbp-2.lan to
// Seans-MacBook-Pro-2.local became a second machine, and every chat pinned to
// the first waited on a machine that never came back.

var (
	fpLaptop = strings.Repeat("a1", 32)
	fpOther  = strings.Repeat("b2", 32)
)

type fakeFingerprintRepo struct {
	rows      []*db.Daemon
	attached  map[string]bool
	listErr   error
	attachErr error
	listCalls int
}

func (f *fakeFingerprintRepo) ListDaemonsByMachineFingerprint(_ context.Context, userID, fingerprint string) ([]*db.Daemon, error) {
	f.listCalls++
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []*db.Daemon
	for _, d := range f.rows {
		if d.UserID == userID && d.MachineFingerprint != nil && *d.MachineFingerprint == fingerprint {
			out = append(out, d)
		}
	}
	return out, nil
}

func (f *fakeFingerprintRepo) IsDaemonIDAttached(_ context.Context, daemonID string, _ time.Duration) (bool, error) {
	if f.attachErr != nil {
		return false, f.attachErr
	}
	return f.attached[daemonID], nil
}

func (f *fakeFingerprintRepo) ClaimOfflineDaemon(_ context.Context, daemonID, _, _ string, _ time.Time, _ time.Duration) (bool, error) {
	if f.attachErr != nil {
		return false, f.attachErr
	}
	if f.attached[daemonID] {
		return false, nil
	}
	if f.attached == nil {
		f.attached = make(map[string]bool)
	}
	f.attached[daemonID] = true
	return true, nil
}

// ListDaemonsByUserID makes the fake the hostname lookup too, over the same
// rows.
func (f *fakeFingerprintRepo) ListDaemonsByUserID(_ context.Context, userID string) ([]*db.Daemon, error) {
	var out []*db.Daemon
	for _, d := range f.rows {
		if d.UserID == userID {
			out = append(out, d)
		}
	}
	return out, nil
}

func machineRow(id, userID, hostname, fingerprint string) *db.Daemon {
	d := &db.Daemon{ID: id, UserID: userID, Hostname: ptrStr(hostname)}
	if fingerprint != "" {
		d.MachineFingerprint = ptrStr(fingerprint)
	}
	return d
}

func resolveWith(repo *fakeFingerprintRepo, reg unboundRegistration, connectedHere ...string) string {
	here := func(id string) bool {
		for _, c := range connectedHere {
			if c == id {
				return true
			}
		}
		return false
	}
	return resolveUnboundMachineID(context.Background(), repo, repo, reg, here)
}

func TestResolveUnboundMachineIDReusesTheOfflineMachineAcrossAHostnameFlip(t *testing.T) {
	repo := &fakeFingerprintRepo{rows: []*db.Daemon{
		machineRow("laptop", "u1", "seans-mbp-2.lan", fpLaptop),
	}}
	got := resolveWith(repo, unboundRegistration{userID: "u1", fingerprint: fpLaptop, hostname: "Seans-MacBook-Pro-2.local"})
	require.Equal(t, "laptop", got)
}

func TestResolveUnboundMachineIDNeverStealsAConnectedMachine(t *testing.T) {
	reg := unboundRegistration{userID: "u1", fingerprint: fpLaptop, hostname: "mbp.lan"}

	// Connected on this replica. Its hostname matches too, and the hostname
	// fallback must not hand it over either: a second daemon on the same
	// machine gets a machine of its own.
	repo := &fakeFingerprintRepo{rows: []*db.Daemon{machineRow("live", "u1", "mbp.lan", fpLaptop)}}
	got := resolveWith(repo, reg, "live")
	require.NotEqual(t, "live", got)
	require.NoError(t, uuid.Validate(got))

	// Connected on another replica: its attachment lease is fresh.
	repo.attached = map[string]bool{"live": true}
	require.NotEqual(t, "live", resolveWith(repo, reg))

	// A lease that cannot be read is treated as connected.
	repo.attached = nil
	repo.attachErr = errors.New("db down")
	require.NotEqual(t, "live", resolveWith(repo, reg))
}

func TestResolveUnboundMachineIDPicksTheOneOfflineMachineBesideConnectedOnes(t *testing.T) {
	repo := &fakeFingerprintRepo{
		rows: []*db.Daemon{
			machineRow("worktree-a", "u1", "mbp.lan", fpLaptop),
			machineRow("desktop-app", "u1", "mbp.lan", fpLaptop),
		},
		attached: map[string]bool{"worktree-a": true},
	}
	got := resolveWith(repo, unboundRegistration{userID: "u1", fingerprint: fpLaptop, hostname: "mbp.local"})
	require.Equal(t, "desktop-app", got)
}

func TestResolveUnboundMachineIDMintsWhenSeveralOfflineMachinesShareTheFingerprint(t *testing.T) {
	repo := &fakeFingerprintRepo{rows: []*db.Daemon{
		machineRow("instance-1", "u1", "mbp.lan", fpLaptop),
		machineRow("instance-2", "u1", "mbp.lan", fpLaptop),
	}}
	got := resolveWith(repo, unboundRegistration{userID: "u1", fingerprint: fpLaptop, hostname: "mbp.lan"})
	require.NotEqual(t, "instance-1", got)
	require.NotEqual(t, "instance-2", got)
	require.NoError(t, uuid.Validate(got))
}

func TestResolveUnboundMachineIDIsScopedToTheOwnerAndOrg(t *testing.T) {
	// Another user's machine with the same fingerprint is never a candidate,
	// even when the lookup returns it (the store scopes by user; this pins it).
	repo := &fakeFingerprintRepo{rows: []*db.Daemon{machineRow("theirs", "u2", "mbp.lan", fpLaptop)}}
	got := resolveUnboundMachineID(context.Background(), crossUserRepo{repo}, repo,
		unboundRegistration{userID: "u1", fingerprint: fpLaptop, hostname: "other"}, nil)
	require.NotEqual(t, "theirs", got)

	// A machine recorded in another org is skipped; one in the credential's
	// org is reused.
	org := "org-a"
	inOrgA := machineRow("in-org-a", "u1", "mbp.lan", fpLaptop)
	inOrgA.OrgID = &org
	repo = &fakeFingerprintRepo{rows: []*db.Daemon{inOrgA}}
	require.NotEqual(t, "in-org-a", resolveWith(repo, unboundRegistration{userID: "u1", credentialOrg: "org-b", fingerprint: fpLaptop, hostname: "x"}))
	require.Equal(t, "in-org-a", resolveWith(repo, unboundRegistration{userID: "u1", credentialOrg: "org-a", fingerprint: fpLaptop, hostname: "x"}))

	// A row reserved for a bound credential is never a candidate.
	reserved := machineRow("reserved", "u1", "mbp.lan", fpLaptop)
	reserved.RequiresBoundToken = true
	repo = &fakeFingerprintRepo{rows: []*db.Daemon{reserved}}
	require.NotEqual(t, "reserved", resolveWith(repo, unboundRegistration{userID: "u1", fingerprint: fpLaptop, hostname: "x"}))
}

// crossUserRepo returns every row whatever the user, to prove the resolver's
// own owner check.
type crossUserRepo struct{ *fakeFingerprintRepo }

func (c crossUserRepo) ListDaemonsByMachineFingerprint(_ context.Context, _, _ string) ([]*db.Daemon, error) {
	return c.rows, nil
}

func TestResolveUnboundMachineIDOldDaemonKeepsTheHostnameFallback(t *testing.T) {
	// A daemon that predates the field sends no fingerprint: the hostname
	// fallback runs exactly as before, and the fingerprint lookup not at all.
	repo := &fakeFingerprintRepo{rows: []*db.Daemon{machineRow("old", "u1", "mbp.lan", "")}}
	got := resolveWith(repo, unboundRegistration{userID: "u1", hostname: "mbp.lan"})
	require.Equal(t, "old", got)
	require.Zero(t, repo.listCalls)
}

func TestResolveUnboundMachineIDFallsBackToTheHostnameWhenNoMachineHasTheFingerprint(t *testing.T) {
	// The first registration of a release that sends the fingerprint: the
	// machine's row predates it and has none, so the hostname finds it.
	repo := &fakeFingerprintRepo{rows: []*db.Daemon{machineRow("before-upgrade", "u1", "mbp.lan", "")}}
	require.Equal(t, "before-upgrade", resolveWith(repo, unboundRegistration{userID: "u1", fingerprint: fpLaptop, hostname: "mbp.lan"}))

	// A row with the same hostname but another fingerprint is another
	// machine or OS user: never taken by hostname.
	repo = &fakeFingerprintRepo{rows: []*db.Daemon{machineRow("namesake", "u1", "mbp.lan", fpOther)}}
	require.NotEqual(t, "namesake", resolveWith(repo, unboundRegistration{userID: "u1", fingerprint: fpLaptop, hostname: "mbp.lan"}))

	// A failed fingerprint lookup degrades to the hostname, never to a
	// refused connection.
	repo = &fakeFingerprintRepo{rows: []*db.Daemon{machineRow("by-host", "u1", "mbp.lan", "")}, listErr: errors.New("db down")}
	require.Equal(t, "by-host", resolveWith(repo, unboundRegistration{userID: "u1", fingerprint: fpLaptop, hostname: "mbp.lan"}))
}

func TestValidMachineFingerprint(t *testing.T) {
	ctx := context.Background()
	require.Equal(t, fpLaptop, validMachineFingerprint(ctx, "u1", "  "+fpLaptop+" "))
	require.Equal(t, "", validMachineFingerprint(ctx, "u1", ""))
	require.Equal(t, "", validMachineFingerprint(ctx, "u1", "raw-machine-id"), "a malformed fingerprint is ignored")
	require.Equal(t, "", validMachineFingerprint(ctx, "u1", strings.ToUpper(fpLaptop)))
}

// Against the real schema: the fingerprint is persisted by the registration
// upsert, kept by one that sends none, looked up only within its owner, and a
// fresh attachment lease keeps the machine from being reused.
func TestResolveUnboundMachineIDAgainstTheRegistry(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	userA := "fp-user-a-" + uuid.NewString()
	userB := "fp-user-b-" + uuid.NewString()

	laptop := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: laptop, UserID: userA, Hostname: ptrStr("seans-mbp-2.lan"), MachineFingerprint: ptrStr(fpLaptop)}))
	// A later registration without the field keeps the stored fingerprint.
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: laptop, UserID: userA, Hostname: ptrStr("seans-mbp-2.lan")}))
	// Another user's machine with the very same fingerprint.
	theirs := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: theirs, UserID: userB, Hostname: ptrStr("seans-mbp-2.lan"), MachineFingerprint: ptrStr(fpLaptop)}))

	// Found by it after both writes, and only for its own owner.
	rows, err := rowreads.Of(repo).ListDaemonsByMachineFingerprint(ctx, userA, fpLaptop)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, laptop, rows[0].ID)

	reg := unboundRegistration{userID: userA, fingerprint: fpLaptop, hostname: "Seans-MacBook-Pro-2.local"}
	require.Equal(t, laptop, resolveUnboundMachineID(ctx, rowreads.WithRepo(repo), rowreads.WithRepo(repo), reg, nil))

	// User B's daemon on the same machine finds its own row, never A's.
	regB := unboundRegistration{userID: userB, fingerprint: fpLaptop, hostname: "Seans-MacBook-Pro-2.local"}
	require.Equal(t, theirs, resolveUnboundMachineID(ctx, rowreads.WithRepo(repo), rowreads.WithRepo(repo), regB, nil))

	// Once the laptop holds a fresh lease (connected on some replica), a
	// second daemon with the fingerprint gets a machine of its own.
	require.NoError(t, rowreads.Of(repo).UpsertDaemonAttachment(ctx, &db.DaemonAttachment{
		DaemonID: laptop, UserID: userA, Source: db.DaemonAttachmentSourceInbound,
	}))
	second := resolveUnboundMachineID(ctx, rowreads.WithRepo(repo), rowreads.WithRepo(repo), reg, nil)
	require.NotEqual(t, laptop, second)
	require.NotEqual(t, theirs, second)
}
