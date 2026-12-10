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
		got, err = c.ResolveSecrets(ctx, activity.GetInfo(ctx).WorkflowExecution.ID, "deploy", []stepsecrets.Ref{traderRef}, host, true)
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

// The caller states whether it holds the request to the returned hosts: the
// controller refuses a pinned value to one that does not, so the flag is the
// caller's to set, not the client's to assume.
func TestResolveSecretsSendsWhatTheCallerSaysAboutEnforcement(t *testing.T) {
	for _, enforces := range []bool{true, false} {
		c, ctl, _ := newController(t, func(_ int, w http.ResponseWriter) { okValues(w) })
		actionTest(t, "Action", func(ctx context.Context) error {
			_, err := c.ResolveSecrets(ctx, activity.GetInfo(ctx).WorkflowExecution.ID, "deploy", []stepsecrets.Ref{traderRef}, "api.example.com", enforces)
			require.NoError(t, err)
			return nil
		})
		require.Len(t, ctl.requests, 1)
		assert.Equal(t, enforces, ctl.requests[0].EnforcesHosts)
	}
}

// A returned allowed_hosts is the pin the worker holds the request to, so it is
// taken only in the form the controller promises: non-empty, sorted, unique and
// canonical. Anything else fails the resolution, once, with nothing handed
// over, rather than reading as "no pin".
func TestResolveSecretsRefusesAnAllowedHostsListItCannotHold(t *testing.T) {
	for name, hosts := range map[string]string{
		"present but empty":  `[]`,
		"an upper-case host": `["API.example.com"]`,
		"a trailing dot":     `["api.example.com."]`,
		"a port":             `["api.example.com:443"]`,
		"a wildcard":         `["*.example.com"]`,
		"an IP address":      `["203.0.113.9"]`,
		"unsorted":           `["b.example.com","a.example.com"]`,
		"a duplicate":        `["a.example.com","a.example.com"]`,
		"an empty entry":     `[""]`,
		"a Unicode host":     `["bücher.example"]`,
		"a scheme":           `["https://a.example.com"]`,
	} {
		t.Run(name, func(t *testing.T) {
			c, ctl, _ := newController(t, func(_ int, w http.ResponseWriter) {
				_, _ = w.Write([]byte(`{"values":[{"environment":"trader/staging","name":"TRADER_KEY","value":"stg_live/secret","version":3,"allowed_hosts":` + hosts + `}]}`))
			})
			got, err := resolveFor(t, c, "a.example.com")
			require.ErrorContains(t, err, "response is invalid")
			assert.Nil(t, got)
			assert.NotContains(t, err.Error(), "stg_live/secret")
			assert.Len(t, ctl.requests, 1, "an invalid answer is not retried")
		})
	}
	// null and absent are both "no pin".
	for name, field := range map[string]string{"absent": ``, "null": `,"allowed_hosts":null`} {
		t.Run(name, func(t *testing.T) {
			c, _, _ := newController(t, func(_ int, w http.ResponseWriter) {
				_, _ = w.Write([]byte(`{"values":[{"environment":"trader/staging","name":"TRADER_KEY","value":"v","version":3` + field + `}]}`))
			})
			got, err := resolveFor(t, c, "a.example.com")
			require.NoError(t, err)
			assert.Empty(t, got[traderRef].AllowedHosts)
		})
	}
}

// One answer per ref. A pinned entry followed by an unpinned duplicate (or the
// reverse, or two identical ones) would let the later replace the earlier and
// drop the pin, so the response is refused whole, with nothing handed over and
// no retry.
func TestResolveSecretsRefusesAResponseThatAnswersARefTwice(t *testing.T) {
	entry := func(hosts string) string {
		return `{"environment":"trader/staging","name":"TRADER_KEY","value":"stg_live/secret","version":3` + hosts + `}`
	}
	pinned, unpinned := entry(`,"allowed_hosts":["api.example.com"]`), entry(``)
	for name, values := range map[string]string{
		"a pinned entry then an unpinned duplicate": pinned + `,` + unpinned,
		"an unpinned entry then a pinned duplicate": unpinned + `,` + pinned,
		"two identical entries":                     pinned + `,` + pinned,
	} {
		t.Run(name, func(t *testing.T) {
			c, ctl, _ := newController(t, func(_ int, w http.ResponseWriter) { _, _ = w.Write([]byte(`{"values":[` + values + `]}`)) })
			got, err := resolveFor(t, c, "api.example.com")
			require.EqualError(t, err, "secret resolution response is invalid")
			assert.Nil(t, got)
			assert.Len(t, ctl.requests, 1, "an invalid answer is not retried")
		})
	}
}
