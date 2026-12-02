// Copyright (c) 2025 Reliant Labs

package mcpaction

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/mcp/serverclient/mcptest"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
	"github.com/reliant-labs/reliant/internal/toolinput"
)

const (
	token     = "tok-secret-1"
	refreshed = "tok-secret-2"
	callID    = "tc-1"
)

// options shape the test manifest's mcp block.
type options struct {
	elicitation string
	timeout     int32
	maxBytes    int64
}

func testManifest(t *testing.T, url string, o options) (*reliantv1.IntegrationManifest, *reliantv1.ActionSpec) {
	t.Helper()
	params, err := structpb.NewStruct(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"document_id":              map[string]any{"type": "string"},
			httpaction.ConnectionParam: map[string]any{"type": "string"},
		},
	})
	require.NoError(t, err)
	a := &reliantv1.ActionSpec{
		Id: "update_doc", Placement: "server", Executor: "go:" + Executor, McpTool: "update_doc",
		Mutates: true, Params: params,
	}
	m := &reliantv1.IntegrationManifest{
		Id: "google_docs", Version: 1, DisplayName: "Google Docs",
		Connection: &reliantv1.ConnectionSpec{
			BaseUrl: "https://docsmcp.googleapis.com",
			Auth:    []*reliantv1.AuthMethod{{Method: &reliantv1.AuthMethod_Oauth2{Oauth2: &reliantv1.OAuth2Auth{}}}},
		},
		Mcp: &reliantv1.McpBackend{
			Url: url, Elicitation: o.elicitation, TimeoutSeconds: o.timeout, MaxResponseBytes: o.maxBytes,
		},
		Actions: []*reliantv1.ActionSpec{a},
	}
	return m, a
}

// staticCred is a bearer token that cannot be replaced.
type staticCred struct{ tok string }

func (c staticCred) ConnectionID() string      { return "conn_google" }
func (c staticCred) Params() map[string]string { return nil }
func (c staticCred) Scrub(s string) string     { return strings.ReplaceAll(s, c.tok, "[redacted]") }
func (c staticCred) Apply(r *http.Request) error {
	r.Header.Set("Authorization", "Bearer "+c.tok)
	return nil
}

// rejectableCred hands out next on Rejected (a refresh), or needs_reauth.
type rejectableCred struct {
	staticCred
	next  string
	calls *int
}

func (c rejectableCred) Rejected(context.Context) (httpaction.Credential, error) {
	*c.calls++
	if c.next == "" {
		return nil, &httpaction.CredentialError{Code: httpaction.CodeNeedsReauth, Message: `connection "work" needs to be reconnected`}
	}
	return staticCred{tok: c.next}, nil
}

func runner(srv *mcptest.Server) *httpaction.Runner {
	pool := srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	return httpaction.NewRunner(netguardtest.Guard()).WithRootCAs(pool)
}

// execute calls the executor directly, as the runner does after resolving the
// credential, so typed errors reach the test unflattened.
func execute(ctx context.Context, t *testing.T, srv *mcptest.Server, o options, cred httpaction.Credential, params map[string]any) (*httpaction.Result, error) {
	t.Helper()
	m, a := testManifest(t, srv.URL, o)
	return run(ctx, httpaction.ExecutorCall{
		Manifest: m, Action: a, Params: params, Credential: cred, Runner: runner(srv),
		Site: httpaction.CallSite{RunID: "run-1", ToolCallID: callID},
	})
}

type staticSource struct{ cred httpaction.Credential }

func (s staticSource) Credential(context.Context, httpaction.CredentialRequest) (httpaction.Credential, error) {
	return s.cred, nil
}

// runAuthenticated runs the action the way the agent tool does: through the
// process registry, with the call site carrying the tool call id.
func runAuthenticated(ctx context.Context, t *testing.T, srv *mcptest.Server, params map[string]any) (*httpaction.Result, error) {
	t.Helper()
	m, a := testManifest(t, srv.URL, options{})
	return runner(srv).RunAuthenticated(ctx, m, a, params, staticSource{staticCred{tok: token}},
		httpaction.CallSite{RunID: "run-1", ToolCallID: callID})
}

func TestRegistered(t *testing.T) {
	m, _ := testManifest(t, "https://docsmcp.googleapis.com/mcp/v1", options{})
	require.NoError(t, httpaction.Executors().CheckManifests([]*reliantv1.IntegrationManifest{m}))
}

func TestCallStripsConnectionAndAuthenticates(t *testing.T) {
	srv := mcptest.NewServer(t, mcptest.Tool{Name: "update_doc"})
	res, err := runAuthenticated(context.Background(), t, srv, map[string]any{"document_id": "d1", "connection": "conn_google"})
	require.NoError(t, err)
	assert.False(t, res.IsError, res.Content)
	assert.Equal(t, `{"document_id":"d1"}`, res.Content)
	assert.Equal(t, "conn_google", res.ConnectionID)
	calls := srv.Calls()
	require.Len(t, calls, 1)
	assert.Equal(t, "update_doc", calls[0].Tool)
	assert.Equal(t, map[string]any{"document_id": "d1"}, calls[0].Arguments)
	assert.Equal(t, "Bearer "+token, calls[0].Authorization)
}

func TestStructuredContentIsData(t *testing.T) {
	srv := mcptest.NewServer(t, mcptest.Tool{Name: "update_doc", Handler: func(context.Context, map[string]any) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			Content:           []mcp.Content{&mcp.TextContent{Text: "ok"}},
			StructuredContent: map[string]any{"revision": "r7"},
		}, nil
	}})
	res, err := execute(context.Background(), t, srv, options{}, staticCred{tok: token}, map[string]any{"document_id": "d1"})
	require.NoError(t, err)
	assert.Equal(t, "ok", res.Content)
	assert.Equal(t, map[string]any{"revision": "r7"}, res.Data)
}

// Each row of design §3.4 that ends in a Result.
func TestErrorRowsAsResults(t *testing.T) {
	cases := []struct {
		name      string
		step      mcptest.Step
		opts      options
		contains  string
		status    int
		retryable bool
	}{
		{name: "other 403", step: mcptest.HTTPError(403, `{"error":{"code":403,"message":"The caller does not have permission"}}`, nil),
			contains: "The caller does not have permission", status: 403},
		{name: "404", step: mcptest.HTTPError(404, `{"error":{"code":404,"message":"File not found: d1."}}`, nil),
			contains: "File not found: d1.", status: 404},
		{name: "5xx", step: mcptest.HTTPError(503, `{"error":{"code":503,"message":"The service is currently unavailable."}}`, nil),
			contains: "currently unavailable", status: 503, retryable: true},
		{name: "timeout", step: mcptest.Stall(), opts: options{timeout: 1}, contains: "did not answer", retryable: true},
		{name: "reset", step: mcptest.Reset(), contains: "did not answer", retryable: true},
		{name: "missing capability", step: mcptest.MissingCapability(), contains: "Google Docs requires a confirmation Reliant could not show"},
		{name: "unknown tool", step: mcptest.InvalidParams("Unknown tool: update_doc"), contains: "Unknown tool: update_doc"},
		{name: "isError", step: mcptest.ToolError("Document is locked."), contains: "Document is locked.", status: http.StatusOK},
		{name: "oversized", step: mcptest.Oversized(20000), opts: options{maxBytes: 8192}, contains: "exceeded"},
		{name: "input with elicitation none", step: mcptest.ApprovalRequired("s", "Allow?"), opts: options{elicitation: ElicitationNone},
			contains: "Google Docs asked for input Reliant cannot show"},
		{name: "input that is not a choice", step: mcptest.InputRequired("note", "s", "Why?", map[string]any{
			"type": "object", "required": []any{"note"}, "properties": map[string]any{"note": map[string]any{"type": "string"}},
		}), contains: "asked for input Reliant cannot show"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := mcptest.NewScripted(t, tc.step)
			res, err := execute(context.Background(), t, srv, tc.opts, staticCred{tok: token}, map[string]any{"document_id": "d1"})
			require.NoError(t, err)
			assert.True(t, res.IsError)
			assert.Contains(t, res.Content, tc.contains)
			assert.Equal(t, tc.status, res.StatusCode)
			assert.Equal(t, tc.retryable, res.Retryable)
			assert.Nil(t, res.InputRequired)
		})
	}
}

func TestRateLimitHonoursRetryAfter(t *testing.T) {
	srv := mcptest.NewScripted(t, mcptest.RateLimited(30*time.Second))
	res, err := execute(context.Background(), t, srv, options{}, staticCred{tok: token}, nil)
	require.NoError(t, err)
	assert.True(t, res.IsError)
	assert.True(t, res.Retryable)
	assert.Equal(t, http.StatusTooManyRequests, res.StatusCode)
	assert.Equal(t, httpaction.RateLimitTooManyRequests, res.RateLimited)
	require.NotNil(t, res.RateLimit)
	require.NotNil(t, res.RateLimit.RetryAfter)
	assert.Equal(t, 30*time.Second, *res.RateLimit.RetryAfter)
	rl := res.RateLimitedError(time.Now())
	require.NotNil(t, rl)
	assert.Equal(t, 30*time.Second, rl.Wait)
}

// The rows of §3.4 that are not a tool's answer: Go errors.
func TestErrorRowsAsGoErrors(t *testing.T) {
	cases := []struct {
		name string
		step mcptest.Step
	}{
		{"service not enabled", mcptest.ServiceNotEnabled()},
		{"405", mcptest.HTTPError(405, "method not allowed", nil)},
		{"other protocol 4xx", mcptest.HTTPError(415, "unsupported media type", nil)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := mcptest.NewScripted(t, tc.step)
			res, err := execute(context.Background(), t, srv, options{}, staticCred{tok: token}, nil)
			require.Error(t, err)
			assert.Nil(t, res)
			var ce *httpaction.CredentialError
			assert.False(t, errors.As(err, &ce), "not a credential problem: %v", err)
		})
	}
}

func TestServiceNotEnabledKeepsTheDumpOutOfTheError(t *testing.T) {
	srv := mcptest.NewScripted(t, mcptest.ServiceNotEnabled())
	_, err := execute(context.Background(), t, srv, options{}, staticCred{tok: token}, nil)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "search_files")
	assert.Contains(t, err.Error(), "not enabled")
}

func TestInsufficientScopeIsMissingScopes(t *testing.T) {
	srv := mcptest.NewScripted(t, mcptest.InsufficientScope("https://www.googleapis.com/auth/documents"))
	_, err := execute(context.Background(), t, srv, options{}, staticCred{tok: token}, nil)
	var ce *httpaction.CredentialError
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, httpaction.CodeFailedPrecondition, ce.Code)
	assert.Equal(t, ReasonMissingScopes, ce.Reason)
	assert.Contains(t, ce.Message, "Reconnect Google Docs and allow access")
}

func TestUnauthorizedRetriesOnceWithTheReplacement(t *testing.T) {
	srv := mcptest.NewScripted(t, mcptest.Unauthorized(), mcptest.Text("done"))
	calls := 0
	cred := rejectableCred{staticCred: staticCred{tok: token}, next: refreshed, calls: &calls}
	res, err := execute(context.Background(), t, srv, options{}, cred, nil)
	require.NoError(t, err)
	assert.Equal(t, "done", res.Content)
	assert.Equal(t, 1, calls)
	got := srv.Calls()
	require.Len(t, got, 2)
	assert.Equal(t, "Bearer "+token, got[0].Authorization)
	assert.Equal(t, "Bearer "+refreshed, got[1].Authorization)
}

func TestSecondUnauthorizedNeedsReauth(t *testing.T) {
	srv := mcptest.NewScripted(t, mcptest.Unauthorized(), mcptest.AttioUnauthorized())
	calls := 0
	cred := rejectableCred{staticCred: staticCred{tok: token}, next: refreshed, calls: &calls}
	_, err := execute(context.Background(), t, srv, options{}, cred, nil)
	var ce *httpaction.CredentialError
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, httpaction.CodeNeedsReauth, ce.Code)
	assert.Contains(t, ce.Message, "reconnect Google Docs")
	assert.Equal(t, 1, calls, "a second 401 is final")
	assert.Len(t, srv.Calls(), 2)
}

func TestUnauthorizedWithoutReplacement(t *testing.T) {
	t.Run("credential cannot be replaced", func(t *testing.T) {
		srv := mcptest.NewScripted(t, mcptest.Unauthorized())
		_, err := execute(context.Background(), t, srv, options{}, staticCred{tok: token}, nil)
		var ce *httpaction.CredentialError
		require.ErrorAs(t, err, &ce)
		assert.Equal(t, httpaction.CodeNeedsReauth, ce.Code)
		assert.Len(t, srv.Calls(), 1)
	})
	t.Run("grant is dead", func(t *testing.T) {
		srv := mcptest.NewScripted(t, mcptest.Unauthorized())
		calls := 0
		_, err := execute(context.Background(), t, srv, options{}, rejectableCred{staticCred: staticCred{tok: token}, calls: &calls}, nil)
		var ce *httpaction.CredentialError
		require.ErrorAs(t, err, &ce)
		assert.Equal(t, httpaction.CodeNeedsReauth, ce.Code)
		assert.Contains(t, ce.Message, "needs to be reconnected")
		assert.Equal(t, 1, calls)
		assert.Len(t, srv.Calls(), 1)
	})
}

// Google's approval pause becomes an InputRequired, and the replay with the
// user's decision echoes the vendor's requestState with identical arguments.
func TestElicitationThenReplay(t *testing.T) {
	srv := mcptest.NewScripted(t,
		mcptest.ApprovalRequired("vendor-state-1", "Reliant wants to **edit** _Plan_."),
		mcptest.Text("Document updated.").Replayed(),
	)
	params := map[string]any{"document_id": "d1"}
	res, err := runAuthenticated(context.Background(), t, srv, params)
	require.NoError(t, err)
	assert.False(t, res.IsError, res.Content)
	ir := res.InputRequired
	require.NotNil(t, ir)
	assert.Equal(t, toolinput.SourceVendor, ir.Source)
	assert.Equal(t, "google_docs", ir.Integration)
	assert.Equal(t, "google_docs__update_doc", ir.Tool)
	assert.Equal(t, mcptest.ApprovalKey, ir.Key)
	assert.Equal(t, "Google Docs: Allow Cymbal Agent to use create_event for these recipients?", ir.Title)
	assert.Equal(t, "Reliant wants to **edit** _Plan_.", ir.BodyMarkdown)
	assert.Equal(t, []toolinput.Option{
		{Value: "ALLOW_ONCE", Label: "Allow once"},
		{Value: "ALLOW_AUDIENCE_ALWAYS", Label: "Always allow for these recipients"},
		{Value: "ALLOW_TOOL_ALWAYS", Label: "Always allow this tool"},
		{Value: "DENY_ONCE", Label: "Don't allow", Denies: true},
	}, ir.Options)
	assert.NotContains(t, res.Content, "vendor-state-1", "requestState is never shown")
	// The encoded metadata survives the trip through the tool response.
	decoded, ok := toolinput.Decode(toolinput.Encode(ir))
	require.True(t, ok)
	assert.Equal(t, ir, decoded)

	ctx := toolinput.WithResumes(context.Background(), map[string]*toolinput.Resume{callID: {
		Source: toolinput.SourceVendor, RequestState: ir.RequestState, Key: ir.Key,
		Decision: toolinput.Decision{Action: toolinput.ActionAccept, Value: "ALLOW_ONCE"}, Round: 1,
	}})
	res, err = runAuthenticated(ctx, t, srv, params)
	require.NoError(t, err)
	assert.False(t, res.IsError, res.Content)
	assert.Equal(t, "Document updated.", res.Content)
	calls := srv.Calls()
	require.Len(t, calls, 2)
	assert.Equal(t, "vendor-state-1", calls[1].RequestState)
	assert.Equal(t, map[string]any{"document_id": "d1"}, calls[1].Arguments)
	assert.Equal(t, map[string]any{mcptest.ApprovalKey: map[string]any{
		"action": "accept", "content": map[string]any{mcptest.ApprovalKey: "ALLOW_ONCE"},
	}}, calls[1].InputResponses)
}

func TestDeclineReplaysWithoutContent(t *testing.T) {
	srv := mcptest.NewScripted(t, mcptest.ApprovalRequired("vendor-state-1", "Allow?"), mcptest.Denied().Replayed())
	params := map[string]any{"document_id": "d1"}
	res, err := runAuthenticated(context.Background(), t, srv, params)
	require.NoError(t, err)
	require.NotNil(t, res.InputRequired)
	ctx := toolinput.WithResumes(context.Background(), map[string]*toolinput.Resume{callID: {
		Source: toolinput.SourceVendor, RequestState: res.InputRequired.RequestState, Key: res.InputRequired.Key,
		Decision: toolinput.Decision{Action: toolinput.ActionDecline},
	}})
	res, err = runAuthenticated(ctx, t, srv, params)
	require.NoError(t, err)
	assert.True(t, res.IsError)
	assert.Contains(t, res.Content, "declined")
	assert.Equal(t, map[string]any{mcptest.ApprovalKey: map[string]any{"action": "decline"}}, srv.Calls()[1].InputResponses)
}

// A replay whose arguments are not the paused call's is refused before the
// vendor is called: the approval was for the other call.
func TestReplayWithChangedArgumentsIsRefused(t *testing.T) {
	srv := mcptest.NewScripted(t, mcptest.ApprovalRequired("vendor-state-1", "Allow?"), mcptest.Text("done").Replayed())
	res, err := runAuthenticated(context.Background(), t, srv, map[string]any{"document_id": "d1"})
	require.NoError(t, err)
	require.NotNil(t, res.InputRequired)
	ctx := toolinput.WithResumes(context.Background(), map[string]*toolinput.Resume{callID: {
		Source: toolinput.SourceVendor, RequestState: res.InputRequired.RequestState, Key: res.InputRequired.Key,
		Decision: toolinput.Decision{Action: toolinput.ActionAccept, Value: "ALLOW_ONCE"},
	}})
	res, err = runAuthenticated(ctx, t, srv, map[string]any{"document_id": "d2"})
	require.NoError(t, err)
	assert.True(t, res.IsError)
	assert.Contains(t, res.Content, "different call")
	assert.Len(t, srv.Calls(), 1, "the vendor never saw the replay")
}

// A resume for another tool call, or the tool layer's own confirm resume, is
// not this call's vendor replay: the call goes out fresh.
func TestOtherResumesAreNotReplays(t *testing.T) {
	for name, resumes := range map[string]map[string]*toolinput.Resume{
		"other call": {"tc-other": {Source: toolinput.SourceVendor, RequestState: "x", Key: mcptest.ApprovalKey}},
		"reliant confirm": {callID: {Source: toolinput.SourceReliant, RequestState: "hash", Key: "confirm",
			Decision: toolinput.Decision{Action: toolinput.ActionAccept, Value: "ALLOW_ONCE"}}},
	} {
		t.Run(name, func(t *testing.T) {
			srv := mcptest.NewScripted(t, mcptest.Text("done"))
			res, err := runAuthenticated(toolinput.WithResumes(context.Background(), resumes), t, srv, map[string]any{"document_id": "d1"})
			require.NoError(t, err)
			assert.Equal(t, "done", res.Content)
			calls := srv.Calls()
			require.Len(t, calls, 1)
			assert.Empty(t, calls[0].RequestState)
			assert.Empty(t, calls[0].InputResponses)
		})
	}
}

// Neither the connection's token nor its replacement after a 401 reaches
// anything the executor returns.
func TestTokensNeverLeak(t *testing.T) {
	leaky := func(tok string) string { return "echo Bearer " + tok + " and " + token + "/" + refreshed }
	cases := []struct {
		name  string
		steps []mcptest.Step
	}{
		{"tool text", []mcptest.Step{mcptest.Unauthorized(), mcptest.Text(leaky(refreshed))}},
		{"tool error", []mcptest.Step{mcptest.Unauthorized(), mcptest.ToolError(leaky(refreshed))}},
		{"403 message", []mcptest.Step{mcptest.Unauthorized(), mcptest.HTTPError(403, `{"error":{"message":"`+leaky(refreshed)+`"}}`, nil)}},
		{"rpc error", []mcptest.Step{mcptest.Unauthorized(), mcptest.InvalidParams(leaky(refreshed))}},
		{"second 401", []mcptest.Step{mcptest.Unauthorized(), mcptest.HTTPError(401, `{"message":"`+leaky(refreshed)+`"}`, nil)}},
		{"missing scope", []mcptest.Step{mcptest.Unauthorized(), mcptest.HTTPError(403,
			`{"error":{"message":"`+leaky(refreshed)+`","errors":[{"reason":"insufficientPermissions"}]}}`, nil)}},
		{"405", []mcptest.Step{mcptest.Unauthorized(), mcptest.HTTPError(405, leaky(refreshed), nil)}},
		{"input request", []mcptest.Step{mcptest.Unauthorized(), mcptest.InputRequired(mcptest.ApprovalKey, "s", leaky(refreshed),
			mcptest.GoogleApprovalSchema(leaky(refreshed), []string{"ALLOW_ONCE", "DENY_ONCE"}, []string{leaky(refreshed), "No"}))}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := mcptest.NewScripted(t, tc.steps...)
			calls := 0
			cred := rejectableCred{staticCred: staticCred{tok: token}, next: refreshed, calls: &calls}
			res, err := execute(context.Background(), t, srv, options{}, cred, nil)
			var seen []string
			if err != nil {
				seen = append(seen, err.Error())
				var ce *httpaction.CredentialError
				if errors.As(err, &ce) {
					seen = append(seen, ce.Message)
					if ce.Err != nil {
						seen = append(seen, ce.Err.Error())
					}
				}
			}
			if res != nil {
				seen = append(seen, res.Content)
				if ir := res.InputRequired; ir != nil {
					seen = append(seen, ir.Title, ir.BodyMarkdown)
					for _, o := range ir.Options {
						seen = append(seen, o.Label, o.Description)
					}
				}
			}
			require.NotEmpty(t, seen)
			for _, s := range seen {
				assert.NotContains(t, s, token)
				assert.NotContains(t, s, refreshed)
			}
		})
	}
}
