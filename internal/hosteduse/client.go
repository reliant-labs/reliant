package hosteduse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"go.temporal.io/sdk/activity"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/pkg/hostedhttp"
)

const ticketTTL = time.Minute
const executePath = "/internal/hosted-http/execute"

// Client issues durable tickets and sends exactly one controller POST. It is
// not registered as an agent tool or a general credential resolver.
type Client struct {
	store    Store
	endpoint string
	// resolveURL is the controller's private secret-resolve route, on the same
	// hop as endpoint.
	resolveURL string
	sign       func() (string, error)
	http       *http.Client
}

// New constructs a fixed-action client. Verified HTTPS is required outside
// loopback development, including for cluster Service names. Auth tokens are
// minted at use; missing configuration fails closed.
func New(d Deps) (Service, error) {
	c, err := newClient(d)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// NewResolver is the same client, for the one thing the generated Service
// interface does not carry: resolving declared secrets. It is deliberately not
// wrapped by the instrumented middleware, so a resolve call's arguments and
// results never reach a span or a log.
func NewResolver(d Deps) (*Client, error) { return newClient(d) }

func newClient(d Deps) (*Client, error) {
	baseURL, caFile := d.Worker.GetHostedActionsUrl(), d.Worker.GetHostedActionsCaFile()
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("hosted HTTP controller URL is invalid")
	}
	ip := net.ParseIP(u.Hostname())
	loopback := u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()
	if u.Scheme != "https" && (u.Scheme != "http" || !loopback || caFile != "") {
		return nil, errors.New("hosted HTTP controller requires HTTPS")
	}
	if d.Store == nil || d.Sign == nil {
		return nil, errors.New("hosted HTTP store and signer are required")
	}
	transport, err := privateControllerTransport(caFile)
	if err != nil {
		return nil, err
	}
	// Traced like every outbound client, over the controller's own transport
	// rather than the process-wide one, which reads the proxy environment.
	h := *observe.NewHTTPClient(observe.HTTPClientOptions{Timeout: 45 * time.Second, Base: transport})
	if d.HTTPClient != nil {
		h = *d.HTTPClient
		if h.Timeout <= 0 {
			h.Timeout = 45 * time.Second
		}
		if caFile != "" {
			h.Transport = transport
		}
	}
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	root := strings.TrimRight(baseURL, "/")
	return &Client{store: d.Store, endpoint: root + executePath, resolveURL: root + resolvePath, sign: d.Sign, http: &h}, nil
}

// Issue accepts only the real Temporal Action activity context matching the
// persisted workflow execution. SDK identity, not tool/model parameters, binds
// the call. The DB supplies owner/project/name and checks active run state.
// Activity retries never get a second ticket, even after expiry/redemption.
func (c *Client) Issue(ctx context.Context, runID, nodeID, grantID string, req hostedhttp.Request) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", errors.New("hosted HTTP action was cancelled")
	}
	if !activity.IsActivity(ctx) {
		return "", errors.New("hosted HTTP requires a fixed Action activity")
	}
	info := activity.GetInfo(ctx)
	if info.ActivityType.Name != "Action" || info.WorkflowExecution.ID != runID || runID == "" || info.WorkflowExecution.RunID == "" || info.ActivityID == "" || nodeID == "" || grantID == "" || len(nodeID) > 512 || len(grantID) > 256 || len(runID) > 512 {
		return "", errors.New("hosted HTTP action provenance denied")
	}
	digest, err := hostedhttp.RequestDigest(req)
	if err != nil {
		return "", errors.New("hosted HTTP request is invalid")
	}
	expires := time.Now().UTC().Add(ticketTTL)
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(expires) {
		expires = deadline
	}
	if !expires.After(time.Now()) {
		return "", errors.New("hosted HTTP activity has expired")
	}
	id := uuid.NewString()
	ok, err := c.store.CreateHostedHTTPActionTicket(ctx, core.HostedHTTPActionTicket{ID: id, WorkflowID: runID, TemporalRunID: info.WorkflowExecution.RunID, ActivityID: info.ActivityID, NodeID: nodeID, GrantID: grantID, RequestSHA256: digest, ExpiresAt: expires})
	if err != nil {
		return "", errors.New("hosted HTTP ticket persistence failed")
	}
	if !ok {
		return "", errors.New("hosted HTTP action denied or already attempted; execution will not be repeated")
	}
	return id, nil
}

// ExecuteAction never retries the controller POST. An uncertain transport
// outcome may have sent a mutation; the durable activity tombstone refuses a
// new ticket on any Temporal retry. Even a failed response body is never echoed.
func (c *Client) ExecuteAction(ctx context.Context, runID, nodeID, grantID string, req hostedhttp.Request) (*hostedhttp.Result, error) {
	// Freeze the typed request before hashing, preserving JSON numbers across
	// the internal wire. The caller cannot mutate a map between hash and send.
	raw, err := json.Marshal(req)
	if err != nil || len(raw) > hostedhttp.MaxRequestBytes {
		return nil, errors.New("hosted HTTP request is invalid")
	}
	var frozen hostedhttp.Request
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err = dec.Decode(&frozen); err != nil {
		return nil, errors.New("hosted HTTP request is invalid")
	}
	// Sign before claiming, so a local configuration failure cannot burn a ticket.
	token, err := c.sign()
	if err != nil || token == "" {
		return nil, errors.New("hosted HTTP service authentication is unavailable")
	}
	ticket, err := c.Issue(ctx, runID, nodeID, grantID, frozen)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(struct {
		GrantID  string             `json:"grant_id"`
		TicketID string             `json:"ticket_id"`
		Request  hostedhttp.Request `json:"request"`
	}{grantID, ticket, frozen})
	if err != nil {
		return nil, errors.New("hosted HTTP request is invalid")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("hosted HTTP controller request could not be created")
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	// Do not give net/http a replay body, even if transport settings later change.
	request.GetBody = nil
	response, err := c.http.Do(request)
	if err != nil {
		return nil, errors.New("hosted HTTP execution outcome is unknown; request will not be repeated")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		if err := secretRefusal(response, grantID); err != nil {
			return nil, err
		}
		return nil, errors.New("hosted HTTP controller refused execution; request will not be repeated")
	}
	payload, err := io.ReadAll(io.LimitReader(response.Body, (8<<20)+1))
	if err != nil || len(payload) > 8<<20 {
		return nil, errors.New("hosted HTTP controller response is invalid; request will not be repeated")
	}
	var result hostedhttp.Result
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&result); err != nil {
		return nil, errors.New("hosted HTTP controller response is invalid; request will not be repeated")
	}
	if err = decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("hosted HTTP controller response is invalid; request will not be repeated")
	}
	// No hosted mutation is automatically retried, including upstream 429/5xx.
	result.Retryable = false
	return &result, nil
}

// refusalHeader is the controller's closed reason for a 403 on the execute
// route (control-plane#2765). A controller that predates it sends none.
const refusalHeader = "X-Hosted-Refusal"

// SecretRefusedError is the controller's refusal because the grant's secret is
// missing, empty or no longer readable by the workflow, which the user fixes
// by re-saving it, or because the secret's organization is suspended or
// closed. Either is a user error, never a prod ERROR. Its text is
// app-authored from the closed refusal and the workflow's own grant id.
type SecretRefusedError struct {
	// Refusal is "secret_not_found", "secret_denied", "org_suspended" or
	// "org_closed".
	Refusal string
	GrantID string
}

func (e *SecretRefusedError) Error() string {
	switch e.Refusal {
	case "org_suspended":
		return fmt.Sprintf("the organization of the workflow's hosted secret (grant %s) is suspended; the secret can be used again once the suspension has ended", e.GrantID)
	case "org_closed":
		return fmt.Sprintf("the organization of the workflow's hosted secret (grant %s) is closed", e.GrantID)
	}
	return fmt.Sprintf("the workflow's hosted secret (grant %s) is missing, empty or no longer granted; re-save it and run the workflow again", e.GrantID)
}

// ErrorClass implements svcerr.Classed.
func (e *SecretRefusedError) ErrorClass() svcerr.Class { return svcerr.ClassUser }

// PublicRefusal is the text the Action shows in the run's history.
func (e *SecretRefusedError) PublicRefusal() string { return e.Error() }

// secretRefusal is the user error a 403's refusal header names, or nil: a
// store outage (secret_unavailable), an unknown value and no header at all keep
// the generic server-fault refusal.
func secretRefusal(response *http.Response, grantID string) error {
	if response.StatusCode != http.StatusForbidden {
		return nil
	}
	switch refusal := response.Header.Get(refusalHeader); refusal {
	case "secret_not_found", "secret_denied", "org_suspended", "org_closed":
		return &SecretRefusedError{Refusal: refusal, GrantID: grantID}
	}
	return nil
}
