package mlremediator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/mlremediate"
)

// The control-plane procedures the executor calls. Its ml:remediate token
// reaches only the two MlRemediationService ones.
const (
	procPull     = "controlplane.v1.MlRemediationService/PullMlRemediationWork"
	procReport   = "controlplane.v1.MlRemediationService/ReportMlRemediation"
	procExchange = "controlplane.v1.AccessTokenService/ExchangeFederatedToken"
	// ProviderClusterServiceAccount is the FederationProvider value (2) of a
	// cluster's projected ServiceAccount token, added beside
	// FEDERATION_PROVIDER_GITHUB_ACTIONS (control-plane#4871).
	ProviderClusterServiceAccount = "FEDERATION_PROVIDER_KUBERNETES_SERVICE_ACCOUNT"
)

// The transitions a report carries.
const (
	TransitionProposed   = "proposed"
	TransitionApplied    = "applied"
	TransitionFailed     = "failed"
	TransitionSuppressed = "suppressed"
)

// OccurrenceOnce is the occurrence id of a transition that happens at most
// once per action (proposed, applied, suppressed): fixed, so a retry or a
// replay after a restart dedupes on the control plane. A repeatable
// transition (failed) carries a fresh UUID, kept in its Event for replay.
const OccurrenceOnce = "once"

// ExecutorInfo is PullMlRemediationWorkRequest.executor.
type ExecutorInfo struct {
	Version      string `json:"version"`
	PolicyDigest string `json:"policyDigest"`
	Mode         string `json:"mode"`
	Leader       string `json:"leader"`
	// Permissions is the self-check: one entry per rule of a
	// SelfSubjectRulesReview, "<verb> <resource>[/<sub>] [-n <ns>]".
	Permissions []string `json:"rbac"`
}

type pullRequest struct {
	OrgID     string `json:"orgId,omitempty"`
	ClusterID string `json:"clusterId"`
	// PolicyCluster is the cluster the policy declares (its kube context,
	// what findings and both planners name it by), beside the connected
	// cluster the token is bound to (control-plane#4871, additive).
	PolicyCluster string       `json:"policyCluster,omitempty"`
	Cursor        string       `json:"cursor,omitempty"`
	Executor      ExecutorInfo `json:"executor"`
}

// Approval is one approved action pulled from the control plane.
type Approval struct {
	ActionID     string    `json:"actionId"`
	ApprovedBy   string    `json:"approvedBy"`
	ApprovedAt   time.Time `json:"approvedAt"`
	ExpiresAt    time.Time `json:"expiresAt"`
	PolicyDigest string    `json:"policyDigest"`
}

// Signal is one control-plane finding about a node or a run of this
// cluster. runUid, rank, pod and since are the run findings' (run-stalled,
// hang-detected, straggler-rank); a node finding leaves them empty.
type Signal struct {
	FindingID  string    `json:"findingId"`
	RuleID     string    `json:"ruleId"`
	Node       string    `json:"node"`
	ObservedAt time.Time `json:"observedAt"`
	RunUID     string    `json:"runUid,omitempty"`
	Rank       int       `json:"rank,omitempty"`
	Pod        string    `json:"pod,omitempty"`
	Since      time.Time `json:"since,omitempty"`
}

// Work is PullMlRemediationWorkResponse.
type Work struct {
	Cursor     string     `json:"cursor"`
	Halted     bool       `json:"halted"`
	HaltReason string     `json:"haltReason"`
	Approved   []Approval `json:"approved"`
	Signals    []Signal   `json:"signals"`
}

// Report is one transition of one action.
type Report struct {
	Action              mlremediate.Action `json:"action"`
	Transition          string             `json:"transition"`
	OccurrenceID        string             `json:"occurrenceId"`
	Reason              string             `json:"reason,omitempty"`
	TimeToResumeSeconds int64              `json:"timeToResumeSeconds,omitempty"`
	At                  time.Time          `json:"at"`
}

// Key is the report's idempotency key on the control plane.
func (r Report) Key() string { return r.Action.ID + "/" + r.Transition + "/" + r.OccurrenceID }

type reportRequest struct {
	OrgID         string   `json:"orgId,omitempty"`
	ClusterID     string   `json:"clusterId"`
	PolicyCluster string   `json:"policyCluster,omitempty"`
	PolicyDigest  string   `json:"policyDigest"`
	Mode          string   `json:"mode"`
	Reports       []Report `json:"reports"`
}

type reportResponse struct {
	Accepted int `json:"accepted"`
}

// exchangeRequest is ExchangeFederatedTokenRequest with the cluster
// variant's additive fields (control-plane#4871): provider
// FEDERATION_PROVIDER_KUBERNETES_SERVICE_ACCOUNT, id_token the projected
// ServiceAccount token, and org_id (4) and cluster_id (5) naming the
// connected cluster whose registered issuer verifies it. The server ignores
// scopes for this provider and mints ml:remediate alone.
type exchangeRequest struct {
	Provider  string   `json:"provider"`
	IDToken   string   `json:"idToken"`
	Scopes    []string `json:"scopes,omitempty"`
	OrgID     string   `json:"orgId,omitempty"`
	ClusterID string   `json:"clusterId,omitempty"`
}

type exchangeResponse struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
	OrgID     string    `json:"orgId"`
	ClusterID string    `json:"clusterId"`
}

// ConnectError is a non-200 Connect answer.
type ConnectError struct {
	Procedure string
	Status    int
	Code      string
	Message   string
}

func (e *ConnectError) Error() string {
	return fmt.Sprintf("%s: HTTP %d %s: %s", e.Procedure, e.Status, e.Code, e.Message)
}

// ErrNoKey is returned, in key-only mode, while the control plane has not yet
// delivered the executor's key (the Secret forge-ml-remediator-key).
var ErrNoKey = errors.New("the control plane has not delivered the executor's key yet (Secret forge-ml-remediator-key, credential = \"key\")")

// ErrOffline is returned when no control plane is configured.
var ErrOffline = errors.New("no control plane configured (FORGE_CONTROL_PLANE_URL is empty)")

// ErrNoOrg is returned when a control plane is configured without the org
// its workload-identity exchange names (control-plane#4871 requires it).
var ErrNoOrg = errors.New("FORGE_ORG_ID is empty: the control plane's token exchange needs the org; set org_id on forge.RemediationExecutor (`forge cloud cluster list --json` shows it)")

// Client talks to the control plane. An empty BaseURL is offline: every
// call returns ErrOffline, and the executor keeps its in-cluster duties.
type Client struct {
	BaseURL string
	OrgID   string
	// ClusterID is the connected cluster's registered name
	// (FORGE_CLUSTER_ID), the cluster the ml:remediate token is bound to.
	ClusterID string
	// PolicyCluster is the policy's cluster, its kube context: the name the
	// control plane keys the cluster's signals and actions by. Sent on Pull
	// and Report; empty sends nothing (an older executor's request).
	PolicyCluster string
	// TokenPath is the projected ServiceAccount token; KeyPath the key the
	// control plane delivers, used instead when it exists (R3 b).
	TokenPath string
	KeyPath   string
	// KeyOnly authenticates with the delivered key alone (the render's
	// RemediationExecutor.credential = "key"): before the first delivery
	// every call fails with ErrNoKey, and the token is never exchanged.
	KeyOnly bool
	HTTP    *http.Client

	mu      sync.Mutex
	token   string
	expires time.Time
}

func (c *Client) post(ctx context.Context, proc, bearer string, req, out any) error {
	if c.BaseURL == "" {
		return ErrOffline
	}
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.BaseURL, "/")+"/"+proc, bytes.NewReader(body))
	if err != nil {
		return err
	}
	hr.Header.Set("Content-Type", "application/json")
	hr.Header.Set("Connect-Protocol-Version", "1")
	if bearer != "" {
		hr.Header.Set("Authorization", "Bearer "+bearer)
	}
	hc := c.HTTP
	if hc == nil {
		// Above the server's 25 s long poll.
		hc = &http.Client{Timeout: 40 * time.Second}
	}
	resp, err := hc.Do(hr)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		ce := &ConnectError{Procedure: proc, Status: resp.StatusCode}
		var e struct{ Code, Message string }
		if json.Unmarshal(raw, &e) == nil {
			ce.Code, ce.Message = e.Code, e.Message
		} else {
			ce.Message = strings.TrimSpace(string(raw))
		}
		return ce
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// bearer returns the ml:remediate token: the delivered key when present,
// else a cached exchange of the projected token, renewed a minute early.
func (c *Client) bearer(ctx context.Context) (string, error) {
	if c.KeyPath != "" {
		if b, err := os.ReadFile(c.KeyPath); err == nil && strings.TrimSpace(string(b)) != "" {
			return strings.TrimSpace(string(b)), nil
		}
	}
	if c.KeyOnly {
		return "", ErrNoKey
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && time.Until(c.expires) > time.Minute {
		return c.token, nil
	}
	if strings.TrimSpace(c.OrgID) == "" {
		return "", ErrNoOrg
	}
	sa, err := os.ReadFile(c.TokenPath)
	if err != nil {
		return "", fmt.Errorf("read the projected ServiceAccount token: %w", err)
	}
	var out exchangeResponse
	req := exchangeRequest{Provider: ProviderClusterServiceAccount, IDToken: strings.TrimSpace(string(sa)),
		Scopes: []string{string(accesstoken.ScopeMLRemediate)}, OrgID: c.OrgID, ClusterID: c.ClusterID}
	if err := c.post(ctx, procExchange, "", req, &out); err != nil {
		return "", fmt.Errorf("exchange the ServiceAccount token for ml:remediate: %w", err)
	}
	if out.Token == "" {
		return "", errors.New("the exchange returned no token")
	}
	c.token, c.expires = out.Token, out.ExpiresAt
	if c.expires.IsZero() {
		c.expires = time.Now().Add(5 * time.Minute)
	}
	return c.token, nil
}

// call posts with the bearer, dropping a cached token the server refused.
func (c *Client) call(ctx context.Context, proc string, req func() any, out any) error {
	if c.BaseURL == "" {
		return ErrOffline
	}
	tok, err := c.bearer(ctx)
	if err != nil {
		return err
	}
	err = c.post(ctx, proc, tok, req(), out)
	var ce *ConnectError
	if errors.As(err, &ce) && ce.Status == http.StatusUnauthorized {
		c.mu.Lock()
		c.token = ""
		c.mu.Unlock()
	}
	return err
}

// Pull long-polls PullMlRemediationWork.
func (c *Client) Pull(ctx context.Context, cursor string, info ExecutorInfo) (Work, error) {
	var w Work
	err := c.call(ctx, procPull, func() any {
		return pullRequest{OrgID: c.org(), ClusterID: c.ClusterID, PolicyCluster: c.PolicyCluster, Cursor: cursor, Executor: info}
	}, &w)
	return w, err
}

// Report sends reports; the server dedupes per (actionId, transition,
// occurrenceId).
func (c *Client) Report(ctx context.Context, digest, mode string, rs []Report) error {
	var out reportResponse
	return c.call(ctx, procReport, func() any {
		return reportRequest{OrgID: c.org(), ClusterID: c.ClusterID, PolicyCluster: c.PolicyCluster, PolicyDigest: digest, Mode: mode, Reports: rs}
	}, &out)
}

func (c *Client) org() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.OrgID
}
