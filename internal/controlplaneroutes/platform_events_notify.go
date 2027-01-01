package controlplaneroutes

import (
	"encoding/json"
	"net/http"
	"strings"
	"unicode"

	"github.com/reliant-labs/reliant/internal/auth"
)

// PlatformEventsNotifyPath is control-plane's doorbell: after an org's
// platform event commits (controlplane.v1.PlatformEventsService's log), it
// posts the org here, and Reliant polls that org's reliant_cloud
// platform-event triggers now rather than at their next interval.
const PlatformEventsNotifyPath = "/internal/triggers/platform-events/notify"

// platformEventsNotifyBodyMax bounds the request: an org id and a cursor.
const platformEventsNotifyBodyMax = 4 << 10

// platformEventsOrgMax bounds the org id.
const platformEventsOrgMax = 256

// PlatformEventsDoorbell asks for an early poll of an org's platform-event
// triggers, returning at once. *reliantcloud.Doorbell is one.
type PlatformEventsDoorbell interface {
	Ring(orgID string)
}

// platformEventsNotifyRequest is the doorbell's body. Fields Reliant does not
// know are accepted and ignored, so control-plane can add to it.
type platformEventsNotifyRequest struct {
	// OrgID is the org an event was recorded in.
	OrgID string `json:"org_id"`
	// Cursor is the event's position. A hint for logs only: the poll reads
	// from each trigger's own cursor, never from here.
	Cursor string `json:"cursor"`
}

// NewPlatformEventsNotifyHandler is the doorbell route. Authenticated as
// NewLinkAppToProjectHandler is: only the short-lived internal-service JWT,
// never a user's credential. It trusts nothing but the org: what is new is
// read from the log by each trigger's poll, with that trigger's credential,
// so a ring can make a poll sooner and can never deliver or skip an event.
// 202 once the ring is taken; the polls are asked for in the background.
func NewPlatformEventsNotifyHandler(bell PlatformEventsDoorbell, keys *auth.InternalServiceKeys) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if bell == nil || !keys.ValidBearer(r.Context(), r.Header.Get("Authorization")) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, platformEventsNotifyBodyMax)
		var req platformEventsNotifyRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !validPlatformEventsOrg(req.OrgID) {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		bell.Ring(req.OrgID)
		w.WriteHeader(http.StatusAccepted)
	})
}

// validPlatformEventsOrg holds the org id to an id: present, bounded,
// printable, no spaces.
func validPlatformEventsOrg(org string) bool {
	if org == "" || len(org) > platformEventsOrgMax || !validEnsureProjectField(org, platformEventsOrgMax) {
		return false
	}
	return !strings.ContainsFunc(org, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) })
}
