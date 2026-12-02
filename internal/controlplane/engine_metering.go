package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// reportNodeExecutionPath is EngineMeteringInternalService.ReportNodeExecution
// (control-plane), spoken as Connect unary over plain HTTP+JSON like the
// service's other rpcs (engine_usage.go).
// TestReportNodeExecution_SpeaksTheVendoredContract pins the path, field names
// and enum names against testdata/engine_metering_internal.proto.
const reportNodeExecutionPath = "/controlplane.v1.EngineMeteringInternalService/ReportNodeExecution"

// ErrEngineMeteringUnsupported is a control plane without
// EngineMeteringInternalService (404, or Unimplemented), or an adapter with no
// internal-service identity to call it with: nothing can be reported, and
// retrying will not change that.
var ErrEngineMeteringUnsupported = errors.New("controlplane: Engine metering is not available")

// NodeExecutionOutcome is what control-plane did with one reported node
// execution.
type NodeExecutionOutcome int

const (
	// NodeExecutionOutcomeUnspecified: control-plane named no outcome.
	NodeExecutionOutcomeUnspecified NodeExecutionOutcome = iota
	// NodeExecutionCharged: the execution was charged at the org's rate.
	NodeExecutionCharged
	// NodeExecutionAlreadyReported: this (run, node, attempt) was charged
	// before; nothing was charged again.
	NodeExecutionAlreadyReported
	// NodeExecutionDrained: the wallet held less than the rate; what it held
	// was charged and the execution recorded.
	NodeExecutionDrained
	// NodeExecutionRateNotConfigured: the org has no Engine rate, so nothing
	// was charged.
	NodeExecutionRateNotConfigured
	// NodeExecutionOutcomeUnknown: an outcome this build does not know (a
	// newer control plane).
	NodeExecutionOutcomeUnknown
)

var nodeExecutionOutcomeNames = map[string]NodeExecutionOutcome{
	"NODE_EXECUTION_OUTCOME_UNSPECIFIED":         NodeExecutionOutcomeUnspecified,
	"NODE_EXECUTION_OUTCOME_CHARGED":             NodeExecutionCharged,
	"NODE_EXECUTION_OUTCOME_ALREADY_REPORTED":    NodeExecutionAlreadyReported,
	"NODE_EXECUTION_OUTCOME_DRAINED":             NodeExecutionDrained,
	"NODE_EXECUTION_OUTCOME_RATE_NOT_CONFIGURED": NodeExecutionRateNotConfigured,
}

// String is the outcome as a log and metric label: "charged",
// "already_reported", "drained", "rate_not_configured", "unspecified" or
// "unknown".
func (o NodeExecutionOutcome) String() string {
	switch o {
	case NodeExecutionCharged:
		return "charged"
	case NodeExecutionAlreadyReported:
		return "already_reported"
	case NodeExecutionDrained:
		return "drained"
	case NodeExecutionRateNotConfigured:
		return "rate_not_configured"
	case NodeExecutionOutcomeUnspecified:
		return "unspecified"
	default:
		return "unknown"
	}
}

// UnmarshalJSON reads the enum by name or, as proto3 JSON parsers allow, by
// number.
func (o *NodeExecutionOutcome) UnmarshalJSON(b []byte) error {
	var name string
	if err := json.Unmarshal(b, &name); err == nil {
		if v, ok := nodeExecutionOutcomeNames[name]; ok {
			*o = v
		} else {
			*o = NodeExecutionOutcomeUnknown
		}
		return nil
	}
	n, err := strconv.ParseInt(string(b), 10, 64)
	if err != nil {
		return fmt.Errorf("node execution outcome %s: %w", b, err)
	}
	if n >= int64(NodeExecutionOutcomeUnspecified) && n < int64(NodeExecutionOutcomeUnknown) {
		*o = NodeExecutionOutcome(n)
	} else {
		*o = NodeExecutionOutcomeUnknown
	}
	return nil
}

// NodeExecutionReport is one execution of an Engine run's node.
// (RunID, NodeID, Attempt) is its idempotency key: reporting it again charges
// nothing more.
type NodeExecutionReport struct {
	OrgID  string
	RunID  string
	NodeID string
	// Attempt is the run's ordinal of this node's execution, from 1.
	Attempt int64
	// NodeType and WorkflowRef are informational.
	NodeType, WorkflowRef string
	// EndUserID and EngineAppID are optional.
	EndUserID, EngineAppID string
	// ExecutedAt is when the node completed; zero means now.
	ExecutedAt time.Time
}

// NodeExecutionReceipt is control-plane's answer to a report.
type NodeExecutionReceipt struct {
	Outcome         NodeExecutionOutcome
	ChargedUSDNanos int64
}

// ReportNodeExecution is Service.ReportNodeExecution.
func (c *client) ReportNodeExecution(ctx context.Context, r NodeExecutionReport) (NodeExecutionReceipt, error) {
	if r.OrgID == "" || r.RunID == "" || r.NodeID == "" || r.Attempt < 1 {
		return NodeExecutionReceipt{}, fmt.Errorf("controlplane: a node execution needs an org, a run, a node and an attempt >= 1 (got attempt %d)", r.Attempt)
	}
	// proto3 JSON: lowerCamel names, int64 as a string, a Timestamp as
	// RFC 3339; an empty optional field is omitted.
	in := map[string]any{
		"orgId":   r.OrgID,
		"runId":   r.RunID,
		"nodeId":  r.NodeID,
		"attempt": strconv.FormatInt(r.Attempt, 10),
	}
	for key, v := range map[string]string{
		"nodeType": r.NodeType, "workflowRef": r.WorkflowRef, "endUserId": r.EndUserID, "engineAppId": r.EngineAppID,
	} {
		if v != "" {
			in[key] = v
		}
	}
	if !r.ExecutedAt.IsZero() {
		in["executedAt"] = r.ExecutedAt.UTC().Format(time.RFC3339Nano)
	}
	var out struct {
		Outcome         NodeExecutionOutcome `json:"outcome"`
		ChargedUSDNanos json64               `json:"chargedUsdNanos"`
	}
	err := c.internalCall(ctx, reportNodeExecutionPath, in, &out, 1<<16)
	if errors.Is(err, ErrProjectOrgMoveUnsupported) {
		return NodeExecutionReceipt{}, ErrEngineMeteringUnsupported
	}
	if err != nil {
		return NodeExecutionReceipt{}, err
	}
	return NodeExecutionReceipt{Outcome: out.Outcome, ChargedUSDNanos: int64(out.ChargedUSDNanos)}, nil
}

// NodeExecutionReportRetryable reports whether a ReportNodeExecution error is
// worth retrying: a transport failure or a server-side fault (Connect's
// unavailable, internal, unknown, deadline_exceeded, resource_exhausted,
// aborted, or a 5xx without a Connect code). A refusal of the report itself
// (invalid_argument, permission_denied, unauthenticated, failed_precondition,
// any other 4xx) and ErrEngineMeteringUnsupported are final: sending the same
// report again gets the same answer.
func NodeExecutionReportRetryable(err error) bool {
	if err == nil || errors.Is(err, ErrEngineMeteringUnsupported) {
		return false
	}
	var refused *ProjectOrgMoveError
	if !errors.As(err, &refused) {
		return true // transport, signing or decoding: try again
	}
	switch refused.Code {
	case "unavailable", "internal", "unknown", "deadline_exceeded", "resource_exhausted", "aborted", "canceled":
		return true
	case "invalid_argument", "not_found", "already_exists", "permission_denied", "unauthenticated",
		"failed_precondition", "out_of_range", "unimplemented":
		return false
	}
	// A status with no Connect code is named by its HTTP status text.
	for status := http.StatusBadRequest; status < http.StatusInternalServerError; status++ {
		if text := http.StatusText(status); text != "" && text == refused.Code {
			return false
		}
	}
	return true
}
