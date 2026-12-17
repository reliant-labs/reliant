package observability

import "github.com/prometheus/client_golang/prometheus"

// Waits (wait_for, internal/waits). Labels are fixed vocabularies: a
// condition kind ("github.pr", "time.at"), an outcome, a source, a read kind
// and a status class; never a wait, chat, repository or owner id.
var (
	// WaitsOpen is the open waits per condition kind, as the scanner last
	// counted them (every worker counts the same rows: read it with max).
	WaitsOpen = newGaugeVec(prometheus.GaugeOpts{
		Namespace: "reliant", Subsystem: "waits", Name: "open",
		Help: "Open waits by condition kind (a wait on two kinds counts under each).",
	}, []string{"kind"})
	// WaitsRegistered counts wait_for registrations per condition kind:
	// stored, met at once, or refused.
	WaitsRegistered = newCounterVec(prometheus.CounterOpts{
		Namespace: "reliant", Subsystem: "waits", Name: "registered_total",
		Help: "wait_for registrations by condition kind and result (stored, met, existing, refused).",
	}, []string{"kind", "result"})
	// WaitsResolved counts waits decided, by outcome and what decided them:
	// an event's nudge, a scheduled poll, the clock (time.at or the
	// deadline), or registration (already true).
	WaitsResolved = newCounterVec(prometheus.CounterOpts{
		Namespace: "reliant", Subsystem: "waits", Name: "resolved_total",
		Help: "Waits resolved by outcome (met, timed_out, failed) and source (event, poll, time, registration).",
	}, []string{"outcome", "source"})
	// WaitDetectLatency is from a condition becoming true (the merge, the
	// close, the review, the time) to the wait's resolution.
	WaitDetectLatency = newHistogramVec(prometheus.HistogramOpts{
		Namespace: "reliant", Name: "wait_detect_latency_seconds",
		Help:    "Seconds from a wait's condition becoming true to its resolution.",
		Buckets: []float64{1, 5, 15, 30, 60, 120, 300, 900, 1800, 3600},
	}, []string{"source"})
	// WaitDeliverLatency is from a wait's resolution to its result in the
	// chat.
	WaitDeliverLatency = newHistogramVec(prometheus.HistogramOpts{
		Namespace: "reliant", Name: "wait_deliver_latency_seconds",
		Help:    "Seconds from a wait's resolution to its result message in the chat.",
		Buckets: []float64{0.5, 1, 5, 15, 30, 60, 300, 900, 3600},
	}, []string{"outcome"})
	// WaitPolls counts the GitHub reads waits make, by read kind and status
	// class (200, 304, 4xx, 5xx, ratelimited, error).
	WaitPolls = newCounterVec(prometheus.CounterOpts{
		Namespace: "reliant", Name: "wait_polls_total",
		Help: "GitHub reads made for waits, by read kind and status class.",
	}, []string{"kind", "status"})
	// WaitDeliveryRetries counts failed deliveries of a resolved wait's
	// result, each retried later.
	WaitDeliveryRetries = newCounterVec(prometheus.CounterOpts{
		Namespace: "reliant", Name: "wait_delivery_retries_total",
		Help: "Failed deliveries of a resolved wait's result into its chat, each retried with backoff.",
	}, []string{})
	// WaitNudges counts the waits webhook events made due early, and the
	// nudges that failed (the scanner's backstop poll covers those).
	WaitNudges = newCounterVec(prometheus.CounterOpts{
		Namespace: "reliant", Subsystem: "waits", Name: "nudges_total",
		Help: "Webhook events' nudges of open waits by outcome (nudged, none, failed).",
	}, []string{"outcome"})
	// WaitRateLimited counts the times GitHub rate-limited a wait owner's
	// reads, pushing back every open wait of theirs.
	WaitRateLimited = newCounterVec(prometheus.CounterOpts{
		Namespace: "reliant", Subsystem: "waits", Name: "rate_limited_total",
		Help: "GitHub rate limits that pushed back a wait owner's open waits.",
	}, []string{})
)
