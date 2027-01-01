// Copyright (c) 2025 Reliant Labs
package core

import (
	"fmt"
	"strings"
	"time"
)

// The two ways a declaration turns an arrived event away AFTER its filters
// passed it: its dedupe_key names an event that already ran, or its
// rate_limit is spent. Each is recorded as a SKIPPED firing whose detail
// starts with one of these prefixes, so the history explains the skip and a
// reader (or a filter over the history) can tell the two apart from a filter
// miss.
const (
	TriggerSkipDeduplicated = "deduplicated"
	TriggerSkipRateLimited  = "rate_limited"
)

// TriggerEventAdmission is what recording an inbound event checks in the same
// transaction as the insert, so every replica of the server agrees on it. The
// zero value admits everything: the plain insert-if-absent.
type TriggerEventAdmission struct {
	// DeliveryKey is the receiver's own key for the delivery, set when the
	// event's DedupeKey is a declared dedupe_key (a different key). The
	// declared key is held only by the event that ran: a delivery whose
	// declared key is already recorded, a delivery the rate limit turns
	// away, and a delivery its filters already settled are recorded under
	// DeliveryKey instead, so each is its own row and a redelivery of it is
	// still a duplicate.
	DeliveryKey string
	// MaxRuns, when above 0, is the trigger's rate_limit: at most MaxRuns of
	// its firings that launched or are about to (pending, launched) created
	// in the Window before this one's CreatedAt.
	MaxRuns int
	Window  time.Duration
	// Source, when set, is where the trigger listened when the event was
	// accepted: a project move that committed since skips the event
	// (TriggerEventOrgMovedDetail).
	Source *TriggerEventSource
}

// TriggerEventSource is the binding of a trigger as its event's accept read it.
type TriggerEventSource struct {
	OrgID, ConnectionID *string
	// InstallationBacked stays true even if the installation is cleared before
	// admission: the event still came through the source org's installation.
	InstallationBacked bool
}

// Active reports whether the admission checks anything beyond the plain
// insert-if-absent.
func (a TriggerEventAdmission) Active() bool {
	return a.DeliveryKey != "" || a.MaxRuns > 0 || a.Source != nil
}

// DeduplicatedDetail is the detail of a firing whose declared dedupe_key was
// already recorded by event firstID.
func DeduplicatedDetail(firstID string) string {
	return fmt.Sprintf("%s: the dedupe_key names event %s, already recorded in this window", TriggerSkipDeduplicated, firstID)
}

// RateLimitedDetail is the detail of a firing the trigger's rate_limit turned
// away: limit firings already launched (or about to) in the last window.
func RateLimitedDetail(limit int, window time.Duration) string {
	w := shortDuration(window)
	return fmt.Sprintf("%s: this activation already started %d runs in the last %s (rate_limit: %d per %s)",
		TriggerSkipRateLimited, limit, w, limit, w)
}

// shortDuration writes d as an author writes it: 1h, 90m, 1h30m, not 1h0m0s.
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}
