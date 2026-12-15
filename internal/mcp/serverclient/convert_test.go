package serverclient

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestConvertContent(t *testing.T) {
	res := convertResult(&mcp.CallToolResult{Content: []mcp.Content{
		&mcp.TextContent{Text: "hello"},
		&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "gdrive://file/1", MIMEType: "text/plain", Text: "body"}},
		&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "gdrive://file/2", MIMEType: "application/pdf", Blob: make([]byte, 12)}},
		&mcp.ResourceLink{URI: "https://docs.google.com/d/1", Name: "Budget"},
		&mcp.ImageContent{MIMEType: "image/png", Data: make([]byte, 5)},
		&mcp.AudioContent{MIMEType: "audio/wav", Data: make([]byte, 7)},
	}})
	want := strings.Join([]string{
		"hello",
		"gdrive://file/1\nbody",
		"[binary application/pdf, 12 bytes omitted]",
		"Budget: https://docs.google.com/d/1",
		"[image image/png, 5 bytes omitted]",
		"[audio audio/wav, 7 bytes omitted]",
	}, "\n")
	if res.Text != want {
		t.Errorf("Text =\n%s\nwant\n%s", res.Text, want)
	}
	if res.Truncated || res.IsError || res.Structured != nil {
		t.Errorf("result = %+v", res)
	}
}

func TestConvertStructured(t *testing.T) {
	res := convertResult(&mcp.CallToolResult{StructuredContent: map[string]any{"id": "f1"}})
	if !reflect.DeepEqual(res.Structured, map[string]any{"id": "f1"}) || res.Text != `{"id":"f1"}` {
		t.Errorf("result = %+v", res)
	}
	// A non-object structuredContent is not Structured, but is still read.
	res = convertResult(&mcp.CallToolResult{StructuredContent: []any{"a"}})
	if res.Structured != nil || res.Text != `["a"]` {
		t.Errorf("result = %+v", res)
	}
}

func TestConvertErrorPassesThrough(t *testing.T) {
	res := convertResult(&mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "  Action canceled.  "}}})
	if !res.IsError || res.Text != "  Action canceled.  " {
		t.Errorf("result = %+v", res)
	}
}

func TestConvertTruncates(t *testing.T) {
	long := strings.Repeat("é", MaxTextChars) // 2 bytes a rune
	res := convertResult(&mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: long}}})
	if !res.Truncated {
		t.Fatal("not truncated")
	}
	shown, note, ok := strings.Cut(res.Text, "…(truncated:")
	if !ok || len(shown) != MaxTextChars || !strings.Contains(note, "of 60000 characters") {
		t.Errorf("shown %d bytes, note %q", len(shown), note)
	}
	if !strings.HasSuffix(shown, "é") {
		t.Error("cut splits a rune")
	}
	res = convertResult(&mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.Repeat("a", MaxTextChars)}}})
	if res.Truncated {
		t.Error("text at the bound was truncated")
	}
}

func TestConvertInputRequests(t *testing.T) {
	// Decoded from the wire, as the client sees them (the sampling and roots
	// types are deprecated in the SDK).
	var requests mcp.InputRequestMap
	if err := requests.UnmarshalJSON([]byte(`{
		"z_roots": {"method": "roots/list", "params": {}},
		"approval_choice": {"method": "elicitation/create", "params": {"message": "Share?", "requestedSchema": {"type": "object"}}},
		"sample": {"method": "sampling/createMessage", "params": {"messages": [], "maxTokens": 10}}
	}`)); err != nil {
		t.Fatal(err)
	}
	res := convertResult(&mcp.CallToolResult{RequestState: "s1", InputRequests: requests})
	want := []InputRequest{
		{Key: "approval_choice", Mode: "form", Message: "Share?", Schema: map[string]any{"type": "object"}},
		{Key: "sample", Mode: "sampling/createMessage"},
		{Key: "z_roots", Mode: "roots/list"},
	}
	if !reflect.DeepEqual(res.InputNeeded, want) || res.RequestState != "s1" {
		t.Errorf("result = %+v", res)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	cases := map[string]time.Duration{
		"":                              0,
		"7":                             7 * time.Second,
		"-3":                            0,
		"soon":                          0,
		"Wed, 02 Dec 2026 10:00:30 GMT": 30 * time.Second,
		"Wed, 02 Dec 2026 09:00:00 GMT": 0,
	}
	for in, want := range cases {
		if got := parseRetryAfter(in, now); got != want {
			t.Errorf("parseRetryAfter(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestVendorMessage(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   string
	}{
		{403, `{"error":{"code":403,"message":"Nope."}}`, "Nope."},
		{401, `{"statusCode":401,"error":"Unauthorized","message":"No token"}`, "No token"},
		{400, `{"error":"invalid_request","error_description":"bad"}`, "bad"},
		{400, `{"error":"invalid_request"}`, "invalid_request"},
		{502, "upstream down\nmore", "upstream down"},
		{500, "<html>oops</html>", "Internal Server Error"},
		{405, "", "Method Not Allowed"},
	}
	for _, tc := range cases {
		if got := vendorMessage(tc.status, tc.body); got != tc.want {
			t.Errorf("vendorMessage(%d, %q) = %q, want %q", tc.status, tc.body, got, tc.want)
		}
	}
}
