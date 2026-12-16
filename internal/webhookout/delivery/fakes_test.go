// Copyright (c) 2025 Reliant Labs
package delivery

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/vault"
	"github.com/reliant-labs/reliant/internal/webhookout/signing"
)

// memStore is every store the package reads, in memory, with the semantics
// of the SQL in internal/store (the store tests pin those).
type memStore struct {
	mu         sync.Mutex
	endpoints  map[string]*core.WebhookEndpoint
	secrets    map[string][]core.WebhookEndpointSecret
	deliveries map[string]*core.WebhookDelivery
	attempts   map[string][]core.WebhookDeliveryAttempt
	events     map[string]*core.RunLogEvent
	outbox     []core.WebhookOutboxRow
	// failDeletes makes DeleteWebhookOutboxRow fail this many times.
	failDeletes int
}

func newMemStore() *memStore {
	return &memStore{
		endpoints: map[string]*core.WebhookEndpoint{}, secrets: map[string][]core.WebhookEndpointSecret{},
		deliveries: map[string]*core.WebhookDelivery{}, attempts: map[string][]core.WebhookDeliveryAttempt{},
		events: map[string]*core.RunLogEvent{},
	}
}

func eventKey(run string, seq int64) string { return fmt.Sprintf("%s#%d", run, seq) }

// addEndpoint registers an enabled endpoint with one secret, sealed by
// fakeVault (which seals nothing), and returns the secret.
func (m *memStore) addEndpoint(id, org, url string, types ...core.RunLogEventType) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	secret, _ := signing.NewSecret()
	m.endpoints[id] = &core.WebhookEndpoint{ID: id, OrgID: org, URL: url, EventTypes: types, Enabled: true}
	m.secrets[id] = []core.WebhookEndpointSecret{{ID: id + "-s1", EndpointID: id, OrgID: org, SecretSealed: []byte(secret)}}
	return secret
}

func (m *memStore) addEvent(run string, seq int64, typ core.RunLogEventType) *core.RunLogEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	ev := &core.RunLogEvent{
		RunID: run, Seq: seq, WorkflowID: run, Type: typ, Version: 1,
		Payload:    json.RawMessage(`{"status":"completed","workflow_name":"triage"}`),
		OccurredAt: time.Date(2026, 11, 30, 12, 0, 0, 123456789, time.UTC),
	}
	m.events[eventKey(run, seq)] = ev
	return ev
}

func (m *memStore) LoadWebhookEndpoint(_ context.Context, id string) (*core.WebhookEndpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ep, ok := m.endpoints[id]
	if !ok {
		return nil, core.ErrWebhookEndpointNotFound
	}
	cp := *ep
	return &cp, nil
}

func (m *memStore) ListWebhookEndpointsForOrg(_ context.Context, org string, enabledOnly bool) ([]*core.WebhookEndpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*core.WebhookEndpoint
	for _, ep := range m.endpoints {
		if ep.OrgID == org && (!enabledOnly || ep.Enabled) {
			cp := *ep
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (m *memStore) MarkWebhookEndpointAttempt(_ context.Context, id string, ok bool, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ep := m.endpoints[id]; ep != nil {
		switch {
		case ok:
			ep.FailingSince = nil
		case ep.FailingSince == nil:
			ep.FailingSince = &at
		}
	}
	return nil
}

func (m *memStore) DisableFailingWebhookEndpoint(_ context.Context, id string, since, at time.Time) (*core.WebhookEndpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ep := m.endpoints[id]
	if ep == nil || !ep.Enabled || ep.FailingSince == nil || ep.FailingSince.After(since) {
		return nil, nil
	}
	ep.Enabled, ep.DisabledReason, ep.DisabledAt = false, core.WebhookDisabledFailing, &at
	cp := *ep
	return &cp, nil
}

func (m *memStore) ListActiveWebhookEndpointSecrets(_ context.Context, id string, now time.Time) ([]core.WebhookEndpointSecret, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []core.WebhookEndpointSecret
	for i := len(m.secrets[id]) - 1; i >= 0; i-- {
		s := m.secrets[id][i]
		if s.ExpiresAt == nil || s.ExpiresAt.After(now) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (m *memStore) EnsureWebhookDelivery(_ context.Context, d *core.WebhookDelivery) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.deliveries[d.ID]; ok {
		return false, nil
	}
	cp := *d
	cp.Status = core.WebhookDeliveryPending
	m.deliveries[d.ID] = &cp
	return true, nil
}

func (m *memStore) LoadWebhookDelivery(_ context.Context, id string) (*core.WebhookDelivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.deliveries[id]
	if !ok {
		return nil, core.ErrWebhookDeliveryNotFound
	}
	cp := *d
	return &cp, nil
}

func (m *memStore) RecordWebhookDeliveryAttempt(_ context.Context, a core.WebhookDeliveryAttempt) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.deliveries[a.DeliveryID]
<<<<<<< HEAD
	if !ok {
=======
	if !ok || d.DispatchGeneration != a.DispatchGeneration || d.Status != core.WebhookDeliveryPending {
>>>>>>> refs/remotes/origin/main
		return 0, core.ErrWebhookDeliveryNotFound
	}
	d.Attempts++
	a.Attempt = d.Attempts
	d.LastStatusCode, d.LastError = a.StatusCode, a.Error
	if a.Succeeded {
		d.Status = core.WebhookDeliverySucceeded
	}
	m.attempts[a.DeliveryID] = append(m.attempts[a.DeliveryID], a)
	return a.Attempt, nil
}

func (m *memStore) FailWebhookDelivery(_ context.Context, id, reason string, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d := m.deliveries[id]; d != nil && d.Status == core.WebhookDeliveryPending {
		d.Status = core.WebhookDeliveryFailed
		if reason != "" {
			d.LastError = reason
		}
	}
	return nil
}

<<<<<<< HEAD
=======
func (m *memStore) ListWebhookDispatches(_ context.Context, limit int) ([]*core.WebhookDelivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*core.WebhookDelivery
	for _, d := range m.deliveries {
		if d.DispatchPending && len(out) < limit {
			cp := *d
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (m *memStore) AckWebhookDispatch(_ context.Context, id string, generation int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d := m.deliveries[id]; d != nil && d.DispatchGeneration == generation {
		d.DispatchPending = false
	}
	return nil
}

func (m *memStore) FailWebhookDeliveryGeneration(_ context.Context, id string, generation int64, reason string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d := m.deliveries[id]; d != nil && d.DispatchGeneration == generation && d.Status == core.WebhookDeliveryPending {
		d.Status, d.CompletedAt = core.WebhookDeliveryFailed, &at
		if reason != "" {
			d.LastError = reason
		}
	}
	return nil
}

>>>>>>> refs/remotes/origin/main
func (m *memStore) LoadRunLogEvent(_ context.Context, run string, seq int64) (*core.RunLogEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ev, ok := m.events[eventKey(run, seq)]
	if !ok {
		return nil, core.ErrRunLogEventNotFound
	}
	return ev, nil
}

func (m *memStore) ClaimWebhookOutbox(context.Context, time.Time, time.Time, int) ([]core.WebhookOutboxRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]core.WebhookOutboxRow(nil), m.outbox...), nil
}

func (m *memStore) DeleteWebhookOutboxRow(_ context.Context, run string, seq int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failDeletes > 0 {
		m.failDeletes--
		return context.DeadlineExceeded
	}
	for i, r := range m.outbox {
		if r.RunID == run && r.Seq == seq {
			m.outbox = append(m.outbox[:i], m.outbox[i+1:]...)
			break
		}
	}
	return nil
}

// fakeVault "seals" nothing: the stored bytes are the plaintext. It checks
// that the secret is opened under its endpoint's org.
type fakeVault struct{ store *memStore }

func (v fakeVault) Open(_ context.Context, tenant vault.Tenant, ciphertext, aad []byte) ([]byte, error) {
	if tenant.Kind != vault.TenantOrg {
		return nil, context.Canceled
	}
	return append([]byte(nil), ciphertext...), nil
}

// fakeStarter records workflow starts with Temporal's id-reuse semantics: an
// id that ever ran is refused under REJECT_DUPLICATE, and one still running
// under any policy.
type fakeStarter struct {
	mu      sync.Mutex
	started []string
	ran     map[string]bool
	running map[string]bool
}

func (f *fakeStarter) ExecuteWorkflow(_ context.Context, o client.StartWorkflowOptions, _ any, _ ...any) (client.WorkflowRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ran == nil {
		f.ran, f.running = map[string]bool{}, map[string]bool{}
	}
	if f.running[o.ID] || (f.ran[o.ID] && o.WorkflowIDReusePolicy != enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE) {
		return nil, serviceerror.NewWorkflowExecutionAlreadyStarted("already started", "", "")
	}
	f.ran[o.ID], f.running[o.ID] = true, true
	f.started = append(f.started, o.ID)
	return nil, nil
}

func (f *fakeStarter) finish(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running[id] = false
}

func activityOpts(name string) activity.RegisterOptions { return activity.RegisterOptions{Name: name} }
