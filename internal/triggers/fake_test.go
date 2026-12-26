// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/google/uuid"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
)

// fakeRepo is enough of Repo to drive the fire path without a database.
type fakeRepo struct {
	idleCapacity
	unwiredReceipts
	mu sync.Mutex

	triggers   map[string]*core.Trigger
	deliveries map[string]*core.TriggerEvent
	events     []*core.TriggerEvent
	statuses   map[string]core.WorkflowStatus
	// startFailed is the chats whose PENDING root carries a failed start.
	startFailed map[string]bool

	getTriggerErr error
	// daemons are the daemon ids that exist; GetDaemon misses on the rest.
	daemons     map[string]bool
	connections map[string]*core.Connection
	// subjects are the users' GitHub ids as the access refresher recorded
	// them, by user id.
	subjects map[string]fakeSubject
	// pauses counts the pauses PauseTrigger wrote.
	pauses int
	// zones is each user's time zone setting; zoneErr fails its read.
	zones   map[string]string
	zoneErr error
	// zoneReads counts the setting reads.
	zoneReads int
}

type fakeSubject struct {
	id          string
	refreshedAt time.Time
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		triggers:    map[string]*core.Trigger{},
		statuses:    map[string]core.WorkflowStatus{},
		startFailed: map[string]bool{},
		daemons:     map[string]bool{testDaemonID: true},

		connections: map[string]*core.Connection{},
		subjects:    map[string]fakeSubject{},
		zones:       map[string]string{},
	}
}

func (r *fakeRepo) GetSetting(_ context.Context, userID string, _ *string, key string) (*core.Setting, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.zoneReads++
	if r.zoneErr != nil {
		return nil, r.zoneErr
	}
	zone, ok := r.zones[userID]
	if !ok || key != TimezoneSettingKey {
		return nil, svcerr.NotFound("setting")
	}
	return &core.Setting{UserID: userID, Key: key, Value: zone}, nil
}

func (r *fakeRepo) ClaimSetting(_ context.Context, s *core.Setting) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.zoneErr != nil {
		return false, r.zoneErr
	}
	if _, ok := r.zones[s.UserID]; ok || s.Key != TimezoneSettingKey {
		return false, r.zoneErr
	}
	r.zones[s.UserID] = s.Value
	return true, nil
}

func (r *fakeRepo) ListTriggersForUser(_ context.Context, f core.TriggerFilters) ([]*core.Trigger, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*core.Trigger
	for _, t := range r.triggers {
		if t.UserID == f.UserID {
			out = append(out, t)
		}
	}
	return out, nil
}

const testDaemonID = "daemon-1"

func (r *fakeRepo) GetDaemon(_ context.Context, id string) (*db.Daemon, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.daemons[id] {
		return nil, svcerr.NotFound("daemon")
	}
	return &db.Daemon{ID: id, UserID: "user-1"}, nil
}

func (r *fakeRepo) GetTrigger(_ context.Context, id string) (*core.Trigger, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.getTriggerErr != nil {
		return nil, r.getTriggerErr
	}
	t, ok := r.triggers[id]
	if !ok {
		return nil, core.ErrTriggerNotFound
	}
	return t, nil
}

func (r *fakeRepo) ListAllTriggers(_ context.Context) ([]*core.Trigger, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*core.Trigger
	for _, t := range r.triggers {
		out = append(out, t)
	}
	return out, nil
}

func (r *fakeRepo) LockTrigger(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.triggers[id]; !ok {
		return core.ErrTriggerNotFound
	}
	return nil
}

func (r *fakeRepo) GetTriggerEventByDedupe(_ context.Context, kind core.TriggerEventKind, dedupeKey string) (*core.TriggerEvent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ev := range r.events {
		if ev.Kind == kind && ev.DedupeKey == dedupeKey {
			copied := *ev
			return &copied, nil
		}
	}
	return nil, core.ErrTriggerEventNotFound
}

func (r *fakeRepo) CreateTriggerEvent(_ context.Context, ev *core.TriggerEvent) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, existing := range r.events {
		if existing.Kind == ev.Kind && existing.DedupeKey == ev.DedupeKey {
			return false, nil
		}
	}
	copied := *ev
	r.events = append(r.events, &copied)
	return true, nil
}

func (r *fakeRepo) TriggerDeliveryEvent(_ context.Context, id, triggerID, userID string) (*core.TriggerEvent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ev := range r.events {
		if ev.ID == id && ev.TriggerID != nil && *ev.TriggerID == triggerID && ev.UserID == userID {
			copied := *ev
			return &copied, nil
		}
	}
	return nil, core.ErrTriggerEventNotFound
}

// AdmitTriggerEvent is store.AdmitTriggerEvent over the in-memory rows, its
// rules mirrored one for one (the store's own tests pin them against
// Postgres, concurrency included).
func (r *fakeRepo) AdmitTriggerEvent(_ context.Context, ev *core.TriggerEvent, adm core.TriggerEventAdmission) (*core.TriggerEvent, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	find := func(key string) *core.TriggerEvent {
		for _, existing := range r.events {
			if existing.Kind == ev.Kind && existing.DedupeKey == key {
				return existing
			}
		}
		return nil
	}
	delivery := string(ev.Kind) + ":" + adm.DeliveryKey
	if adm.DeliveryKey != "" {
		existing := r.deliveries[delivery]
		if existing == nil {
			existing = find(adm.DeliveryKey)
		}
		if existing != nil {
			copied := *existing
			return &copied, false, nil
		}
	}
	row := *ev
	rekey := func() {
		if adm.DeliveryKey != "" {
			row.DedupeKey = adm.DeliveryKey
		}
	}
	switch {
	case row.Outcome != core.TriggerEventPending:
		rekey()
	case adm.DeliveryKey != "" && adm.DeliveryKey != row.DedupeKey:
		if first := find(row.DedupeKey); first != nil {
			rekey()
			row.Outcome, row.OutcomeDetail = core.TriggerEventSkipped, core.DeduplicatedDetail(first.ID)
		}
	}
	if row.Outcome == core.TriggerEventPending && adm.MaxRuns > 0 && row.TriggerID != nil {
		since, n := row.CreatedAt.Add(-adm.Window), 0
		for _, existing := range r.events {
			if existing.TriggerID != nil && *existing.TriggerID == *row.TriggerID && existing.CreatedAt.After(since) &&
				(existing.Outcome == core.TriggerEventPending || existing.Outcome == core.TriggerEventLaunched) {
				n++
			}
		}
		if n >= adm.MaxRuns {
			rekey()
			row.Outcome, row.OutcomeDetail = core.TriggerEventSkipped, core.RateLimitedDetail(adm.MaxRuns, adm.Window)
		}
	}
	if existing := find(row.DedupeKey); existing != nil {
		copied := *existing
		return &copied, false, nil
	}
	stored := row
	if adm.DeliveryKey != "" {
		if r.deliveries == nil {
			r.deliveries = make(map[string]*core.TriggerEvent)
		}
		r.deliveries[delivery] = &stored
	}
	r.events = append(r.events, &stored)
	return &row, true, nil
}

func (r *fakeRepo) GetLatestTriggerEvent(_ context.Context, triggerID string, outcome *core.TriggerEventOutcome) (*core.TriggerEvent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var latest *core.TriggerEvent
	for _, ev := range r.events {
		if ev.TriggerID == nil || *ev.TriggerID != triggerID {
			continue
		}
		if outcome != nil && ev.Outcome != *outcome {
			continue
		}
		if latest == nil || ev.OccurredAt.After(latest.OccurredAt) {
			latest = ev
		}
	}
	return latest, nil
}

func (r *fakeRepo) RootWorkflowStatusForChats(_ context.Context, chatIDs []string) (map[string]core.WorkflowStatus, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]core.WorkflowStatus, len(chatIDs))
	for _, id := range chatIDs {
		if status, ok := r.statuses[id]; ok {
			out[id] = status
		}
	}
	return out, nil
}

// ListRootWorkflows models one root per chat, id = chat id, at the chat's
// status; startFailed marks the chats whose PENDING root's start failed.
func (r *fakeRepo) ListRootWorkflows(_ context.Context, chatID string) ([]*core.Workflow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	status, ok := r.statuses[chatID]
	if !ok {
		return nil, nil
	}
	root := &core.Workflow{ID: chatID, ChatID: chatID, Status: status}
	if r.startFailed[chatID] {
		failedAt := time.Date(2026, 1, 1, 9, 1, 0, 0, time.UTC)
		root.StartFailedAt = &failedAt
	}
	return []*core.Workflow{root}, nil
}

func (r *fakeRepo) AbandonFailedWorkflowStart(_ context.Context, id string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.statuses[id] != core.Pending() || !r.startFailed[id] {
		return false, nil
	}
	r.statuses[id] = core.Failed()
	return true, nil
}

func (r *fakeRepo) SettlePendingTriggerEvent(_ context.Context, id string, outcome core.TriggerEventOutcome, detail string, def *core.TriggerEventDefinition) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ev := range r.events {
		if ev.ID == id {
			if ev.Outcome != core.TriggerEventPending {
				return false, nil
			}
			ev.Outcome, ev.OutcomeDetail = outcome, detail
			if def != nil {
				ev.Definition = def
			}
			return true, nil
		}
	}
	return false, nil
}

func (r *fakeRepo) ListStalePendingTriggerEvents(_ context.Context, olderThan time.Time, limit int) ([]*core.TriggerEvent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*core.TriggerEvent
	for _, ev := range r.events {
		if ev.Outcome == core.TriggerEventPending && ev.CreatedAt.Before(olderThan) {
			copied := *ev
			out = append(out, &copied)
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (r *fakeRepo) eventsFor(triggerID string) []*core.TriggerEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*core.TriggerEvent
	for _, ev := range r.events {
		if ev.TriggerID != nil && *ev.TriggerID == triggerID {
			out = append(out, ev)
		}
	}
	return out
}

// fakeLauncher records what it was asked to launch and returns a scripted
// result or error.
type fakeLauncher struct {
	mu    sync.Mutex
	calls []launchCall
	// defaultWorkflow is what ResolveDefaultWorkflow names; empty is the
	// system default.
	defaultWorkflow string

	err    error
	result *launch.Result
}

type launchCall struct {
	Event launch.Event
	Spec  launch.Spec
}

func (l *fakeLauncher) Launch(ctx context.Context, ev launch.Event, spec launch.Spec) (*launch.Result, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, launchCall{Event: ev, Spec: spec})
	if spec.Guard != nil {
		reason, err := spec.Guard(ctx)
		if err != nil {
			return nil, err
		}
		if reason != "" {
			return nil, &launch.DeclinedError{Reason: reason}
		}
	}
	if l.err != nil {
		return nil, l.err
	}
	if l.result != nil {
		return l.result, nil
	}
	chatID := spec.NewChatID
	if chatID == "" {
		chatID = uuid.NewString()
	}
	return &launch.Result{
		Chat:       &db.Chat{ID: chatID},
		WorkflowID: chatID,
		EventID:    uuid.NewString(),
	}, nil
}

func (l *fakeLauncher) snapshot() []launchCall {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]launchCall(nil), l.calls...)
}

// testTrigger builds a schedule trigger with the given config overrides
// applied to a working default.
func testTrigger(t *testing.T, mutate func(*core.Trigger, *core.ScheduleConfig)) *core.Trigger {
	t.Helper()
	cfg := core.ScheduleConfig{Cron: []string{"0 9 * * *"}, Timezone: "UTC"}
	trigger := &core.Trigger{
		ID:        uuid.NewString(),
		UserID:    "user-1",
		ProjectID: "project-1",
		Name:      "nightly audit",
		Kind:      core.TriggerKindSchedule,
		Enabled:   true,
		Workflow:  "builtin://agent",
		Presets:   map[string]string{"model": "fast"},
		Params:    map[string]any{"depth": float64(2)},
		Message:   "Audit the dependency tree.",
		DaemonID:  testDaemonID,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	if mutate != nil {
		mutate(trigger, &cfg)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	trigger.Config = raw
	return trigger
}

// connections are the connections GetConnection finds, by id; a connection
// belongs to the user it names.
func (r *fakeRepo) GetConnection(_ context.Context, userID, id string) (*core.Connection, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.connections[id]; ok && c.UserID == userID {
		return c, nil
	}
	return nil, core.ErrConnectionNotFound
}

// GetIntegrationAccessSubject is the user's recorded GitHub id, or "" when
// none was refreshed at or after freshAfter.
func (r *fakeRepo) GetIntegrationAccessSubject(_ context.Context, userID, integrationID string, freshAfter time.Time) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.subjects[userID]; ok && integrationID == "github" && !s.refreshedAt.Before(freshAfter) {
		return s.id, nil
	}
	return "", nil
}

func (l *fakeLauncher) ResolveDefaultWorkflow(_ context.Context, _, reqWorkflow string) string {
	switch {
	case reqWorkflow != "":
		return reqWorkflow
	case l.defaultWorkflow != "":
		return l.defaultWorkflow
	}
	return "builtin://agent"
}
