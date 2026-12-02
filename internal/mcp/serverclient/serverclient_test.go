package serverclient_test

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/reliant-labs/reliant/internal/mcp/serverclient"
	"github.com/reliant-labs/reliant/internal/mcp/serverclient/mcptest"
)

const token = "ya29.secret-token"

type bearer string

func (b bearer) Apply(r *http.Request) error {
	r.Header.Set("Authorization", "Bearer "+string(b))
	return nil
}

func endpoint(srv *mcptest.Server) serverclient.Endpoint {
	return serverclient.Endpoint{
		URL:            srv.URL,
		Elicitation:    true,
		Timeout:        10 * time.Second,
		ClientVersion:  "1.2.3",
		AcceptLanguage: "es-419, es;q=0.9",
	}
}

func call(t *testing.T, srv *mcptest.Server, ep serverclient.Endpoint, req serverclient.CallRequest) (*serverclient.Result, error) {
	t.Helper()
	return serverclient.New(srv.Client().Transport).Call(context.Background(), ep, bearer(token), req)
}

// assertNoStandaloneGET checks the client never opened the standalone SSE
// stream, which Google answers with 405.
func assertNoStandaloneGET(t *testing.T, srv *mcptest.Server) {
	t.Helper()
	for _, r := range srv.Requests() {
		if r.HTTPMethod != http.MethodPost {
			t.Errorf("client sent %s; want only POST", r.HTTPMethod)
		}
	}
}

func TestCallAgainstSDKServer(t *testing.T) {
	srv := mcptest.NewServer(t, mcptest.Tool{
		Name: "search_files",
		Handler: func(_ context.Context, args map[string]any) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{
				Content:           []mcp.Content{&mcp.TextContent{Text: "found " + args["query"].(string)}},
				StructuredContent: map[string]any{"files": []any{"a", "b"}},
			}, nil
		},
	})
	res, err := call(t, srv, endpoint(srv), serverclient.CallRequest{Tool: "search_files", Arguments: map[string]any{"query": "budget"}})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if res.Text != "found budget" || res.IsError || len(res.InputNeeded) != 0 {
		t.Fatalf("result = %+v", res)
	}
	if !reflect.DeepEqual(res.Structured, map[string]any{"files": []any{"a", "b"}}) {
		t.Errorf("Structured = %v", res.Structured)
	}
	for _, r := range srv.Requests() {
		if r.Authorization != "Bearer "+token {
			t.Errorf("%s request Authorization = %q", r.Method, r.Authorization)
		}
		if r.AcceptLanguage != "es-419, es;q=0.9" {
			t.Errorf("%s request Accept-Language = %q", r.Method, r.AcceptLanguage)
		}
	}
	calls := srv.Calls()
	if len(calls) != 1 {
		t.Fatalf("tools/call requests = %d, want 1", len(calls))
	}
	meta := calls[0].Meta
	if got := meta["io.modelcontextprotocol/clientInfo"]; !reflect.DeepEqual(got, map[string]any{"name": "Reliant", "version": "1.2.3"}) {
		t.Errorf("clientInfo = %v", got)
	}
	if got := meta["io.modelcontextprotocol/clientCapabilities"]; !reflect.DeepEqual(got, map[string]any{"elicitation": map[string]any{"form": map[string]any{}}}) {
		t.Errorf("clientCapabilities = %v, want exactly form elicitation", got)
	}
	if got := meta["io.modelcontextprotocol/protocolVersion"]; got != "2026-07-28" {
		t.Errorf("protocolVersion = %v", got)
	}
	assertNoStandaloneGET(t, srv)
}

func TestCallWithoutElicitationAdvertisesNone(t *testing.T) {
	srv := mcptest.NewServer(t, mcptest.Tool{Name: "read_doc"})
	ep := endpoint(srv)
	ep.Elicitation = false
	if _, err := call(t, srv, ep, serverclient.CallRequest{Tool: "read_doc"}); err != nil {
		t.Fatalf("Call: %v", err)
	}
	caps, _ := srv.Calls()[0].Meta["io.modelcontextprotocol/clientCapabilities"].(map[string]any)
	if len(caps) != 0 {
		t.Errorf("clientCapabilities = %v, want none", caps)
	}
}

func TestListTools(t *testing.T) {
	srv := mcptest.NewServer(t,
		mcptest.Tool{Name: "search_files", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		mcptest.Tool{Name: "create_file"})
	tools, err := serverclient.New(srv.Client().Transport).ListTools(context.Background(), endpoint(srv), bearer(token))
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	var names []string
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	if !reflect.DeepEqual(names, []string{"create_file", "search_files"}) && !reflect.DeepEqual(names, []string{"search_files", "create_file"}) {
		t.Errorf("tools = %v", names)
	}
}

func TestCallUnknownToolOnSDKServer(t *testing.T) {
	srv := mcptest.NewServer(t, mcptest.Tool{Name: "read_doc"})
	_, err := call(t, srv, endpoint(srv), serverclient.CallRequest{Tool: "nope"})
	var e *serverclient.Error
	if !errors.As(err, &e) || e.RPCCode != -32602 || !strings.Contains(e.Message, "nope") {
		t.Fatalf("err = %#v, want a -32602 *Error naming the tool", err)
	}
}

// TestErrorTable plays every signal of the design's error table (§3.4) and
// checks the call surfaces what mcpaction classifies it by.
func TestErrorTable(t *testing.T) {
	longBody := `{"error":{"message":"` + strings.Repeat("y", 5000) + `"}}`
	cases := []struct {
		name  string
		step  mcptest.Step
		ep    func(*serverclient.Endpoint)
		check func(t *testing.T, res *serverclient.Result, err error)
	}{
		{name: "401", step: mcptest.Unauthorized(), check: wantErr(func(t *testing.T, e *serverclient.Error) {
			if e.Status != 401 || !strings.Contains(e.AuthHeader, `error="invalid_token"`) ||
				!strings.HasPrefix(e.Message, "Request had invalid authentication credentials") {
				t.Errorf("error = %+v", e)
			}
		})},
		{name: "401 attio", step: mcptest.AttioUnauthorized(), check: wantErr(func(t *testing.T, e *serverclient.Error) {
			if e.Status != 401 || e.Message != "The requesting user did not present an authentication token" {
				t.Errorf("error = %+v", e)
			}
		})},
		{name: "403 insufficient scope", step: mcptest.InsufficientScope("https://www.googleapis.com/auth/drive"),
			check: wantErr(func(t *testing.T, e *serverclient.Error) {
				if e.Status != 403 || !strings.Contains(e.BodyPrefix, "ACCESS_TOKEN_SCOPE_INSUFFICIENT") ||
					!strings.Contains(e.BodyPrefix, "insufficientPermissions") ||
					!strings.Contains(e.AuthHeader, `error="insufficient_scope"`) {
					t.Errorf("error = %+v", e)
				}
			})},
		{name: "403 service not enabled", step: mcptest.ServiceNotEnabled(), check: wantErr(func(t *testing.T, e *serverclient.Error) {
			if e.Status != 403 || !strings.HasPrefix(e.BodyPrefix, `{"result":{"tools":`) {
				t.Errorf("error = %+v", e)
			}
		})},
		{name: "403 other", step: mcptest.HTTPError(403, `{"error":{"code":403,"message":"The user does not have access to this file."}}`, nil),
			check: wantErr(func(t *testing.T, e *serverclient.Error) {
				if e.Status != 403 || e.Message != "The user does not have access to this file." {
					t.Errorf("error = %+v", e)
				}
			})},
		{name: "404", step: mcptest.HTTPError(404, `{"error":{"code":404,"message":"File not found: abc."}}`, nil),
			check: wantErr(func(t *testing.T, e *serverclient.Error) {
				if e.Status != 404 || e.Message != "File not found: abc." {
					t.Errorf("error = %+v", e)
				}
			})},
		{name: "405", step: mcptest.HTTPError(405, "", nil), check: wantErr(func(t *testing.T, e *serverclient.Error) {
			if e.Status != 405 || e.Message != "Method Not Allowed" {
				t.Errorf("error = %+v", e)
			}
		})},
		{name: "400 protocol", step: mcptest.HTTPError(400, "bad request: missing _meta\n", http.Header{"Content-Type": {"text/plain"}}),
			check: wantErr(func(t *testing.T, e *serverclient.Error) {
				if e.Status != 400 || e.Message != "bad request: missing _meta" {
					t.Errorf("error = %+v", e)
				}
			})},
		{name: "redirect is not followed", step: mcptest.HTTPError(302, "", http.Header{"Location": {"https://evil.example/mcp"}}),
			check: wantErr(func(t *testing.T, e *serverclient.Error) {
				if e.Status != 302 {
					t.Errorf("error = %+v", e)
				}
			})},
		{name: "429 with Retry-After", step: mcptest.RateLimited(7 * time.Second), check: wantErr(func(t *testing.T, e *serverclient.Error) {
			if e.Status != 429 || e.RetryAfter != 7*time.Second || !strings.HasPrefix(e.Message, "Quota exceeded") {
				t.Errorf("error = %+v", e)
			}
		})},
		{name: "503", step: mcptest.HTTPError(503, `{"error":{"code":503,"message":"The service is currently unavailable."}}`, nil),
			check: wantErr(func(t *testing.T, e *serverclient.Error) {
				if e.Status != 503 || e.Message != "The service is currently unavailable." {
					t.Errorf("error = %+v", e)
				}
			})},
		{name: "timeout", step: mcptest.Stall(), ep: func(ep *serverclient.Endpoint) { ep.Timeout = 300 * time.Millisecond },
			check: wantErr(func(t *testing.T, e *serverclient.Error) {
				if e.Status != 0 || !errors.Is(e, context.DeadlineExceeded) || !strings.Contains(e.Message, "300ms") {
					t.Errorf("error = %+v (cause %v)", e, errors.Unwrap(e))
				}
			})},
		{name: "reset", step: mcptest.Reset(), check: wantErr(func(t *testing.T, e *serverclient.Error) {
			if e.Status != 0 || e.RPCCode != 0 || e.Message == "" || errors.Unwrap(e) == nil {
				t.Errorf("error = %+v", e)
			}
		})},
		{name: "-32021 missing capability", step: mcptest.MissingCapability(), check: wantErr(func(t *testing.T, e *serverclient.Error) {
			if e.RPCCode != -32021 || !strings.Contains(e.Message, "form elicitation") {
				t.Errorf("error = %+v", e)
			}
		})},
		{name: "-32602 invalid params", step: mcptest.InvalidParams("Invalid arguments: documentId is required"),
			check: wantErr(func(t *testing.T, e *serverclient.Error) {
				if e.RPCCode != -32602 || e.Message != "Invalid arguments: documentId is required" {
					t.Errorf("error = %+v", e)
				}
			})},
		{name: "isError", step: mcptest.ToolError("Drive says no: quota"), check: func(t *testing.T, res *serverclient.Result, err error) {
			if err != nil || !res.IsError || res.Text != "Drive says no: quota" {
				t.Errorf("res = %+v, err = %v", res, err)
			}
		}},
		{name: "input required", step: mcptest.ApprovalRequired("state-1", "**Budget** will be shared"), check: func(t *testing.T, res *serverclient.Result, err error) {
			if err != nil {
				t.Fatalf("Call: %v", err)
			}
			if len(res.InputNeeded) != 1 || res.RequestState != "state-1" || res.IsError || res.Text != "" {
				t.Fatalf("res = %+v", res)
			}
			in := res.InputNeeded[0]
			if in.Key != "approval_choice" || in.Mode != "form" || in.Message != "**Budget** will be shared" {
				t.Errorf("input request = %+v", in)
			}
			key, _, choices, ok := serverclient.ParseFormChoice(in.Schema)
			if !ok || key != "approval_choice" || len(choices) != 4 {
				t.Errorf("ParseFormChoice(%v) = %q, %v, %v", in.Schema, key, choices, ok)
			}
		}},
		{name: "SSE framing", step: mcptest.Text("framed").AsSSE(), check: func(t *testing.T, res *serverclient.Result, err error) {
			if err != nil || res.Text != "framed" {
				t.Errorf("res = %+v, err = %v", res, err)
			}
		}},
		{name: "oversized body", step: mcptest.Oversized(4096), ep: func(ep *serverclient.Endpoint) { ep.MaxResponseBytes = 1024 },
			check: wantErr(func(t *testing.T, e *serverclient.Error) {
				if !strings.Contains(e.Message, "exceeded 1024 bytes") {
					t.Errorf("error = %+v", e)
				}
			})},
		{name: "body prefix is capped", step: mcptest.HTTPError(403, longBody, nil), check: wantErr(func(t *testing.T, e *serverclient.Error) {
			if e.Status != 403 || len(e.BodyPrefix) != 2048 {
				t.Errorf("status %d, body prefix %d bytes, want 403 and 2048", e.Status, len(e.BodyPrefix))
			}
		})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := mcptest.NewScripted(t, tc.step)
			ep := endpoint(srv)
			if tc.ep != nil {
				tc.ep(&ep)
			}
			res, err := call(t, srv, ep, serverclient.CallRequest{Tool: "update_doc", Arguments: map[string]any{"documentId": "d1"}})
			if err != nil && strings.Contains(err.Error(), token) {
				t.Errorf("error leaks the token: %v", err)
			}
			tc.check(t, res, err)
			assertNoStandaloneGET(t, srv)
		})
	}
}

func wantErr(check func(*testing.T, *serverclient.Error)) func(*testing.T, *serverclient.Result, error) {
	return func(t *testing.T, res *serverclient.Result, err error) {
		t.Helper()
		var e *serverclient.Error
		if !errors.As(err, &e) {
			t.Fatalf("Call = %+v, %v; want a *serverclient.Error", res, err)
		}
		check(t, e)
	}
}

func TestUnauthorizedThenOK(t *testing.T) {
	srv := mcptest.NewScripted(t, mcptest.Unauthorized(), mcptest.Text("ok"))
	ep := endpoint(srv)
	req := serverclient.CallRequest{Tool: "read_doc", Arguments: map[string]any{"documentId": "d1"}}
	_, err := call(t, srv, ep, req)
	var e *serverclient.Error
	if !errors.As(err, &e) || e.Status != 401 {
		t.Fatalf("first call err = %v, want a 401 *Error", err)
	}
	res, err := call(t, srv, ep, req)
	if err != nil || res.Text != "ok" {
		t.Fatalf("second call = %+v, %v", res, err)
	}
}

func TestElicitationReplay(t *testing.T) {
	args := map[string]any{"documentId": "d1", "requests": []any{map[string]any{"insertText": map[string]any{"text": "hi"}}}}
	approve := map[string]serverclient.InputResponse{
		"approval_choice": {Action: "accept", Content: map[string]any{"approval_choice": "ALLOW_ONCE"}},
	}

	t.Run("matching replay completes", func(t *testing.T) {
		srv := mcptest.NewScripted(t, mcptest.ApprovalRequired("opaque-state", "Insert text"), mcptest.Text("updated").Replayed())
		ep := endpoint(srv)
		first, err := call(t, srv, ep, serverclient.CallRequest{Tool: "update_doc", Arguments: args})
		if err != nil || len(first.InputNeeded) != 1 {
			t.Fatalf("first call = %+v, %v", first, err)
		}
		res, err := call(t, srv, ep, serverclient.CallRequest{Tool: "update_doc", Arguments: args,
			RequestState: first.RequestState, InputResponses: approve})
		if err != nil || res.Text != "updated" || len(res.InputNeeded) != 0 {
			t.Fatalf("replay = %+v, %v", res, err)
		}
		replay := srv.Calls()[1]
		if replay.RequestState != "opaque-state" {
			t.Errorf("replay requestState = %q", replay.RequestState)
		}
		want := map[string]any{"approval_choice": map[string]any{"action": "accept", "content": map[string]any{"approval_choice": "ALLOW_ONCE"}}}
		if !reflect.DeepEqual(replay.InputResponses, want) {
			t.Errorf("replay inputResponses = %v, want %v", replay.InputResponses, want)
		}
		if _, nested := replay.Meta["inputResponses"]; nested {
			t.Error("inputResponses nested in _meta; Google wants them in params")
		}
	})

	t.Run("replay with other arguments is refused", func(t *testing.T) {
		srv := mcptest.NewScripted(t, mcptest.ApprovalRequired("opaque-state", "Insert text"), mcptest.Text("updated").Replayed())
		ep := endpoint(srv)
		if _, err := call(t, srv, ep, serverclient.CallRequest{Tool: "update_doc", Arguments: args}); err != nil {
			t.Fatal(err)
		}
		_, err := call(t, srv, ep, serverclient.CallRequest{Tool: "update_doc", Arguments: map[string]any{"documentId": "other"},
			RequestState: "opaque-state", InputResponses: approve})
		var e *serverclient.Error
		if !errors.As(err, &e) || e.RPCCode != -32602 {
			t.Fatalf("err = %v, want -32602", err)
		}
	})

	t.Run("denied replay is a tool error", func(t *testing.T) {
		srv := mcptest.NewScripted(t, mcptest.ApprovalRequired("opaque-state", "Insert text"), mcptest.Denied().Replayed())
		ep := endpoint(srv)
		if _, err := call(t, srv, ep, serverclient.CallRequest{Tool: "update_doc", Arguments: args}); err != nil {
			t.Fatal(err)
		}
		res, err := call(t, srv, ep, serverclient.CallRequest{Tool: "update_doc", Arguments: args, RequestState: "opaque-state",
			InputResponses: map[string]serverclient.InputResponse{"approval_choice": {Action: "accept", Content: map[string]any{"approval_choice": "DENY_ONCE"}}}})
		if err != nil || !res.IsError || !strings.Contains(res.Text, "declined") {
			t.Fatalf("replay = %+v, %v", res, err)
		}
	})
}

type failingAuth struct{ err error }

func (f failingAuth) Apply(*http.Request) error { return f.err }

func TestAuthorizerErrorIsReturnedAndNothingIsSent(t *testing.T) {
	errPinned := errors.New("credential is pinned to another host")
	srv := mcptest.NewServer(t, mcptest.Tool{Name: "read_doc"})
	_, err := serverclient.New(srv.Client().Transport).Call(context.Background(), endpoint(srv), failingAuth{errPinned},
		serverclient.CallRequest{Tool: "read_doc"})
	if !errors.Is(err, errPinned) {
		t.Fatalf("err = %v, want the authorizer's error", err)
	}
	var e *serverclient.Error
	if errors.As(err, &e) {
		t.Errorf("err is a *serverclient.Error (%+v); an authorizer failure is not the server's", e)
	}
	if n := len(srv.Requests()); n != 0 {
		t.Errorf("server received %d requests", n)
	}
}

func TestScriptedServerAnswersGETWith405(t *testing.T) {
	srv := mcptest.NewScripted(t)
	resp, err := srv.Client().Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET status = %d, want 405", resp.StatusCode)
	}
}

func TestEndpointWithoutURL(t *testing.T) {
	if _, err := serverclient.New(nil).Call(context.Background(), serverclient.Endpoint{}, nil, serverclient.CallRequest{Tool: "x"}); err == nil {
		t.Fatal("Call with no URL succeeded")
	}
}
