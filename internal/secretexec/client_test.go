package secretexec

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/stepsecrets"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
)

const secretValue = "cf_live_TOKEN_value_42"

var (
	tokenRef = SecretRef{Environment: "reliant/prod", Name: "CLOUDFLARE_API_TOKEN"}
	zoneRef  = SecretRef{Environment: "reliant/prod", Name: "CLOUDFLARE_ZONE"}
)

// memoryStore is the tickets table: UNIQUE approval_id, one redemption,
// digests must match and a mismatch consumes nothing.
type memoryStore struct {
	mu      sync.Mutex
	tickets map[string]*core.SecretExecTicket
	deny    bool // the approval is not approved by the chat's owner
	fail    error
}

func (s *memoryStore) CreateSecretExecTicket(_ context.Context, t core.SecretExecTicket) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return false, s.fail
	}
	if s.deny {
		return false, nil
	}
	for _, have := range s.tickets {
		if have.ApprovalID == t.ApprovalID {
			return false, nil
		}
	}
	if s.tickets == nil {
		s.tickets = map[string]*core.SecretExecTicket{}
	}
	t.CreatedAt = time.Now()
	s.tickets[t.ID] = &t
	return true, nil
}

func (s *memoryStore) SecretExecTicketIssued(_ context.Context, approvalID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, have := range s.tickets {
		if have.ApprovalID == approvalID {
			return true, nil
		}
	}
	return false, nil
}

func (s *memoryStore) RedeemSecretExecTicket(_ context.Context, id, refs, argv string) (*core.SecretExecTicket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tickets[id]
	if !ok || t.RedeemedAt != nil || !t.ExpiresAt.After(time.Now()) || t.RefsSHA256 != refs || t.ArgvSHA256 != argv {
		return nil, nil
	}
	now := time.Now()
	t.RedeemedAt = &now
	out := *t
	return &out, nil
}

// controlPlane stands in for /internal/secrets/resolve-exec: it decodes the
// request strictly, redeems the ticket as the real one does, and seals the
// value to the TICKET's key.
type controlPlane struct {
	t       *testing.T
	store   Store
	calls   atomic.Int32
	bodies  []string
	mu      sync.Mutex
	respond func(w http.ResponseWriter, meta *Metadata, refs []stepsecrets.Ref)
}

func (c *controlPlane) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.calls.Add(1)
	raw, err := io.ReadAll(r.Body)
	require.NoError(c.t, err)
	c.mu.Lock()
	c.bodies = append(c.bodies, string(raw))
	c.mu.Unlock()
	require.Equal(c.t, ResolvePath, r.URL.Path)
	require.Equal(c.t, "Bearer internal-token", r.Header.Get("Authorization"))
	var req struct {
		TicketID           string            `json:"ticket_id"`
		Refs               []stepsecrets.Ref `json:"refs"`
		ArgvSHA256         string            `json:"argv_sha256"`
		RecipientPublicKey string            `json:"recipient_public_key"`
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	require.NoError(c.t, dec.Decode(&req))
	meta, err := Redeem(r.Context(), c.store, RedeemRequest{TicketID: req.TicketID, RefsSHA256: stepsecrets.RefsDigest(req.Refs), ArgvSHA256: req.ArgvSHA256})
	if err != nil {
		http.Error(w, "secret ticket was not accepted", http.StatusForbidden)
		return
	}
	require.Equal(c.t, req.RecipientPublicKey, meta.RecipientPublicKey)
	c.respond(w, meta, req.Refs)
}

func sealAll(t *testing.T) func(http.ResponseWriter, *Metadata, []stepsecrets.Ref) {
	return func(w http.ResponseWriter, meta *Metadata, refs []stepsecrets.Ref) {
		pub, err := DecodeKey(meta.RecipientPublicKey)
		require.NoError(t, err)
		values := []map[string]any{}
		for _, r := range refs {
			sealed, err := Seal(pub, SecretRef{Environment: r.Environment, Name: r.Name}, []byte(secretValue+"_"+r.Name))
			require.NoError(t, err)
			values = append(values, map[string]any{"environment": r.Environment, "name": r.Name, "environment_id": "env-uuid", "version": 7, "protected": true, "sealed": sealed})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"exec_id": "cp-exec-1", "values": values})
	}
}

func newHarness(t *testing.T, respond func(http.ResponseWriter, *Metadata, []stepsecrets.Ref)) (*Client, *controlPlane, *memoryStore) {
	t.Helper()
	store := &memoryStore{}
	cp := &controlPlane{t: t, store: store, respond: respond}
	server := httptest.NewServer(cp)
	t.Cleanup(server.Close)
	c, err := New(Deps{Store: store, Worker: &configv1.WorkerConfig{HostedActionsUrl: server.URL}, Sign: func() (string, error) { return "internal-token", nil }})
	require.NoError(t, err)
	return c.(*Client), cp, store
}

func inActivity(t *testing.T, name string, fn func(ctx context.Context)) {
	t.Helper()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivityWithOptions(func(ctx context.Context) error { fn(ctx); return nil }, activity.RegisterOptions{Name: name})
	_, err := env.ExecuteActivity(name)
	require.NoError(t, err)
}

func resolve(t *testing.T, c *Client, in TicketInput) (Resolution, error) {
	t.Helper()
	var (
		res Resolution
		err error
	)
	inActivity(t, execActivityType, func(ctx context.Context) { res, err = c.Resolve(ctx, in) })
	return res, err
}

func ticketInput(t *testing.T) (TicketInput, *[32]byte, *[32]byte) {
	t.Helper()
	pub, priv, err := GenerateKey()
	require.NoError(t, err)
	return TicketInput{
		ApprovalID: "approval-1", ChatID: "chat-1", ThreadID: "thread-1", OwnerUserID: "owner-1", DaemonID: "daemon-1",
		Refs:       []SecretRef{zoneRef, tokenRef, zoneRef},
		ArgvSHA256: ArgvDigest([]string{"scripts/downloads-cdn.sh", "--apply"}), ScriptSHA256: strings.Repeat("c", 64),
		RecipientPublicKey: EncodeKey(pub),
	}, pub, priv
}

func TestResolveReturnsSealedValuesOnlyTheExecCanOpen(t *testing.T) {
	c, cp, store := newHarness(t, sealAll(t))
	in, pub, priv := ticketInput(t)
	res, err := resolve(t, c, in)
	require.NoError(t, err)
	assert.Equal(t, "cp-exec-1", res.ExecID)
	require.Len(t, res.Values, 2, "one per distinct ref")
	assert.Equal(t, tokenRef, res.Values[0].Ref, "canonical order")
	assert.Equal(t, zoneRef, res.Values[1].Ref)
	for _, v := range res.Values {
		assert.Equal(t, int64(7), v.Version)
		assert.True(t, v.Protected)
		assert.Equal(t, "env-uuid", v.EnvironmentID)
		assert.NotContains(t, v.Sealed, secretValue)
		opened, err := Open(pub, priv, v.Ref, v.Sealed)
		require.NoError(t, err)
		assert.Equal(t, secretValue+"_"+v.Ref.Name, string(opened))
	}

	// The ticket binds the approval, machine, digests and key; it was redeemed.
	require.Len(t, store.tickets, 1)
	for id, tk := range store.tickets {
		assert.Len(t, id, 43, "256 random bits")
		assert.Equal(t, "approval-1", tk.ApprovalID)
		assert.Equal(t, "daemon-1", tk.DaemonID)
		assert.Equal(t, stepsecrets.RefsDigest([]stepsecrets.Ref{{Environment: "reliant/prod", Name: "CLOUDFLARE_API_TOKEN"}, {Environment: "reliant/prod", Name: "CLOUDFLARE_ZONE"}}), tk.RefsSHA256)
		assert.Equal(t, in.ArgvSHA256, tk.ArgvSHA256)
		assert.Equal(t, in.ScriptSHA256, tk.ScriptSHA256)
		assert.Equal(t, in.RecipientPublicKey, tk.RecipientPublicKey)
		assert.WithinDuration(t, time.Now().Add(TicketTTL), tk.ExpiresAt, 5*time.Second)
		assert.NotNil(t, tk.RedeemedAt)
	}

	// What the worker sends carries refs, digests and the public key: no value.
	require.Len(t, cp.bodies, 1)
	body := cp.bodies[0]
	assert.NotContains(t, body, secretValue)
	var sent map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &sent))
	assert.ElementsMatch(t, []string{"ticket_id", "refs", "argv_sha256", "recipient_public_key"}, keys(sent))
}

func keys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestResolveSecondCallForOneApprovalIsRefused(t *testing.T) {
	c, cp, _ := newHarness(t, sealAll(t))
	in, _, _ := ticketInput(t)
	_, err := resolve(t, c, in)
	require.NoError(t, err)
	_, err = resolve(t, c, in)
	var refusal *RefusedError
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, "this approval was already used; approve again", refusal.Line)
	assert.EqualValues(t, 1, cp.calls.Load(), "the control plane is not asked again")
}

func TestResolveRefusesAnApprovalTheStoreDoesNotAuthorize(t *testing.T) {
	c, cp, store := newHarness(t, sealAll(t))
	store.deny = true
	in, _, _ := ticketInput(t)
	_, err := resolve(t, c, in)
	var refusal *RefusedError
	require.ErrorAs(t, err, &refusal)
	assert.Contains(t, refusal.Line, "approved by the chat's owner")
	assert.Zero(t, cp.calls.Load())
}

func TestResolveShowsAControlPlaneRefusalLine(t *testing.T) {
	const line = "you may not use secrets in reliant/prod: an org admin can grant secret:use on reliant/prod"
	c, cp, _ := newHarness(t, func(w http.ResponseWriter, _ *Metadata, _ []stepsecrets.Ref) {
		http.Error(w, line, http.StatusForbidden)
	})
	in, _, _ := ticketInput(t)
	_, err := resolve(t, c, in)
	var refusal *RefusedError
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, line, refusal.Line)
	assert.EqualValues(t, 1, cp.calls.Load())
}

func TestResolveTreatsAnUnprintableRefusalAsGeneric(t *testing.T) {
	c, _, _ := newHarness(t, func(w http.ResponseWriter, _ *Metadata, _ []stepsecrets.Ref) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("line one\nline two"))
	})
	in, _, _ := ticketInput(t)
	_, err := resolve(t, c, in)
	var refusal *RefusedError
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, "secret ticket was not accepted; approve again", refusal.Line)
}

// An outage after the request was sent ends the use: no retry, no new ticket.
func TestResolveNeverRetriesAfterSending(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			c, cp, store := newHarness(t, func(w http.ResponseWriter, _ *Metadata, _ []stepsecrets.Ref) {
				http.Error(w, "secret resolution unavailable", status)
			})
			in, _, _ := ticketInput(t)
			_, err := resolve(t, c, in)
			require.Error(t, err)
			var refusal *RefusedError
			assert.False(t, errors.As(err, &refusal), "an outage is not a refusal")
			assert.Contains(t, err.Error(), "approve again")
			assert.EqualValues(t, 1, cp.calls.Load())
			assert.Len(t, store.tickets, 1)
		})
	}
}

func TestResolveRejectsGarbageAndIncompleteResponses(t *testing.T) {
	for name, body := range map[string]string{
		"garbage":       "not json",
		"unknown-field": `{"exec_id":"x","values":[],"value":"plaintext"}`,
		"trailing":      `{"exec_id":"x","values":[]} {}`,
		"incomplete":    `{"exec_id":"x","values":[{"environment":"reliant/prod","name":"CLOUDFLARE_API_TOKEN","environment_id":"e","version":1,"protected":false,"sealed":"AAAA"}]}`,
		"no-exec-id":    `{"exec_id":"","values":[]}`,
		"plaintext":     `{"exec_id":"x","values":[{"environment":"reliant/prod","name":"CLOUDFLARE_API_TOKEN","value":"` + secretValue + `"},{"environment":"reliant/prod","name":"CLOUDFLARE_ZONE","value":"` + secretValue + `"}]}`,
		"not-base64": `{"exec_id":"x","values":[` +
			`{"environment":"reliant/prod","name":"CLOUDFLARE_API_TOKEN","environment_id":"e","version":1,"protected":false,"sealed":"%%%"},` +
			`{"environment":"reliant/prod","name":"CLOUDFLARE_ZONE","environment_id":"e","version":1,"protected":false,"sealed":"AAAA"}]}`,
		"duplicate": `{"exec_id":"x","values":[` +
			`{"environment":"reliant/prod","name":"CLOUDFLARE_API_TOKEN","environment_id":"e","version":1,"protected":false,"sealed":"AAAA"},` +
			`{"environment":"reliant/prod","name":"CLOUDFLARE_API_TOKEN","environment_id":"e","version":1,"protected":false,"sealed":"AAAA"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			c, _, _ := newHarness(t, func(w http.ResponseWriter, _ *Metadata, _ []stepsecrets.Ref) {
				_, _ = w.Write([]byte(body))
			})
			in, _, _ := ticketInput(t)
			_, err := resolve(t, c, in)
			require.Error(t, err)
			assert.Equal(t, "secret resolution response is invalid; approve again", err.Error())
			assert.NotContains(t, err.Error(), secretValue)
		})
	}
}

func TestResolveValidatesBeforeMinting(t *testing.T) {
	good, _, _ := ticketInput(t)
	for name, mutate := range map[string]func(*TicketInput){
		"no-approval":   func(in *TicketInput) { in.ApprovalID = "" },
		"no-daemon":     func(in *TicketInput) { in.DaemonID = "" },
		"no-refs":       func(in *TicketInput) { in.Refs = nil },
		"bad-name":      func(in *TicketInput) { in.Refs = []SecretRef{{Environment: "reliant/prod", Name: "BAD-NAME"}} },
		"bad-env":       func(in *TicketInput) { in.Refs = []SecretRef{{Environment: "reliant prod", Name: "TOKEN"}} },
		"upper-digest":  func(in *TicketInput) { in.ArgvSHA256 = strings.ToUpper(in.ArgvSHA256) },
		"short-script":  func(in *TicketInput) { in.ScriptSHA256 = "abc" },
		"bad-key":       func(in *TicketInput) { in.RecipientPublicKey = "AAAA" },
		"too-many-refs": func(in *TicketInput) { in.Refs = manyRefs(MaxRefs + 1) },
	} {
		t.Run(name, func(t *testing.T) {
			c, cp, store := newHarness(t, sealAll(t))
			in := good
			mutate(&in)
			_, err := resolve(t, c, in)
			var refusal *RefusedError
			require.ErrorAs(t, err, &refusal)
			assert.Empty(t, store.tickets)
			assert.Zero(t, cp.calls.Load())
		})
	}
}

func manyRefs(n int) []SecretRef {
	out := make([]SecretRef, n)
	for i := range out {
		out[i] = SecretRef{Environment: "reliant/prod", Name: "S" + strings.Repeat("X", i)}
	}
	return out
}

// Only the tool-call activity mints, and a signer failure spends nothing.
func TestResolveRequiresTheToolCallActivityAndASigner(t *testing.T) {
	c, cp, store := newHarness(t, sealAll(t))
	in, _, _ := ticketInput(t)
	_, err := c.Resolve(context.Background(), in)
	require.Error(t, err)
	inActivity(t, "Action", func(ctx context.Context) { _, err = c.Resolve(ctx, in) })
	require.Error(t, err)
	assert.Empty(t, store.tickets)

	// The CLI marker mints only the approval it names.
	_, err = c.Resolve(WithCLIApproval(context.Background(), "another-approval"), in)
	require.Error(t, err)
	_, err = c.Resolve(WithCLIApproval(context.Background(), ""), in)
	require.Error(t, err)
	assert.Empty(t, store.tickets)

	c.sign = func() (string, error) { return "", errors.New("no key") }
	_, err = resolve(t, c, in)
	require.Error(t, err)
	assert.Empty(t, store.tickets)
	assert.Zero(t, cp.calls.Load())
}

func TestNewRequiresVerifiedTransport(t *testing.T) {
	sign := func() (string, error) { return "t", nil }
	for _, u := range []string{"", "http://controller.example", "https://user@controller.example", "https://controller.example/path", "https://controller.example?q=1"} {
		_, err := New(Deps{Store: &memoryStore{}, Worker: &configv1.WorkerConfig{HostedActionsUrl: u}, Sign: sign})
		assert.Error(t, err, u)
	}
	_, err := New(Deps{Store: &memoryStore{}, Worker: &configv1.WorkerConfig{HostedActionsUrl: "https://controller.example"}, Sign: nil})
	assert.Error(t, err, "a signer is required")
	_, err = New(Deps{Store: &memoryStore{}, Worker: &configv1.WorkerConfig{HostedActionsUrl: "https://controller.example"}, Sign: sign})
	assert.NoError(t, err)
}

// SecretExecService mints the one approval it marks, outside any activity.
func TestResolveForTheCLIApprovalItNames(t *testing.T) {
	c, cp, store := newHarness(t, sealAll(t))
	in, _, _ := ticketInput(t)
	res, err := c.Resolve(WithCLIApproval(context.Background(), in.ApprovalID), in)
	require.NoError(t, err)
	assert.Len(t, res.Values, 2)
	assert.Len(t, store.tickets, 1)
	assert.EqualValues(t, 1, cp.calls.Load())
}
