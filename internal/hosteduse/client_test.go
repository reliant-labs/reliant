package hosteduse

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/pkg/hostedhttp"
)

type memoryStore struct {
	mu      sync.Mutex
	tickets []core.HostedHTTPActionTicket
	// provenance is what the run's root recorded; nil is a recorded account
	// workflow with no same-named twin.
	provenance    *core.RunDefinitionProvenance
	provenanceErr error
}

func (s *memoryStore) GetRunDefinitionProvenance(context.Context, string) (*core.RunDefinitionProvenance, error) {
	if s.provenanceErr != nil {
		return nil, s.provenanceErr
	}
	if s.provenance != nil {
		return s.provenance, nil
	}
	return &core.RunDefinitionProvenance{Recorded: true, Ref: "trader-bot", Source: "user", ShadowKnown: true}, nil
}

func (s *memoryStore) CreateHostedHTTPActionTicket(_ context.Context, t core.HostedHTTPActionTicket) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, old := range s.tickets {
		if old.WorkflowID == t.WorkflowID && old.TemporalRunID == t.TemporalRunID && old.ActivityID == t.ActivityID {
			return false, nil
		}
	}
	t.OwnerUserID = "trusted-owner"
	t.ProjectID = "trusted-project"
	t.WorkflowName = "trader-bot"
	s.tickets = append(s.tickets, t)
	return true, nil
}
func (s *memoryStore) RedeemHostedHTTPActionTicket(_ context.Context, id, grant, digest string) (*core.HostedHTTPActionTicket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.tickets {
		t := &s.tickets[i]
		if t.ID == id && t.GrantID == grant && t.RequestSHA256 == digest && t.RedeemedAt == nil && t.ExpiresAt.After(time.Now()) {
			now := time.Now()
			t.RedeemedAt = &now
			out := *t
			return &out, nil
		}
	}
	return nil, nil
}

func actionTest(t *testing.T, name string, fn func(context.Context) error) {
	t.Helper()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	_, err := env.ExecuteActivity(name)
	require.NoError(t, err)
}
func newTestClient(t *testing.T, store Store, base string) *Client {
	t.Helper()
	c, err := New(Deps{Store: store, Worker: &configv1.WorkerConfig{HostedActionsUrl: base}, Sign: func() (string, error) { return "internal-token", nil }})
	require.NoError(t, err)
	return c.(*Client)
}

var sampleRequest = hostedhttp.Request{URL: "https://trader.example/rpc", Method: "POST", Body: map[string]any{"amount": 1}}

func TestIssueRequiresRealFixedActivity(t *testing.T) {
	store := &memoryStore{}
	c := newTestClient(t, store, "https://controller.example")
	_, err := c.Issue(context.Background(), "forged", "node", "grant", sampleRequest)
	require.Error(t, err)
	actionTest(t, "ExecuteTools", func(ctx context.Context) error {
		_, err := c.Issue(ctx, activity.GetInfo(ctx).WorkflowExecution.ID, "node", "grant", sampleRequest)
		require.Error(t, err)
		return nil
	})
	actionTest(t, "Action", func(ctx context.Context) error {
		_, err := c.Issue(ctx, "foreign-run", "node", "grant", sampleRequest)
		require.Error(t, err)
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		_, err = c.Issue(cancelled, activity.GetInfo(ctx).WorkflowExecution.ID, "node", "grant", sampleRequest)
		require.Error(t, err)
		return nil
	})
	require.Empty(t, store.tickets)
}

func TestIssueBoundToActivityAndDeadline(t *testing.T) {
	store := &memoryStore{}
	c := newTestClient(t, store, "https://controller.example")
	actionTest(t, "Action", func(ctx context.Context) error {
		info := activity.GetInfo(ctx)
		deadline := time.Now().Add(10 * time.Second)
		ctx, cancel := context.WithDeadline(ctx, deadline)
		defer cancel()
		id, err := c.Issue(ctx, info.WorkflowExecution.ID, "fixed-node", "grant", sampleRequest)
		require.NoError(t, err)
		require.NotEmpty(t, id)
		saved := store.tickets[0]
		digest, err := hostedhttp.RequestDigest(sampleRequest)
		require.NoError(t, err)
		require.Equal(t, info.WorkflowExecution.RunID, saved.TemporalRunID)
		require.Equal(t, info.ActivityID, saved.ActivityID)
		require.Equal(t, digest, saved.RequestSHA256)
		require.Equal(t, deadline, saved.ExpiresAt)
		_, err = c.Issue(ctx, info.WorkflowExecution.ID, "fixed-node", "grant", sampleRequest)
		require.Error(t, err)
		return nil
	})
}

func TestExecuteNeverResendsUncertainMutation(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		require.Equal(t, "Bearer internal-token", r.Header.Get("Authorization"))
		http.Error(w, "synthetic-sensitive-error", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	store := &memoryStore{}
	c := newTestClient(t, store, server.URL)
	actionTest(t, "Action", func(ctx context.Context) error {
		run := activity.GetInfo(ctx).WorkflowExecution.ID
		_, err := c.ExecuteAction(ctx, run, "node", "grant", sampleRequest)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "synthetic-sensitive-error")
		_, err = c.ExecuteAction(ctx, run, "node", "grant", sampleRequest)
		require.Error(t, err)
		return nil
	})
	require.EqualValues(t, 1, calls.Load())
}

// The controller's X-Hosted-Refusal tells a user's missing or revoked secret
// from a store outage (control-plane#2765). The former is a user error that
// says to re-save the secret; an outage, an unknown value and an old
// controller's missing header keep today's server-fault refusal.
func TestExecuteSecretRefusalClass(t *testing.T) {
	const generic = "hosted HTTP controller refused execution; request will not be repeated"
	for _, tc := range []struct {
		name, header string
		status       int
		user         bool
	}{
		{"not found", "secret_not_found", http.StatusForbidden, true},
		{"denied", "secret_denied", http.StatusForbidden, true},
		{"org suspended", "org_suspended", http.StatusForbidden, true},
		{"org closed", "org_closed", http.StatusForbidden, true},
		{"store outage", "secret_unavailable", http.StatusForbidden, false},
		{"old controller", "", http.StatusForbidden, false},
		{"unknown value", "secret_other", http.StatusForbidden, false},
		{"not a 403", "secret_not_found", http.StatusServiceUnavailable, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.header != "" {
					w.Header().Set("X-Hosted-Refusal", tc.header)
				}
				http.Error(w, "hosted HTTP use denied or unavailable", tc.status)
			}))
			defer server.Close()
			c := newTestClient(t, &memoryStore{}, server.URL)
			actionTest(t, "Action", func(ctx context.Context) error {
				_, err := c.ExecuteAction(ctx, activity.GetInfo(ctx).WorkflowExecution.ID, "node", "grant-1", sampleRequest)
				require.Error(t, err)
				var refused *SecretRefusedError
				if tc.user {
					require.ErrorAs(t, err, &refused)
					require.Equal(t, tc.header, refused.Refusal)
					require.Equal(t, svcerr.ClassUser, svcerr.Classify(err))
					require.Contains(t, err.Error(), "grant-1")
					want := map[string]string{"org_suspended": "is suspended", "org_closed": "is closed"}[tc.header]
					require.Contains(t, err.Error(), cmp.Or(want, "re-save it"))
					require.Equal(t, err.Error(), refused.PublicRefusal())
				} else {
					require.False(t, errors.As(err, &refused))
					require.Equal(t, svcerr.ClassServer, svcerr.Classify(err))
					require.EqualError(t, err, generic)
				}
				return nil
			})
		})
	}
}

func TestExecuteRedirectRefusedAndNativeResult(t *testing.T) {
	for _, redirect := range []bool{true, false} {
		t.Run(map[bool]string{true: "redirect", false: "result"}[redirect], func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if redirect {
					http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
					return
				}
				_, _ = w.Write([]byte(`{"content":"safe","data":{"json":{"n":9007199254740993}},"status_code":200,"is_error":false,"retryable":true}`))
			}))
			defer server.Close()
			c := newTestClient(t, &memoryStore{}, server.URL)
			actionTest(t, "Action", func(ctx context.Context) error {
				out, err := c.ExecuteAction(ctx, activity.GetInfo(ctx).WorkflowExecution.ID, "node", "grant", sampleRequest)
				if redirect {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
					require.Equal(t, "safe", out.Content)
					require.False(t, out.Retryable)
					_, conversionErr := structpb.NewStruct(out.Data)
					require.NoError(t, conversionErr, "native result numbers must be compatible with ActionOutput")
				}
				return nil
			})
			require.EqualValues(t, 1, calls.Load())
		})
	}
}

func TestRedeemMismatchDoesNotConsumeAndConcurrentSingleUse(t *testing.T) {
	store := &memoryStore{}
	c := newTestClient(t, store, "https://controller.example")
	actionTest(t, "Action", func(ctx context.Context) error {
		id, err := c.Issue(ctx, activity.GetInfo(ctx).WorkflowExecution.ID, "fixed-node", "grant", sampleRequest)
		require.NoError(t, err)
		digest, _ := hostedhttp.RequestDigest(sampleRequest)
		_, err = Redeem(ctx, store, RedeemRequest{id, "foreign", digest})
		require.Error(t, err)
		_, err = Redeem(ctx, store, RedeemRequest{id, "grant", strings.Repeat("0", 64)})
		require.Error(t, err)
		var wg sync.WaitGroup
		var successes atomic.Int32
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				out, err := Redeem(ctx, store, RedeemRequest{id, "grant", digest})
				if err == nil {
					successes.Add(1)
					require.Equal(t, "trusted-owner", out.OwnerUserID)
					require.Equal(t, "trader-bot", out.WorkflowName)
				}
			}()
		}
		wg.Wait()
		require.EqualValues(t, 1, successes.Load())
		return nil
	})
}

func TestNewFailsClosed(t *testing.T) {
	for _, base := range []string{"", "http://external.example", "http://controller.ns.svc.cluster.local:9443", "http://controller.ns.svc:9443", "http://10.0.0.8:8090", "http://admin-server:8090", "https://user:pass@controller.example", "https://controller.example/path", "https://controller.example?query=1"} {
		_, err := New(Deps{Store: &memoryStore{}, Worker: &configv1.WorkerConfig{HostedActionsUrl: base}, Sign: func() (string, error) { return "", errors.New("no token") }})
		require.Error(t, err, base)
	}
	_, err := New(Deps{Store: &memoryStore{}, Worker: &configv1.WorkerConfig{HostedActionsUrl: "http://external.example"}, Sign: func() (string, error) { return "t", nil }})
	require.ErrorContains(t, err, "requires HTTPS", "plaintext controller URLs are refused")
}

// Only loopback development may use HTTP. Cluster DNS does not provide TLS.
func TestNewAcceptsVerifiedHTTPSAndLoopbackHTTP(t *testing.T) {
	for _, base := range []string{
		"http://127.0.0.1:8090",
		"http://localhost:8090/",
		"https://controller.example",
	} {
		_, err := New(Deps{Store: &memoryStore{}, Worker: &configv1.WorkerConfig{HostedActionsUrl: base}, Sign: func() (string, error) { return "t", nil }})
		require.NoError(t, err, base)
	}
}
