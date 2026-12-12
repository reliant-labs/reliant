package obsbackend

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/pkg/obsquery"
)

// GenAI message content: the prompts, completions and tool arguments an app
// opted in to capturing (pkg/observe/genai content keys). It is stored apart
// from span metadata and read through its own audited RPC, which needs the
// env's obs:content:read grant: obs:read alone never returns it.
//
// Where the scope comes from. DeclareCloudScopes declares obs:content:read
// for the read, like every telemetry procedure's scope, so a stored
// credential exchanges for it before the call; the exchange yields it only
// while the person behind the credential holds the env's content grant, and
// the control plane audits it. A refusal left after that is
// GenAIContentNoPermission, never a failure of the command.

// procGetGenAIContent is control-plane's GenAIContentService.GetGenAIContent.
const procGetGenAIContent = "controlplane.v1.GenAIContentService/GetGenAIContent"

// GenAIContentState says whether a trace's content could be read, and if not
// why. The values are `forge obs trace --transcript`'s transcript.content.
type GenAIContentState string

const (
	// GenAIContentCaptured means content was read (Items may still be empty for
	// steps that captured nothing).
	GenAIContentCaptured GenAIContentState = "captured"
	// GenAIContentNotCaptured means nothing is stored for this trace (capture is
	// on but the trace was unsampled or is past retention), or the backend
	// stores no content at all (the local ClickStack).
	GenAIContentNotCaptured GenAIContentState = "not_captured"
	// GenAIContentCaptureOff means the env or org is not capturing content.
	GenAIContentCaptureOff GenAIContentState = "capture_off"
	// GenAIContentNoPermission means the credential lacks obs:content:read for
	// the env.
	GenAIContentNoPermission GenAIContentState = "no_permission"
	// GenAIContentUnavailable means the read could not be made (an older control
	// plane, a transport failure).
	GenAIContentUnavailable GenAIContentState = "unavailable"
)

// GenAIContentRequest names the trace, and optionally its spans, whose
// content to read. Reason is recorded in the read's audit record.
type GenAIContentRequest struct {
	Narrow
	TraceID string
	SpanIDs []string
	Reason  string
}

// GenAIContentItem is one captured message of a span.
type GenAIContentItem struct {
	SpanID    string
	Timestamp time.Time
	// Category is the content's family (input, output, tool, system), Kind
	// its message kind and Key the content key it was captured under.
	Category  string
	Kind      string
	Key       string
	Role      string
	Index     int
	Body      string
	Truncated bool
	SHA256    string
}

// GenAIContentResult is a content read. Truncated says the control plane
// capped the items returned; AuditID names the read's audit record.
type GenAIContentResult struct {
	State     GenAIContentState
	Items     []GenAIContentItem
	Truncated bool
	AuditID   string
}

// GenAIContentReader reads a trace's captured GenAI message content. A
// refusal or an older server is a State, never an error: content is extra to
// the metadata a command already has.
//
//forge:contract
type GenAIContentReader interface {
	GenAIContent(ctx context.Context, req GenAIContentRequest) (GenAIContentResult, error)
}

// GenAIContent implements GenAIContentReader: the local ClickStack stores no
// content.
func (l Local) GenAIContent(context.Context, GenAIContentRequest) (GenAIContentResult, error) {
	return GenAIContentResult{State: GenAIContentNotCaptured}, nil
}

// GenAIContent implements GenAIContentReader over GetGenAIContent.
func (c Cloud) GenAIContent(ctx context.Context, req GenAIContentRequest) (GenAIContentResult, error) {
	id, err := obsquery.NormalizeTraceID(req.TraceID)
	if err != nil {
		return GenAIContentResult{}, compileErr(err)
	}
	in := struct {
		Scope   wireScope `json:"scope"`
		TraceID string    `json:"traceId"`
		SpanIDs []string  `json:"spanIds,omitempty"`
		Reason  string    `json:"reason,omitempty"`
	}{c.scope(req.Narrow), id, req.SpanIDs, req.Reason}
	var out struct {
		State string `json:"state"`
		Items []struct {
			SpanID    string    `json:"spanId"`
			Timestamp time.Time `json:"timestamp"`
			Category  string    `json:"category"`
			Kind      string    `json:"kind"`
			Key       string    `json:"key"`
			Role      string    `json:"role"`
			Index     int       `json:"index"`
			Body      string    `json:"body"`
			Truncated bool      `json:"truncated"`
			SHA256    string    `json:"sha256"`
		} `json:"items"`
		Truncated bool   `json:"truncated"`
		AuditID   string `json:"auditId"`
	}
	if c.Caller == nil || c.EnvID == "" {
		// A content read names exactly one env.
		return GenAIContentResult{State: GenAIContentUnavailable}, nil
	}
	// Called directly, not through c.call: its error mapping makes a refusal
	// exit 2, and here a refusal is a state. The trace id is the narrowing;
	// the trace itself was read under the backend's instance scope.
	if err := c.Caller.Call(ctx, procGetGenAIContent, in, &out); err != nil {
		return GenAIContentResult{State: genAIContentRefusal(err)}, nil
	}
	res := GenAIContentResult{Truncated: out.Truncated, AuditID: out.AuditID}
	switch strings.TrimPrefix(out.State, "GEN_AI_CONTENT_STATE_") {
	case "CAPTURED":
		res.State = GenAIContentCaptured
	case "CAPTURE_OFF":
		return GenAIContentResult{State: GenAIContentCaptureOff, AuditID: out.AuditID}, nil
	case "NOT_CAPTURED":
		return GenAIContentResult{State: GenAIContentNotCaptured, AuditID: out.AuditID}, nil
	default:
		// A state this forge does not know: show nothing it cannot explain.
		return GenAIContentResult{State: GenAIContentUnavailable}, nil
	}
	for _, it := range out.Items {
		res.Items = append(res.Items, GenAIContentItem{SpanID: it.SpanID, Timestamp: it.Timestamp.UTC(), Category: it.Category, Kind: it.Kind,
			Key: it.Key, Role: it.Role, Index: it.Index, Body: it.Body, Truncated: it.Truncated, SHA256: it.SHA256})
	}
	return res, nil
}

// genAIContentRefusal is the state a failed content read leaves: a refusal
// for want of the scope is no_permission, anything else unavailable.
func genAIContentRefusal(err error) GenAIContentState {
	var ce *cloud.Error
	if errors.As(err, &ce) && (ce.HasCode(cloud.CodePermissionDenied) || ce.HTTPStatus == http.StatusForbidden) {
		return GenAIContentNoPermission
	}
	return GenAIContentUnavailable
}
