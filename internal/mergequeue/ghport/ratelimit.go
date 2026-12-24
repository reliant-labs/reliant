// Copyright (c) 2025 Reliant Labs
package ghport

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// RateLimitFromResponse reads GitHub's primary and secondary rate-limit
// answers: a 403 or 429 with X-RateLimit-Remaining: 0 (reset at
// X-RateLimit-Reset), with a Retry-After, or whose message names a secondary
// rate limit. It is nil for any other answer. message is GitHub's `message`
// field; now dates a Retry-After.
//
// Every adapter onto GitHub's REST API (the merge queue's ghrest, the waits'
// reader) reads rate limits through this one function.
func RateLimitFromResponse(status int, h http.Header, message string, now time.Time) *RateLimitError {
	if status != http.StatusForbidden && status != http.StatusTooManyRequests {
		return nil
	}
	if secs, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After"))); err == nil && secs >= 0 {
		return &RateLimitError{Reset: now.Add(time.Duration(secs) * time.Second), Secondary: true}
	}
	if strings.TrimSpace(h.Get("X-RateLimit-Remaining")) == "0" {
		out := &RateLimitError{}
		if epoch, err := strconv.ParseInt(strings.TrimSpace(h.Get("X-RateLimit-Reset")), 10, 64); err == nil && epoch > 0 {
			out.Reset = time.Unix(epoch, 0)
		}
		return out
	}
	if strings.Contains(strings.ToLower(message), "secondary rate limit") || status == http.StatusTooManyRequests {
		return &RateLimitError{Secondary: true}
	}
	return nil
}
