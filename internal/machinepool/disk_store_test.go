// Copyright (c) 2026 Reliant Labs
package machinepool_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/diskwatch"
	"github.com/reliant-labs/reliant/internal/machinepool"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

const gib = uint64(1) << 30

// diskEnv is disk-aware placement over Postgres.
type diskEnv struct {
	*storetest.Env
	t      *testing.T
	pools  store.MachinePoolExtStore
	placer *machinepool.RunPlacer
}

func newDiskEnv(t *testing.T) *diskEnv {
	t.Helper()
	env := storetest.New(t)
	pools := store.NewMachinePoolExtStore(env.ORM)
	return &diskEnv{Env: env, t: t, pools: pools,
		placer: machinepool.NewRunPlacer(pools, store.NewRunMachinePlacementExtStore(env.ORM), env.ORM).
			WithQueue(store.NewMachinePoolWaiterExtStore(env.ORM))}
}

func (e *diskEnv) exec(query string, args ...any) {
	e.t.Helper()
	_, err := e.SQL.Exec(query, args...)
	require.NoError(e.t, err, query)
}

func (e *diskEnv) project(owner string) string {
	e.t.Helper()
	id, now := "project-"+owner, time.Now().UTC()
	require.NoError(e.t, rowreads.Of(e.Repo).CreateProject(context.Background(), &core.Project{ID: id, UserID: owner, Name: id, Path: "/srv/" + id, CreatedAt: now, UpdatedAt: now}))
	return id
}

// machine is owner's connected machine with owner's project on it, which has
// just reported freeGiB free.
func (e *diskEnv) machine(owner, id string, labels map[string]string, freeGiB uint64) {
	e.t.Helper()
	ctx, now := context.Background(), time.Now().UTC()
	require.NoError(e.t, rowreads.Of(e.Repo).UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: owner, Hostname: &id}))
	ok, err := store.SetDaemonLabels(ctx, e.ORM, owner, id, labels)
	require.NoError(e.t, err)
	require.True(e.t, ok)
	_, err = store.UpsertDaemonAttachment(ctx, e.ORM, &core.DaemonAttachment{DaemonID: id, UserID: owner,
		Source: core.DaemonAttachmentSourceInbound, AttachedAt: now.Add(-time.Hour), LastStreamActivity: now})
	require.NoError(e.t, err)
	require.NoError(e.t, store.AttachProjectDaemon(ctx, e.Repo.ORM(), "project-"+owner, id, "/srv/"+id, nil))
	e.exec(`INSERT INTO project_machine_catalogs (project_id, daemon_id, workflows_json, pushed_at, updated_at) VALUES ($1, $2, '[{"slug":"pr","content_hash":"A"}]', now(), now())
ON CONFLICT (project_id, daemon_id) DO UPDATE SET workflows_json = EXCLUDED.workflows_json`, "project-"+owner, id)
	report, err := diskwatch.Encode(diskwatch.Stamp(&reliantv1.DiskReport{Volumes: []*reliantv1.DiskVolume{{Label: "home", TotalBytes: 878 * gib, FreeBytes: freeGiB * gib}}}, nil, now))
	require.NoError(e.t, err)
	require.NoError(e.t, store.SetDaemonStorageState(ctx, e.ORM, id, report))
}

func (e *diskEnv) pool(owner, name string, selector map[string]string) machinepool.Pool {
	e.t.Helper()
	row, err := store.PutMachinePool(context.Background(), e.ORM, &core.MachinePool{UserID: owner, Name: name, Selector: selector, MaxRunsPerMember: 8}, "pool-"+owner+"-"+name, time.Now().UTC())
	require.NoError(e.t, err)
	return machinepool.PoolFromCore(row)
}

// request is a live run of owner's that asks pool for need.
func (e *diskEnv) request(owner, pool, run string, need machinepool.DiskNeed) machinepool.RunRequest {
	e.t.Helper()
	ctx, now := context.Background(), time.Now().UTC()
	require.NoError(e.t, rowreads.Of(e.Repo).CreateChat(ctx, &db.Chat{ID: run, UserID: owner, ProjectID: "project-" + owner, Title: run, State: db.ChatStateIdle, CreatedAt: now, UpdatedAt: now, LastActive: now}))
	require.NoError(e.t, rowreads.WorkflowsOf(e.Repo).CreateWorkflow(ctx, &db.Workflow{ID: run, ChatID: run, WorkflowName: "pr", Thread: run, Status: core.Active(), CreatedAt: now}))
	return machinepool.RunRequest{PlaceRunInput: machinepool.PlaceRunInput{ChatID: run, WorkflowID: run, Pool: pool}, UserID: owner, ProjectID: "project-" + owner, Disk: need}
}

// One machine in two pools has room for one more run. A launch onto one pool
// takes it and has not committed when a run is placed on the other: that one
// waits for it, on the machine's lock and not the pool's, and then sees the
// room gone. Both slot guards, the firing's and the run's, are held to it.
func TestDisk_TwoPoolsNeverShareTheLastRoom(t *testing.T) {
	t.Parallel()
	need := machinepool.DiskNeed{MinFreeBytes: 100 * gib, PerRunBytes: 10 * gib}
	for _, second := range []string{"run", "firing"} {
		t.Run(second, func(t *testing.T) {
			t.Parallel()
			e := newDiskEnv(t)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			e.project("alice")
			e.machine("alice", "box", map[string]string{"ci": "yes", "gate": "yes"}, 105)
			ci, gate := e.pool("alice", "ci", map[string]string{"ci": "yes"}), e.pool("alice", "gate", map[string]string{"gate": "yes"})
			e.request("alice", "ci", "first", need)
			req := e.request("alice", "gate", "second", need)
			box := machinepool.Member{DaemonID: "box", Name: "box"}
			ask := func(run string) machinepool.Ask {
				a := machinepool.RunAsk(run, "", 0)
				a.Disk = need
				return a
			}

			// place is the second placement: the reason it was turned away, ""
			// when it was given the machine.
			place := func() (string, error) {
				if second == "run" {
					out, err := e.placer.PlaceRun(ctx, req)
					return out.Reason, err
				}
				var reason string
				err := e.ORM.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) (err error) {
					reason, err = e.placer.SlotGuardFor(gate, box, "project-alice", ask("second"))(ctx)
					return err
				})
				return reason, err
			}
			type answer struct {
				reason string
				err    error
			}
			answered := make(chan answer, 1)
			require.NoError(t, e.ORM.RunTx(ctx, orm.ReadCommitted, func(tx context.Context) error {
				reason, err := e.placer.SlotGuardFor(ci, box, "project-alice", ask("first"))(tx)
				if err != nil || reason != "" {
					t.Errorf("first launch: %q %v, want the machine", reason, err)
					return err
				}
				if _, err := store.RecordRunMachinePlacement(tx, e.ORM, &core.RunMachinePlacement{WorkflowID: "first", ChatID: "first", UserID: "alice",
					MachinePoolID: ci.ID, Selector: ci.Selector, DaemonID: "box", DiskPerRunBytes: need.PerRunBytes}); err != nil {
					return err
				}
				go func() {
					reason, err := place()
					answered <- answer{reason, err}
				}()
				// Until the second is waiting on this transaction, or did not.
				for tx.Err() == nil {
					var waiting int
					if err := e.SQL.QueryRowContext(ctx, `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted`).Scan(&waiting); err != nil {
						return err
					}
					if waiting > 0 || len(answered) > 0 {
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
				return nil
			}))
			got := <-answered
			require.NoError(t, got.err)
			want := machinepool.MemberBusy
			if second == "run" { // it places again, and waits saying why
				want = "box: not enough disk (105 GiB free, 10 GiB of it kept for runs already here; the run needs 100 GiB)"
			}
			require.Contains(t, got.reason, want, "both launches counted on the same 105 GiB")
		})
	}
}

// Two owners' machines carry the same labels. Each owner's runs are placed by
// that owner's machine, report and kept disk alone, and the other's never show
// in why a run waits.
func TestDisk_TenantIsolation(t *testing.T) {
	t.Parallel()
	e := newDiskEnv(t)
	ctx := context.Background()
	labels := map[string]string{"pool": "pipeline"}
	owners := []struct {
		name          string
		free, kept    uint64 // GiB
		fits, tooMuch uint64
	}{
		{"alice", 120, 10, 110, 111}, // bob's roomier machine must not take alice's runs
		{"bob", 500, 30, 470, 471},
	}
	for _, o := range owners {
		e.project(o.name)
		e.machine(o.name, "box-"+o.name, labels, o.free)
		e.pool(o.name, "pipeline", labels)
		out, err := e.placer.PlaceRun(ctx, e.request(o.name, "pipeline", "held-"+o.name, machinepool.DiskNeed{PerRunBytes: o.kept * gib}))
		require.NoError(t, err)
		require.Equal(t, "box-"+o.name, out.DaemonID)
	}
	for i, o := range owners {
		other := owners[1-i]
		out, err := e.placer.PlaceRun(ctx, e.request(o.name, "pipeline", "fits-"+o.name, machinepool.DiskNeed{MinFreeBytes: o.fits * gib}))
		require.NoError(t, err)
		require.Equal(t, "box-"+o.name, out.DaemonID, "%s has exactly this much left on their own machine", o.name)

		out, err = e.placer.PlaceRun(ctx, e.request(o.name, "pipeline", "waits-"+o.name, machinepool.DiskNeed{MinFreeBytes: o.tooMuch * gib}))
		require.NoError(t, err)
		require.True(t, out.Waiting, "%+v", out)
		require.Contains(t, out.Reason, "box-"+o.name+": not enough disk")
		require.False(t, strings.Contains(out.Reason, other.name), "%s's reason names the other owner's machine: %s", o.name, out.Reason)

		// Naming the other owner's machine reads nothing of it.
		rows, err := e.pools.ListMachineDisk(ctx, o.name, []string{"box-alice", "box-bob"})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, "box-"+o.name, rows[0].DaemonID)
		require.Equal(t, o.kept*gib, rows[0].ReservedBytes)
	}
}
