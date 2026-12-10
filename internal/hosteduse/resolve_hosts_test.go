package hosteduse

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"

	"github.com/reliant-labs/reliant/internal/stepsecrets"
)

func okValuesWithHosts(hosts ...string) func(int, http.ResponseWriter) {
	return func(_ int, w http.ResponseWriter) {
		_ = json.NewEncoder(w).Encode(map[string]any{"values": []map[string]any{
			{"environment": "trader/staging", "name": "TRADER_KEY", "value": "stg_live/secret", "version": 3, "allowed_hosts": hosts},
		}})
	}
}

func resolveFor(t *testing.T, c *Client, host string) (map[stepsecrets.Ref]stepsecrets.Secret, error) {
	t.Helper()
	var (
		got map[stepsecrets.Ref]stepsecrets.Secret
		err error
	)
	actionTest(t, "Action", func(ctx context.Context) error {
		got, err = c.ResolveSecrets(ctx, activity.GetInfo(ctx).WorkflowExecution.ID, "deploy", []stepsecrets.Ref{traderRef}, host)
		return nil
	})
	return got, err
}

// The ticket carries the step's host: the digest it is bound to covers it, the
// request says so and says the worker holds the value to the hosts it gets
// back. The host is sent in hostlist's canonical form.
func TestResolveSecretsBindsTheTicketToTheStepsHost(t *testing.T) {
	c, ctl, store := newController(t, okValuesWithHosts("api.example.com"))
	got, err := resolveFor(t, c, "API.Example.COM.")
	require.NoError(t, err)

	require.Len(t, ctl.requests, 1)
	assert.Equal(t, "api.example.com", ctl.requests[0].Host)
	assert.True(t, ctl.requests[0].EnforcesHosts)
	require.Len(t, store.tickets, 1)
	assert.Equal(t, stepsecrets.RefsDigestForHost([]stepsecrets.Ref{traderRef}, "api.example.com"), store.tickets[0].RequestSHA256)
	assert.NotEqual(t, stepsecrets.RefsDigest([]stepsecrets.Ref{traderRef}), store.tickets[0].RequestSHA256)
	assert.Equal(t, []string{"api.example.com"}, got[traderRef].AllowedHosts)
	assert.Equal(t, "stg_live/secret", got[traderRef].Value)
}

// A target the host-list normalizer refuses has no canonical form: the host is
// left out and the ticket is today's refs digest. It is never a failure.
func TestResolveSecretsOmitsAHostTheNormalizerRefuses(t *testing.T) {
	for _, host := range []string{"", "127.0.0.1", "10.0.0.5", "[::1]", "::1", "localhost", "app.localhost", "intranet", "metadata.google.internal", "api.example.com:8443", "https://api.example.com"} {
		t.Run(host, func(t *testing.T) {
			c, ctl, store := newController(t, func(_ int, w http.ResponseWriter) { okValues(w) })
			got, err := resolveFor(t, c, host)
			require.NoError(t, err)
			require.Len(t, ctl.requests, 1)
			assert.Empty(t, ctl.requests[0].Host)
			assert.True(t, ctl.requests[0].EnforcesHosts)
			assert.Equal(t, stepsecrets.RefsDigest([]stepsecrets.Ref{traderRef}), store.tickets[0].RequestSHA256)
			assert.Empty(t, got[traderRef].AllowedHosts, "an entry that pins none returns none")
		})
	}
}

// The response decoder is strict about everything but accepts allowed_hosts.
func TestResolveSecretsDecodesAllowedHosts(t *testing.T) {
	c, _, _ := newController(t, okValuesWithHosts("a.example.com", "b.example.com"))
	got, err := resolveFor(t, c, "a.example.com")
	require.NoError(t, err)
	assert.Equal(t, []string{"a.example.com", "b.example.com"}, got[traderRef].AllowedHosts)

	c, _, _ = newController(t, func(_ int, w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"values":[{"environment":"trader/staging","name":"TRADER_KEY","value":"v","version":1,"allowed_hosts":["a.example.com"],"extra":1}]}`))
	})
	_, err = resolveFor(t, c, "a.example.com")
	require.Error(t, err, "an unknown field is still refused")
}
