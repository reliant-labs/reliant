// Package serverclient calls a vendor's hosted MCP server from the Reliant
// server (the worker or the api server), never from the daemon. It is
// vendor-neutral and manifest-neutral: it owns the transport, one call, result
// conversion, parsing an elicitation form's choices, and typed errors. Mapping
// those outcomes to tool results is the caller's job (mcpaction).
//
// There is one MCP session per call, so no state or credential outlives it.
// The package speaks streamable HTTP only: it must never start a process
// (TOOL_PLACEMENT.md §4.2; importguard_test.go enforces it).
//
//forge:exclude-contract: MCP protocol client over streamable HTTP with a pinned New(http.RoundTripper) API (design §3.2); its fake is the mcptest server, and consumers declare the narrow interface they take
package serverclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// DefaultTimeout bounds a call whose Endpoint sets no Timeout.
	DefaultTimeout = 60 * time.Second
	// DefaultMaxResponseBytes caps one HTTP response whose Endpoint sets no
	// MaxResponseBytes.
	DefaultMaxResponseBytes int64 = 4 << 20
	// DefaultClientName is the clientInfo name sent when the Endpoint names
	// none. Google shows it in its approval question.
	DefaultClientName = "Reliant"
)

// Authorizer authorizes one outgoing request. httpaction.Credential satisfies
// it, and its Apply enforces the credential's host pin.
type Authorizer interface{ Apply(*http.Request) error }

// Endpoint is one hosted MCP server and how to talk to it.
type Endpoint struct {
	URL                       string
	Elicitation               bool // advertise {"elicitation":{"form":{}}}
	Timeout                   time.Duration
	MaxResponseBytes          int64
	ClientName, ClientVersion string // "Reliant", build version (Google shows the name)
	AcceptLanguage            string
}

// InputResponse answers one input request on a replayed call.
type InputResponse struct {
	Action  string         // accept | decline | cancel
	Content map[string]any // {"approval_choice": "ALLOW_ONCE"} on accept
}

// CallRequest is one tools/call. A replay carries the vendor's RequestState
// and the user's InputResponses, with the identical Tool and Arguments.
type CallRequest struct {
	Tool           string
	Arguments      map[string]any
	RequestState   string
	InputResponses map[string]InputResponse
}

// InputRequest is one entry of a result's inputRequests.
type InputRequest struct {
	Key     string         // e.g. "approval_choice"
	Mode    string         // "form"; another input kind (sampling, roots) carries its method name
	Message string         // markdown
	Schema  map[string]any // requestedSchema
}

// Result is a call the server answered. A tool that failed is IsError with
// the server's text, not a Go error.
type Result struct {
	Text         string
	Structured   map[string]any
	IsError      bool
	InputNeeded  []InputRequest // non-empty when the server paused for input
	RequestState string
	Truncated    bool
}

// Client calls hosted MCP servers through base.
type Client struct{ base http.RoundTripper }

// New returns a Client whose every request goes through base: in production
// the netguard transport (ExecutorCall.Runner.Client().Transport), which
// refuses private addresses after DNS. A nil base is http.DefaultTransport.
func New(base http.RoundTripper) *Client {
	if base == nil {
		base = http.DefaultTransport
	}
	return &Client{base: base}
}

// Call makes one tools/call in its own session. A transport or protocol
// failure is an *Error; a failing Authorizer's error is returned wrapped, so
// errors.As still finds its type.
func (c *Client) Call(ctx context.Context, ep Endpoint, auth Authorizer, req CallRequest) (*Result, error) {
	var out *Result
	err := c.session(ctx, ep, auth, func(ctx context.Context, cs *mcp.ClientSession) error {
		args := req.Arguments
		if args == nil {
			args = map[string]any{}
		}
		params := &mcp.CallToolParams{Name: req.Tool, Arguments: args, RequestState: req.RequestState}
		if len(req.InputResponses) > 0 {
			params.InputResponses = make(mcp.InputResponseMap, len(req.InputResponses))
			for key, r := range req.InputResponses {
				params.InputResponses[key] = &mcp.ElicitResult{Action: r.Action, Content: r.Content}
			}
		}
		res, err := cs.CallTool(ctx, params)
		if err != nil {
			return err
		}
		if res.NeedsInput() && len(res.InputRequests) == 0 {
			// SEP-2322: an input-required result with no requests is the
			// server shedding load.
			return errors.New("the server asked for input without saying what (it is busy)")
		}
		out = convertResult(res)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListTools lists every tool the server offers, following pagination. It is
// for the snapshot tool and identity probes, never the call path.
func (c *Client) ListTools(ctx context.Context, ep Endpoint, auth Authorizer) ([]*mcp.Tool, error) {
	var tools []*mcp.Tool
	err := c.session(ctx, ep, auth, func(ctx context.Context, cs *mcp.ClientSession) error {
		for tool, err := range cs.Tools(ctx, nil) {
			if err != nil {
				return err
			}
			tools = append(tools, tool)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return tools, nil
}

// session connects, runs fn, and closes, all under the endpoint's timeout.
func (c *Client) session(ctx context.Context, ep Endpoint, auth Authorizer, fn func(context.Context, *mcp.ClientSession) error) error {
	if ep.URL == "" {
		return errors.New("serverclient: endpoint has no URL")
	}
	timeout := ep.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	maxBytes := ep.MaxResponseBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxResponseBytes
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	rec := &recorder{}
	hc := &http.Client{
		Transport: &authTransport{base: c.base, auth: auth, acceptLanguage: ep.AcceptLanguage, maxBytes: maxBytes, rec: rec},
		// A redirect would turn the POST into a GET; the MCP endpoint is
		// pinned, so a 3xx is an answer, not a hop.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	name := ep.ClientName
	if name == "" {
		name = DefaultClientName
	}
	caps := &mcp.ClientCapabilities{}
	if ep.Elicitation {
		caps.Elicitation = &mcp.ElicitationCapabilities{Form: &mcp.FormElicitationCapabilities{}}
	}
	client := mcp.NewClient(&mcp.Implementation{Name: name, Version: ep.ClientVersion}, &mcp.ClientOptions{
		Capabilities: caps,
		// Input requests are returned to the caller (§5), never fulfilled here.
		MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
	})
	transport := &mcp.StreamableClientTransport{
		Endpoint:   ep.URL,
		HTTPClient: hc,
		// No standalone GET: Google answers it with 405.
		DisableStandaloneSSE: true,
		MaxRetries:           -1, // the SDK reads 0 as "5"; negative disables retries
	}
	cs, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return classify(ctx, err, rec, timeout, maxBytes)
	}
	err = fn(ctx, cs)
	if err != nil {
		// Classify before Close, whose own traffic would overwrite the record.
		err = classify(ctx, err, rec, timeout, maxBytes)
	}
	_ = cs.Close()
	return err
}

// classify turns an SDK failure into an *Error carrying what the transport
// saw, or returns the Authorizer's own error.
func classify(ctx context.Context, err error, rec *recorder, timeout time.Duration, maxBytes int64) error {
	snap := rec.snapshot()
	if snap.applyErr != nil {
		return fmt.Errorf("serverclient: authorizing the request: %w", snap.applyErr)
	}
	e := &Error{cause: err}
	if f := snap.failure; f != nil {
		e.Status = f.status
		e.BodyPrefix = f.bodyPrefix
		e.RetryAfter = f.retryAfter
		e.AuthHeader = f.authHeader
	}
	wire := serverRPCError(err)
	switch {
	case snap.tooLarge:
		e.Message = fmt.Sprintf("the server's response exceeded %d bytes", maxBytes)
	case wire != nil:
		e.RPCCode = int(wire.Code)
		e.Message = wire.Message
	case e.Status != 0:
		e.Message = vendorMessage(e.Status, e.BodyPrefix)
	case ctx.Err() != nil:
		e.cause = errors.Join(ctx.Err(), err)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			e.Message = fmt.Sprintf("the server did not answer within %s", timeout)
		} else {
			e.Message = "the call was cancelled"
		}
	default:
		e.Message = err.Error()
	}
	return e
}
