// Copyright (c) 2025 Reliant Labs

// Package mcpaction is the go:mcp executor: it runs an integration action
// derived from a vendor's hosted MCP server (manifest `mcp:` block) by calling
// the vendor's tool through serverclient, as the call's connection.
//
// It maps every outcome onto the executor contract (design
// integration-mcp-backend.md §3.4): a failed call is a Result with IsError, a
// credential problem is an *httpaction.CredentialError, a call that could not
// be attempted is a Go error, and a vendor's request for the user's input
// (Google's approval elicitation) is a Result carrying a
// toolinput.InputRequired. A replay of that call (a toolinput.Resume for its
// tool call id) sends the vendor its requestState with the user's decision.
//
// Importing the package registers the executor in httpaction.Executors().
//
//forge:lint-disable-next-line forge-exclude-contract-outbound-io: an httpaction executor registered by name from init (as gmail and ghmerge are); its one outbound call is serverclient over the guarded runner's transport, and its tests run it against the mcptest fake server, so a generated mock would stand in for nothing a test substitutes
//forge:exclude-contract: a registered httpaction executor function with no constructor; callers reach it only through httpaction's executor registry
package mcpaction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/integrations/tmpl"
	"github.com/reliant-labs/reliant/internal/mcp/serverclient"
	"github.com/reliant-labs/reliant/internal/toolinput"
	"github.com/reliant-labs/reliant/internal/version"
)

// Executor is the name derived actions write after "go:".
const Executor = "mcp"

// ReasonMissingScopes is the CredentialError Reason of a call the vendor
// refused because the connection was not granted a scope the tool needs. It
// is the same reason the connections layer reports for a `use` connection
// missing its consumer's scopes, so the UI offers "Allow access" for both.
const ReasonMissingScopes = "missing_scopes"

// ElicitationNone is the mcp.elicitation value that advertises no form
// elicitation; any other value (the default "form") advertises it.
const ElicitationNone = "none"

// stateVersion prefixes the requestState this package hands out, which binds
// the vendor's opaque state to the call's arguments (see bindState).
const stateVersion = "mcp1"

func init() {
	httpaction.Executors().MustRegister(Executor, run)
}

// caller is what run needs of serverclient.
type caller interface {
	Call(ctx context.Context, ep serverclient.Endpoint, auth serverclient.Authorizer, req serverclient.CallRequest) (*serverclient.Result, error)
}

// newCaller builds the MCP client over the guarded runner's transport.
func newCaller(base http.RoundTripper) caller { return serverclient.New(base) }

func run(ctx context.Context, call httpaction.ExecutorCall) (*httpaction.Result, error) {
	m, a := call.Manifest, call.Action
	backend := m.GetMcp()
	tool := a.GetMcpTool()
	if backend.GetUrl() == "" || tool == "" {
		return nil, fmt.Errorf("%s/%s: a go:mcp action needs the manifest's mcp.url and the action's mcp_tool", m.GetId(), a.GetId())
	}
	if call.Runner == nil {
		return nil, fmt.Errorf("%s/%s: no runner", m.GetId(), a.GetId())
	}
	ep, err := endpoint(backend, call.Credential)
	if err != nil {
		return nil, fmt.Errorf("%s/%s: %w", m.GetId(), a.GetId(), err)
	}
	x := &execution{
		provider: providerName(m),
		toolName: manifest.ToolName(m, a),
		m:        m,
		client:   newCaller(call.Runner.Client().Transport),
		ep:       ep,
		creds:    []httpaction.Credential{call.Credential},
	}
	// The hash binds a vendor's requestState to the call (bindState). It is
	// of the agent's params, attachment ids and all, not of the arguments
	// resolveParams expands: those carry every attachment's bytes, so hashing
	// them would cost a pass over megabytes per call for no stronger binding
	// (an attachment's bytes never change under its id).
	hash := toolinput.ArgsHash(tool, call.Params)
	var resume *toolinput.Resume
	var state string
	if r, ok := vendorResume(ctx, call.Site.ToolCallID); ok {
		if state, ok = unbindState(r.RequestState, hash); !ok {
			return x.toolError(fmt.Sprintf("%s: the confirmation was given for a different call, so this one was not made. "+
				"Call the tool again to ask the user afresh.", x.provider)), nil
		}
		resume = r
	}

	// Resolved after the replay check, so a refused replay reads no
	// attachment, and on every call, the replay included: the vendor is sent
	// the arguments it paused on again. A file named by path is read again
	// too, as it is on disk at the replay.
	args, err := x.resolveParams(ctx, backend.GetTools()[tool].GetParams(), call.Site, arguments(call.Params))
	if err != nil {
		var refusal *paramRefusal
		if errors.As(err, &refusal) {
			return x.toolError(refusal.msg), nil
		}
		return nil, errors.New(x.scrub(err.Error()))
	}
	req := serverclient.CallRequest{Tool: tool, Arguments: args}
	if resume != nil {
		req.RequestState = state
		req.InputResponses = map[string]serverclient.InputResponse{resume.Key: inputResponse(resume)}
	}

	if answer, err := x.checkOwnMail(ctx, tool, args); answer != nil || err != nil {
		return answer, err
	}
	if m.GetId() == gmailIntegration && tool == gmailSearch {
		return x.searchMail(ctx, args)
	}
	metadataOnly := m.GetId() == gmailIntegration && tool == gmailThread && args["messageFormat"] == formatMetadataOnly
	if metadataOnly {
		// That format leaves out the subject, which tells a mail's kind.
		req.Arguments = maps.Clone(args)
		req.Arguments["messageFormat"] = formatMinimal
	}
	res, err := x.call(ctx, x.creds[len(x.creds)-1], req)
	if err != nil {
		return x.classify(ctx, err)
	}
	if len(res.InputNeeded) > 0 {
		return x.inputRequired(res, hash), nil
	}
	return x.dropOwnMail(res, messageToCheck(tool, args) != "", metadataOnly), nil
}

// execution is one go:mcp call in flight.
type execution struct {
	provider string // the integration's display name, for messages
	toolName string // the agent tool name
	m        *reliantv1.IntegrationManifest
	client   caller
	ep       serverclient.Endpoint
	// creds is every credential the call was sent with: the connection's,
	// and its replacement after a 401. Everything returned is scrubbed of
	// each, since the runner knows only the first.
	creds []httpaction.Credential
}

// call sends req, and on a 401 replaces a credential that can be replaced and
// sends it once more (httpaction.RejectableCredential). A second 401, or a
// credential that cannot be replaced, needs the user to reconnect.
func (x *execution) call(ctx context.Context, cred httpaction.Credential, req serverclient.CallRequest) (*serverclient.Result, error) {
	res, err := x.client.Call(ctx, x.ep, authorizer(cred), req)
	if !unauthorized(err) {
		return res, err
	}
	rc, ok := cred.(httpaction.RejectableCredential)
	if !ok {
		return nil, x.needsReauth(err)
	}
	next, rerr := rc.Rejected(ctx)
	if rerr != nil {
		var ce *httpaction.CredentialError
		if errors.As(rerr, &ce) {
			return nil, rerr
		}
		return nil, &httpaction.CredentialError{Code: httpaction.CodeInternal, Message: "could not refresh the connection", Err: rerr}
	}
	x.creds = append(x.creds, next)
	res, err = x.client.Call(ctx, x.ep, authorizer(next), req)
	if unauthorized(err) {
		return nil, x.needsReauth(err)
	}
	return res, err
}

// authorizer is cred as a serverclient.Authorizer; a nil credential (an
// integration that takes none) authorizes nothing.
func authorizer(cred httpaction.Credential) serverclient.Authorizer {
	if cred == nil {
		return nil
	}
	return cred
}

func unauthorized(err error) bool {
	var se *serverclient.Error
	return errors.As(err, &se) && se.Status == http.StatusUnauthorized
}

func (x *execution) needsReauth(err error) error {
	msg := "the credential was refused"
	var se *serverclient.Error
	if errors.As(err, &se) && se.Message != "" {
		msg = se.Message
	}
	return &httpaction.CredentialError{
		Code:    httpaction.CodeNeedsReauth,
		Message: x.scrub(fmt.Sprintf("%s rejected the connection's credential (%s): reconnect %s in Settings.", x.provider, msg, x.provider)),
		Err:     errors.New(x.scrub(err.Error())),
	}
}

// classify maps a failed call per §3.4.
func (x *execution) classify(ctx context.Context, err error) (*httpaction.Result, error) {
	var ce *httpaction.CredentialError
	if errors.As(err, &ce) {
		// The connection could not be refreshed, or the credential refused
		// to authorize the request (its host pin).
		ce.Message = x.scrub(ce.Message)
		return nil, err
	}
	var se *serverclient.Error
	if !errors.As(err, &se) {
		return nil, errors.New(x.scrub(fmt.Sprintf("%s: %v", x.provider, err)))
	}
	msg := x.scrub(se.Message)
	switch {
	case se.Status == http.StatusForbidden && insufficientScope(se):
		return nil, &httpaction.CredentialError{
			Code:    httpaction.CodeFailedPrecondition,
			Reason:  ReasonMissingScopes,
			Message: fmt.Sprintf("Reconnect %s and allow access: the connection was not granted what this tool needs (%s).", x.provider, msg),
		}
	case se.Status == http.StatusForbidden && serviceNotEnabled(se.BodyPrefix):
		slog.WarnContext(ctx, "mcpaction: the vendor's MCP service is not enabled",
			"integration", x.m.GetId(), "body_prefix", x.scrub(cut(se.BodyPrefix, 120)))
		return nil, fmt.Errorf("%s's MCP service is not enabled for Reliant (HTTP 403)", x.provider)
	case se.Status == http.StatusForbidden, se.Status == http.StatusNotFound:
		res := x.toolError(fmt.Sprintf("%s refused the request (HTTP %d): %s", x.provider, se.Status, msg))
		res.StatusCode = se.Status
		return res, nil
	case se.Status == http.StatusTooManyRequests:
		res := x.toolError(fmt.Sprintf("%s rate limit exceeded: %s", x.provider, msg))
		res.Retryable, res.StatusCode = true, se.Status
		res.RateLimited = httpaction.RateLimitTooManyRequests
		if se.RetryAfter > 0 {
			wait := se.RetryAfter
			res.RateLimit = &httpaction.RateLimit{RetryAfter: &wait}
			res.Content += fmt.Sprintf(" Retry after at least %s.", wait.Round(time.Second))
		}
		return res, nil
	case se.Status >= 500:
		res := x.toolError(fmt.Sprintf("%s failed (HTTP %d): %s", x.provider, se.Status, msg))
		res.Retryable, res.StatusCode = true, se.Status
		return res, nil
	case se.RPCCode == rpcMissingClientCapability:
		return x.toolError(fmt.Sprintf("%s requires a confirmation Reliant could not show.", x.provider)), nil
	case se.RPCCode != 0:
		// -32602 (invalid params, an unknown tool) and any other error the
		// server answered the call with: the vendor's words, for the agent.
		return x.toolError(fmt.Sprintf("%s: %s", x.provider, msg)), nil
	case se.Status != 0:
		// 405, another protocol 4xx, a redirect: the endpoint does not
		// speak MCP as configured. Ours to fix, not the agent's.
		return nil, errors.New(x.scrub(fmt.Sprintf("%s: %s", x.provider, se.Error())))
	case errors.Is(err, context.Canceled):
		return nil, ctx.Err()
	case strings.Contains(se.Message, "response exceeded"):
		// serverclient's oversize answer: retrying returns the same bytes.
		return x.toolError(fmt.Sprintf("%s: %s; narrow the request.", x.provider, msg)), nil
	default:
		// A timeout or a dropped connection: nothing was answered.
		res := x.toolError(fmt.Sprintf("%s did not answer: %s", x.provider, msg))
		res.Retryable = true
		return res, nil
	}
}

// rpcMissingClientCapability is MCP's MissingRequiredClientCapability.
const rpcMissingClientCapability = -32021

// insufficientScope recognises a 403 for a token missing a scope: Google's
// ACCESS_TOKEN_SCOPE_INSUFFICIENT or insufficientPermissions, or RFC 6750's
// error="insufficient_scope" challenge.
func insufficientScope(se *serverclient.Error) bool {
	return strings.Contains(se.BodyPrefix, "ACCESS_TOKEN_SCOPE_INSUFFICIENT") ||
		strings.Contains(se.BodyPrefix, "insufficientPermissions") ||
		strings.Contains(strings.ReplaceAll(se.AuthHeader, " ", ""), `error="insufficient_scope"`)
}

// serviceNotEnabled recognises the 403 Google sends when its MCP service is
// not enabled for the calling project: a body that starts as a tools dump.
func serviceNotEnabled(body string) bool {
	return strings.HasPrefix(strings.Join(strings.Fields(body), ""), `{"result":{"tools":`)
}

// inputRequired maps a vendor's request for input to an InputRequired (§5.2),
// or to a tool error when Reliant cannot show it: elicitation is off, more
// than one input is asked for, or the one asked for is not a single choice.
func (x *execution) inputRequired(res *serverclient.Result, hash string) *httpaction.Result {
	cannot := x.toolError(fmt.Sprintf("%s asked for input Reliant cannot show.", x.provider))
	if !x.ep.Elicitation || len(res.InputNeeded) != 1 {
		return cannot
	}
	in := res.InputNeeded[0]
	if in.Mode != "form" {
		return cannot
	}
	// The replay answers under the input's key with the value under the
	// form's property key: Toolinput carries one Key, so they must agree
	// (Google's are both approval_choice).
	key, title, choices, ok := serverclient.ParseFormChoice(in.Schema)
	if !ok || (in.Key != "" && key != in.Key) {
		return cannot
	}
	values := make([]string, len(choices))
	labels := make([]string, len(choices))
	for i, c := range choices {
		values[i], labels[i] = c.Value, x.scrub(c.Label)
	}
	if title = strings.TrimSpace(x.scrub(title)); title == "" {
		title = "Allow " + x.toolName + "?"
	}
	ir := &toolinput.InputRequired{
		Source:       toolinput.SourceVendor,
		Integration:  x.m.GetId(),
		Tool:         x.toolName,
		Key:          key,
		Title:        x.provider + ": " + title,
		BodyMarkdown: x.scrub(in.Message),
		Options:      toolinput.OptionsFromChoices(values, labels),
		RequestState: bindState(hash, res.RequestState),
	}
	return &httpaction.Result{
		Content:       fmt.Sprintf("Waiting for the user's decision: %s", ir.Title),
		InputRequired: ir,
		Pages:         1,
		Host:          x.host(),
	}
}

// success is a call the server answered (isError included: the server's text
// is the agent's to read).
func (x *execution) success(res *serverclient.Result) *httpaction.Result {
	out := &httpaction.Result{
		Content:    httpaction.Truncate(x.scrub(res.Text)),
		IsError:    res.IsError,
		StatusCode: http.StatusOK,
		Data:       x.scrubData(res.Structured),
		Pages:      1,
		Host:       x.host(),
	}
	return out
}

func (x *execution) toolError(msg string) *httpaction.Result {
	return &httpaction.Result{Content: x.scrub(msg), IsError: true, Host: x.host()}
}

func (x *execution) host() string {
	u, err := url.Parse(x.ep.URL)
	if err != nil {
		return ""
	}
	return u.Host
}

// scrub removes every credential the call was sent with from s.
func (x *execution) scrub(s string) string {
	for _, c := range x.creds {
		if c != nil {
			s = c.Scrub(s)
		}
	}
	return s
}

func (x *execution) scrubData(data map[string]any) map[string]any {
	if data == nil {
		return nil
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return nil
	}
	var clean map[string]any
	if json.Unmarshal([]byte(x.scrub(string(raw))), &clean) != nil {
		return nil
	}
	return clean
}

// endpoint is the manifest's mcp block as a serverclient Endpoint, its url
// rendered with the connection's params. A templated url needs a credential:
// a connection is what holds the params it names.
func endpoint(b *reliantv1.McpBackend, cred httpaction.Credential) (serverclient.Endpoint, error) {
	var params map[string]string
	if tmpl.HasExpr(b.GetUrl()) {
		if cred == nil {
			return serverclient.Endpoint{}, fmt.Errorf("mcp.url names connection params, and the call has no connection")
		}
		params = cred.Params()
	}
	u, err := manifest.McpURL(b, params)
	if err != nil {
		return serverclient.Endpoint{}, err
	}
	return serverclient.Endpoint{
		URL:              u,
		Elicitation:      b.GetElicitation() != ElicitationNone,
		Timeout:          time.Duration(b.GetTimeoutSeconds()) * time.Second,
		MaxResponseBytes: b.GetMaxResponseBytes(),
		ClientName:       serverclient.DefaultClientName,
		ClientVersion:    version.Version,
	}, nil
}

// arguments are the call's params without the connection reference, which
// names Reliant's connection and is never the vendor's.
func arguments(params map[string]any) map[string]any {
	args := make(map[string]any, len(params))
	for k, v := range params {
		if k != httpaction.ConnectionParam {
			args[k] = v
		}
	}
	return args
}

// vendorResume is the replay decision for this tool call, when the workflow
// replays a call the vendor paused. A Reliant-source resume is the tool
// layer's (its confirm policy), not the vendor's, so it is not one.
func vendorResume(ctx context.Context, toolCallID string) (*toolinput.Resume, bool) {
	if toolCallID == "" {
		return nil, false
	}
	r, ok := toolinput.ResumeFor(ctx, toolCallID)
	if !ok || r.Source != toolinput.SourceVendor || r.Key == "" {
		return nil, false
	}
	return r, true
}

// inputResponse is the user's decision as the vendor's elicitation result:
// the chosen value under the input's key on accept, nothing otherwise.
func inputResponse(r *toolinput.Resume) serverclient.InputResponse {
	out := serverclient.InputResponse{Action: r.Decision.Action}
	if r.Decision.Action == toolinput.ActionAccept && r.Decision.Value != "" {
		out.Content = map[string]any{r.Key: r.Decision.Value}
	}
	return out
}

// bindState binds the vendor's opaque requestState to the call it paused:
// mcp1.<ArgsHash>.<vendor state>. A replay whose arguments hash differently
// is refused before the vendor is called, whether or not the vendor binds its
// state to the arguments itself (Google does).
func bindState(hash, vendorState string) string {
	return stateVersion + "." + hash + "." + vendorState
}

// unbindState returns the vendor's state from a bound requestState, when it
// was bound to arguments that hash to hash.
func unbindState(bound, hash string) (string, bool) {
	prefix := stateVersion + "." + hash + "."
	if !strings.HasPrefix(bound, prefix) {
		return "", false
	}
	return bound[len(prefix):], true
}

func providerName(m *reliantv1.IntegrationManifest) string {
	if n := strings.TrimSpace(m.GetDisplayName()); n != "" {
		return n
	}
	return m.GetId()
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
