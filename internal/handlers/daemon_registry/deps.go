// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them. rowreads.Repo satisfies Repository.
package daemon_registry

import (
	"context"
	"time"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// Repository is the slice of rowreads.Repo the daemon_registry handlers use.
type Repository interface {
	GetDaemon(ctx context.Context, id string) (*db.Daemon, error)
	ListDaemonsByUserID(ctx context.Context, userID string) ([]*db.Daemon, error)
	ListFreshDaemonAttachmentsForUser(ctx context.Context, userID string, staleThreshold time.Duration) ([]*db.DaemonAttachment, error)
	ListDaemonLocalModels(ctx context.Context, userID string) (map[string]string, error)
	ListDaemonStorageState(ctx context.Context, userID string) (map[string]string, error)

	SetDefaultDaemon(ctx context.Context, userID, daemonID string) error
}

// Pools reads and writes machine labels and pools
// (dev-docs/design/machine-pools.md). store.MachinePoolExtStore satisfies it.
type Pools interface {
	SetDaemonLabels(ctx context.Context, userID, daemonID string, labels map[string]string) (bool, error)
	ListMachinePoolsForUser(ctx context.Context, userID string) ([]*core.MachinePool, error)
	PutMachinePool(ctx context.Context, p *core.MachinePool, newID string, now time.Time) (*core.MachinePool, error)
	DeleteMachinePoolByName(ctx context.Context, userID, name string) error
	ListMachinePoolMembers(ctx context.Context, pool *core.MachinePool, projectID string) ([]core.MachinePoolMemberRow, error)
}

// PoolQueues reads the runs waiting for a pool's slots, for ListMachinePools
// (internal/machinepool queue.go). store.MachinePoolWaiterExtStore satisfies
// it.
type PoolQueues interface {
	ListMachinePoolWaiters(ctx context.Context, poolID string) ([]core.MachinePoolWaiter, error)
}

// MachineSamples reads what a machine reported over time. It checks no owner:
// the caller decides whose machine it is. store.MachineSampleExtStore satisfies
// it.
type MachineSamples interface {
	MachineHistory(ctx context.Context, daemonID string, from, to time.Time, step time.Duration) ([]core.MachineHistoryPoint, error)
	MachineWriters(ctx context.Context, userID, daemonID string, windows []core.WriterWindow, limit int) (map[string][]core.DiskWriter, error)
}

// MachineAlerts reads what was wrong with a machine, on the same terms.
// store.MachineAlertExtStore satisfies it.
type MachineAlerts interface {
	ListMachineAlerts(ctx context.Context, daemonID string, since time.Time, limit int) ([]core.MachineAlert, error)
}

// MachineDrives reads what is kept of a machine's drives, and sets whether its
// daemon may use sudo to read them. store.MachineDriveReportExtStore satisfies it.
type MachineDrives interface {
	GetMachineDrives(ctx context.Context, userID, daemonID string) (core.MachineDrives, error)
	SetMachineDriveSudo(ctx context.Context, userID, daemonID string, allowed bool) error
}

// Mirror writes a renamed machine's name onto its registry row.
// daemonmirror.Service satisfies it.
type Mirror interface {
	UpsertDaemonIdentity(ctx context.Context, id core.DaemonIdentity) (bool, error)
}

// MachineNames renames a machine at the control plane, which owns the name.
// controlplane.Service implements it.
type MachineNames interface {
	RenameDaemon(ctx context.Context, jwt, daemonID, name string) error
}

// MemberIdleTimeouts sets a managed machine's idle timeout at the control
// plane. controlplane.Service implements it.
type MemberIdleTimeouts interface {
	SetDaemonIdleTimeout(ctx context.Context, jwt, daemonID, idleTimeout string) error
}

// Router is the slice of toolexec.DaemonRouter the daemon_registry handlers
// use. toolexec.DaemonRouter implements it.
type Router interface {
	IsDaemonOnline(ctx context.Context, userID string, selector *toolexec.DaemonSelector) (bool, error)
	SendDaemonCommandToDaemon(ctx context.Context, userID, daemonID, commandType string, payload []byte, timeoutMs int32) ([]byte, error)
	RefreshLocalModels(ctx context.Context, userID, daemonID string) (*pb.LocalModelInventory, error)
}
