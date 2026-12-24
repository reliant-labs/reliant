package mcpaction

import (
	"net/http"
	"strings"
	"testing"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// paramCred is a connection with params.
type paramCred struct{ params map[string]string }

func (c paramCred) ConnectionID() string      { return "conn_ws" }
func (c paramCred) Params() map[string]string { return c.params }
func (c paramCred) Scrub(s string) string     { return s }
func (c paramCred) Apply(*http.Request) error { return nil }

// A templated mcp.url is rendered with the call's connection params; a
// literal one is used as is, with or without a connection.
func TestEndpointRendersTheConnectionsURL(t *testing.T) {
	tmpl := &reliantv1.McpBackend{Url: "https://app.example.com/mcp/w/{{ connection.params.workspace }}"}
	ep, err := endpoint(tmpl, paramCred{params: map[string]string{"workspace": "ws_1"}})
	if err != nil || ep.URL != "https://app.example.com/mcp/w/ws_1" {
		t.Fatalf("endpoint = %q, %v", ep.URL, err)
	}
	if _, err := endpoint(tmpl, nil); err == nil || !strings.Contains(err.Error(), "no connection") {
		t.Errorf("a templated url with no credential: want an error, got %v", err)
	}
	if _, err := endpoint(tmpl, paramCred{}); err == nil || !strings.Contains(err.Error(), "workspace") {
		t.Errorf("a connection without the param: want an error naming it, got %v", err)
	}
	literal := &reliantv1.McpBackend{Url: "https://app.example.com/mcp"}
	if ep, err := endpoint(literal, nil); err != nil || ep.URL != literal.GetUrl() {
		t.Errorf("a literal url: %q, %v", ep.URL, err)
	}
}
