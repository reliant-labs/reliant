package handlers

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.temporal.io/sdk/activity"
	"google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/writeledger"
	"github.com/reliant-labs/reliant/internal/telemetry"
	"github.com/reliant-labs/reliant/pkg/hostedhttp"
)

// HostedDisabledError is an executor's refusal that is safe to publish: hosted
// HTTP is switched off on this worker for a stated configuration reason. It is
// the one executor error executeHosted passes through to the run's history;
// every other cause (remote, storage) stays generic.
type HostedDisabledError struct{ Reason string }

func (e *HostedDisabledError) Error() string { return "hosted HTTP disabled: " + e.Reason }

// publicRefusal is an executor refusal whose text was written for the
// workflow's author, such as hosteduse.SecretRefusedError (the workflow's
// secret is missing or no longer granted).
type publicRefusal interface {
	PublicRefusal() string
}

// executeHosted is deliberately not a CredentialSource: tools cannot discover
// or use hosted grants through the shared saved-connection path.
//
// It returns an error only for a write an earlier attempt or start of the step
// may have made, which is not made again (action_write_cut_off.go).
func (a *ActionActivity) executeHosted(ctx context.Context, action *catalog.Action, uses, grant string, params map[string]any, rtx RuntimeContext) (*reliantv1.ActionOutput, error) {
	out := &reliantv1.ActionOutput{Uses: uses}
	fail := func(code, message string) (*reliantv1.ActionOutput, error) {
		return failedAction(uses, code, message), nil
	}
	if strings.TrimSpace(grant) == "" {
		return fail("invalid_argument", "hosted HTTP use grant must not be empty")
	}
	if uses != "http/request@1" {
		return fail("invalid_argument", "hosted use grants are only accepted by fixed http/request@1 actions")
	}
	// Headers are supplied by the controller, never from a template. Do not
	// silently ignore conflicting auth or transport options.
	for name := range params {
		switch name {
		case "url", "method", "body":
		default:
			return fail("invalid_argument", "hosted HTTP actions accept only url, method and body; connection and headers are not permitted")
		}
	}
	if a.hosted == nil {
		return fail("failed_precondition", "hosted HTTP execution is not configured")
	}
	if rtx.WorkflowID == "" || rtx.StepID == "" {
		return fail("failed_precondition", "hosted HTTP execution requires a fixed workflow action")
	}
	rawURL, ok := params["url"].(string)
	if !ok || strings.TrimSpace(rawURL) == "" {
		return fail("invalid_argument", "hosted HTTP action requires a URL")
	}
	method := "GET"
	if raw, exists := params["method"]; exists {
		var valid bool
		method, valid = raw.(string)
		if !valid {
			return fail("invalid_argument", "hosted HTTP action method must be a string")
		}
	}
	call := &hostedCall{executor: a.hosted, runID: rtx.WorkflowID, nodeID: rtx.StepID, grant: grant,
		request: hostedhttp.Request{URL: rawURL, Method: method, Body: params["body"]}}
	var runner writeledger.Runner = call
	if a.ledger != nil {
		runner = a.ledger.Wrap(call)
	}
	// The ticket refuses a second attempt of one activity. Only the ledger
	// knows a step that was started again, which is a new activity.
	refused, err := runner.RunAuthenticated(ctx, action.Manifest, action.Spec, params, nil, a.callSite(ctx, rtx))
	if cutOut, failure, cut := writeCutOff(ctx, uses, rtx.Unattended, err); cut {
		activity.GetLogger(ctx).Warn("[Action] Not sending a hosted write an earlier attempt may have sent", "stepID", rtx.StepID, "reason", err)
		return cutOut, failure
	}
	switch {
	case err != nil:
		return fail("failed_precondition", err.Error())
	case call.result == nil:
		// The ledger could not record the write, so it was not made.
		out.Content, out.IsError, out.Retryable = refused.Content, refused.IsError, refused.Retryable
		return out, nil
	}
	result := call.result
	out.Content = result.Content
	out.StatusCode = int32(result.StatusCode)
	out.IsError = result.IsError
	out.Retryable = result.Retryable
	if result.Data != nil {
		data, err := structpb.NewStruct(result.Data)
		if err != nil {
			return fail("internal", "hosted HTTP returned an invalid result")
		}
		out.Data = data
	}
	return out, nil
}

// hostedCall is one hosted call as the write ledger's Runner: the ledger
// records it and decides whether it may go out, as for any other action.
type hostedCall struct {
	executor             HostedActionExecutor
	runID, nodeID, grant string
	request              hostedhttp.Request
	// result is the controller's answer, nil when there is none.
	result *hostedhttp.Result
}

// RunAuthenticated makes the call. Its error is what the run's history shows.
//
// Remote/storage errors may carry internal details. The executor's own
// metadata-only audit records the precise rejection; history and the ledger get
// no cause, except a HostedDisabledError, which names a configuration reason
// only, and a publicRefusal, whose text the executor wrote for the user. Both
// say that nothing was sent, which a CredentialError tells the ledger.
func (c *hostedCall) RunAuthenticated(ctx context.Context, _ *reliantv1.IntegrationManifest, _ *reliantv1.ActionSpec, _ map[string]any, _ httpaction.CredentialSource, _ httpaction.CallSite) (*httpaction.Result, error) {
	result, err := c.executor.ExecuteAction(ctx, c.runID, c.nodeID, c.grant, c.request)
	var disabled *HostedDisabledError
	if errors.As(err, &disabled) {
		return nil, &httpaction.CredentialError{Code: "failed_precondition", Message: disabled.Error()}
	}
	var refusal publicRefusal
	if errors.As(err, &refusal) {
		return nil, &httpaction.CredentialError{Code: "failed_precondition", Message: refusal.PublicRefusal()}
	}
	if err != nil || result == nil {
		return nil, errors.New("hosted HTTP execution was refused or could not be completed")
	}
	c.result = result
	return &httpaction.Result{Content: result.Content, IsError: result.IsError, Retryable: result.Retryable, StatusCode: result.StatusCode, Data: result.Data}, nil
}

// endHostedCall ends a hosted call's integration.call span from its output. A
// failure the provider answered is an error. One with only a code was never
// answered: failed_precondition (a missing or refused grant, hosted HTTP
// switched off) is a refusal, anything else (invalid params, a result that
// would not convert) a failure. Only the status, the retry verdict and the
// URL's host reach the span, never the content. The controller returns no
// response headers, so a hosted call carries no rate limit.
func endHostedCall(call *telemetry.IntegrationCall, out *reliantv1.ActionOutput, params map[string]any) {
	outcome, code := telemetry.IntegrationAnswerOutcome(out.GetIsError(), int(out.GetStatusCode()))
	if out.GetIsError() && out.GetStatusCode() == 0 && out.GetErrorCode() != "" {
		outcome, code = telemetry.IntegrationOutcomeFailed, out.GetErrorCode()
		if code == "failed_precondition" {
			outcome = telemetry.IntegrationOutcomeRefused
		}
	}
	var attrs []attribute.KeyValue
	if out.GetStatusCode() != 0 {
		attrs = append(attrs, attribute.Int(telemetry.AttrHTTPResponseStatusCode, int(out.GetStatusCode())))
	}
	if out.GetIsError() {
		attrs = append(attrs, attribute.Bool(telemetry.AttrIntegrationRetryable, out.GetRetryable()))
	}
	if raw, ok := params["url"].(string); ok {
		if u, err := url.Parse(strings.TrimSpace(raw)); err == nil && u.Hostname() != "" {
			attrs = append(attrs, attribute.String(telemetry.AttrServerAddress, u.Hostname()))
		}
	}
	call.End(outcome, code, attrs...)
}
