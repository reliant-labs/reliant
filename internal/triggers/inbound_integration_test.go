// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/rowreads"

	"github.com/reliant-labs/reliant/internal/daemonplacement"

	"github.com/reliant-labs/reliant/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/projectaccess"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// These drive the inbound path through the REAL launcher against a real
// database: the receiver's pending row must be ADOPTED by the launch (one row
// per event, no matter how many fires race), which no fake can show.

func newWebhookFixture(t *testing.T, filter string) (*fireFixture, *EventFirer, *Intake, *recordingStarter) {
	t.Helper()
	f := newFireFixture(t, func(tr *core.Trigger, _ *core.ScheduleConfig) {
		tr.Kind = core.TriggerKindWebhook
		tr.Filter = filter
	})
	// newFireFixture stored a schedule config; a webhook trigger has none.
	f.trigger.Config = json.RawMessage(`{}`)
	require.NoError(t, triggertest.Update(context.Background(), f.repo, f.trigger))
	launcher := launch.New(launch.Deps{Store: catalogpintest.Repo(t, f.repo), Locks: locks.NewFromORM(f.repo.ORM()), Messages: messagewrite.Over(f.repo), Chats: store.NewChatsWithActivityExtStore(f.repo.ORM()), Workflows: store.NewWorkflowExtStore(f.repo.ORM()), Worktrees: store.NewWorktreeExtStore(f.repo.ORM()), Installs: daemonplacement.NewRecords(f.repo.ORM()), ProjectRows: store.NewProjectExtStore(f.repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(f.repo.ORM()), Projects: projectaccess.NewFromORM(f.repo.ORM()), Selections: store.NewChatSelectionExtStore(f.repo.ORM()), Threads: threads.New(threads.Deps{Repo: rowreads.WithRepo(f.repo), Messages: store.NewMessageExtStore(f.repo.ORM()), Senders: store.NewThreadExtStore(f.repo.ORM())}), Temporal: f.starter, Runs: noopRunRecorder{}, TaskQueue: "test-queue"})
	starter := &recordingStarter{}
	return f, NewEventFirer(NewStores(f.repo), launcher), NewIntake(NewStores(f.repo), starter, "test-queue"), starter
}

func TestInboundInstallationSnapshotAfterMoveAndPersonalRebindStartsNothing(t *testing.T) {
	f, _, intake, starter := newWebhookFixture(t, "")
	ctx := context.Background()
	org := "org-before-move"
	f.trigger.Kind = core.TriggerKindIntegration
	f.trigger.OrgID = &org
	f.trigger.Config = json.RawMessage(`{"integration":"github","events":["issues.*"],"installation":"42"}`)
	require.NoError(t, triggertest.Update(ctx, f.repo, f.trigger))

	// The receiver has read the installation-bound trigger. Before admission,
	// the project moves and its owner switches the trigger to personal access.
	// Keep the receiver's snapshot unchanged.
	_, err := f.repo.ORM().Bun().NewRaw(`UPDATE triggers SET org_id = ?, config = ?::jsonb WHERE id = ?`,
		"org-after-move", `{"integration":"github","events":["issues.*"]}`, f.trigger.ID).Exec(ctx)
	require.NoError(t, err)
	ev := inbound(f.trigger, "old-installation-delivery", map[string]any{"action": "opened"})
	ev.Kind = core.TriggerEventKindIntegration
	accepted, err := intake.Accept(ctx, f.trigger, ev, AcceptOptions{})
	require.NoError(t, err)
	assert.Equal(t, core.TriggerEventSkipped, accepted.Outcome)
	assert.Equal(t, core.TriggerEventOrgMovedDetail, accepted.Detail)
	assert.Empty(t, starter.snapshot(), "a skipped admission must not start a fire")
	assert.Zero(t, f.starter.startCount(), "the old installation's event must not launch a run")

	events, _, err := store.ListTriggerEventsPage(ctx, f.repo.ORM(), core.TriggerEventFilters{UserID: f.trigger.UserID, TriggerID: f.trigger.ID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, core.TriggerEventSkipped, events[0].Event.Outcome)
	assert.Nil(t, events[0].Event.ChatID)
}

func TestInboundDeliveryLaunchesOnceAndAdoptsTheReceiversRow(t *testing.T) {
	f, firer, intake, starter := newWebhookFixture(t, "")
	ctx := context.Background()
	ev := inbound(f.trigger, "delivery-1", map[string]any{"body": map[string]any{"ref": "main"}})

	accepted, err := intake.Accept(ctx, f.trigger, ev, AcceptOptions{})
	require.NoError(t, err)
	require.Equal(t, core.TriggerEventPending, accepted.Outcome)

	// The sender redelivers before the worker gets to it.
	again, err := intake.Accept(ctx, f.trigger, ev, AcceptOptions{})
	require.NoError(t, err)
	assert.True(t, again.Duplicate)

	// Every start the receiver made names the one fire; run it — twice, as
	// a racing redrive would, concurrently.
	input := starter.snapshot()[0].Input.(EventFireInput)
	var wg sync.WaitGroup
	outs := make([]*FireOutput, 2)
	errs := make([]error, 2)
	for i := range outs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			outs[i], errs[i] = firer.Fire(ctx, input)
		}(i)
	}
	wg.Wait()
	for i := range outs {
		require.NoError(t, errs[i])
		assert.Equal(t, string(core.TriggerEventLaunched), outs[i].Outcome)
	}
	assert.Equal(t, 1, f.starter.startCount(), "one delivery, however many fires, starts one run")

	events, _, err := store.ListTriggerEventsPage(ctx, f.repo.ORM(), core.TriggerEventFilters{UserID: f.trigger.UserID, TriggerID: f.trigger.ID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, events, 1, "the launch adopts the receiver's row instead of writing a second one")
	stored := events[0].Event
	assert.Equal(t, accepted.EventID, stored.ID)
	assert.Equal(t, core.TriggerEventLaunched, stored.Outcome)
	require.NotNil(t, stored.ChatID)
	assert.Equal(t, outs[0].ChatID, *stored.ChatID)
	body, _ := stored.Payload["body"].(map[string]any)
	assert.Equal(t, "main", body["ref"], "the event payload survives the adoption")
	assert.NotNil(t, stored.Payload["start"], "and gains the launch's start record")
	assert.Equal(t, ev.Sender, stored.Sender, "the sender intake recorded survives the adoption")
}

// Once a delivery's chat is deleted for good, the same delivery, and a late
// fire of it, start no second run: the event stays, without its payload and
// with the key it was recorded under.
func TestInboundRedeliveryAfterItsChatIsDeletedStartsNothing(t *testing.T) {
	for _, tc := range []struct {
		name, key string
		kind      core.TriggerEventKind
	}{
		{"webhook", "key:call Ada back", core.TriggerEventKindWebhook},
		{"alert", "alert.firing:alert/prod/Ada's checkout is slow/f00d/firing/1700000000", core.TriggerEventKindIntegration},
	} {
		t.Run(tc.name, func(t *testing.T) { assertRedeliveryStartsNothing(t, tc.kind, tc.key) })
	}
}

func assertRedeliveryStartsNothing(t *testing.T, kind core.TriggerEventKind, key string) {
	t.Helper()
	f, firer, intake, starter := newWebhookFixture(t, "")
	ctx := context.Background()
	ev := inbound(f.trigger, key, map[string]any{"body": map[string]any{"ref": "main"}})
	ev.Kind = kind
	accepted, err := intake.Accept(ctx, f.trigger, ev, AcceptOptions{})
	require.NoError(t, err)
	input := starter.snapshot()[0].Input.(EventFireInput)
	out, err := firer.Fire(ctx, input)
	require.NoError(t, err)
	require.NoError(t, store.RemoveChat(ctx, f.repo.ORM(), out.ChatID))

	again, err := intake.Accept(ctx, f.trigger, ev, AcceptOptions{})
	require.NoError(t, err)
	assert.True(t, again.Duplicate)
	assert.Equal(t, accepted.EventID, again.EventID)
	assert.Len(t, starter.snapshot(), 1, "the redelivery asked for no fire")
	late, err := firer.Fire(ctx, input)
	require.NoError(t, err)
	assert.Equal(t, string(core.TriggerEventLaunched), late.Outcome)
	assert.Equal(t, 1, f.starter.startCount())

	events, _, err := store.ListTriggerEventsPage(ctx, f.repo.ORM(), core.TriggerEventFilters{UserID: f.trigger.UserID, TriggerID: f.trigger.ID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Empty(t, events[0].Event.Payload)
	assert.Nil(t, events[0].Event.ChatID)
	assert.Equal(t, ev.DedupeKey, events[0].Event.DedupeKey)
}

// An inbound launch — a webhook delivery or a provider event — gives its run
// the two facts preflight needs to wake the trigger's machine when nobody is
// signed in: the run is pinned to the trigger's daemon, and the launch event
// preflight finds by chat is of an unattended kind.
func TestInboundLaunchPinsTheTriggersDaemonUnderAnUnattendedLaunchEvent(t *testing.T) {
	for _, kind := range []core.TriggerKind{core.TriggerKindWebhook, core.TriggerKindIntegration} {
		t.Run(string(kind), func(t *testing.T) {
			f := newFireFixture(t, func(tr *core.Trigger, _ *core.ScheduleConfig) { tr.Kind = kind })
			ctx := context.Background()
			f.trigger.Config = json.RawMessage(`{}`)
			require.NoError(t, triggertest.Update(ctx, f.repo, f.trigger))
			runs := &recordingStarter{}
			firer := NewEventFirer(NewStores(f.repo), launch.New(launch.Deps{Store: catalogpintest.Repo(t, f.repo), Locks: locks.NewFromORM(f.repo.ORM()), Messages: messagewrite.Over(f.repo), Chats: store.NewChatsWithActivityExtStore(f.repo.ORM()), Workflows: store.NewWorkflowExtStore(f.repo.ORM()), Worktrees: store.NewWorktreeExtStore(f.repo.ORM()), Installs: daemonplacement.NewRecords(f.repo.ORM()), ProjectRows: store.NewProjectExtStore(f.repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(f.repo.ORM()), Projects: projectaccess.NewFromORM(f.repo.ORM()), Selections: store.NewChatSelectionExtStore(f.repo.ORM()), Threads: threads.New(threads.Deps{Repo: rowreads.WithRepo(f.repo), Messages: store.NewMessageExtStore(f.repo.ORM()), Senders: store.NewThreadExtStore(f.repo.ORM())}), Temporal: runs, Runs: noopRunRecorder{}, TaskQueue: "test-queue"}))
			fires := &recordingStarter{}
			intake := NewIntake(NewStores(f.repo), fires, "test-queue")

			ev := inbound(f.trigger, "delivery-1", map[string]any{"body": map[string]any{"ref": "main"}})
			ev.Kind = kind.EventKind()
			_, err := intake.Accept(ctx, f.trigger, ev, AcceptOptions{})
			require.NoError(t, err)
			out, err := firer.Fire(ctx, fires.snapshot()[0].Input.(EventFireInput))
			require.NoError(t, err)
			require.Equal(t, string(core.TriggerEventLaunched), out.Outcome)

			chat, err := store.GetChat(ctx, f.repo.ORM(), out.ChatID)
			require.NoError(t, err)
			require.NotNil(t, chat.ActiveDaemonID, "the run is pinned to a daemon")
			assert.Equal(t, f.trigger.DaemonID, *chat.ActiveDaemonID, "the run is pinned to the trigger's daemon")
			assert.False(t, chat.NoMachine)
			// An automation's run is born a run: out of the chat list, in Runs.
			assert.Equal(t, core.ChatOriginAutomation, chat.Origin)
			assert.False(t, chat.ListInSidebar)

			var root *v2.WorkflowInput
			for _, start := range runs.snapshot() {
				if in, ok := start.Input.(v2.WorkflowInput); ok {
					root = &in
				}
			}
			require.NotNil(t, root, "the run's root workflow was started")
			assert.Equal(t, f.trigger.DaemonID, root.Inputs["session_daemon_id"],
				"the runtime hands this daemon to preflight as its selector")
			require.NotNil(t, root.Trigger)
			assert.Equal(t, ev.Sender, root.Trigger.Sender, "the run sees the recorded sender as trigger.sender")
			assert.Equal(t, map[string]any{"kind": "webhook", "id": f.trigger.ID, "display_name": "", "verified": true},
				root.Trigger.CELValue()["sender"])

			launchEv, err := store.GetTriggerEventByChatID(ctx, f.repo.ORM(), out.ChatID)
			require.NoError(t, err)
			assert.Equal(t, kind.EventKind(), launchEv.Kind)
			assert.True(t, launchEv.Kind.Unattended(), "preflight may wake this run's daemon with the stored token")
		})
	}
}

func TestInboundFilterMissNeverReachesTheLauncher(t *testing.T) {
	f, _, intake, starter := newWebhookFixture(t, "trigger.payload.body.ref == 'release'")
	ctx := context.Background()

	res, err := intake.Accept(ctx, f.trigger, inbound(f.trigger, "d1", map[string]any{"body": map[string]any{"ref": "main"}}), AcceptOptions{})
	require.NoError(t, err)
	assert.Equal(t, core.TriggerEventSkipped, res.Outcome)
	assert.Empty(t, starter.snapshot())

	stored, err := rowreads.Of(f.repo).GetTriggerEventByDedupe(ctx, core.TriggerEventKindWebhook, f.trigger.ID+":d1")
	require.NoError(t, err)
	assert.Equal(t, core.TriggerEventSkipped, stored.Outcome)
	assert.Contains(t, stored.OutcomeDetail, "filter did not match")
}
