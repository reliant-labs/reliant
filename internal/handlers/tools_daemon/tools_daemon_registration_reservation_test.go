package tools_daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/stretchr/testify/require"
)

type failedRegistrationRepo struct {
	Repository
	fail bool
}

func (r *failedRegistrationRepo) UpsertDaemon(ctx context.Context, d *db.Daemon) error {
	if r.fail {
		return errors.New("registration persistence failed")
	}
	return r.Repository.UpsertDaemon(ctx, d)
}

func TestRegistrationReservationCleanupKeepsNewerSession(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	id, user := uuid.NewString(), uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, machineRow(id, user, "laptop", fpLaptop)))
	reservation := &machineReservation{}
	got := resolveUnboundMachineID(ctx, rowreads.WithRepo(repo), rowreads.WithRepo(repo), unboundRegistration{userID: user, fingerprint: fpLaptop, reservation: reservation}, nil)
	require.Equal(t, id, got)
	require.Equal(t, id, reservation.daemonID)
	require.False(t, reservation.attachedAt.IsZero())
	newer := reservation.attachedAt.Add(time.Second)
	require.NoError(t, rowreads.Of(repo).UpsertDaemonAttachment(ctx, &db.DaemonAttachment{DaemonID: id, UserID: user, Source: db.DaemonAttachmentSourceInbound, AttachedAt: newer, LastStreamActivity: newer}))
	require.NoError(t, store.ReleaseDaemonAttachment(ctx, repo.ORM(), id, reservation.attachedAt))
	attached, err := rowreads.Of(repo).IsDaemonIDAttached(ctx, id, 90*time.Second)
	require.NoError(t, err)
	require.True(t, attached, "failed registration cleanup must not delete a newer session")
}

func TestRegistrationFailureReleasesAdoptionReservation(t *testing.T) {
	for _, fingerprint := range []string{fpLaptop, ""} {
		for _, failure := range []string{"version", "projects", "persistence"} {
			t.Run(failure+fingerprint, func(t *testing.T) {
				repo, cleanup := db.SetupTestDB(t)
				defer cleanup()
				ctx := context.Background()
				id, user := uuid.NewString(), uuid.NewString()
				require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, machineRow(id, user, "laptop", fingerprint)))
				wrapped := &failedRegistrationRepo{Repository: rowreads.WithRepo(repo)}
				svc := newTestService(rowreads.WithRepo(repo))
				svc.deps.Repo = wrapped
				svc.deps.ClientVersions = testFloorPolicy(true)
				reg := &reliantv1.DaemonRegister{Hostname: "laptop", MachineFingerprint: fingerprint, CommitTimeUnix: floorCommitTime}
				switch failure {
				case "version":
					reg.CommitTimeUnix = floorCommitTime - 1
				case "projects":
					svc.deps.Installs = &MockProjectDaemons{ListProjectDaemonsForDaemonFunc: func(context.Context, string) ([]*db.ProjectDaemon, error) {
						return nil, errors.New("project lookup failed")
					}}
				case "persistence":
					wrapped.fail = true
				}
				stream := sendRegistration(t, svc, user, reg)
				_, err := stream.Receive()
				require.Error(t, err)
				attached, err := rowreads.Of(repo).IsDaemonIDAttached(ctx, id, 90*time.Second)
				require.NoError(t, err)
				require.False(t, attached, "a refused registration must not leave a lease")
				wrapped.fail = false
				svc.deps.Installs = noInstalls()
				reg.CommitTimeUnix = floorCommitTime
				retry := sendRegistration(t, svc, user, reg)
				ack, err := retry.Receive()
				require.NoError(t, err)
				require.Equal(t, id, ack.GetRegistrationAck().GetDaemonId())
			})
		}
	}
}
