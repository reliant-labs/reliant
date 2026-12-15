// Package mcptest is a fake hosted MCP server for tests: a streamable-HTTP
// endpoint over TLS that records every request. NewServer wraps the SDK's own
// stateless server; NewScripted plays raw responses for what the SDK server
// will not produce (Google's input_required elicitation, a missing-scope 403,
// a 429 with Retry-After, a stall, ...).
//
// Test-only by intent: only _test.go files import it.
//
//forge:exclude-contract: test support: a fake MCP server for _test.go files; it serves, it calls nothing out
package mcptest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Tool is one tool NewServer serves.
type Tool struct {
	Name        string
	Description string
	InputSchema map[string]any // nil: {"type":"object"}
	Annotations *mcp.ToolAnnotations
	// Handler answers a call; nil returns the arguments as JSON text.
	Handler func(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error)
}

// Request is one HTTP request the server received, with its JSON-RPC parts
// decoded.
type Request struct {
	HTTPMethod     string
	Header         http.Header
	Authorization  string
	AcceptLanguage string
	Body           []byte

	Method         string         // JSON-RPC method
	Meta           map[string]any // params._meta
	Tool           string         // params.name of a tools/call
	Arguments      map[string]any // params.arguments of a tools/call
	RequestState   string         // params.requestState
	InputResponses map[string]any // params.inputResponses
}

// Server is a running fake MCP server, closed when the test ends.
type Server struct {
	// URL is the MCP endpoint.
	URL string

	srv  *httptest.Server
	done chan struct{}

	mu   sync.Mutex
	reqs []Request
}

// Client returns an HTTP client that trusts the server's TLS certificate.
func (s *Server) Client() *http.Client { return s.srv.Client() }

// Requests returns every request received so far, in order.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.reqs...)
}

// Calls returns the tools/call requests received so far, in order.
func (s *Server) Calls() []Request {
	var out []Request
	for _, r := range s.Requests() {
		if r.Method == "tools/call" {
			out = append(out, r)
		}
	}
	return out
}

// NewServer serves tools through the SDK's stateless streamable-HTTP handler.
func NewServer(t testing.TB, tools ...Tool) *Server {
	t.Helper()
	h := sdkHandler(tools)
	return start(t, func(<-chan struct{}) http.Handler { return h })
}

func sdkHandler(tools []Tool) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "mcptest", Version: "1.0.0"}, nil)
	for _, tool := range tools {
		schema := tool.InputSchema
		if schema == nil {
			schema = map[string]any{"type": "object"}
		}
		handler := tool.Handler
		server.AddTool(&mcp.Tool{Name: tool.Name, Description: tool.Description, InputSchema: schema, Annotations: tool.Annotations},
			func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				args := map[string]any{}
				if len(req.Params.Arguments) > 0 {
					if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
						return nil, err
					}
				}
				if handler == nil {
					b, _ := json.Marshal(args)
					return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}, nil
				}
				return handler(ctx, args)
			})
	}
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true})
}

// start serves the handler newHandler builds; done closes when the test ends.
func start(t testing.TB, newHandler func(done <-chan struct{}) http.Handler) *Server {
	s := &Server{done: make(chan struct{})}
	h := newHandler(s.done)
	s.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(body))
		s.record(r, body)
		h.ServeHTTP(w, r)
	}))
	// A client that closes a pooled connection mid-handshake is not news.
	s.srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.srv.StartTLS()
	s.URL = s.srv.URL + "/mcp/v1"
	t.Cleanup(func() {
		close(s.done) // release stalled handlers before Close waits on them
		s.srv.Close()
	})
	return s
}

func (s *Server) record(r *http.Request, body []byte) {
	rec := Request{
		HTTPMethod:     r.Method,
		Header:         r.Header.Clone(),
		Authorization:  r.Header.Get("Authorization"),
		AcceptLanguage: r.Header.Get("Accept-Language"),
		Body:           body,
	}
	var msg rpcMessage
	if json.Unmarshal(body, &msg) == nil {
		rec.Method = msg.Method
		rec.Meta = msg.Params.Meta
		rec.Tool = msg.Params.Name
		rec.Arguments = msg.Params.Arguments
		rec.RequestState = msg.Params.RequestState
		rec.InputResponses = msg.Params.InputResponses
	}
	s.mu.Lock()
	s.reqs = append(s.reqs, rec)
	s.mu.Unlock()
}

type rpcMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		Meta           map[string]any `json:"_meta"`
		Name           string         `json:"name"`
		Arguments      map[string]any `json:"arguments"`
		RequestState   string         `json:"requestState"`
		InputResponses map[string]any `json:"inputResponses"`
	} `json:"params"`
}
