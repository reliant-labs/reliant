// Copyright (c) 2026 Reliant Labs
package triggers

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/models"
)

type recordingNotices struct {
	mu   sync.Mutex
	keys map[string]*core.InboxNotice
}

func (n *recordingNotices) InsertInboxNotice(_ context.Context, notice *core.InboxNotice) (string, bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.keys == nil {
		n.keys = map[string]*core.InboxNotice{}
	}
	if old, ok := n.keys[notice.DedupeKey]; ok {
		return old.ID, false, nil
	}
	n.keys[notice.DedupeKey] = notice
	return notice.ID, true, nil
}

func noAccounts(context.Context, drivers.Scope) (models.AvailableDrivers, error) {
	return models.AvailableDrivers{Drivers: map[models.DriverID]models.DriverConfig{}}, nil
}

func briefTrigger(t *testing.T) *core.Trigger {
	return testTrigger(t, func(tr *core.Trigger, _ *core.ScheduleConfig) {
		tr.Workflow = BriefWorkflow
		tr.NoMachine = true
		tr.DaemonID = ""
		tr.Params = map[string]any{"model": map[string]any{"tags": []any{"flagship"}}}
	})
}

// A daily brief its owner has no AI account or credit for is skipped, with
// one line on the firing and one Inbox notice, never launched to fail.
func TestFireSkipsABriefNobodyCanPayFor(t *testing.T) {
	repo := newFakeRepo()
	trigger := briefTrigger(t)
	repo.triggers[trigger.ID] = trigger
	launcher := &fakeLauncher{}
	notices := &recordingNotices{}
	firer := NewFirer(repo, launcher).WithBriefPreflight(noAccounts, notices)

	out, err := firer.Fire(context.Background(), fireReq(trigger.ID))
	if err != nil {
		t.Fatalf("Fire: %v", err)
	}
	if out.Outcome != string(core.TriggerEventSkipped) {
		t.Fatalf("Outcome = %q, want skipped", out.Outcome)
	}
	if len(launcher.snapshot()) != 0 {
		t.Fatal("a brief nobody can pay for must not launch")
	}
	events := repo.eventsFor(trigger.ID)
	if len(events) != 1 || !strings.Contains(events[0].OutcomeDetail, "none of your AI accounts or Reliant credit") {
		t.Fatalf("events = %+v, want one skipped row saying why", events)
	}
	if strings.Contains(events[0].OutcomeDetail, "\n") {
		t.Errorf("the reason is one line, got %q", events[0].OutcomeDetail)
	}
	if len(notices.keys) != 1 {
		t.Fatalf("notices = %d, want 1", len(notices.keys))
	}

	// The next weekday's skip in the same week tells nobody again.
	next := fireReq(trigger.ID)
	next.FireWorkflowID = FireWorkflowID(trigger.ID) + "-2026-01-03T09:00:00Z"
	if _, err := firer.Fire(context.Background(), next); err != nil {
		t.Fatalf("Fire: %v", err)
	}
	if len(notices.keys) != 1 {
		t.Errorf("a second skip in the week sent another notice (%d)", len(notices.keys))
	}
}

func TestBriefPreflightLetsTheRunDecideWhenItCannotTell(t *testing.T) {
	trigger := briefTrigger(t)
	p := &briefPreflight{lookup: func(context.Context, drivers.Scope) (models.AvailableDrivers, error) {
		return models.AvailableDrivers{}, errors.New("store down")
	}, now: time.Now}
	if got := p.skipReason(context.Background(), nil, trigger); got != "" {
		t.Errorf("a failed read skipped the brief: %q", got)
	}

	p.lookup = noAccounts
	other := testTrigger(t, nil)
	if got := p.skipReason(context.Background(), nil, other); got != "" {
		t.Errorf("a trigger of another workflow was judged: %q", got)
	}
	plain := briefTrigger(t)
	plain.Params["synthesis"] = false
	if got := p.skipReason(context.Background(), nil, plain); got != "" {
		t.Errorf("a brief with no model call was skipped: %q", got)
	}
	var none *briefPreflight
	if got := none.skipReason(context.Background(), nil, trigger); got != "" {
		t.Errorf("a firer without the preflight skipped: %q", got)
	}
}

// "Run now" is the person's own request: it is never preflighted away.
func TestManualBriefFireIsNotPreflighted(t *testing.T) {
	repo := newFakeRepo()
	trigger := briefTrigger(t)
	repo.triggers[trigger.ID] = trigger
	launcher := &fakeLauncher{}
	req := fireReq(trigger.ID)
	req.Manual = true
	out, err := NewFirer(repo, launcher).WithBriefPreflight(noAccounts, nil).Fire(context.Background(), req)
	if err != nil {
		t.Fatalf("Fire: %v", err)
	}
	if out.Outcome != string(core.TriggerEventLaunched) {
		t.Fatalf("Outcome = %q, want launched", out.Outcome)
	}
}
