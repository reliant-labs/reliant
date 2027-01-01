package controlplaneroutes

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/reliant-labs/reliant/internal/auth"
)

// TriggerDeliverPath is where control-plane delivers one of its own event
// sources (a contact form message, say) to the webhook trigger this deployment
// binds that source to.
const TriggerDeliverPath = "/internal/triggers/deliver/{source}"

// triggerDeliverBodyMax bounds one event.
const triggerDeliverBodyMax = 64 << 10

// TriggerDeliverer records a delivery for a webhook trigger whose caller is
// already authorized, and answers w. *webhook.Inbound is one.
type TriggerDeliverer interface {
	DeliverTo(w http.ResponseWriter, r *http.Request, triggerID string, body []byte)
}

// ParseTriggerSources reads source=trigger_id pairs
// (ApiServerConfig.control_plane_trigger_sources) into source to trigger id. A
// source named twice is an error: which trigger it meant is not guessed.
func ParseTriggerSources(pairs []string) (map[string]string, error) {
	sources := make(map[string]string, len(pairs))
	for _, pair := range pairs {
		source, triggerID, ok := strings.Cut(pair, "=")
		if !ok || source == "" || triggerID == "" {
			return nil, fmt.Errorf("RELIANT_CONTROL_PLANE_TRIGGER_SOURCES: %q is not source=trigger_id", pair)
		}
		if _, dup := sources[source]; dup {
			return nil, fmt.Errorf("RELIANT_CONTROL_PLANE_TRIGGER_SOURCES names the source %q twice", source)
		}
		sources[source] = triggerID
	}
	return sources, nil
}

// NewTriggerDeliverHandler is the delivery route. Authenticated as
// NewLinkAppToProjectHandler is: only the short-lived internal-service JWT,
// never a user's credential.
//
// That JWT is shared by many callers and does not say which one is calling, so
// the request names a SOURCE and never a trigger: sources, from the
// deployment's config, is the only way to a trigger id, and any other source
// is a 404. Nothing a workflow's author writes can bind a source, so nobody
// can subscribe their own workflow to another's events.
//
// Past that, a delivery is the trigger's own webhook's: the same payload, the
// same enabled check (409), filter and history. The Idempotency-Key is
// required, since the sender retries: it is the event's id, and a repeat
// records nothing new.
func NewTriggerDeliverHandler(deliverer TriggerDeliverer, sources map[string]string, keys *auth.InternalServiceKeys) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if deliverer == nil || !keys.ValidBearer(r.Context(), r.Header.Get("Authorization")) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		triggerID, ok := sources[r.PathValue("source")]
		if !ok {
			http.Error(w, "unknown source", http.StatusNotFound)
			return
		}
		if strings.TrimSpace(r.Header.Get("Idempotency-Key")) == "" {
			http.Error(w, "an Idempotency-Key is required", http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, triggerDeliverBodyMax))
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "could not read body", http.StatusBadRequest)
			return
		}
		deliverer.DeliverTo(w, r, triggerID, body)
	})
}
