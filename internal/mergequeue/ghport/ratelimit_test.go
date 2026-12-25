// Copyright (c) 2025 Reliant Labs
package ghport

import (
	"net/http"
	"testing"
	"time"
)

func TestRateLimitFromResponse(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	reset := now.Add(time.Hour)
	tests := []struct {
		name    string
		status  int
		headers map[string]string
		message string
		want    *RateLimitError
	}{
		{"primary", http.StatusForbidden, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "1797429600"}, "API rate limit exceeded", &RateLimitError{Reset: time.Unix(1797429600, 0)}},
		{"retry after", http.StatusTooManyRequests, map[string]string{"Retry-After": "3600"}, "", &RateLimitError{Reset: reset, Secondary: true}},
		{"secondary by message", http.StatusForbidden, nil, "You have exceeded a secondary rate limit", &RateLimitError{Secondary: true}},
		{"bare 429", http.StatusTooManyRequests, nil, "", &RateLimitError{Secondary: true}},
		{"permission 403", http.StatusForbidden, map[string]string{"X-RateLimit-Remaining": "4999"}, "Resource not accessible by integration", nil},
		{"not found", http.StatusNotFound, map[string]string{"X-RateLimit-Remaining": "0"}, "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := http.Header{}
			for k, v := range tt.headers {
				h.Set(k, v)
			}
			got := RateLimitFromResponse(tt.status, h, tt.message, now)
			switch {
			case tt.want == nil && got != nil:
				t.Fatalf("got %v, want no rate limit", got)
			case tt.want != nil && (got == nil || got.Secondary != tt.want.Secondary || !got.Reset.Equal(tt.want.Reset)):
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}
