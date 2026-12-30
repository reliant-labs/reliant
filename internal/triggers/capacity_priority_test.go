package triggers

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"

	"github.com/reliant-labs/reliant/internal/daemonplacement"

	"github.com/reliant-labs/reliant/internal/store"

	"github.com/stretchr/testify/require"
	enums "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/workflowservice/v1"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/machinepool"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/projectaccess"
	"github.com/reliant-labs/reliant/internal/threads"
)

func policyCapacityFixture(t *testing.T, policy *reliantv1.WorkflowConcurrency) (*fireFixture, *describedStarter, *recordingStarter) {
	f := newFireFixture(t, nil)
	starter := &describedStarter{flakyStarter: f.starter, descriptions: map[string]*workflowservice.DescribeWorkflowExecutionResponse{}}
	launcher := launch.New(launch.Deps{Store: catalogpintest.Repo(t, f.repo), Locks: locks.NewFromORM(f.repo.ORM()), Messages: messagewrite.Over(f.repo), Chats: store.NewChatsWithActivityExtStore(f.repo.ORM()), Workflows: store.NewWorkflowExtStore(f.repo.ORM()), Worktrees: store.NewWorktreeExtStore(f.repo.ORM()), Installs: daemonplacement.NewRecords(f.repo.ORM()), ProjectRows: store.NewProjectExtStore(f.repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(f.repo.ORM()), Projects: projectaccess.NewFromORM(f.repo.ORM()), Selections: store.NewChatSelectionExtStore(f.repo.ORM()), Threads: threads.New(threads.Deps{Repo: rowreads.WithRepo(f.repo), Messages: store.NewMessageExtStore(f.repo.ORM()), Senders: store.NewThreadExtStore(f.repo.ORM())}), Temporal: starter, Runs: noopRunRecorder{}, TaskQueue: "test-queue"})
	wake := &recordingStarter{}
	f.firer = NewFirer(NewStores(f.repo), launcher).WithWorkflows(capacityResolver{wf: &reliantv1.Workflow{Concurrency: policy}}).
		WithCapacityDescriptions(starter).WithCapacityWake(wake, "test-queue")
	return f, starter, wake
}

func (s *describedStarter) complete(chatID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.descriptions[chatID].WorkflowExecutionInfo.Status = enums.WORKFLOW_EXECUTION_STATUS_COMPLETED
}

// concurrency.priority is evaluated per firing and fixed on its event; a
// freed slot goes to the highest-priority waiting firing, not the oldest. A
// fire of a lower-priority event (the redriver's, or a retry) that finds a
// higher one ahead declines and hands that one its fire at once.
func TestCapacityPriorityAdmitsHighestWaitingFiringFirst(t *testing.T) {
	f, starter, wake := policyCapacityFixture(t, &reliantv1.WorkflowConcurrency{
		MaxRunning: 1, Priority: "trigger.payload.scheduled_for.contains('-05T') ? 10 : 0",
	})
	ctx := context.Background()

	first, err := f.firer.Fire(ctx, f.fireAt(2))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventLaunched), first.Outcome)
	for _, day := range []int{3, 4, 5} {
		out, err := f.firer.Fire(ctx, f.fireAt(day))
		require.NoError(t, err)
		require.Equal(t, string(core.TriggerEventPending), out.Outcome)
	}
	require.Equal(t, int64(0), *f.eventOf(t, 3).CapacityPriority)
	urgent := f.eventOf(t, 5)
	require.NotNil(t, urgent.CapacityPriority)
	require.Equal(t, int64(10), *urgent.CapacityPriority)

	starter.complete(first.ChatID)
	before := len(wake.snapshot())
	older, err := f.firer.Fire(ctx, f.fireAt(3))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventPending), older.Outcome, "an older, lower-priority firing waits behind a higher one")
	starts := wake.snapshot()[before:]
	require.Len(t, starts, 1, "the declined fire hands its turn to the firing the scope admits next")
	require.True(t, strings.HasPrefix(starts[0].ID, "capacity-redrive:"+urgent.ID+":"), "woke %q", starts[0].ID)

	out, err := f.firer.Fire(ctx, f.fireAt(5))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventLaunched), out.Outcome)
	require.Equal(t, core.TriggerEventPending, f.eventOf(t, 3).Outcome)
}

// placerWithQueue is fullOrFreePlacer that keeps the pool's queue.
type placerWithQueue struct {
	*fullOrFreePlacer
	queued map[string]bool
}

func (p placerWithQueue) Enroll(_ context.Context, _ machinepool.Pool, _ string, ask machinepool.Ask) error {
	p.queued[ask.TriggerEventID] = true
	return nil
}

func (p placerWithQueue) Dequeue(_ context.Context, _ string, ask machinepool.Ask) error {
	delete(p.queued, ask.TriggerEventID)
	return nil
}

// reliant#5176: the redriver does not know concurrency.max_aged_priority, so it
// nominates the firing of the highest declared priority, pass after pass. No
// firing raised by waiting starves for that: the nominee's fire declines and
// hands it the turn, whether the scope declines it or its machine pool is full
// and declines it before the scope is asked. There the raised firing takes the
// place in the pool's queue, which a freed member goes by.
func TestRedriverNomineeHandsTheTurnOnToTheFiringWaitingRaised(t *testing.T) {
	limit := int64(10)
	for _, pooled := range []bool{false, true} {
		t.Run(map[bool]string{false: "one machine", true: "full machine pool"}[pooled], func(t *testing.T) {
			f, starter, wake := policyCapacityFixture(t, &reliantv1.WorkflowConcurrency{
				MaxRunning: 1, MaxAgedPriority: &limit, Priority: "trigger.payload.scheduled_for.contains('-04T') ? 10 : 0",
			})
			ctx := context.Background()
			first, err := f.firer.Fire(ctx, f.fireAt(2))
			require.NoError(t, err)
			require.Equal(t, string(core.TriggerEventLaunched), first.Outcome)

			queued := map[string]bool{}
			var placer placerWithQueue
			poolID := ""
			if pooled {
				pool, err := store.PutMachinePool(ctx, f.repo.ORM(), &core.MachinePool{UserID: f.trigger.UserID, Name: "ovh", Selector: map[string]string{"pool": "ovh"}, MaxRunsPerMember: 1}, uuid.NewString(), time.Now().UTC())
				require.NoError(t, err)
				poolID = pool.ID
				placer = placerWithQueue{&fullOrFreePlacer{full: map[string]bool{poolID: true}, member: machinepool.Member{DaemonID: f.trigger.DaemonID, Name: "member", Phase: "connected", Installed: true, Verified: true}}, queued}
				f.firer = f.firer.WithPlacer(placer)
				f.trigger.DaemonID, f.trigger.MachinePoolID = "", poolID
				require.NoError(t, store.ReplaceTrigger(ctx, f.repo.ORM(), f.trigger))
			}
			for _, day := range []int{3, 4} {
				out, err := f.firer.Fire(ctx, f.fireAt(day))
				require.NoError(t, err)
				require.Equal(t, string(core.TriggerEventPending), out.Outcome)
			}
			low, high := f.eventOf(t, 3), f.eventOf(t, 4)
			for id, waited := range map[string]time.Duration{low.ID: 12 * core.PriorityAgingInterval, high.ID: 5 * time.Minute} {
				_, err = f.repo.ORM().Bun().NewRaw(`UPDATE trigger_events SET created_at = created_at - make_interval(secs => ?) WHERE id = ?`, waited.Seconds(), id).Exec(ctx)
				require.NoError(t, err)
			}
			starter.complete(first.ChatID)
			woken := func(from *recordingStarter, since int) []string {
				var ids []string
				for _, s := range from.snapshot()[since:] {
					ids = append(ids, strings.Split(s.ID, ":")[1])
				}
				return ids
			}

			redrives := &recordingStarter{}
			require.NoError(t, NewRedriver(NewStores(f.repo), redrives, "test-queue").RedriveOnce(ctx))
			require.Equal(t, []string{high.ID}, woken(redrives, 0), "the redriver nominates by declared priority")

			before := len(wake.snapshot())
			out, err := f.firer.Fire(ctx, f.fireAt(4))
			require.NoError(t, err)
			require.Equal(t, string(core.TriggerEventPending), out.Outcome, "ten intervals of waiting make up ten priorities")
			require.Equal(t, pooled, isPoolWaiting(out.Reason), "%q", out.Reason)
			require.Equal(t, []string{low.ID}, woken(wake, before), "the nominee hands the turn on")

			if pooled {
				before = len(wake.snapshot())
				out, err = f.firer.Fire(ctx, f.fireAt(3))
				require.NoError(t, err)
				require.True(t, isPoolWaiting(out.Reason), "%q", out.Reason)
				require.Empty(t, woken(wake, before), "the firing next in its scope wakes nothing: two waiters never wake each other in turn")
				require.Equal(t, map[string]bool{low.ID: true}, queued, "it alone holds the scope's place in the pool's queue")
				placer.setFull(poolID, false)
			}
			out, err = f.firer.Fire(ctx, f.fireAt(3))
			require.NoError(t, err)
			require.Equal(t, string(core.TriggerEventLaunched), out.Outcome, "%q", out.Reason)
			require.Equal(t, core.TriggerEventPending, f.eventOf(t, 4).Outcome)
		})
	}
}

// max_running_per_key caps the running runs of one key, and a firing whose
// key is at its cap does not hold back a firing of another key behind it.
// Under FIFO the key supersedes nothing.
func TestCapacityPerKeyCapHoldsOnlyItsOwnKey(t *testing.T) {
	f, starter, _ := policyCapacityFixture(t, &reliantv1.WorkflowConcurrency{
		MaxRunning: 3, MaxRunningPerKey: 1,
		Key: "{{ trigger.payload.scheduled_for.contains('-04T') ? 'b' : 'a' }}",
	})
	ctx := context.Background()

	first, err := f.firer.Fire(ctx, f.fireAt(2)) // key a
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventLaunched), first.Outcome)
	held, err := f.firer.Fire(ctx, f.fireAt(3)) // key a: at its cap
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventPending), held.Outcome, "one running run per key")
	other, err := f.firer.Fire(ctx, f.fireAt(4)) // key b
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventLaunched), other.Outcome, "another key is not held behind a capped one")

	waiting := f.eventOf(t, 3)
	require.Nil(t, waiting.CapacityKey, "FIFO: the key supersedes nothing")
	require.NotNil(t, waiting.CapacityRunningKey)
	require.Equal(t, *f.eventOf(t, 2).CapacityRunningKey, *waiting.CapacityRunningKey)
	require.NotEqual(t, *f.eventOf(t, 4).CapacityRunningKey, *waiting.CapacityRunningKey)

	starter.complete(first.ChatID)
	again, err := f.firer.Fire(ctx, f.fireAt(3))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventLaunched), again.Outcome, "the key's run finished, so its waiting firing runs")
}
