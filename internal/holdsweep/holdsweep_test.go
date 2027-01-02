// Copyright (c) 2027 Reliant Labs
package holdsweep

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow"
)

// world is everything the sweeper reads and stops, and what it did, in order.
type world struct {
	mu  sync.Mutex
	did []string

	toHold   []string
	deleted  bool // the project is still scheduled for deletion under the lock
	live     []core.HeldLiveChat
	settling *core.HeldLiveChat // what a read under the lock finds, nil for live's
	ended    bool               // the reason ends before the pause is marked
	standing workflow.PauseStanding
	goesOn   bool

	lockErr, compactionErr, callsErr, pauseErr, standingErr error
	taken                                                   bool // another worker passes
	overdue                                                 int
	locked                                                  map[string]bool
	failing                                                 map[string]bool // whose lock cannot be had
}

func (w *world) do(what string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.did = append(w.did, what)
}

func (w *world) HoldChatOfDeletedProject(_ context.Context, id string) (bool, error) {
	w.do("hold " + id)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.deleted {
		w.live = append(w.live, core.HeldLiveChat{ChatID: id, UserID: "u", WorkflowID: id, RootLive: true, Lasting: true})
	}
	return w.deleted, nil
}
func (w *world) EndHoldsOfLiveProjects(context.Context) error { w.do("end"); return nil }
func (w *world) MarkHoldPauseSent(_ context.Context, id string) (bool, error) {
	w.do("mark " + id)
	return !w.ended, nil
}
func (w *world) ListProjectChatsToHold(context.Context) ([]string, error) {
	w.do("list")
	return w.toHold, nil
}
func (w *world) CountProjectChatsToHold(context.Context) (core.HoldCount, error) {
	w.do("count")
	return core.HoldCount{}, nil
}
func (w *world) ListHeldLiveChats(_ context.Context, id string) ([]core.HeldLiveChat, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if id == "" {
		return slices.Clone(w.live), nil
	}
	if w.settling != nil {
		return []core.HeldLiveChat{*w.settling}, nil
	}
	for _, c := range w.live {
		if c.ChatID == id {
			return []core.HeldLiveChat{c}, nil
		}
	}
	return nil, nil
}
func (w *world) ReleaseEndedChatHolds(_ context.Context, id string) error {
	w.do("release " + id)
	return nil
}
func (w *world) PauseWorkflow(_ context.Context, _, id, _ string) error {
	w.do("pause " + id)
	return w.pauseErr
}
func (w *world) PauseStanding(_ context.Context, id string) (workflow.PauseStanding, error) {
	w.mu.Lock()
	locked := w.locked[id]
	w.mu.Unlock()
	if locked {
		w.do("READ UNDER THE LOCK")
	}
	return w.standing, w.standingErr
}
func (w *world) SettleEndedHold(_ context.Context, c core.HeldLiveChat, _ workflow.PauseStanding) (bool, error) {
	w.do("settle " + c.ChatID)
	return w.goesOn, nil
}
func (w *world) TryLockRunControl(_ context.Context, id string) (func(), error) {
	if w.lockErr != nil {
		return nil, w.lockErr
	}
	if w.failing[id] {
		return nil, errDown
	}
	set := func(locked bool) {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.locked == nil {
			w.locked = map[string]bool{}
		}
		w.locked[id] = locked
	}
	set(true)
	return func() { set(false) }, nil
}
func (w *world) CancelChatToolCalls(_ context.Context, o threads.CancelChatToolCallsOpts) (threads.CancelChatToolCallsResult, error) {
	if !o.Held {
		w.do("AS A USER'S PAUSE")
	}
	w.do("calls " + o.ChatID)
	return threads.CancelChatToolCallsResult{}, w.callsErr
}
func (w *world) CancelCompaction(_ context.Context, id string) error {
	w.do("compaction " + id)
	return w.compactionErr
}
func (w *world) TryLock(context.Context, dblock.Key) (func(), bool, error) {
	return func() {}, !w.taken, nil
}

func (w *world) deps(mode Mode) Deps {
	return Deps{Mode: mode, Store: w, Chats: w, Runs: w, ChatLocks: w, ToolCalls: w, Compactions: w, Locks: w,
		Overdue: func(n int) { w.overdue = n }}
}

func (w *world) sweeper(t *testing.T, mode Mode) *Sweeper {
	t.Helper()
	s, err := New(w.deps(mode))
	require.NoError(t, err)
	return s
}

func held(id string, change ...func(*core.HeldLiveChat)) core.HeldLiveChat {
	c := core.HeldLiveChat{ChatID: id, UserID: "u", WorkflowID: id, RunID: "r", RootLive: true, Lasting: true}
	for _, f := range change {
		f(&c)
	}
	return c
}

func over(c *core.HeldLiveChat) { c.Lasting, c.SendSettled = false, true }

var errDown = errors.New("down")

// A chat is held under its lock, and its commands stop before its run does.
func TestPass_HoldsAChatOfADeletedProject(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		world *world
		want  []string
		fails bool
	}{
		"held and stopped":                       {&world{deleted: true}, []string{"end", "list", "hold c", "compaction c", "calls c", "mark c", "pause c"}, false},
		"restored meanwhile":                     {&world{}, []string{"end", "list", "hold c"}, false},
		"restored before the pause":              {&world{deleted: true, ended: true}, []string{"end", "list", "hold c", "compaction c", "calls c", "mark c"}, false},
		"its commands cannot be read":            {&world{deleted: true, callsErr: errDown}, []string{"end", "list", "hold c", "compaction c", "calls c"}, true},
		"its compaction cannot be stopped":       {&world{deleted: true, compactionErr: errDown}, []string{"end", "list", "hold c", "compaction c"}, true},
		"its lock cannot be had":                 {&world{deleted: true, lockErr: errDown}, []string{"end", "list"}, true},
		"the pause does not arrive, and is told": {&world{deleted: true, pauseErr: errDown}, []string{"end", "list", "hold c", "compaction c", "calls c", "mark c", "pause c"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := tc.world
			w.toHold = []string{"c"}
			err := w.sweeper(t, On).Pass(context.Background())
			assert.Equal(t, tc.fails, err != nil, "%v", err)
			assert.Equal(t, tc.want, w.did)
		})
	}
}

// What a pass does with a chat that is held and still reads live.
func TestPass_HeldChatThatStillRuns(t *testing.T) {
	t.Parallel()
	stopped := []string{"end", "compaction c", "calls c", "mark c", "pause c", "list"}
	for name, tc := range map[string]struct {
		chat  core.HeldLiveChat
		world *world
		want  []string
		fails bool
	}{
		"paused again":                   {held("c"), &world{}, stopped, false},
		"only its compaction runs":       {held("c", func(c *core.HeldLiveChat) { c.RootLive = false }), &world{}, []string{"end", "compaction c", "calls c", "list"}, false},
		"over, and the run goes on":      {held("c", over), &world{standing: workflow.NoPauseStands, goesOn: true}, []string{"end", "settle c", "release c", "list"}, false},
		"over, and the run is paused":    {held("c", over), &world{standing: workflow.PauseStands}, []string{"end", "settle c", "list"}, false},
		"over, its history unreadable":   {held("c", over), &world{standingErr: errDown}, []string{"end", "list"}, true},
		"over, only its compaction runs": {held("c", over, func(c *core.HeldLiveChat) { c.RootLive = false }), &world{}, []string{"end", "list"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := tc.world
			w.live = []core.HeldLiveChat{tc.chat}
			err := w.sweeper(t, On).Pass(context.Background())
			assert.Equal(t, tc.fails, err != nil, "%v", err)
			assert.Equal(t, tc.want, w.did)
		})
	}
}

// What the history said counts only for the state it was read in.
func TestPass_ChangedSinceTheHistoryWasRead(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*core.HeldLiveChat){
		"another run":           func(c *core.HeldLiveChat) { c.RunID = "r2" },
		"paused meanwhile":      func(c *core.HeldLiveChat) { c.RootLive = false },
		"held again":            func(c *core.HeldLiveChat) { c.Lasting = true },
		"sent another pause":    func(c *core.HeldLiveChat) { c.PauseSent = time.Unix(99, 0) },
		"another root workflow": func(c *core.HeldLiveChat) { c.WorkflowID = "w2" },
	} {
		now := held("c", over, change)
		w := &world{live: []core.HeldLiveChat{held("c", over)}, settling: &now, standing: workflow.NoPauseStands, goesOn: true}
		require.NoError(t, w.sweeper(t, On).Pass(context.Background()), name)
		assert.Equal(t, []string{"end", "list"}, w.did, name)
	}
	// The clock alone changes nothing.
	now := held("c", over, func(c *core.HeldLiveChat) { c.Overdue = true })
	w := &world{live: []core.HeldLiveChat{held("c", over)}, settling: &now, standing: workflow.NoPauseStands, goesOn: true}
	require.NoError(t, w.sweeper(t, On).Pass(context.Background()))
	assert.Equal(t, []string{"end", "settle c", "release c", "list"}, w.did)
}

// Chats that fail keep no other from its turn, however many they are, and the
// overdue ones are told.
func TestPass_ReachesEveryChat(t *testing.T) {
	t.Parallel()
	const all, failing = 250, 200
	w := &world{deleted: true, failing: map[string]bool{}}
	var want []string
	for i := range all {
		running, deleted := fmt.Sprintf("running-%03d", i), fmt.Sprintf("deleted-%03d", i)
		w.live = append(w.live, held(running, func(c *core.HeldLiveChat) { c.Overdue = i < 2 }))
		w.toHold = append(w.toHold, deleted)
		if i < failing {
			w.failing[running], w.failing[deleted] = true, true
		} else {
			want = append(want, "pause "+running, "pause "+deleted)
		}
	}
	err := w.sweeper(t, On).Pass(context.Background())
	require.ErrorIs(t, err, errDown)
	assert.Equal(t, 2, strings.Count(err.Error(), "200 of 250 chats failed"), "%v", err)
	assert.Equal(t, 2, w.overdue)
	var paused []string
	for _, what := range w.did {
		if strings.HasPrefix(what, "pause ") {
			paused = append(paused, what)
		}
	}
	assert.ElementsMatch(t, want, paused)
}

// Off does nothing, count only counts, and one worker passes at a time.
func TestPass_Modes(t *testing.T) {
	t.Parallel()
	for mode, want := range map[Mode][]string{"": nil, Off: nil, Count: {"count"}} {
		w := &world{toHold: []string{"c"}, deleted: true, live: []core.HeldLiveChat{held("c")}}
		s := w.sweeper(t, mode)
		require.NoError(t, s.Pass(context.Background()))
		assert.Equal(t, want, w.did, string(mode))
	}
	w := &world{live: []core.HeldLiveChat{held("c")}, taken: true}
	require.NoError(t, w.sweeper(t, On).Pass(context.Background()))
	assert.Empty(t, w.did)

	_, err := ParseMode("enable")
	assert.Error(t, err)
	incomplete := w.deps(On)
	incomplete.Overdue = nil
	_, err = New(incomplete)
	assert.Error(t, err)
}
