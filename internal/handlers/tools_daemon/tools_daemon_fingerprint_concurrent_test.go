package tools_daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/stretchr/testify/require"
)

// Both replicas finish reading the offline lease before either can claim it.
type synchronizedFingerprintRepo struct {
	rowreads.Repo
	ready   chan struct{}
	proceed chan struct{}
}

func (r synchronizedFingerprintRepo) IsDaemonIDAttached(ctx context.Context, id string, threshold time.Duration) (bool, error) {
	attached, err := r.Repo.IsDaemonIDAttached(ctx, id, threshold)
	r.ready <- struct{}{}
	<-r.proceed
	return attached, err
}

func TestConcurrentFingerprintRegistrationsClaimOfflineMachineOnce(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	id, user := uuid.NewString(), uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: user, MachineFingerprint: ptrStr(fpLaptop)}))
	synced := synchronizedFingerprintRepo{Repo: rowreads.WithRepo(repo), ready: make(chan struct{}, 2), proceed: make(chan struct{})}
	results := make(chan string, 2)
	reg := unboundRegistration{userID: user, fingerprint: fpLaptop, hostname: "laptop"}
	for range 2 {
		go func() { results <- resolveUnboundMachineID(ctx, synced, rowreads.WithRepo(repo), reg, nil) }()
	}
	testkit.Receive(t, "first registration reads the offline lease", synced.ready)
	testkit.Receive(t, "second registration reads the offline lease", synced.ready)
	close(synced.proceed)
	first := testkit.Receive(t, "first claim result", results)
	second := testkit.Receive(t, "second claim result", results)
	require.NotEqual(t, first, second)
	require.True(t, first == id || second == id, "exactly one registration must adopt the offline row")
}

func TestHostnameFallbackEnforcesCandidateRestrictions(t *testing.T) {
	for _, lookupFails := range []bool{false, true} {
		for _, fingerprint := range []string{fpLaptop, ""} {
			for _, kind := range []string{"org", "reserved", "owner"} {
				t.Run(kind+fingerprint+map[bool]string{false: "/lookup", true: "/error"}[lookupFails], func(t *testing.T) {
					row := machineRow("excluded", "u1", "same-host", fpLaptop)
					switch kind {
					case "org":
						row.OrgID = ptrStr("org-a")
					case "reserved":
						row.RequiresBoundToken = true
					case "owner":
						row.UserID = "u2"
					}
					repo := &fakeFingerprintRepo{rows: []*db.Daemon{row}}
					if lookupFails {
						repo.listErr = errors.New("lookup failed")
					}
					got := resolveUnboundMachineID(context.Background(), repo, unscopedHostnameRepo{repo}, unboundRegistration{userID: "u1", credentialOrg: "org-b", fingerprint: fingerprint, hostname: "same-host"}, nil)
					require.NotEqual(t, row.ID, got)
					require.NoError(t, uuid.Validate(got))
				})
			}
		}
	}
}

type unscopedHostnameRepo struct{ *fakeFingerprintRepo }

func (r unscopedHostnameRepo) ListDaemonsByUserID(context.Context, string) ([]*db.Daemon, error) {
	return r.rows, nil
}
