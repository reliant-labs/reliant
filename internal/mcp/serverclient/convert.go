package serverclient

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MaxTextChars bounds the text an agent sees of a result: httpaction's bound
// (maxContentChars), mirrored here because this package imports nothing of
// internal/integrations.
const MaxTextChars = 30000

// convertResult maps an SDK tool result to a Result (§3.3).
func convertResult(res *mcp.CallToolResult) *Result {
	out := &Result{IsError: res.IsError, RequestState: res.RequestState}
	if len(res.InputRequests) > 0 {
		out.InputNeeded = convertInputRequests(res.InputRequests)
		return out
	}
	parts := make([]string, 0, len(res.Content))
	for _, c := range res.Content {
		if s := contentText(c); s != "" {
			parts = append(parts, s)
		}
	}
	if m, ok := asObject(res.StructuredContent); ok {
		out.Structured = m
	}
	text := strings.Join(parts, "\n")
	if text == "" && res.StructuredContent != nil {
		// A server that sends only structuredContent still owes the agent
		// something to read.
		if b, err := json.Marshal(res.StructuredContent); err == nil {
			text = string(b)
		}
	}
	out.Text, out.Truncated = truncateText(text)
	return out
}

func contentText(c mcp.Content) string {
	switch v := c.(type) {
	case *mcp.TextContent:
		return v.Text
	case *mcp.EmbeddedResource:
		r := v.Resource
		if r == nil {
			return ""
		}
		if r.Blob != nil {
			return binaryMarker("binary", r.MIMEType, len(r.Blob))
		}
		if r.URI == "" {
			return r.Text
		}
		return r.URI + "\n" + r.Text
	case *mcp.ResourceLink:
		name := v.Name
		if name == "" {
			name = v.Title
		}
		if name == "" {
			return v.URI
		}
		return name + ": " + v.URI
	case *mcp.ImageContent:
		return binaryMarker("image", v.MIMEType, len(v.Data))
	case *mcp.AudioContent:
		return binaryMarker("audio", v.MIMEType, len(v.Data))
	default:
		return fmt.Sprintf("[%T content omitted]", c)
	}
}

func binaryMarker(kind, mime string, n int) string {
	if mime == "" {
		mime = "application/octet-stream"
	}
	return fmt.Sprintf("[%s %s, %d bytes omitted]", kind, mime, n)
}

// convertInputRequests lists the server's input requests in key order, so a
// result reads the same on every replay.
func convertInputRequests(m mcp.InputRequestMap) []InputRequest {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]InputRequest, 0, len(keys))
	for _, k := range keys {
		ir := InputRequest{Key: k}
		switch p := m[k].(type) {
		case *mcp.ElicitParams:
			ir.Mode = p.Mode
			ir.Message = p.Message
			ir.Schema, _ = asObject(p.RequestedSchema)
			if ir.Mode == "" {
				// A schema with no mode is a form (the SDK infers the same).
				ir.Mode = "form"
				if p.URL != "" {
					ir.Mode = "url"
				}
			}
		default:
			// Sampling or roots: Reliant fulfils neither, so the caller only
			// needs to know what was asked, by its wire method.
			ir.Mode = wireMethod(k, p)
		}
		out = append(out, ir)
	}
	return out
}

// wireMethod is the JSON-RPC method an input request is sent as.
func wireMethod(key string, ir mcp.InputRequest) string {
	b, err := mcp.InputRequestMap{key: ir}.MarshalJSON()
	if err == nil {
		var wire map[string]struct {
			Method string `json:"method"`
		}
		if json.Unmarshal(b, &wire) == nil && wire[key].Method != "" {
			return wire[key].Method
		}
	}
	return fmt.Sprintf("%T", ir)
}

// asObject returns v as a JSON object, round-tripping a typed value.
func asObject(v any) (map[string]any, bool) {
	switch t := v.(type) {
	case nil:
		return nil, false
	case map[string]any:
		return t, true
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, false
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil || m == nil {
		return nil, false
	}
	return m, true
}

// truncateText bounds text as httpaction does, saying in words what was cut so
// the agent narrows the request instead of reasoning over a cut document.
func truncateText(text string) (string, bool) {
	if len(text) <= MaxTextChars {
		return text, false
	}
	cut := cutAt(text, MaxTextChars)
	return cut + fmt.Sprintf("…(truncated: the first %d of %d characters are shown; the rest was dropped. "+
		"Narrow the request to read the rest.)", len(cut), len(text)), true
}

// cutAt returns at most n bytes of s, never splitting a rune.
func cutAt(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
