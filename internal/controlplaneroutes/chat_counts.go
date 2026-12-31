package controlplaneroutes

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
)

// ChatCountsPath is control-plane's read of how many chats people created.
const ChatCountsPath = "/internal/usage/chat-counts"

const (
	// chatCountsMaxUsers bounds one read; control-plane asks in batches of it.
	chatCountsMaxUsers = 1000
	// chatCountsMaxRange is a little over control-plane's longest range.
	chatCountsMaxRange = 100 * 24 * time.Hour
)

// ChatCountStore counts people's chats. store.ChatExtStore is one.
type ChatCountStore interface {
	CountChatsByUserAndOrigin(ctx context.Context, userIDs []string, from, to time.Time) ([]store.ChatOriginCount, error)
}

type chatCountsRequest struct {
	UserIDs   []string  `json:"user_ids"`
	StartTime time.Time `json:"start_time"`
	EndTime   time.Time `json:"end_time"`
}

type chatCountsRow struct {
	UserID string `json:"user_id"`
	// Origin is core.ChatOriginLabel's name for who started the chats.
	Origin string `json:"origin"`
	Chats  int64  `json:"chats"`
}

type chatCountsResponse struct {
	Rows []chatCountsRow `json:"rows"`
}

// NewChatCountsHandler is control-plane's internal-service route onto the
// number of chats each named person created in [start_time, end_time), by who
// started them, for Reliant's own usage page. Counts only: never a chat's id,
// title or content.
//
// It accepts only the short-lived internal-service JWT (the one
// /internal/hosted-http/redeem accepts), never a user's credential.
func NewChatCountsHandler(chats ChatCountStore, keys *auth.InternalServiceKeys) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if chats == nil || !keys.ValidBearer(r.Context(), r.Header.Get("Authorization")) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var req chatCountsRequest
		if err := decoder.Decode(&req); err != nil || decoder.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		if len(req.UserIDs) == 0 || len(req.UserIDs) > chatCountsMaxUsers || req.StartTime.IsZero() ||
			!req.EndTime.After(req.StartTime) || req.EndTime.Sub(req.StartTime) > chatCountsMaxRange {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		counts, err := chats.CountChatsByUserAndOrigin(r.Context(), req.UserIDs, req.StartTime, req.EndTime)
		if err != nil {
			logging.WarnContext(r.Context(), "[chat-counts] counting chats failed", "users", len(req.UserIDs), "error", err)
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		out := chatCountsResponse{Rows: make([]chatCountsRow, 0, len(counts))}
		for _, c := range counts {
			out.Rows = append(out.Rows, chatCountsRow{UserID: c.UserID, Origin: core.ChatOriginLabel(core.ChatOrigin(c.Origin)), Chats: c.Chats})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
}
