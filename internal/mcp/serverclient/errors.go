package serverclient

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
)

type mcpWireError = jsonrpc.Error

// sdkSentinels are the SDK's own transport errors (internal/jsonrpc2), which
// wrap a failure but were never sent by the server. They are package-internal
// values, so they are known by code and message.
var sdkSentinels = map[int64]string{
	-32001: "unknown error",
	-32003: "client is closing",
	-32004: "server is closing",
	-32005: "rejected by transport",
}

// serverRPCError finds the JSON-RPC error the server sent in err's tree,
// skipping the SDK's own sentinels.
func serverRPCError(err error) *mcpWireError {
	if err == nil {
		return nil
	}
	if w, ok := err.(*mcpWireError); ok && w != nil {
		if msg, sentinel := sdkSentinels[w.Code]; !sentinel || msg != w.Message {
			return w
		}
	}
	switch u := err.(type) {
	case interface{ Unwrap() error }:
		return serverRPCError(u.Unwrap())
	case interface{ Unwrap() []error }:
		for _, e := range u.Unwrap() {
			if w := serverRPCError(e); w != nil {
				return w
			}
		}
	}
	return nil
}

// Error is a transport or protocol failure with what §3.4 needs to classify it.
type Error struct {
	Status     int // HTTP status of the failing response when it was not 2xx, 0 if none
	RPCCode    int // JSON-RPC error code, 0 if none
	Message    string
	BodyPrefix string // at most 2 KiB, for classification only
	RetryAfter time.Duration
	AuthHeader string // WWW-Authenticate

	// cause is the SDK's error (with ctx.Err() joined on a timeout or a
	// cancellation), so errors.Is(err, context.DeadlineExceeded) holds.
	cause error
}

func (e *Error) Error() string {
	switch {
	case e.Status != 0 && e.RPCCode != 0:
		return fmt.Sprintf("mcp server: HTTP %d, JSON-RPC error %d: %s", e.Status, e.RPCCode, e.Message)
	case e.Status != 0:
		return fmt.Sprintf("mcp server: HTTP %d: %s", e.Status, e.Message)
	case e.RPCCode != 0:
		return fmt.Sprintf("mcp server: JSON-RPC error %d: %s", e.RPCCode, e.Message)
	default:
		return "mcp server: " + e.Message
	}
}

func (e *Error) Unwrap() error { return e.cause }

// vendorMessage is the human message of a non-2xx response body: Google's
// {"error":{"message"}}, a flat {"message"} (Attio), an OAuth
// error_description, else the body's first line, else the status text.
func vendorMessage(status int, body string) string {
	var doc map[string]any
	if json.Unmarshal([]byte(body), &doc) == nil {
		if inner, ok := doc["error"].(map[string]any); ok {
			if m, ok := inner["message"].(string); ok && m != "" {
				return m
			}
		}
		for _, k := range []string{"message", "error_description", "error"} {
			if m, ok := doc[k].(string); ok && m != "" {
				return m
			}
		}
	}
	text := strings.TrimSpace(body)
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = strings.TrimSpace(text[:i])
	}
	if text != "" && !strings.HasPrefix(text, "{") && !strings.HasPrefix(text, "<") {
		return cutAt(text, 200)
	}
	return http.StatusText(status)
}
