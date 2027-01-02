// Copyright (c) 2025 Reliant Labs
package machinepool

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"go.temporal.io/sdk/temporal"

	"github.com/reliant-labs/reliant/internal/db/core"
)

var runCatalog = `[{"slug":"pr-review","content_hash":"A"}]`

func memberRow(name, phase string, live int) core.MachinePoolMemberRow {
	return core.MachinePoolMemberRow{DaemonID: "id-" + name, Name: name, Phase: phase, LiveRuns: live,
		Installed: true, Verified: phase == "connected", WorkflowsJSON: &runCatalog, CatalogPushedAt: &t0}
}

// fakeRunStore is a RunStore over maps: one pool ("cicd"), its members and
// the recorded placements (every one live).
type fakeRunStore struct {
	pools   map[string]*core.MachinePool
	members []core.MachinePoolMemberRow
	placed  map[string]*core.RunMachinePlacement
	// slotCount is what the slot guard counts for a member, by attempt; nil
	// counts the member's row.
	slotCount func(daemonID string) int
	// disks is each machine's stored disk report; diskReads counts the reads.
	disks     map[string]core.MachineDiskRow
	diskReads int
	diskLocks int
	locks     int
	txs       int
}

func newFakeRunStore(members ...core.MachinePoolMemberRow) *fakeRunStore {
	return &fakeRunStore{
		pools:   map[string]*core.MachinePool{"cicd": {ID: "pool-1", UserID: "u", Name: "cicd", Selector: DefaultSelector("cicd"), MaxRunsPerMember: 2}},
		members: members,
		placed:  map[string]*core.RunMachinePlacement{},
	}
}

func (f *fakeRunStore) GetMachinePoolForUser(_ context.Context, userID, id string) (*core.MachinePool, error) {
	for _, p := range f.pools {
		if p.ID == id && p.UserID == userID {
			return p, nil
		}
	}
	return nil, core.ErrMachinePoolNotFound
}

// ListMachineDisk adds the disk the recorded placements keep on each machine
// to the row's own.
func (f *fakeRunStore) ListMachineDisk(_ context.Context, _ string, daemonIDs []string) ([]core.MachineDiskRow, error) {
	f.diskReads++
	var out []core.MachineDiskRow
	for _, id := range daemonIDs {
		row := f.disks[id]
		row.DaemonID = id
		for _, p := range f.placed {
			if p.DaemonID == id {
				row.ReservedBytes += p.DiskPerRunBytes
			}
		}
		out = append(out, row)
	}
	return out, nil
}

func (f *fakeRunStore) LockMachineDisk(context.Context, string) error {
	f.diskLocks++
	return nil
}

func (f *fakeRunStore) GetMachinePoolByName(_ context.Context, userID, name string) (*core.MachinePool, error) {
	if p, ok := f.pools[name]; ok && p.UserID == userID {
		return p, nil
	}
	return nil, core.ErrMachinePoolNotFound
}

func (f *fakeRunStore) ListMachinePoolMembers(context.Context, *core.MachinePool, string) ([]core.MachinePoolMemberRow, error) {
	return f.members, nil
}

func (f *fakeRunStore) ListChatHeldPoolMembers(_ context.Context, poolID, chatID string) ([]string, error) {
	var ids []string
	for _, p := range f.placed {
		if p.ChatID == chatID && p.MachinePoolID == poolID {
			ids = append(ids, p.DaemonID)
		}
	}
	return ids, nil
}

func (f *fakeRunStore) LockMachinePool(context.Context, string) error {
	f.locks++
	return nil
}

func (f *fakeRunStore) ListChatHeldMachines(_ context.Context, chatID string) ([]string, error) {
	var ids []string
	for _, p := range f.placed {
		if p.ChatID == chatID {
			ids = append(ids, p.DaemonID)
		}
	}
	return ids, nil
}

func (f *fakeRunStore) CountMachinePoolMemberLiveRuns(_ context.Context, _, daemonID string) (int, error) {
	if f.slotCount != nil {
		return f.slotCount(daemonID), nil
	}
	for _, m := range f.members {
		if m.DaemonID == daemonID {
			return m.LiveRuns, nil
		}
	}
	return 0, nil
}

func (f *fakeRunStore) CountTriggerCapacityHeldByMember(context.Context, string, string, string, string) (map[string]int, error) {
	return nil, nil
}

func (f *fakeRunStore) GetRunMachinePlacement(_ context.Context, workflowID, scope string) (*core.RunMachinePlacement, error) {
	if p, ok := f.placed[workflowID+"/"+scope]; ok {
		return p, nil
	}
	return nil, core.ErrRunMachinePlacementNotFound
}

func (f *fakeRunStore) RecordRunMachinePlacement(_ context.Context, p *core.RunMachinePlacement) (*core.RunMachinePlacement, error) {
	key := p.WorkflowID + "/" + p.Scope
	if existing, ok := f.placed[key]; ok {
		return existing, nil
	}
	stored := *p
	f.placed[key] = &stored
	return &stored, nil
}

func (f *fakeRunStore) MoveRunMachinePlacement(ctx context.Context, p *core.RunMachinePlacement, from string) (*core.RunMachinePlacement, error) {
	key := p.WorkflowID + "/" + p.Scope
	if existing, ok := f.placed[key]; ok && existing.DaemonID == from {
		existing.DaemonID, existing.MachinePoolID = p.DaemonID, p.MachinePoolID
		return existing, nil
	}
	return f.RecordRunMachinePlacement(ctx, p)
}

func (f *fakeRunStore) RunTx(ctx context.Context, _ orm.TxPolicy, fn func(context.Context) error) error {
	f.txs++
	return fn(ctx)
}

type recordingWaker struct{ woke []string }

func (w *recordingWaker) WakeMember(_ context.Context, _, daemonID string) error {
	w.woke = append(w.woke, daemonID)
	return nil
}

func poolRequest(scope string) RunRequest {
	return RunRequest{PlaceRunInput: PlaceRunInput{ChatID: "chat-1", WorkflowID: "wf-1", Scope: scope, Pool: "cicd"}, UserID: "u", ProjectID: "proj"}
}

func TestPlaceRun(t *testing.T) {
	tests := []struct {
		name  string
		store func() *fakeRunStore
		req   RunRequest
		// want is the answer; wantReason a substring of a Waiting reason.
		want       PlaceRunOutput
		wantReason string
		wantErr    error
		wantWoke   []string
		// wantRecord is the placement recorded for the request ("" none).
		wantRecord     string
		wantRecordPool string
	}{
		{
			name: "pool places on the least-loaded connected member",
			store: func() *fakeRunStore {
				return newFakeRunStore(memberRow("a", "connected", 1), memberRow("b", "connected", 0), memberRow("c", "suspended", 0))
			},
			req:        poolRequest(""),
			want:       PlaceRunOutput{DaemonID: "id-b", DaemonName: "b", PoolID: "pool-1", PoolName: "cicd"},
			wantRecord: "id-b", wantRecordPool: "pool-1",
		},
		{
			// cicd-style: a busy with runs pinned to it by id (or another
			// pool's), which this pool did not place.
			name: "a member busy with runs the pool did not place is passed over for an idle one",
			store: func() *fakeRunStore {
				a := memberRow("a", "connected", 0)
				a.MachineLiveRuns = 1
				return newFakeRunStore(a, memberRow("b", "connected", 0))
			},
			req:        poolRequest(""),
			want:       PlaceRunOutput{DaemonID: "id-b", DaemonName: "b", PoolID: "pool-1", PoolName: "cicd"},
			wantRecord: "id-b", wantRecordPool: "pool-1",
		},
		{
			name: "unrelated runs do not consume pool slots; equal machine load prefers fewer pool runs",
			store: func() *fakeRunStore {
				a, b := memberRow("a", "connected", 0), memberRow("b", "connected", 1)
				a.MachineLiveRuns, b.MachineLiveRuns = 2, 2
				return newFakeRunStore(a, b)
			},
			req:        poolRequest(""),
			want:       PlaceRunOutput{DaemonID: "id-a", DaemonName: "a", PoolID: "pool-1", PoolName: "cicd"},
			wantRecord: "id-a", wantRecordPool: "pool-1",
		},
		{
			name: "the machine the chat runs on counts the chat once, so its own run never fills it",
			store: func() *fakeRunStore {
				a, b := memberRow("a", "connected", 0), memberRow("b", "connected", 0)
				a.MachineLiveRuns, b.MachineLiveRuns = 2, 2
				return newFakeRunStore(a, b)
			},
			req: func() RunRequest {
				r := poolRequest("")
				r.ChatDaemonID = "id-a"
				return r
			}(),
			want:       PlaceRunOutput{DaemonID: "id-a", DaemonName: "a", PoolID: "pool-1", PoolName: "cicd"},
			wantRecord: "id-a", wantRecordPool: "pool-1",
		},
		{
			name: "a recorded placement is the answer, whatever the members are now",
			store: func() *fakeRunStore {
				s := newFakeRunStore(memberRow("a", "connected", 0), memberRow("b", "disconnected", 0))
				s.placed["wf-1/"] = &core.RunMachinePlacement{WorkflowID: "wf-1", ChatID: "chat-1", MachinePoolID: "pool-1", DaemonID: "id-b"}
				return s
			},
			req:        poolRequest(""),
			want:       PlaceRunOutput{DaemonID: "id-b", DaemonName: "b", PoolID: "pool-1", PoolName: "cicd"},
			wantRecord: "id-b", wantRecordPool: "pool-1",
		},
		{
			name: "a full pool waits, saying why",
			store: func() *fakeRunStore {
				return newFakeRunStore(memberRow("a", "connected", 2), memberRow("b", "connected", 2))
			},
			req:        poolRequest(""),
			want:       PlaceRunOutput{Waiting: true, PoolID: "pool-1", PoolName: "cicd"},
			wantReason: WaitingPrefix + "cicd (a: full (2/2 runs); b: full (2/2 runs))",
		},
		{
			name: "a suspended member is woken and the run waits for it",
			store: func() *fakeRunStore {
				return newFakeRunStore(memberRow("a", "suspended", 0), memberRow("b", "disconnected", 0))
			},
			req:        poolRequest(""),
			want:       PlaceRunOutput{Waiting: true, PoolID: "pool-1", PoolName: "cicd"},
			wantReason: "waking a",
			wantWoke:   []string{"id-a"},
		},
		{
			name: "a trigger-placed chat keeps its member for the workflow-level placement",
			store: func() *fakeRunStore {
				return newFakeRunStore(memberRow("a", "connected", 0), memberRow("b", "connected", 2))
			},
			req: func() RunRequest {
				r := poolRequest("")
				r.ChatPoolID, r.ChatDaemonID = "pool-1", "id-b"
				return r
			}(),
			want:       PlaceRunOutput{DaemonID: "id-b", DaemonName: "b", PoolID: "pool-1", PoolName: "cicd"},
			wantRecord: "id-b", wantRecordPool: "pool-1",
		},
		{
			name: "a node of a trigger-placed chat stays on the chat's member, which it holds",
			store: func() *fakeRunStore {
				return newFakeRunStore(memberRow("a", "connected", 0), memberRow("b", "connected", 2))
			},
			req: func() RunRequest {
				r := poolRequest("review")
				r.ChatPoolID, r.ChatDaemonID = "pool-1", "id-b"
				return r
			}(),
			want:       PlaceRunOutput{DaemonID: "id-b", DaemonName: "b", PoolID: "pool-1", PoolName: "cicd"},
			wantRecord: "id-b", wantRecordPool: "pool-1",
		},
		{
			name: "a chat placed on another pool is placed afresh",
			store: func() *fakeRunStore {
				return newFakeRunStore(memberRow("a", "connected", 0), memberRow("b", "connected", 1))
			},
			req: func() RunRequest {
				r := poolRequest("")
				r.ChatPoolID, r.ChatDaemonID = "pool-other", "id-b"
				return r
			}(),
			want:       PlaceRunOutput{DaemonID: "id-a", DaemonName: "a", PoolID: "pool-1", PoolName: "cicd"},
			wantRecord: "id-a", wantRecordPool: "pool-1",
		},
		{
			name: "a slot taken by a concurrent placement re-places",
			store: func() *fakeRunStore {
				s := newFakeRunStore(memberRow("a", "connected", 0), memberRow("b", "connected", 1))
				// a's last slot went between the choice and the guard; the
				// next read sees it.
				s.slotCount = func(daemonID string) int {
					if daemonID == "id-a" {
						s.members[0].LiveRuns = 2
						return 2
					}
					return 1
				}
				return s
			},
			req:        poolRequest(""),
			want:       PlaceRunOutput{DaemonID: "id-b", DaemonName: "b", PoolID: "pool-1", PoolName: "cicd"},
			wantRecord: "id-b", wantRecordPool: "pool-1",
		},
		{
			name: "every attempt losing its slot waits",
			store: func() *fakeRunStore {
				s := newFakeRunStore(memberRow("a", "connected", 0))
				s.slotCount = func(string) int { return 2 }
				return s
			},
			req:        poolRequest(""),
			want:       PlaceRunOutput{Waiting: true, PoolID: "pool-1", PoolName: "cicd"},
			wantReason: "taken by a concurrent placement",
		},
		{
			name:    "an unknown pool is not found",
			store:   func() *fakeRunStore { return newFakeRunStore() },
			req:     func() RunRequest { r := poolRequest(""); r.Pool = "nope"; return r }(),
			wantErr: core.ErrMachinePoolNotFound,
		},
		{
			name:    "a request naming no pool is refused",
			store:   func() *fakeRunStore { return newFakeRunStore() },
			req:     func() RunRequest { r := poolRequest(""); r.Pool = ""; return r }(),
			wantErr: ErrInvalidRunRequest,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := tt.store()
			waker := &recordingWaker{}
			got, err := NewRunPlacer(store, store, store).WithWaker(waker).PlaceRun(context.Background(), tt.req)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				if len(store.placed) != 0 {
					t.Fatalf("recorded %v on an error", store.placed)
				}
				return
			}
			if err != nil {
				t.Fatalf("PlaceRun: %v", err)
			}
			if tt.wantReason != "" && !strings.Contains(got.Reason, tt.wantReason) {
				t.Fatalf("reason = %q, want it to contain %q", got.Reason, tt.wantReason)
			}
			got.Reason = ""
			if got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
			if strings.Join(waker.woke, ",") != strings.Join(tt.wantWoke, ",") {
				t.Fatalf("woke %v, want %v", waker.woke, tt.wantWoke)
			}
			rec := store.placed[tt.req.WorkflowID+"/"+tt.req.Scope]
			switch {
			case tt.wantRecord == "" && rec != nil:
				t.Fatalf("recorded %+v, want nothing (the run waits)", rec)
			case tt.wantRecord != "" && (rec == nil || rec.DaemonID != tt.wantRecord || rec.MachinePoolID != tt.wantRecordPool):
				t.Fatalf("recorded %+v, want %s on pool %q", rec, tt.wantRecord, tt.wantRecordPool)
			}
		})
	}
}

// Asking twice records once and answers the same member, even when the
// members' load changed in between.
func TestPlaceRun_IsIdempotent(t *testing.T) {
	store := newFakeRunStore(memberRow("a", "connected", 0), memberRow("b", "connected", 1))
	placer := NewRunPlacer(store, store, store)
	first, err := placer.PlaceRun(context.Background(), poolRequest("review"))
	if err != nil || first.DaemonID != "id-a" {
		t.Fatalf("first = %+v, %v; want a", first, err)
	}
	store.members[0].LiveRuns = 2
	again, err := placer.PlaceRun(context.Background(), poolRequest("review"))
	if err != nil || again != first {
		t.Fatalf("again = %+v, %v; want %+v", again, err, first)
	}
	if len(store.placed) != 1 || store.txs != 1 || store.locks != 1 {
		t.Fatalf("placed %d, %d transactions, %d locks; want one of each", len(store.placed), store.txs, store.locks)
	}
}

// A chat counts once among its member's live runs, so placing the same chat
// again on a member where it already holds a live run takes no extra slot:
// with one member and max_runs_per_member 1, a run's second placement —
// another node, or a node beside the workflow-level placement on the same
// pool — is placed at once, never waiting on the slot its own chat holds.
func TestPlaceRun_SameChatNeverWaitsOnItsOwnSlot(t *testing.T) {
	for _, tt := range []struct {
		name          string
		first, second string // scopes
	}{
		{"sequential nodes on one pool", "build", "test"},
		{"workflow-level then node-level on the same pool", "", "build"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := newFakeRunStore(memberRow("a", "connected", 0))
			store.pools["cicd"].MaxRunsPerMember = 1
			placer := NewRunPlacer(store, store, store)
			first, err := placer.PlaceRun(context.Background(), poolRequest(tt.first))
			if err != nil || first.DaemonID != "id-a" {
				t.Fatalf("first = %+v, %v; want a", first, err)
			}
			// The member now counts the chat's live run, as the database
			// would: it is full for every other chat.
			store.members[0].LiveRuns = 1

			second, err := placer.PlaceRun(context.Background(), poolRequest(tt.second))
			if err != nil {
				t.Fatalf("second: %v", err)
			}
			if second.Waiting || second.DaemonID != "id-a" {
				t.Fatalf("second = %+v; want placed on a without waiting", second)
			}
			if rec := store.placed["wf-1/"+tt.second]; rec == nil || rec.DaemonID != "id-a" {
				t.Fatalf("second recorded %+v, want id-a", rec)
			}

			// Another chat still finds the member full.
			other := poolRequest("x")
			other.ChatID, other.WorkflowID = "chat-2", "wf-2"
			got, err := placer.PlaceRun(context.Background(), other)
			if err != nil || !got.Waiting {
				t.Fatalf("another chat = %+v, %v; want it to wait for the full member", got, err)
			}
		})
	}
}

type fakeChats map[string]*core.RunPlacementChat

func (f fakeChats) GetRunPlacementChat(_ context.Context, id string) (*core.RunPlacementChat, error) {
	if c, ok := f[id]; ok {
		return c, nil
	}
	return nil, core.ErrChatNotFound
}

// ownProjects reads every project as this user's.
type ownProjects string

func (p ownProjects) GetProject(_ context.Context, id string) (*core.Project, error) {
	return &core.Project{ID: id, UserID: string(p)}, nil
}

func TestPlaceRunActivity(t *testing.T) {
	chats := fakeChats{"chat-1": {ID: "chat-1", UserID: "u", ProjectID: "proj", MachinePoolID: "pool-1", ActiveDaemonID: "id-b"}}
	store := newFakeRunStore(memberRow("a", "connected", 0), memberRow("b", "connected", 1))
	act := PlaceRunActivity{Chats: chats, Projects: ownProjects("u"), Placer: NewRunPlacer(store, store, store)}

	tests := []struct {
		name     string
		in       PlaceRunInput
		want     string
		wantType string
		wantMsg  string
	}{
		{name: "the chat's owner and trigger placement are used", in: PlaceRunInput{ChatID: "chat-1", WorkflowID: "wf-1", Pool: "cicd"}, want: "id-b"},
		{name: "an unknown pool fails for good, saying what to do", in: PlaceRunInput{ChatID: "chat-1", WorkflowID: "wf-2", Pool: "gpu"},
			wantType: PoolNotFoundErrorType, wantMsg: `no machine pool named "gpu" — create it in Settings → Machines or fix the workflow's daemon: {pool: gpu}`},
		{name: "a missing chat fails for good", in: PlaceRunInput{ChatID: "chat-gone", WorkflowID: "wf-3", Pool: "cicd"}, wantType: invalidPlaceRunErrorType},
		{name: "an invalid request fails for good", in: PlaceRunInput{ChatID: "chat-1", WorkflowID: "wf-4"}, wantType: invalidPlaceRunErrorType},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := act.Execute(context.Background(), tt.in)
			if tt.wantType == "" {
				if err != nil || got.DaemonID != tt.want {
					t.Fatalf("got %+v, %v; want %s", got, err, tt.want)
				}
				return
			}
			var appErr *temporal.ApplicationError
			if !errors.As(err, &appErr) || appErr.Type() != tt.wantType || !appErr.NonRetryable() {
				t.Fatalf("err = %v, want a non-retryable %s", err, tt.wantType)
			}
			if tt.wantMsg != "" && appErr.Message() != tt.wantMsg {
				t.Fatalf("message = %q, want %q", appErr.Message(), tt.wantMsg)
			}
		})
	}
}

// A node's preflight excludes the members it failed on: a placement recorded
// on one moves to another member, keeping its identity; one elsewhere stands;
// and a pool with every member excluded is exhausted, never a wait.
func TestPlaceRun_Exclude(t *testing.T) {
	excluding := func(scope string, ids ...string) RunRequest {
		r := poolRequest(scope)
		r.Exclude = ids
		return r
	}
	t.Run("a fresh placement skips the excluded member", func(t *testing.T) {
		store := newFakeRunStore(memberRow("a", "connected", 0), memberRow("b", "connected", 1))
		got, err := NewRunPlacer(store, store, store).PlaceRun(context.Background(), excluding("fix", "id-a"))
		if err != nil || got.DaemonID != "id-b" {
			t.Fatalf("got %+v, %v; want b", got, err)
		}
	})
	t.Run("a placement on an excluded member moves, once", func(t *testing.T) {
		store := newFakeRunStore(memberRow("a", "connected", 0), memberRow("b", "connected", 1))
		placer := NewRunPlacer(store, store, store)
		first, err := placer.PlaceRun(context.Background(), poolRequest("fix"))
		if err != nil || first.DaemonID != "id-a" {
			t.Fatalf("first = %+v, %v; want a", first, err)
		}
		moved, err := placer.PlaceRun(context.Background(), excluding("fix", "id-a"))
		if err != nil || moved.DaemonID != "id-b" {
			t.Fatalf("moved = %+v, %v; want b", moved, err)
		}
		if len(store.placed) != 1 || store.placed["wf-1/fix"].DaemonID != "id-b" {
			t.Fatalf("placements %+v; want the one placement, now on b", store.placed)
		}
		// A retried ask, with the same exclusions, answers where it went.
		again, err := placer.PlaceRun(context.Background(), excluding("fix", "id-a"))
		if err != nil || again.DaemonID != "id-b" {
			t.Fatalf("again = %+v, %v; want b", again, err)
		}
	})
	t.Run("every member excluded is exhausted", func(t *testing.T) {
		store := newFakeRunStore(memberRow("a", "connected", 0), memberRow("b", "connected", 0))
		store.placed["wf-1/fix"] = &core.RunMachinePlacement{WorkflowID: "wf-1", Scope: "fix", ChatID: "chat-1", MachinePoolID: "pool-1", DaemonID: "id-b"}
		got, err := NewRunPlacer(store, store, store).PlaceRun(context.Background(), excluding("fix", "id-a", "id-b"))
		if err != nil || !got.Exhausted || got.Waiting || got.DaemonID != "" {
			t.Fatalf("got %+v, %v; want exhausted", got, err)
		}
		if !strings.Contains(got.Reason, "every member of pool cicd (2) failed") {
			t.Fatalf("reason = %q", got.Reason)
		}
		if store.placed["wf-1/fix"].DaemonID != "id-b" {
			t.Fatalf("an exhausted pool moved the placement: %+v", store.placed["wf-1/fix"])
		}
	})
	t.Run("a member the chat holds is not preferred once excluded", func(t *testing.T) {
		store := newFakeRunStore(memberRow("a", "connected", 0), memberRow("b", "connected", 1))
		r := excluding("fix", "id-a")
		r.ChatPoolID, r.ChatDaemonID = "pool-1", "id-a"
		got, err := NewRunPlacer(store, store, store).PlaceRun(context.Background(), r)
		if err != nil || got.DaemonID != "id-b" {
			t.Fatalf("got %+v, %v; want b", got, err)
		}
	})
}

// runRows is each run's status; a run that is not in it has no row.
type runRows map[string]core.WorkflowStatus

func (r runRows) LoadWorkflow(_ context.Context, id string) (*core.Workflow, error) {
	status, ok := r[id]
	if !ok {
		return nil, nil
	}
	return &core.Workflow{ID: id, Status: status}, nil
}

// A paused run takes a member that is free and awake. Otherwise it waits
// without waking one.
func TestPlaceRun_WhilePaused(t *testing.T) {
	ctx := context.Background()
	runs := runRows{"wf-1": core.Paused()}
	place := func(members ...core.MachinePoolMemberRow) (PlaceRunOutput, []string) {
		t.Helper()
		s, waker := newFakeRunStore(members...), &recordingWaker{}
		out, err := NewRunPlacer(s, s, s).WithQueue(&fakeQueue{}).WithWaker(waker).WithRuns(runs).PlaceRun(ctx, poolRequest(""))
		if err != nil {
			t.Fatal(err)
		}
		return out, waker.woke
	}
	if out, _ := place(memberRow("a", "connected", 0)); out.DaemonID != "id-a" {
		t.Fatalf("got %+v, want the free member", out)
	}
	out, woke := place(memberRow("a", "suspended", 0))
	if !out.Waiting || !out.Paused || len(woke) != 0 {
		t.Fatalf("got %+v, woke %v; want a paused wait and no wake", out, woke)
	}
	runs["wf-1"] = core.Active()
	if out, woke = place(memberRow("a", "suspended", 0)); !out.Waiting || out.Paused || len(woke) != 1 {
		t.Fatalf("resumed: got %+v, woke %v; want the member woken", out, woke)
	}
}

// A paused run holds no slot back from a run behind it: its place stops
// counting once it stops asking, and is not taken again while it is paused.
func TestPlaceRun_APausedWaiterLetsALaterRunPass(t *testing.T) {
	ctx := context.Background()
	s, q, now := newFakeRunStore(memberRow("a", "connected", 2)), &fakeQueue{}, t0
	runs := runRows{"wf-1": core.Active(), "wf-2": core.Active()}
	placer := NewRunPlacer(s, s, s).WithQueue(q).WithRuns(runs).WithClock(func() time.Time { return now })
	later := poolRequest("")
	later.WorkflowID, later.ChatID = "wf-2", "chat-2"
	ask := func(req RunRequest) PlaceRunOutput {
		t.Helper()
		out, err := placer.PlaceRun(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := ask(poolRequest("")); !out.Waiting || out.Paused || !q.has(RunWaiterKey("wf-1", "")) {
		t.Fatalf("got %+v, want a wait in the queue", out)
	}
	runs["wf-1"] = core.Paused()
	for range 4 {
		now = now.Add(5 * time.Minute)
		if out := ask(poolRequest("")); !out.Paused {
			t.Fatalf("got %+v, want a paused wait", out)
		}
		if out := ask(later); !out.Waiting {
			t.Fatalf("got %+v, want the later run to wait: no slot is free", out)
		}
	}
	s.members[0] = memberRow("a", "connected", 1)
	if out := ask(later); out.DaemonID != "id-a" {
		t.Fatalf("got %+v, want the slot for the run that can work", out)
	}
}

// A chat is given no member, and none is woken, for a project its owner
// doesn't own.
func TestPlaceRunActivity_ChatOfTwoPeople(t *testing.T) {
	chats := fakeChats{"chat-1": {ID: "chat-1", UserID: "u", ProjectID: "proj"}}
	store := newFakeRunStore(memberRow("a", "connected", 0))
	act := PlaceRunActivity{Chats: chats, Projects: ownProjects("u-other"), Placer: NewRunPlacer(store, store, store)}

	out, err := act.Execute(context.Background(), PlaceRunInput{ChatID: "chat-1", WorkflowID: "wf-1", Pool: "cicd"})

	if err != nil || out.DaemonID != "" || out.Waiting {
		t.Fatalf("got %+v %v, want no member and no wait", out, err)
	}
}
