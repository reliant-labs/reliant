// Copyright (c) 2025 Reliant Labs
package serveraction

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	pipelineEcho = "reliant/pr.echo@1"
	briefEcho    = "reliant/brief.echo@1"
	// otherEcho is declared, bound and in a group nobody switches.
	otherEcho = "reliant/other.echo@1"
)

func groupsCatalog(t *testing.T) *Catalog {
	t.Helper()
	c, err := NewCatalog(
		Spec{Name: pipelineEcho, Description: "a pipeline group's action"},
		Spec{Name: briefEcho, Description: "an independent group's action"},
		Spec{Name: otherEcho, Description: "an unswitched group's action"},
	)
	require.NoError(t, err)
	return c
}

// TestGroupsSwitchIndependently: the pipeline groups follow pipeline.enabled
// exactly as every action did before groups were switched apart, another
// group runs only when Config.Groups turns it on, whatever pipeline.enabled
// is, and a group nobody switched never runs.
func TestGroupsSwitchIndependently(t *testing.T) {
	const (
		switchOff = "server actions are switched off on this server (pipeline.enabled is false)"
		briefOff  = "the reliant/brief.* server actions are switched off"
		otherOff  = "the reliant/other.* server actions are switched off"
	)
	type want struct {
		uses string
		code string // "" runs the handler
		says string
	}
	for _, tc := range []struct {
		name     string
		pipeline bool
		groups   map[string]bool
		calls    []want
	}{
		{"pipeline off, no groups: every call refused by the switch", false, nil, []want{
			{pipelineEcho, CodeFailedPrecondition, switchOff},
			{briefEcho, CodeFailedPrecondition, switchOff},
			{otherEcho, CodeFailedPrecondition, switchOff},
			{"reliant/nope.nope@1", CodeFailedPrecondition, switchOff},
			{"reliant/Malformed", CodeFailedPrecondition, switchOff},
		}},
		{"pipeline on, no groups: pipeline runs, other groups off", true, nil, []want{
			{pipelineEcho, "", ""},
			{briefEcho, CodeFailedPrecondition, briefOff},
			{otherEcho, CodeFailedPrecondition, otherOff},
			{"reliant/pr.nope@1", CodeInvalidArgument, "unknown server action"},
			{"reliant/nope.nope@1", CodeInvalidArgument, "unknown server action"},
			{"reliant/Malformed", CodeInvalidArgument, "reliant/<namespace>.<verb>@<major>"},
		}},
		{"pipeline off, brief on: brief runs, pipeline still off", false, map[string]bool{"brief": true}, []want{
			{pipelineEcho, CodeFailedPrecondition, switchOff},
			{briefEcho, "", ""},
			{otherEcho, CodeFailedPrecondition, switchOff},
			{"reliant/brief.nope@1", CodeInvalidArgument, "unknown server action"},
		}},
		{"pipeline on, brief on: both run, an unswitched group is off", true, map[string]bool{"brief": true}, []want{
			{pipelineEcho, "", ""},
			{briefEcho, "", ""},
			{otherEcho, CodeFailedPrecondition, otherOff},
		}},
		{"pipeline off, brief switched off: refused by its own switch", false, map[string]bool{"brief": false}, []want{
			{pipelineEcho, CodeFailedPrecondition, switchOff},
			{briefEcho, CodeFailedPrecondition, briefOff},
		}},
		{"pipeline on, brief switched off", true, map[string]bool{"brief": false}, []want{
			{pipelineEcho, "", ""},
			{briefEcho, CodeFailedPrecondition, briefOff},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, call := range tc.calls {
				ran := 0
				resolver := &fakeResolver{}
				handler := HandlerFunc(func(context.Context, *Request) (*Result, error) { ran++; return &Result{Content: "ran"}, nil })
				d, err := NewDispatcher(Config{Enabled: tc.pipeline, Groups: tc.groups, Catalog: groupsCatalog(t), Resolver: resolver,
					Handlers: map[string]Handler{pipelineEcho: handler, briefEcho: handler, otherEcho: handler}})
				require.NoError(t, err)
				c := echoCall()
				c.Uses, c.Params = call.uses, map[string]any{}
				out := d.Dispatch(context.Background(), c)
				if call.code == "" {
					require.Nil(t, out.Err, call.uses)
					assert.Equal(t, "ran", out.Result.Content, call.uses)
					assert.Equal(t, 1, ran, call.uses)
					continue
				}
				require.NotNil(t, out.Err, call.uses)
				assert.Equal(t, call.code, out.Err.Code, call.uses)
				assert.Contains(t, out.Err.Message, call.says, call.uses)
				assert.Zero(t, ran, "%s: no handler runs while its group is off", call.uses)
				assert.Zero(t, resolver.calls, "%s: nothing about the run is read while its group is off", call.uses)
			}
		})
	}
}

func TestGroupEnabled(t *testing.T) {
	for _, tc := range []struct {
		pipeline bool
		groups   map[string]bool
		on       []string
		off      []string
	}{
		{false, nil, nil, []string{"pipeline", "pr", "queue", "sweep", "brief", "other", ""}},
		{true, nil, []string{"pipeline", "pr", "queue", "sweep"}, []string{"brief", "other", ""}},
		{false, map[string]bool{"brief": true}, []string{"brief"}, []string{"pipeline", "pr", "queue", "sweep", "other", ""}},
		{true, map[string]bool{"brief": false}, []string{"pipeline", "pr", "queue", "sweep"}, []string{"brief", "other"}},
	} {
		d, err := NewDispatcher(Config{Enabled: tc.pipeline, Groups: tc.groups})
		require.NoError(t, err)
		assert.Equal(t, tc.pipeline, d.Enabled())
		for _, g := range tc.on {
			assert.True(t, d.GroupEnabled(g), "pipeline=%v groups=%v: %q on", tc.pipeline, tc.groups, g)
		}
		for _, g := range tc.off {
			assert.False(t, d.GroupEnabled(g), "pipeline=%v groups=%v: %q off", tc.pipeline, tc.groups, g)
		}
	}
	var none *Dispatcher
	assert.False(t, none.GroupEnabled("brief"), "a worker with no dispatcher runs no group")
}

func TestNewDispatcherRefusesBadGroupSwitches(t *testing.T) {
	for group := range pipelineGroups {
		_, err := NewDispatcher(Config{Groups: map[string]bool{group: true}})
		assert.ErrorContains(t, err, SwitchName, "%q follows pipeline.enabled alone", group)
	}
	for _, group := range []string{"", "Brief", "brief.gather", "reliant/brief"} {
		_, err := NewDispatcher(Config{Groups: map[string]bool{group: true}})
		assert.Error(t, err, "%q is not a namespace", group)
	}
	_, err := NewDispatcher(Config{Groups: map[string]bool{"brief": true}})
	assert.NoError(t, err)
}

// TestEveryBuiltinActionHasAGroup: every action Reliant ships is in a group
// something switches, so none is silently off (or silently on) on every
// server. A new namespace either joins pipelineGroups or DefaultGroups, which
// the worker's Config.Groups switches (app.WorkerServerActions).
func TestEveryBuiltinActionHasAGroup(t *testing.T) {
	defaults := DefaultGroups()
	for _, name := range Builtin().Names() {
		group := groupOf(name)
		_, switched := defaults[group]
		assert.True(t, pipelineGroups[group] || switched, "%s is in group %q, which nothing switches", name, group)
	}
}

// TestMemoryGroupIsOnByDefault: memory's actions run on a server whose
// pipeline is off (memory is on for everyone), and a server can still switch
// the group off on its own.
func TestMemoryGroupIsOnByDefault(t *testing.T) {
	for _, name := range []string{MemoryPrepareConsolidation, MemoryApplyConsolidation} {
		_, err := Builtin().Resolve(name)
		require.NoError(t, err, name)
		assert.Equal(t, GroupMemory, groupOf(name))
	}
	assert.False(t, pipelineGroups[GroupMemory], "memory does not follow pipeline.enabled")
	d, err := NewDispatcher(Config{Enabled: false, Groups: DefaultGroups()})
	require.NoError(t, err)
	assert.True(t, d.GroupEnabled(GroupMemory))
	off := DefaultGroups()
	off[GroupMemory] = false
	d, err = NewDispatcher(Config{Enabled: true, Groups: off})
	require.NoError(t, err)
	assert.False(t, d.GroupEnabled(GroupMemory))
}

// TestMemoryActionParams: the schemas accept what the daily brief passes and
// refuse what it must not.
func TestMemoryActionParams(t *testing.T) {
	c := Builtin()
	ok := func(name string, params map[string]any) {
		t.Helper()
		assert.NoError(t, c.CheckParams(name, params), "%s %v", name, params)
	}
	bad := func(name string, params map[string]any) {
		t.Helper()
		assert.Error(t, c.CheckParams(name, params), "%s %v", name, params)
	}
	ok(MemoryPrepareConsolidation, map[string]any{"local_date": "2026-12-17"})
	ok(MemoryPrepareConsolidation, map[string]any{"local_date": "2026-12-17", "max_threads": 10, "max_input_tokens": 50000})
	bad(MemoryPrepareConsolidation, map[string]any{})
	bad(MemoryPrepareConsolidation, map[string]any{"local_date": "17/12/2026"})
	bad(MemoryPrepareConsolidation, map[string]any{"local_date": "2026-12-17", "max_threads": 41})
	bad(MemoryPrepareConsolidation, map[string]any{"local_date": "2026-12-17", "actor_user_id": "someone-else"})

	ok(MemoryApplyConsolidation, map[string]any{})
	ok(MemoryApplyConsolidation, map[string]any{
		"batch_id": "memcons:ada:2026-12-17:1", "model_cost_usd": 0.04, "review_shown_on": "2026-12-17",
		"results": []any{map[string]any{
			"thread_id": "t1", "extra_model_key": true,
			"episode": map[string]any{"title": "Fixed CI", "summary": "Fixed the flaky test", "outcome": "done", "refs": []any{}},
			"decisions": []any{map[string]any{"op": "add", "fact": map[string]any{
				"kind": "preference", "subject": "Tabs", "body": "Prefers tabs", "user_quote": "I prefer tabs"}}},
		}},
		"routine_facts": []any{map[string]any{"kind": "preference", "subject": "Snooze pr:a#1", "body": "snoozed",
			"tags": []any{"brief:snooze", "brief-item:pr:a#1"}, "expires_at": "2026-12-24T09:00:00Z"}},
	})
	bad(MemoryApplyConsolidation, map[string]any{"actor_user_id": "someone-else"})
	bad(MemoryApplyConsolidation, map[string]any{"results": []any{map[string]any{"decisions": []any{}}}})
	bad(MemoryApplyConsolidation, map[string]any{"results": []any{map[string]any{"thread_id": "t", "decisions": []any{
		map[string]any{"op": "merge_everything"}}}}})
	bad(MemoryApplyConsolidation, map[string]any{"routine_facts": []any{map[string]any{"kind": "fact", "subject": "s", "body": "b"}}})
	bad(MemoryApplyConsolidation, map[string]any{"daily_note": map[string]any{"subject": "s", "body": "b"}})
	ok(MemoryApplyConsolidation, map[string]any{"routine_facts": []any{map[string]any{"kind": "preference", "subject": "s", "body": "b", "never_expires": true}}})
	bad(MemoryApplyConsolidation, map[string]any{"model_cost_usd": -1})
}
