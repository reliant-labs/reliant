package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/uptrace/bun"
	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// Machine pools (dev-docs/design/machine-pools.md). A pool's members are not
// stored: they are the owner's daemons whose labels contain its selector, so
// every read here joins daemons by `labels @> selector`.

// MachinePoolExtra holds no computed fields; it exists for the generated
// struct's embed.
type MachinePoolExtra struct{}

func machinePoolToCore(row *MachinePool) (*core.MachinePool, error) {
	selector := map[string]string{}
	if len(row.Selector) > 0 {
		if err := json.Unmarshal(row.Selector, &selector); err != nil {
			return nil, fmt.Errorf("read machine pool %s selector: %w", row.ID, err)
		}
	}
	var limits map[string]core.MachinePoolMemberLimit
	if len(row.MemberLimits) > 0 {
		if err := json.Unmarshal(row.MemberLimits, &limits); err != nil {
			return nil, fmt.Errorf("read machine pool %s member limits: %w", row.ID, err)
		}
	}
	pool := &core.MachinePool{
		ID: row.ID, UserID: row.UserID, Name: row.Name, Selector: selector,
		MinMembers: int(row.MinMembers), MaxMembers: int(row.MaxMembers), MemberSize: row.MemberSize,
		MaxRunsPerMember: int(row.MaxRunsPerMember), MemberIdleTimeout: core.DefaultMemberIdleTimeout,
		ReservedSlots: int(row.ReservedSlots), ReservedMinPriority: int(row.ReservedMinPriority),
		MemberLimits: limits,
		CreatedAt:    row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
	if row.MemberIdleTimeout != nil && *row.MemberIdleTimeout != "" {
		pool.MemberIdleTimeout = *row.MemberIdleTimeout
	}
	return pool, nil
}

func scanMachinePools(rows []*MachinePool) ([]*core.MachinePool, error) {
	out := make([]*core.MachinePool, 0, len(rows))
	for _, r := range rows {
		p, err := machinePoolToCore(r)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// GetMachinePoolForUser reads one of userID's pools by id;
// core.ErrMachinePoolNotFound when it is missing or another user's.
func GetMachinePoolForUser(ctx context.Context, db orm.Context, userID, id string) (*core.MachinePool, error) {
	var row MachinePool
	err := db.Bun().NewSelect().Model(&row).Where("id = ? AND user_id = ?", id, userID).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, core.ErrMachinePoolNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read machine pool %s: %w", id, err)
	}
	return machinePoolToCore(&row)
}

// GetMachinePoolByName reads userID's pool of that name.
func GetMachinePoolByName(ctx context.Context, db orm.Context, userID, name string) (*core.MachinePool, error) {
	var row MachinePool
	err := db.Bun().NewSelect().Model(&row).Where("user_id = ? AND name = ?", userID, name).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, core.ErrMachinePoolNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read machine pool %q: %w", name, err)
	}
	return machinePoolToCore(&row)
}

// ListMachinePoolsForUser lists userID's pools by name.
func ListMachinePoolsForUser(ctx context.Context, db orm.Context, userID string) ([]*core.MachinePool, error) {
	var rows []*MachinePool
	if err := db.Bun().NewSelect().Model(&rows).Where("user_id = ?", userID).Order("name").Scan(ctx); err != nil {
		return nil, fmt.Errorf("list machine pools: %w", err)
	}
	return scanMachinePools(rows)
}

// PutMachinePool creates userID's pool named p.Name, or replaces its
// definition (keeping its id), and returns the stored row. A reservation
// machine_pools_reserved_slots_valid refuses is core.ErrInvalidMachinePoolReservation.
func PutMachinePool(ctx context.Context, db orm.Context, p *core.MachinePool, newID string, now time.Time) (*core.MachinePool, error) {
	var stored *core.MachinePool
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		// Lock the owner/name even on creation: a row lock alone cannot
		// serialize two writers when the pool does not exist yet.
		key, err := json.Marshal([]string{p.UserID, p.Name})
		if err != nil {
			return err
		}
		if _, err := db.Bun().NewRaw(`SELECT pg_advisory_xact_lock(hashtextextended(?, 0))`, "machine-pool:"+string(key)).Exec(ctx); err != nil {
			return fmt.Errorf("lock machine pool: %w", err)
		}
		merged := *p
		if p.KeepReservedSlots || p.KeepReservedMinPriority || p.KeepMemberLimits {
			current, err := GetMachinePoolByName(ctx, db, p.UserID, p.Name)
			if err != nil && !errors.Is(err, core.ErrMachinePoolNotFound) {
				return err
			}
			if current == nil {
				current = &core.MachinePool{}
			}
			if p.KeepReservedSlots {
				merged.ReservedSlots = current.ReservedSlots
			}
			if p.KeepReservedMinPriority {
				merged.ReservedMinPriority = current.ReservedMinPriority
			}
			if p.KeepMemberLimits {
				merged.MemberLimits = current.MemberLimits
			}
			if err := merged.ValidateReservation(); err != nil {
				return svcerr.InvalidArgument(err.Error())
			}
		}
		stored, err = putMachinePool(ctx, db, &merged, newID, now)
		return err
	})
	return stored, err
}

func putMachinePool(ctx context.Context, db orm.Context, p *core.MachinePool, newID string, now time.Time) (*core.MachinePool, error) {
	selector, err := json.Marshal(p.Selector)
	if err != nil {
		return nil, fmt.Errorf("encode machine pool selector: %w", err)
	}
	limits := []byte("{}")
	if len(p.MemberLimits) > 0 {
		if limits, err = json.Marshal(p.MemberLimits); err != nil {
			return nil, fmt.Errorf("encode machine pool member limits: %w", err)
		}
	}
	idleTimeout := p.MemberIdleTimeout
	if idleTimeout == "" {
		idleTimeout = core.DefaultMemberIdleTimeout
	}
	var row MachinePool
	err = db.Bun().NewRaw(`
INSERT INTO machine_pools (id, user_id, name, selector, min_members, max_members, member_size, max_runs_per_member, member_idle_timeout, reserved_slots, reserved_min_priority, member_limits, created_at, updated_at)
VALUES (?0, ?1, ?2, ?3::jsonb, ?4, ?5, ?6, ?7, ?9, ?10, ?11, ?12::jsonb, ?8, ?8)
ON CONFLICT (user_id, name) DO UPDATE SET
    selector = EXCLUDED.selector,
    min_members = EXCLUDED.min_members,
    max_members = EXCLUDED.max_members,
    member_size = EXCLUDED.member_size,
    max_runs_per_member = EXCLUDED.max_runs_per_member,
    member_idle_timeout = EXCLUDED.member_idle_timeout,
    reserved_slots = EXCLUDED.reserved_slots,
    reserved_min_priority = EXCLUDED.reserved_min_priority,
    member_limits = EXCLUDED.member_limits,
    updated_at = EXCLUDED.updated_at
RETURNING `+columnsOf[MachinePool]("machine_pools"),
		newID, p.UserID, p.Name, string(selector), p.MinMembers, p.MaxMembers, p.MemberSize, p.MaxRunsPerMember, now, idleTimeout,
		p.ReservedSlots, p.ReservedMinPriority, string(limits)).Scan(ctx, &row)
	if orm.ConstraintName(err) == MachinePoolConstraintReservedSlotsValid {
		return nil, core.ErrInvalidMachinePoolReservation
	}
	if err != nil {
		return nil, fmt.Errorf("write machine pool %q: %w", p.Name, err)
	}
	return machinePoolToCore(&row)
}

// DeleteMachinePoolByName deletes userID's pool of that name.
// core.ErrMachinePoolNotFound when there is none; core.ErrMachinePoolInUse
// while a trigger runs on it (triggers.machine_pool_id is ON DELETE RESTRICT).
func DeleteMachinePoolByName(ctx context.Context, db orm.Context, userID, name string) error {
	res, err := db.Bun().NewDelete().Model((*MachinePool)(nil)).Where("user_id = ? AND name = ?", userID, name).Exec(ctx)
	if err != nil {
		if orm.ConstraintName(err) == TriggerConstraintMachinePoolIDFkey {
			return core.ErrMachinePoolInUse
		}
		return fmt.Errorf("delete machine pool %q: %w", name, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return core.ErrMachinePoolNotFound
	}
	return nil
}

// LockMachinePool row-locks a pool for the enclosing transaction, so launches
// placing on it check and take member slots one at a time.
func LockMachinePool(ctx context.Context, db orm.Context, id string) error {
	var got string
	err := db.Bun().NewRaw(`SELECT id FROM machine_pools WHERE id = ?0 FOR UPDATE`, id).Scan(ctx, &got)
	if errors.Is(err, sql.ErrNoRows) {
		return core.ErrMachinePoolNotFound
	}
	if err != nil {
		return fmt.Errorf("lock machine pool %s: %w", id, err)
	}
	return nil
}

// LockMachineDisk takes the transaction-scoped advisory lock under which a
// placement checks a machine's disk and keeps the run's share of it. A
// machine can be a member of several pools, whose row locks (LockMachinePool)
// do not exclude each other, so the pool's lock alone would let two of them
// count on the same free space. It is taken after the pool's, for one machine
// a transaction, so placements never wait on each other in a circle. ctx must
// carry a transaction.
func LockMachineDisk(ctx context.Context, db orm.Context, daemonID string) error {
	if _, err := db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "machine-disk:"+daemonID); err != nil {
		return fmt.Errorf("lock the disk of machine %s: %w", daemonID, err)
	}
	return nil
}

// liveRootSQL is true for a chat (alias ch) whose newest root workflow is
// live: pending, active, or paused (core.WorkflowStatus.Live).
const liveRootSQL = `EXISTS (
    SELECT 1 FROM (
        SELECT w.state, w.stop_reason FROM workflows w
        WHERE w.chat_id = ch.id AND w.parent_id IS NULL
        ORDER BY w.created_at DESC LIMIT 1
    ) r
    WHERE r.state IN (1, 2) OR (r.state = 3 AND r.stop_reason = 3))`

// livePlacementSQL is true for a run placement (alias p) whose workflow is
// live, by the same states as liveRootSQL.
const livePlacementSQL = `EXISTS (
    SELECT 1 FROM workflows pw WHERE pw.id = p.workflow_id
    AND (pw.state IN (1, 2) OR (pw.state = 3 AND pw.stop_reason = 3)))`

// memberLiveRunsSQL counts the live runs on the machine daemonExpr names, as
// distinct chats: the chats a pool placed there (a trigger's launch) whose
// root run is live, and the chats with a live run placement there (a
// workflow's `daemon: {pool: …}` or labels-only selector). A chat counted by
// both (a trigger-placed chat whose run recorded its member) counts once.
//
// poolExpr (a placeholder) scopes both to one pool; "" counts every pool's,
// and every labels placement: a machine's whole load.
//
// The chats are found from the live root workflows, as machineLiveRunsSQL's
// are and for the same reason: read by (pool, member), every chat the pool
// ever placed there was tested for a live root, 22,552 of them on prod's
// busiest member (2026-12-22) against 48 live runs in all, and placement
// counts under the pool's row lock (machinepool.SlotGuardFor).
func memberLiveRunsSQL(daemonExpr, poolExpr string) string {
	chatPool, placementPool := "ch.machine_pool_id IS NOT NULL", "TRUE"
	if poolExpr != "" {
		chatPool = "ch.machine_pool_id = " + poolExpr
		placementPool = "p.machine_pool_id = " + poolExpr
	}
	return `(SELECT count(DISTINCT live.chat_id) FROM (
    SELECT ch.id AS chat_id FROM chats ch
    WHERE ch.id IN (SELECT w.chat_id FROM workflows w WHERE ` + liveRootWorkflowSQL + `)
      AND ` + chatPool + ` AND ch.active_daemon_id = ` + daemonExpr + ` AND ` + liveRootSQL + `
    UNION ALL
    SELECT p.chat_id FROM run_machine_placements p
    WHERE ` + placementPool + ` AND p.daemon_id = ` + daemonExpr + ` AND ` + livePlacementSQL + `
) live)`
}

// liveRootWorkflowSQL is true for a root workflow (alias w) in a live state,
// by the same states as liveRootSQL. The states are literals, not
// parameters, so the planner estimates them from idx_workflows_state's
// statistics (few live rows) even in a generic plan.
const liveRootWorkflowSQL = `w.parent_id IS NULL AND (w.state IN (1, 2) OR (w.state = 3 AND w.stop_reason = 3))`

// machineLiveRunsSQL counts every live run on the machine daemonExpr names,
// however it got there, as distinct chats: a chat on the machine (its
// active_daemon_id: pinned to it by id, placed by any pool, or opened there)
// whose root run is live, and a live run placement there (any pool's, or a
// labels placement's). This is the machine's load, which a pool's
// max_runs_per_member bounds and placement balances: a pool that counted
// only its own runs saw a member busy with pinned runs, or another pool's,
// as idle.
//
// The chats are found from the live root workflows (idx_workflows_state, a
// literal state) and probed by key, so the read is bounded by the runs live
// now, not by every chat the machine has ever run.
func machineLiveRunsSQL(daemonExpr string) string {
	return `(SELECT count(DISTINCT live.chat_id) FROM (
    SELECT ch.id AS chat_id FROM chats ch
    WHERE ch.id IN (SELECT w.chat_id FROM workflows w WHERE ` + liveRootWorkflowSQL + `)
      AND ch.active_daemon_id = ` + daemonExpr + ` AND ` + liveRootSQL + `
    UNION ALL
    SELECT p.chat_id FROM run_machine_placements p
    WHERE p.daemon_id = ` + daemonExpr + ` AND ` + livePlacementSQL + `
) live)`
}

// ListChatHeldPoolMembers is the members of poolID on which chatID already
// holds a live run, by the same predicates memberLiveRunsSQL counts: the
// member a pool-bound trigger placed the chat on while its root run is live,
// and the members its live run placements are on. A chat counts once among a
// member's live runs, so placing it there again takes no extra slot.
func ListChatHeldPoolMembers(ctx context.Context, db orm.Context, poolID, chatID string) ([]string, error) {
	var ids []string
	err := db.Bun().NewRaw(`
SELECT DISTINCT held.daemon_id FROM (
    SELECT ch.active_daemon_id AS daemon_id FROM chats ch
    WHERE ch.id = ?1 AND ch.machine_pool_id = ?0 AND ch.active_daemon_id IS NOT NULL AND `+liveRootSQL+`
    UNION ALL
    SELECT p.daemon_id FROM run_machine_placements p
    WHERE p.chat_id = ?1 AND p.machine_pool_id = ?0 AND `+livePlacementSQL+`
) held ORDER BY held.daemon_id`, poolID, chatID).Scan(ctx, &ids)
	if err != nil {
		return nil, fmt.Errorf("list the members of pool %s chat %s holds: %w", poolID, chatID, err)
	}
	return ids, nil
}

// ListChatHeldMachines lists every machine holding this chat's live load,
// including placements from other pools and labels-only placements.
func ListChatHeldMachines(ctx context.Context, db orm.Context, chatID string) ([]string, error) {
	var ids []string
	err := db.Bun().NewRaw(`SELECT DISTINCT held.daemon_id FROM (
    SELECT ch.active_daemon_id AS daemon_id FROM chats ch
    WHERE ch.id = ?0 AND ch.active_daemon_id IS NOT NULL AND `+liveRootSQL+`
    UNION ALL
    SELECT p.daemon_id FROM run_machine_placements p
    WHERE p.chat_id = ?0 AND `+livePlacementSQL+`
) held ORDER BY held.daemon_id`, chatID).Scan(ctx, &ids)
	return ids, err
}

// CountMachinePoolMemberLiveRuns counts this pool's live placements for capacity.
func CountMachinePoolMemberLiveRuns(ctx context.Context, db orm.Context, poolID, daemonID string) (int, error) {
	var n int
	err := db.Bun().NewRaw(`SELECT `+memberLiveRunsSQL("?1", "?0"), poolID, daemonID).Scan(ctx, &n)
	return n, err
}

// CountMachineLiveRuns counts every live run for machine-wide ranking.
func CountMachineLiveRuns(ctx context.Context, db orm.Context, daemonID string) (int, error) {
	var n int
	err := db.Bun().NewRaw(`SELECT `+machineLiveRunsSQL("?0"), daemonID).Scan(ctx, &n)
	if err != nil {
		return 0, fmt.Errorf("count live runs on %s: %w", daemonID, err)
	}
	return n, nil
}

// CountTriggerCapacityHeldByMember is, per member, how many slots of one
// trigger-capacity scope the runs pool placed there still hold: admitted
// (capacity_order set), launched and not released, the same predicate
// CanLaunchTriggerCapacity counts as occupied (occupiedForAdmission): a run
// parked on a provider holds no slot.
func CountTriggerCapacityHeldByMember(ctx context.Context, db orm.Context, poolID, userID, projectID, workflowRef string) (map[string]int, error) {
	var rows []struct {
		DaemonID string `bun:"daemon_id"`
		Held     int    `bun:"held"`
	}
	err := db.Bun().NewRaw(`
SELECT ch.active_daemon_id AS daemon_id, count(*) AS held
FROM trigger_events occupied
JOIN chats ch ON ch.id = occupied.chat_id
WHERE occupied.user_id = ?1 AND occupied.capacity_project_id = ?2 AND occupied.capacity_workflow_ref = ?3
  AND `+occupiedForAdmission+`
  AND ch.machine_pool_id = ?0 AND ch.active_daemon_id IS NOT NULL
GROUP BY ch.active_daemon_id`, poolID, userID, projectID, workflowRef).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("count capacity held on members of pool %s: %w", poolID, err)
	}
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		out[r.DaemonID] = r.Held
	}
	return out, nil
}

// ListMachinePoolMembers reads pool's members with what placement needs about
// them for projectID ("" for no project: Installed false, no catalog).
//
// Phase is derived exactly as a trigger's machine_state (namedTriggerSQL), so
// a pool and a trigger never disagree about a machine. LiveRuns counts the
// pool's runs on each member, MachineLiveRuns every live run there.
func ListMachinePoolMembers(ctx context.Context, db orm.Context, pool *core.MachinePool, projectID string) ([]core.MachinePoolMemberRow, error) {
	rows, err := ListLabelledMachines(ctx, db, pool.UserID, pool.Selector, projectID, pool.ID)
	if err != nil {
		return nil, fmt.Errorf("list members of machine pool %s: %w", pool.Name, err)
	}
	return rows, nil
}

// ListLabelledMachines reads userID's machines whose durable labels contain
// every selector entry, with what placement needs about them for projectID
// ("" for no project: Installed false, no catalog). It is the one read of
// durable labels placement makes: a pool's members, and the machines a
// labels-only `daemon: {labels: …}` places on. An empty selector selects
// nothing (machinepool.Matches).
//
// poolID scopes LiveRuns to that pool's runs on each machine; "" counts every
// live run placed on it, any pool's or a labels placement's. MachineLiveRuns
// is every live run on the machine however it got there (machineLiveRunsSQL),
// and CPUs the CPU count its daemon last reported (0 when unknown).
func ListLabelledMachines(ctx context.Context, db orm.Context, userID string, labels map[string]string, projectID, poolID string) ([]core.MachinePoolMemberRow, error) {
	if len(labels) == 0 {
		return nil, nil
	}
	selector, err := json.Marshal(labels)
	if err != nil {
		return nil, fmt.Errorf("encode machine label selector: %w", err)
	}
	liveRuns := memberLiveRunsSQL("d.id", "")
	if poolID != "" {
		liveRuns = memberLiveRunsSQL("d.id", "?3")
	}
	var rows []struct {
		DaemonID        string     `bun:"daemon_id"`
		Name            string     `bun:"name"`
		Size            string     `bun:"size"`
		Phase           string     `bun:"phase"`
		Installed       bool       `bun:"installed"`
		Verified        bool       `bun:"verified"`
		WorkflowsJSON   *string    `bun:"workflows_json"`
		PresetsJSON     *string    `bun:"presets_json"`
		CatalogPushedAt *time.Time `bun:"pushed_at"`
		CatalogChanged  *time.Time `bun:"catalog_changed_at"`
		RepoStatesJSON  *string    `bun:"repo_states_json"`
		LiveRuns        int        `bun:"live_runs"`
		MachineLiveRuns int        `bun:"machine_live_runs"`
		ResourceStats   string     `bun:"resource_stats"`
		UpgradeState    string     `bun:"upgrade_state"`
	}
	err = db.Bun().NewRaw(`
SELECT d.id AS daemon_id,
    COALESCE(NULLIF(d.name, ''), d.hostname, '')::text AS name,
    COALESCE(d.size, '')::text AS size,
    CASE WHEN EXISTS (SELECT 1 FROM daemon_attachment a WHERE a.daemon_id = d.id
           AND a.user_id = d.user_id AND a.last_stream_activity > now() - interval '90 seconds') THEN 'connected'
         WHEN d.lifecycle_phase IN ('provisioning', 'cloning') THEN 'starting'
         WHEN d.lifecycle_phase IN ('suspending', 'suspended') THEN 'suspended'
         WHEN d.lifecycle_phase = 'failed' THEN 'failed'
         ELSE 'disconnected' END::text AS phase,
    EXISTS (SELECT 1 FROM project_daemons pd WHERE pd.project_id = ?2 AND pd.daemon_id = d.id
           AND pd.install_state = 'installed') AS installed,
    -- The checkout was seen on disk since the machine's current connection.
    -- A machine whose disk is the pod's own wakes with nothing on it while
    -- install_state still says installed, so "installed" alone is not enough
    -- to put a run on a member that just connected.
    EXISTS (SELECT 1 FROM project_daemons pd JOIN daemon_attachment a ON a.daemon_id = pd.daemon_id
           WHERE pd.project_id = ?2 AND pd.daemon_id = d.id AND pd.install_state = 'installed'
           AND pd.verified_at >= a.attached_at) AS verified,
    c.workflows_json, c.presets_json, c.pushed_at, c.catalog_changed_at, c.repo_states_json,
    `+liveRuns+` AS live_runs,
    `+machineLiveRunsSQL("d.id")+` AS machine_live_runs,
    COALESCE(att.resource_stats, '') AS resource_stats,
    COALESCE(att.upgrade_state, '') AS upgrade_state
FROM daemons d
LEFT JOIN project_machine_catalogs c ON c.project_id = ?2 AND c.daemon_id = d.id
LEFT JOIN daemon_attachment att ON att.daemon_id = d.id AND att.user_id = d.user_id
WHERE d.user_id = ?0 AND d.labels @> ?1::jsonb
ORDER BY name, d.id`, userID, string(selector), projectID, poolID).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("list machines labelled %s: %w", selector, err)
	}
	out := make([]core.MachinePoolMemberRow, len(rows))
	for i, r := range rows {
		out[i] = core.MachinePoolMemberRow{
			DaemonID: r.DaemonID, Name: r.Name, Size: r.Size, Phase: r.Phase,
			Installed: r.Installed, Verified: r.Verified,
			WorkflowsJSON: r.WorkflowsJSON, PresetsJSON: r.PresetsJSON, CatalogPushedAt: r.CatalogPushedAt,
			CatalogChangedAt: r.CatalogChanged, RepoStatesJSON: r.RepoStatesJSON,
			LiveRuns: r.LiveRuns, MachineLiveRuns: r.MachineLiveRuns, CPUs: reportedCPUs(r.ResourceStats),
			Restarting: r.Phase == "connected" && core.DaemonUpgrade{State: r.UpgradeState}.Restarting(),
		}
	}
	return out, nil
}

// ListMachineDisk reads, for each machine of daemonIDs that is userID's, the
// disk report its gateway last stored and the disk kept there for the runs pools placed on it:
// the sum, over the chats memberLiveRunsSQL counts for every pool, of what each
// chat's launch event (a trigger placed it) or live placement (its workflow
// did) records. A chat both record counts once, its larger share.
//
// Placement reads it only for a run that asks for free disk.
func ListMachineDisk(ctx context.Context, db orm.Context, userID string, daemonIDs []string) ([]core.MachineDiskRow, error) {
	if len(daemonIDs) == 0 {
		return nil, nil
	}
	var rows []struct {
		DaemonID     string `bun:"daemon_id"`
		StorageState string `bun:"storage_state"`
		Reserved     int64  `bun:"reserved"`
	}
	err := db.Bun().NewRaw(`
WITH machines AS (
    SELECT id, storage_state FROM daemons WHERE user_id = ?1 AND id IN (?0)
), held AS (
    SELECT live.daemon_id, live.chat_id, max(live.bytes) AS bytes FROM (
        SELECT ch.active_daemon_id AS daemon_id, ch.id AS chat_id, e.placement_disk_per_run AS bytes
        FROM chats ch JOIN trigger_events e ON e.chat_id = ch.id AND e.placement_disk_per_run > 0
        WHERE ch.id IN (SELECT w.chat_id FROM workflows w WHERE `+liveRootWorkflowSQL+`)
          AND ch.active_daemon_id IN (SELECT id FROM machines) AND ch.machine_pool_id IS NOT NULL AND `+liveRootSQL+`
        UNION ALL
        SELECT p.daemon_id, p.chat_id, p.disk_per_run
        FROM run_machine_placements p
        WHERE p.daemon_id IN (SELECT id FROM machines) AND p.disk_per_run > 0 AND `+livePlacementSQL+`
    ) live GROUP BY live.daemon_id, live.chat_id
)
SELECT d.id AS daemon_id, COALESCE(d.storage_state, '') AS storage_state,
    COALESCE((SELECT sum(h.bytes) FROM held h WHERE h.daemon_id = d.id), 0)::bigint AS reserved
FROM machines d ORDER BY d.id`, bun.List(daemonIDs), userID).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("read the disk of %d machines: %w", len(daemonIDs), err)
	}
	out := make([]core.MachineDiskRow, len(rows))
	for i, r := range rows {
		out[i] = core.MachineDiskRow{DaemonID: r.DaemonID, StorageState: r.StorageState, ReservedBytes: uint64(r.Reserved)}
	}
	return out, nil
}

// reportedCPUs is the CPU count in a daemon attachment's resource_stats
// (protojson of reliantv1.DaemonResourceStats: machine.cpus, the cgroup CPU
// quota or nproc), or 0 when none was reported or it does not decode:
// placement then treats the machine as full size rather than failing.
func reportedCPUs(stored string) float64 {
	if stored == "" {
		return 0
	}
	stats := &reliantv1.DaemonResourceStats{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(stored), stats); err != nil {
		return 0
	}
	cpus := stats.GetMachine().GetCpus()
	if math.IsNaN(cpus) || math.IsInf(cpus, 0) || cpus < 0 {
		return 0
	}
	return cpus
}

// SetDaemonLabels replaces a machine's durable labels. False when userID has
// no such machine.
func SetDaemonLabels(ctx context.Context, db orm.Context, userID, daemonID string, labels map[string]string) (bool, error) {
	if labels == nil {
		labels = map[string]string{}
	}
	encoded, err := json.Marshal(labels)
	if err != nil {
		return false, fmt.Errorf("encode machine labels: %w", err)
	}
	res, err := db.Bun().NewRaw(`UPDATE daemons SET labels = ?0::jsonb, updated_at = now() WHERE id = ?1 AND user_id = ?2`,
		string(encoded), daemonID, userID).Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("set labels of machine %s: %w", daemonID, err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// MergeDeclaredDaemonLabels merges the labels a daemon declared at
// registration into its machine's durable labels: each declared key is set to
// its value, every other label is left alone. It writes only userID's own row,
// and, for an unbound credential (boundCredential false), only a row not
// reserved for bound credentials: the same guard UpsertDaemonRegistration
// applies. It writes nothing when the labels already hold every declared pair
// (a reconnect), or when the merge would leave the machine more than
// maxLabels labels. True when it wrote.
func MergeDeclaredDaemonLabels(ctx context.Context, db orm.Context, userID, daemonID string, boundCredential bool, labels map[string]string, maxLabels int) (bool, error) {
	if len(labels) == 0 {
		return false, nil
	}
	encoded, err := json.Marshal(labels)
	if err != nil {
		return false, fmt.Errorf("encode declared machine labels: %w", err)
	}
	res, err := db.Bun().NewRaw(`
UPDATE daemons SET labels = labels || ?0::jsonb, updated_at = now()
WHERE id = ?1 AND user_id = ?2
  AND (?3 OR NOT requires_bound_token)
  AND NOT (labels @> ?0::jsonb)
  AND (SELECT count(*) FROM jsonb_object_keys(labels || ?0::jsonb)) <= ?4`,
		string(encoded), daemonID, userID, boundCredential, maxLabels).Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("merge declared labels of machine %s: %w", daemonID, err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// daemonLabels decodes a daemons row's labels column. A value that is not a
// string map (never written by this code) reads as no labels: the machine is
// then in no pool, which fails closed.
func daemonLabels(raw json.RawMessage) map[string]string {
	out := map[string]string{}
	if len(raw) == 0 {
		return out
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]string{}
	}
	return out
}
