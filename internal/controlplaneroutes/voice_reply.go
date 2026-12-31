package controlplaneroutes

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
)

// VoiceReplyPath is where control-plane's voice server has a live call's
// reply made on the caller's own provider accounts (control-plane
// internal/voicesession).
const VoiceReplyPath = "/internal/voice/reply"

// voiceReplyBodyMax bounds a request: a call's settings alone may be 1 MiB.
const voiceReplyBodyMax = 4 << 20

// VoiceReplier makes one reply, streaming it to emit.
// handlers.VoiceReplier is one.
type VoiceReplier interface {
	Reply(ctx context.Context, req handlers.VoiceReplyRequest, emit func(handlers.VoiceReplyEvent))
}

// NewVoiceReplyHandler is control-plane's internal-service route for the
// replies of a live voice call. It answers newline-delimited
// handlers.VoiceReplyEvent as the model streams, ending with a credits, done
// or error event; a stream that ends without one was cut. Hanging up cancels
// the reply.
//
// It accepts only the short-lived internal-service JWT, never a user's
// credential: control-plane authenticated the person and names them. The org is
// checked here, so a call draws on an org's accounts only for its member.
func NewVoiceReplyHandler(replies VoiceReplier, members OrgMembership, keys *auth.InternalServiceKeys) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if replies == nil || members == nil || !keys.ValidBearer(r.Context(), r.Header.Get("Authorization")) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		// Unknown fields are allowed: a newer control-plane may send one.
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, voiceReplyBodyMax))
		var req handlers.VoiceReplyRequest
		if err := decoder.Decode(&req); err != nil || decoder.Decode(new(any)) != io.EOF || req.Validate() != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		member, ok, err := members.IsMember(r.Context(), req.UserID, req.OrgID)
		if err != nil {
			logging.WarnContext(r.Context(), "[voice-reply] membership check failed", "org_id", req.OrgID, "error", err)
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		if !ok || !member {
			http.Error(w, "not a member", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("X-Accel-Buffering", "no")
		flush := http.NewResponseController(w)
		encoder := json.NewEncoder(w)
		replies.Reply(r.Context(), req, func(ev handlers.VoiceReplyEvent) {
			// A failed write is the caller gone; its context ends the reply.
			if encoder.Encode(ev) == nil {
				_ = flush.Flush()
			}
		})
	})
}
