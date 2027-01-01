// Copyright (c) 2025 Reliant Labs
package webhook

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
)

func deliverInternal(env *hooksEnv, triggerID, key string) *httptest.ResponseRecorder {
	body := `{"id":"m1","type":"contact.submitted"}`
	req := httptest.NewRequest(http.MethodPost, "/internal/triggers/deliver/contact", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer internal-jwt")
	req.Header.Set("Idempotency-Key", key)
	rec := httptest.NewRecorder()
	in := &Inbound{hooks: NewHooksReceiver(HooksOptions{Store: env.store, Intake: env.intake, Opener: fakeOpener{}})}
	in.DeliverTo(rec, req, triggerID, []byte(body))
	return rec
}

// An internal delivery is the trigger's own webhook's, less the token: the
// workflow sees the same payload, a repeat of the id records nothing, and the
// caller's bearer never reaches the event.
func TestDeliverToRecordsAnOrdinaryDelivery(t *testing.T) {
	env := newHooksEnv(t, core.WebhookConfig{}, "")
	require.Equal(t, http.StatusAccepted, deliverInternal(env, "trig-1", "m1").Code)
	repeat := deliverInternal(env, "trig-1", "m1")
	require.Equal(t, http.StatusAccepted, repeat.Code)
	assert.Contains(t, repeat.Body.String(), `"duplicate":true`)

	got := env.intake.all()
	require.Len(t, got, 1)
	assert.Equal(t, "trig-1:key:m1", got[0].Event.DedupeKey)
	assert.Equal(t, core.TriggerEventKindWebhook, got[0].Event.Kind)
	body, _ := got[0].Event.Payload["body"].(map[string]any)
	assert.Equal(t, "contact.submitted", body["type"])
	headers, _ := got[0].Event.Payload["headers"].(map[string]any)
	assert.NotContains(t, headers, "Authorization")
}

func TestDeliverToRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		with func(*hooksEnv)
		id   string
		want int
	}{
		{name: "disabled", with: func(e *hooksEnv) { e.trigger.Enabled = false }, id: "trig-1", want: http.StatusConflict},
		{name: "missing", with: func(*hooksEnv) {}, id: "gone", want: http.StatusNotFound},
		{name: "not a webhook", with: func(e *hooksEnv) { e.trigger.Kind = core.TriggerKindSchedule }, id: "trig-1", want: http.StatusNotFound},
		{name: "unreadable", with: func(e *hooksEnv) { e.store.readErr = errors.New("down") }, id: "trig-1", want: http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newHooksEnv(t, core.WebhookConfig{}, "")
			tc.with(env)
			assert.Equal(t, tc.want, deliverInternal(env, tc.id, "m1").Code)
			assert.Empty(t, env.intake.all())
		})
	}
}
