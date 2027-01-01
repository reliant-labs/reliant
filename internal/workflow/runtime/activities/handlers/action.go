// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	structpb "google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/chatattach"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/integrations/writeledger"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/serveraction"
	"github.com/reliant-labs/reliant/internal/telemetry"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/schema"
	"github.com/reliant-labs/reliant/pkg/hostedhttp"
)

// An action node runs ONE integration action because the graph says so. The
// action is resolved from the integration catalog by its `uses` reference and
// executed by the declarative HTTP runtime. A `uses: reliant/...` is a Reliant
// server action instead (action_server.go), dispatched before the catalog is
// consulted.
//
// Placement: every action the catalog can hold today is `server`/`any`, so it
// runs right here on the worker with no daemon involved — which is why
// preflight treats such a workflow as daemon-free. A `daemon`-placed action
// has no executor yet and is refused rather than silently run on the wrong
// side of the trust boundary.

// ActionActivity implements the action node type.
type ActionActivity struct {
	catalog     *catalog.Catalog
	runner      writeledger.Runner
	credentials httpaction.CredentialSource
	hosted      HostedActionExecutor
	secrets     SecretResolver
	// requests files a credential request when control-plane refuses a
	// step's secret because the workflow is not on its access list; nil
	// files none.
	requests SecretRequestFiler
	// server runs the reliant/ server actions (action_server.go); nil
	// refuses them as switched off.
	server *serveraction.Dispatcher
	// attachments is the store a run's chat attachments are read from and
	// saved to (CallSite.Attachments); nil leaves every call without them.
	attachments chatattach.Store
	// launches reads the event that launched a run's chat, which may limit
	// what its steps do (launchLimits); nil limits none.
	launches runevents.LaunchEvents
	limits   *launchLimits
}

// WithLaunches sets where a step reads how its run's chat was launched, and
// the chats it launched.
func (a *ActionActivity) WithLaunches(launches runevents.LaunchEvents, chats runevents.ChatReader) *ActionActivity {
	clone := *a
	clone.launches, clone.limits = launches, newLaunchLimits(chats)
	return &clone
}

// WithAttachments lets the actions a run in a chat makes read and store that
// chat's attachments, as its owner (chatattach.ForChat). A nil store, or a
// run with no chat, leaves the call without attachments.
func (a *ActionActivity) WithAttachments(store chatattach.Store) *ActionActivity {
	clone := *a
	clone.attachments = store
	return &clone
}

// WithSecretResolver lets an action's credential slots (an http/request header,
// credential: {secret: NAME}) use the workflow's declared secrets. A nil
// resolver makes such an action fail rather than send the placeholder.
func (a *ActionActivity) WithSecretResolver(r SecretResolver) *ActionActivity {
	clone := *a
	clone.secrets = r
	return &clone
}

// WithSecretRequests files a request to use a refused secret
// (step_secret_requests.go). A nil filer files none.
func (a *ActionActivity) WithSecretRequests(f SecretRequestFiler) *ActionActivity {
	clone := *a
	clone.requests = f
	return &clone
}

// HostedActionExecutor is used only by fixed action nodes, never by the
// generic integration-tool credential source. It issues a durable one-use
// ticket from trusted activity context before dispatching to the controller.
type HostedActionExecutor interface {
	ExecuteAction(ctx context.Context, runID, nodeID, grantID string, req hostedhttp.Request) (*hostedhttp.Result, error)
}

// WithHostedExecutor enables explicitly granted hosted HTTP actions. A nil
// executor leaves them fail-closed; it never falls back to an unauthenticated
// request or saved connection.
func (a *ActionActivity) WithHostedExecutor(executor HostedActionExecutor) *ActionActivity {
	clone := *a
	clone.hosted = executor
	return &clone
}

// WithLedger records every mutating call this activity makes in the write
// ledger. A nil ledger changes nothing.
func (a *ActionActivity) WithLedger(rec writeledger.Service) *ActionActivity {
	clone := *a
	if rec != nil {
		clone.runner = rec.Wrap(a.runner)
	}
	return &clone
}

// NewActionActivity builds the activity over the embedded catalog and a runner
// whose connections go through the SSRF guard.
//
// credentials resolves a named connection for the run's owner; nil means the
// process has none, and an action that names a connection then fails with a
// FailedPrecondition instead of running unauthenticated.
func NewActionActivity(credentials httpaction.CredentialSource) *ActionActivity {
	return &ActionActivity{catalog: catalog.MustBuiltin(), runner: httpaction.NewRunner(netguard.New()), credentials: credentials}
}

// NewActionActivityWith builds the activity over a specific catalog and runner.
func NewActionActivityWith(c *catalog.Catalog, r *httpaction.Runner, credentials httpaction.CredentialSource) *ActionActivity {
	return &ActionActivity{catalog: c, runner: r, credentials: credentials}
}

func (a *ActionActivity) Name() string        { return "Action" }
func (a *ActionActivity) DisplayName() string { return "Action" }
func (a *ActionActivity) Description() string {
	return "Run an integration action (for example an HTTP request)"
}
func (a *ActionActivity) Category() schema.ActivityCategory { return schema.CategoryUtility }

// Execute resolves and runs the action. A failing action does NOT fail the
// activity: the graph decides what an error means, and returning one here
// would burn Temporal retries on something the manifest may have classified as
// permanent. The output's retryable flag carries the manifest's verdict.
//
// Two transient failures are tried again first, by failing the attempt: a
// rate limit (action_rate_limit.go) and a read's first attempt
// (action_read_retry.go). A write an earlier attempt may have sent is not
// sent again (action_write_cut_off.go).
func (a *ActionActivity) Execute(ctx context.Context, input ActivityInput) (*reliantv1.ActionOutput, error) {
	rtx := input.Runtime
	args := input.Node.GetAction()
	if args == nil {
		return nil, fmt.Errorf("expected action node, got %s", model.NodeType(input.Node))
	}
	uses := strings.TrimSpace(model.CelStringRaw(args.GetUses()))
	if uses == "" {
		return nil, fmt.Errorf("action node %s: uses is required", rtx.StepID)
	}
	rtx, err := a.limits.step(ctx, a.launches, rtx)
	if err != nil {
		return nil, fmt.Errorf("action node %s: %w", rtx.StepID, err)
	}
	// Said for whatever the step calls that asks (authz.LimitOf).
	ctx = a.limits.context(ctx, a.launches, rtx.ChatID)
	if serveraction.IsRef(uses) {
		// An end user's run has none of Reliant's own actions. The memory
		// ones refuse it themselves, as an output the graph reads.
		if rtx.EndUserRun && !strings.HasPrefix(uses, "reliant/memory.") {
			return nil, stepConfigFailed(fmt.Sprintf("action node %s: %s is not available in an end user's run", rtx.StepID, uses) + tools.EndUserAlso)
		}
		return a.executeServer(ctx, input, uses)
	}
	resolved, err := a.catalog.ResolveStep(uses)
	if err != nil {
		// An agent-only (MCP-derived) action is refused at validation; this
		// is the backstop for a workflow saved before its integration moved
		// to MCP. The refusal is the definition's, so it is final, as
		// invoke_tool's unexposed-tool refusal is.
		var agentOnly *catalog.AgentOnlyError
		if errors.As(err, &agentOnly) {
			return nil, stepConfigFailed(fmt.Sprintf("action node %s: %v", rtx.StepID, err))
		}
		return nil, fmt.Errorf("action node %s: %w", rtx.StepID, err)
	}
	if p := resolved.Spec.GetPlacement(); p != manifest.PlacementServer && p != manifest.PlacementAny {
		return nil, fmt.Errorf("action node %s: %s is %s-placed, which has no executor yet", rtx.StepID, uses, p)
	}

	if refusal := endUserStepRefusal(rtx, manifest.ToolName(resolved.Manifest, resolved.Spec), args.GetWith()); refusal != "" {
		return nil, stepConfigFailed(fmt.Sprintf("action node %s: %s", rtx.StepID, refusal))
	}

	params := make(map[string]any, len(args.GetWith())+1)
	for name, value := range args.GetWith() {
		params[name] = value.AsInterface()
	}
	// Only the connection REFERENCE travels in the node. The secret is resolved
	// here, on the worker, at call time, and never enters history.
	if connection := strings.TrimSpace(model.CelStringRaw(args.GetConnection())); connection != "" {
		params[httpaction.ConnectionParam] = connection
	}

	// Declared secrets reach an action only in a credential slot: a header of
	// the generic HTTP request, or the action's credential. Slot headers leave
	// params here, so nothing
	// that renders, records or returns params (the request template, the write
	// ledger, the output) ever holds a value; a marker anywhere else fails the
	// step before anything is resolved or sent.
	slots, failure := takeSecretHeaders(uses, resolved.Manifest.GetId(), resolved.Spec.GetId(), params)
	if failure != nil {
		return failure, nil
	}
	// The other slot: credential {secret: NAME}, written where the
	// integration's api_key method puts a key.
	if c := args.GetCredential(); c != nil {
		slot, failure := credentialSlot(uses, resolved.Manifest, c.GetSecret(), params, len(slots) > 0, args.GetHostedUse() != nil, rtx.ActingIdentity)
		if failure != nil {
			return failure, nil
		}
		slots = append(slots, slot)
	}

	if args.GetHostedUse() != nil {
		if len(slots) > 0 {
			return failedAction(uses, "invalid_argument", "a hosted_use action cannot use declared secrets"), nil
		}
		grant := strings.TrimSpace(model.CelStringRaw(args.GetHostedUse()))
		// The controller makes this call, not the runner, so its
		// integration.call span is opened here.
		ctx, call := telemetry.StartIntegrationCall(httpaction.WithCallOrg(ctx, a.credentials, rtx.WorkflowID),
			resolved.Manifest.GetId(), resolved.Spec.GetId(), uses,
			attribute.Bool(telemetry.AttrIntegrationHosted, true))
		out := a.executeHosted(ctx, uses, grant, params, rtx)
		endHostedCall(call, out, params)
		return out, nil
	}

	// A run that says nothing of whom it was started for goes by the chat as
	// it is before the call, not as it is when the call stores a file
	// (chatattach.Stamp). A chat that cannot be read now is read then.
	if _, known := authz.RunEndUser(ctx); !known && a.attachments != nil && rtx.ChatID != "" {
		if chat, err := a.attachments.GetChat(ctx, rtx.ChatID); err == nil && chat != nil {
			ctx = authz.WithRunEndUser(ctx, authz.ChatEndUser(chat))
		}
	}

	inv := serverActionInvocation(ctx, rtx)
	site := httpaction.CallSite{
		RunID: rtx.WorkflowID, NodeID: rtx.StepID, ToolCallID: invokeToolCallID(rtx.WorkflowID, rtx.StepID, rtx.LoopNodeID, rtx.LoopIteration),
		ExecutionKey: inv.ExecutionKey, Attempt: inv.Attempt,
		WriteKey: writeKey(inv, rtx), Dispatch: rtx.WriteDispatch, DispatchAttempts: activitytypes.StepActivityMaxAttempts, FirstDispatch: rtx.WriteStartedAt,
		ActingIdentity: rtx.ActingIdentity, Automation: rtx.Automation,
		// A workflow's own action step: the one caller a server-side
		// repository content write is allowed from (httpaction's
		// repoContentWrites).
		WorkflowStep: true,
		Attachments:  chatattach.ForChat(a.attachments, rtx.ChatID),
	}
	if len(slots) > 0 {
		cred, failure := a.secretHeaderCredential(ctx, input, uses, slots, stepHost(params))
		if failure != nil {
			return failure, nil
		}
		// A credential holds the call to https and to the host it started at
		// (redirects and pagination links included), as a saved connection does.
		site.StepCredential = cred
	}
	result, runErr := a.runner.RunAuthenticated(ctx, resolved.Manifest, resolved.Spec, params, a.credentials, site)
	// A write an earlier attempt of this step may have sent was not sent
	// again (action_write_cut_off.go).
	if out, failure, cut := writeCutOff(ctx, uses, rtx.Unattended, runErr); cut {
		activity.GetLogger(ctx).Warn("[Action] Not sending a write an earlier attempt may have sent", "stepID", rtx.StepID, "uses", uses,
			"attempt", site.Attempt, "reason", runErr)
		return out, failure
	}
	// A rate limit is waited out before the graph hears of it
	// (action_rate_limit.go).
	if limited := rateLimitRetry(ctx, result, runErr); limited != nil {
		delay, _ := limited.RetryAfter()
		activity.GetLogger(ctx).Info("[Action] Rate limited; retrying after the wait", "stepID", rtx.StepID, "uses", uses,
			"status", limited.Status, "reason", limited.Reason, "attempt", limited.Attempt, "retryDelay", delay)
		return nil, limited
	}
	// A read that failed for a transient reason is tried once more
	// (action_read_retry.go).
	if retry := readRetry(ctx, resolved.Spec, result); retry != nil {
		activity.GetLogger(ctx).Info("[Action] Read failed; trying once more", "stepID", rtx.StepID, "uses", uses,
			"status", retry.status)
		return nil, retry
	}
	out := &reliantv1.ActionOutput{Uses: uses}
	if runErr != nil {
		out.Content = runErr.Error()
		out.IsError = true
		var credErr *httpaction.CredentialError
		if errors.As(runErr, &credErr) {
			out.ErrorCode = credErr.Code
			out.Content = credErr.Message
		}
	} else {
		out.ConnectionId = result.ConnectionID
		out.Content = result.Content
		out.IsError = result.IsError
		out.Retryable = result.Retryable
		out.StatusCode = int32(result.StatusCode)
		if result.Data != nil {
			if data, convErr := structpb.NewStruct(result.Data); convErr == nil {
				out.Data = data
			}
		}
	}
	activity.GetLogger(ctx).Debug("[Action] Completed", "stepID", rtx.StepID, "uses", uses,
		"isError", out.IsError, "status", out.StatusCode)
	return out, nil
}

// secretHeaderCredential resolves the secrets the step's header slots name and
// returns the credential that writes them into the request.
func (a *ActionActivity) secretHeaderCredential(ctx context.Context, input ActivityInput, uses string, slots []secretHeader, host string) (httpaction.Credential, *reliantv1.ActionOutput) {
	rtx := input.Runtime
	fail := func(code, message string) *reliantv1.ActionOutput { return failedAction(uses, code, message) }
	names := make([]string, 0, len(slots))
	for _, h := range slots {
		names = append(names, h.secret)
	}
	want, err := nodeSecretRefs(input.Node, names)
	if err != nil {
		return nil, fail("invalid_argument", err.Error())
	}
	if rtx.WorkflowID == "" || rtx.StepID == "" {
		return nil, fail("failed_precondition", "secrets require a fixed workflow step")
	}
	values, err := resolveStepSecrets(ctx, a.secrets, rtx.WorkflowID, rtx.StepID, want)
	if err != nil {
		message, denied := secretFailure(err)
		code := "failed_precondition"
		if denied {
			code = "permission_denied"
			message += a.requestRefusedSecret(ctx, rtx.WorkflowID, err, host)
		}
		return nil, fail(code, message)
	}
	cred, err := newSecretHeaderCredential(slots, values)
	if err != nil {
		return nil, fail("invalid_argument", err.Error())
	}
	return cred, nil
}

// stepConfigFailed is a refusal the workflow's definition causes: no retry can
// fix it, so it ends the run instead of pausing it, and Benign keeps a user's
// workflow out of the ERROR log.
func stepConfigFailed(message string) error {
	return temporal.NewApplicationErrorWithOptions(message, activitytypes.StepConfigFailedErrType,
		temporal.ApplicationErrorOptions{NonRetryable: true, Category: temporal.ApplicationErrorCategoryBenign})
}

func failedAction(uses, code, message string) *reliantv1.ActionOutput {
	return &reliantv1.ActionOutput{Uses: uses, IsError: true, ErrorCode: code, Content: message}
}
