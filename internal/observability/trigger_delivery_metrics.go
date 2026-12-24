package observability

import "github.com/prometheus/client_golang/prometheus"

// TriggerDeliveryOutcomes counts durable receipt and worker outcomes. Labels
// come from fixed code paths, never payloads, delivery IDs or trigger IDs.
var TriggerDeliveryOutcomes = newCounterVec(prometheus.CounterOpts{
	Namespace: "reliant", Subsystem: "trigger_inbox", Name: "outcomes_total",
	Help: "Inbound trigger delivery receipts and processing results by source and outcome.",
}, []string{"source", "outcome"})

// TriggerDeliveryRejections counts integration deliveries refused before
// anything was recorded, by provider and a fixed reason ("signature",
// "timestamp", "stale"). A rise in "stale" for one provider means its
// retries arrive outside the replay window; never a payload or an id.
var TriggerDeliveryRejections = newCounterVec(prometheus.CounterOpts{
	Namespace: "reliant", Subsystem: "trigger_inbox", Name: "rejections_total",
	Help: "Integration deliveries refused at verification, by provider and reason.",
}, []string{"provider", "reason"})
