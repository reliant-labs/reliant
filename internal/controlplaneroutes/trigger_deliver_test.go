package controlplaneroutes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeDeliverer struct{ triggerID, body string }

func (d *fakeDeliverer) DeliverTo(w http.ResponseWriter, _ *http.Request, triggerID string, body []byte) {
	d.triggerID, d.body = triggerID, string(body)
	w.WriteHeader(http.StatusAccepted)
}

// The route reaches a trigger only through the deployment's allowlist, and
// only with the internal-service JWT: a trigger id in place of a source is
// refused like any unknown one.
func TestTriggerDeliver(t *testing.T) {
	t.Parallel()
	const secret = "internal-secret"
	sources := map[string]string{"contact": "trigger-1"}
	tests := []struct {
		name, method, source, auth, secret, key, body string
		want                                          int
		wantTrigger                                   string
	}{
		{name: "delivered", body: `{"id":"m1"}`, want: http.StatusAccepted, wantTrigger: "trigger-1"},
		{name: "a source not listed", source: "feedback", want: http.StatusNotFound},
		{name: "a trigger id is not a source", source: "trigger-1", want: http.StatusNotFound},
		{name: "get refused", method: http.MethodGet, want: http.StatusMethodNotAllowed},
		{name: "no token", auth: "-", want: http.StatusUnauthorized},
		{name: "a user's token", auth: "Bearer not-a-jwt", want: http.StatusUnauthorized},
		{name: "wrong secret", auth: "Bearer " + sign(t, "other"), want: http.StatusUnauthorized},
		{name: "unset secret", secret: "-", want: http.StatusUnauthorized},
		{name: "no idempotency key", key: "-", want: http.StatusBadRequest},
		{name: "a body too large", body: strings.Repeat("x", triggerDeliverBodyMax+1), want: http.StatusRequestEntityTooLarge},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			deliverer := &fakeDeliverer{}
			or := func(v, def string) string {
				switch v {
				case "":
					return def
				case "-":
					return ""
				}
				return v
			}
			mux := http.NewServeMux()
			mux.Handle(TriggerDeliverPath, NewTriggerDeliverHandler(deliverer, sources, oneKey(t, or(tc.secret, secret))))
			req := httptest.NewRequest(or(tc.method, http.MethodPost), "/internal/triggers/deliver/"+or(tc.source, "contact"), strings.NewReader(tc.body))
			if auth := or(tc.auth, "Bearer "+sign(t, secret)); auth != "" {
				req.Header.Set("Authorization", auth)
			}
			req.Header.Set("Idempotency-Key", or(tc.key, "m1"))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			assert.Equal(t, tc.want, rec.Code, rec.Body.String())
			assert.Equal(t, tc.wantTrigger, deliverer.triggerID)
			if tc.wantTrigger != "" {
				assert.Equal(t, tc.body, deliverer.body)
			}
		})
	}
}

func TestParseTriggerSources(t *testing.T) {
	t.Parallel()
	got, err := ParseTriggerSources([]string{"contact=t1", "feedback=t2"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"contact": "t1", "feedback": "t2"}, got)
	for _, bad := range [][]string{{"contact"}, {"contact="}, {"=t1"}, {"contact=t1", "contact=t2"}} {
		_, err := ParseTriggerSources(bad)
		assert.Error(t, err, bad)
	}
}
