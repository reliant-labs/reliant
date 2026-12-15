package mcptest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Step is one scripted answer. Steps are played in order, each to the next
// request whose JSON-RPC method is the step's Method. Requests no step claims
// (server/discover, initialize, notifications) go to an SDK server with no
// tools, so the handshake is real; a tools/call left with no step gets a
// JSON-RPC error naming that. GET and DELETE always get 405, as Google answers.
type Step struct {
	Method string      // JSON-RPC method this step answers; "" means tools/call
	Status int         // HTTP status; 0 means 200
	Header http.Header // extra response headers
	Body   string      // raw body, sent verbatim; overrides Result and Error
	Result any         // JSON-RPC result, sent in a response carrying the request's id
	Error  *RPCError   // JSON-RPC error, likewise
	SSE    bool        // frame the JSON-RPC response as text/event-stream
	Stall  bool        // never answer: hold the request until the client gives up
	Reset  bool        // close the connection without answering
	// Replay requires the request to replay the last input_required call:
	// the same tool, identical arguments and its requestState echoed, as
	// Google binds requestState to the arguments. A mismatch gets -32602.
	Replay bool

	issuesState string // requestState an InputRequired step hands out
}

// RPCError is a JSON-RPC error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// Replayed returns s requiring a matching replay (Step.Replay).
func (s Step) Replayed() Step { s.Replay = true; return s }

// AsSSE returns s framed as a server-sent event.
func (s Step) AsSSE() Step { s.SSE = true; return s }

// Text completes a call with text content.
func Text(text string) Step {
	return Step{Result: map[string]any{
		"resultType": "complete",
		"content":    []any{map[string]any{"type": "text", "text": text}},
	}}
}

// ToolError completes a call with isError and text content.
func ToolError(text string) Step {
	s := Text(text)
	s.Result.(map[string]any)["isError"] = true
	return s
}

// Denied is Google's answer to a replay the user declined (UserDeniedAction).
func Denied() Step {
	return ToolError("Action canceled. The user declined the confirmation request.")
}

// Oversized completes a call with text content of n bytes.
func Oversized(n int) Step { return Text(strings.Repeat("x", n)) }

// InputRequired pauses a call for one form elicitation, as Google does:
// resultType input_required, inputRequests[key] an elicitation/create in form
// mode, and an opaque requestState to echo on the replay.
func InputRequired(key, state, message string, schema map[string]any) Step {
	return Step{
		Result: map[string]any{
			"resultType": "input_required",
			"inputRequests": map[string]any{key: map[string]any{
				"method": "elicitation/create",
				"params": map[string]any{"mode": "form", "message": message, "requestedSchema": schema},
			}},
			"requestState": state,
		},
		issuesState: state,
	}
}

// ApprovalRequired is Google's approval pause with Google's own example form
// (GoogleExampleApprovalSchema).
func ApprovalRequired(state, message string) Step {
	return InputRequired(ApprovalKey, state, message, GoogleExampleApprovalSchema())
}

// ApprovalKey is the input key of every Google approval.
const ApprovalKey = "approval_choice"

// GoogleApprovalSchema is the requestedSchema of a Google approval: one
// required string property, approval_choice, whose title is the question and
// whose enum and parallel enumNames are the choices.
func GoogleApprovalSchema(title string, values, labels []string) map[string]any {
	return map[string]any{
		"type":     "object",
		"required": []any{ApprovalKey},
		"properties": map[string]any{ApprovalKey: map[string]any{
			"type":      "string",
			"title":     title,
			"enum":      toAny(values),
			"enumNames": toAny(labels),
		}},
	}
}

// GoogleExampleApprovalSchema is the schema of Google's documented
// create_event approval, verbatim: allow once, two "always" scopes, deny.
func GoogleExampleApprovalSchema() map[string]any {
	return GoogleApprovalSchema("Allow Cymbal Agent to use create_event for these recipients?",
		[]string{"ALLOW_ONCE", "ALLOW_AUDIENCE_ALWAYS", "ALLOW_TOOL_ALWAYS", "DENY_ONCE"},
		[]string{"Allow once", "Always allow for these recipients", "Always allow this tool", "Don't allow"})
}

// RPCErr answers with a JSON-RPC error.
func RPCErr(code int, message string) Step {
	return Step{Error: &RPCError{Code: code, Message: message}}
}

// InvalidParams is a -32602 JSON-RPC error.
func InvalidParams(message string) Step { return RPCErr(-32602, message) }

// MissingCapability is Google's -32021 for a confirmation-gated tool called
// by a client that did not declare form elicitation.
func MissingCapability() Step {
	return Step{Error: &RPCError{
		Code: -32021,
		Message: "Action could not be completed. This action requires user confirmation, which this client " +
			"does not support. Use a client that supports form elicitation to perform this action.",
		Data: map[string]any{"requiredCapabilities": map[string]any{"elicitation": map[string]any{"form": map[string]any{}}}},
	}}
}

// HTTPError answers with a raw HTTP status, body and headers.
func HTTPError(status int, body string, header http.Header) Step {
	if header == nil {
		header = http.Header{}
	}
	if header.Get("Content-Type") == "" {
		header.Set("Content-Type", "application/json")
	}
	return Step{Status: status, Body: body, Header: header}
}

// Unauthorized is Google's 401 for a token it does not accept.
func Unauthorized() Step {
	return HTTPError(http.StatusUnauthorized,
		`{"error":{"code":401,"message":"Request had invalid authentication credentials. Expected OAuth 2 access token, login cookie or other valid authentication credential.","status":"UNAUTHENTICATED"}}`,
		http.Header{"Www-Authenticate": {`Bearer realm="https://accounts.google.com/", error="invalid_token"`}})
}

// AttioUnauthorized is Attio's 401, verbatim, for a request with no token.
func AttioUnauthorized() Step {
	return HTTPError(http.StatusUnauthorized,
		`{"statusCode":401,"error":"Unauthorized","message":"The requesting user did not present an authentication token","status_code":401}`,
		http.Header{"Www-Authenticate": {`Bearer error="invalid_token"`}})
}

// InsufficientScope is Google's 403 for a token missing a scope the tool
// needs.
func InsufficientScope(scope string) Step {
	return HTTPError(http.StatusForbidden,
		`{"error":{"code":403,"message":"Request had insufficient authentication scopes.","errors":[{"message":"Insufficient Permission","domain":"global","reason":"insufficientPermissions"}],"status":"PERMISSION_DENIED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"ACCESS_TOKEN_SCOPE_INSUFFICIENT","domain":"googleapis.com"}]}}`,
		http.Header{"Www-Authenticate": {fmt.Sprintf(`Bearer realm="https://accounts.google.com/", error="insufficient_scope", scope=%q`, scope)}})
}

// ServiceNotEnabled is the 403 Google sends when the project has not enabled
// the product's MCP service: a body that starts as a tools dump.
func ServiceNotEnabled() Step {
	return HTTPError(http.StatusForbidden,
		`{"result":{"tools":[{"name":"search_files","description":"Search for files in Google Drive."}]}}`, nil)
}

// RateLimited is a 429 with Retry-After in whole seconds.
func RateLimited(retryAfter time.Duration) Step {
	return HTTPError(http.StatusTooManyRequests,
		`{"error":{"code":429,"message":"Quota exceeded for quota metric 'Requests' and limit 'Requests per day'.","status":"RESOURCE_EXHAUSTED"}}`,
		http.Header{"Retry-After": {strconv.Itoa(int(retryAfter / time.Second))}})
}

// Stall never answers.
func Stall() Step { return Step{Stall: true} }

// Reset closes the connection without answering.
func Reset() Step { return Step{Reset: true} }

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// NewScripted serves steps in order (Step).
func NewScripted(t testing.TB, steps ...Step) *Server {
	t.Helper()
	return start(t, func(done <-chan struct{}) http.Handler {
		return &scripted{steps: steps, fallback: sdkHandler(nil), done: done}
	})
}

type scripted struct {
	fallback http.Handler
	done     <-chan struct{}

	mu        sync.Mutex
	steps     []Step
	next      int
	lastInput *pausedCall
}

type pausedCall struct {
	tool  string
	args  map[string]any
	state string
}

func (sc *scripted) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(r.Body)
	body := buf.Bytes()
	r.Body = readCloser{bytes.NewReader(body)}
	var msg rpcMessage
	_ = json.Unmarshal(body, &msg)

	step, ok := sc.take(msg.Method)
	if !ok {
		if msg.Method == "tools/call" {
			writeRPC(w, Step{Error: &RPCError{Code: -32603, Message: "mcptest: no scripted step left for tools/call"}}, msg.ID)
			return
		}
		sc.fallback.ServeHTTP(w, r)
		return
	}
	switch {
	case step.Stall:
		select {
		case <-r.Context().Done():
		case <-sc.done:
		}
		return
	case step.Reset:
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_ = conn.Close()
				return
			}
		}
		panic(http.ErrAbortHandler)
	}
	if step.Replay {
		if why := sc.replayMismatch(msg); why != "" {
			writeRPC(w, Step{Error: &RPCError{Code: -32602, Message: "mcptest: " + why}}, msg.ID)
			return
		}
	}
	if step.issuesState != "" {
		sc.mu.Lock()
		sc.lastInput = &pausedCall{tool: msg.Params.Name, args: msg.Params.Arguments, state: step.issuesState}
		sc.mu.Unlock()
	}
	writeRPC(w, step, msg.ID)
}

func (sc *scripted) take(method string) (Step, bool) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.next >= len(sc.steps) {
		return Step{}, false
	}
	s := sc.steps[sc.next]
	want := s.Method
	if want == "" {
		want = "tools/call"
	}
	if method != want {
		return Step{}, false
	}
	sc.next++
	return s, true
}

func (sc *scripted) replayMismatch(msg rpcMessage) string {
	sc.mu.Lock()
	paused := sc.lastInput
	sc.mu.Unlock()
	switch {
	case paused == nil:
		return "a replay with no input_required call before it"
	case msg.Params.Name != paused.tool:
		return fmt.Sprintf("the replay calls %q, not %q", msg.Params.Name, paused.tool)
	case msg.Params.RequestState != paused.state:
		return "the replay does not echo the requestState"
	case !reflect.DeepEqual(normalize(msg.Params.Arguments), normalize(paused.args)):
		return "the requestState is bound to other arguments"
	case len(msg.Params.InputResponses) == 0:
		return "the replay carries no inputResponses"
	}
	return ""
}

// normalize treats absent and empty arguments alike.
func normalize(m map[string]any) map[string]any {
	if len(m) == 0 {
		return nil
	}
	return m
}

func writeRPC(w http.ResponseWriter, s Step, id json.RawMessage) {
	for k, vs := range s.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	payload := []byte(s.Body)
	if s.Body == "" {
		resp := map[string]any{"jsonrpc": "2.0", "id": id}
		if len(id) == 0 {
			resp["id"] = nil
		}
		if s.Error != nil {
			resp["error"] = s.Error
		} else {
			resp["result"] = s.Result
		}
		payload, _ = json.Marshal(resp)
	}
	if s.SSE {
		w.Header().Set("Content-Type", "text/event-stream")
		payload = []byte("event: message\ndata: " + string(payload) + "\n\n")
	} else if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json")
	}
	status := s.Status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}

type readCloser struct{ *bytes.Reader }

func (readCloser) Close() error { return nil }
