// Copyright (c) 2026 Reliant Labs

package credwire_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"

	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/credwire"
	"github.com/reliant-labs/reliant/internal/integrations/reliantcloud"
)

// The Reliant Cloud broker a hosted deployment registers can mint both kinds
// of token, under different names: a mint rotates the (user, org)'s live token
// of its name, so one name for both would revoke each kind's cached token when
// the other is minted.
func TestHostedReliantCloudBrokerMintsBothKindsUnderTheirOwnNames(t *testing.T) {
	var mu sync.Mutex
	var names []string
	var scopes [][]string
	cp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name   string   `json:"name"`
			Scopes []string `json:"scopes"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		names, scopes = append(names, req.Name), append(scopes, req.Scopes)
		mu.Unlock()
		minted, err := fat.Mint()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"secret": minted.Plaintext, "scopes": req.Scopes})
	}))
	t.Cleanup(cp.Close)

	src, err := credwire.New(nil, &configv1.ControlPlaneConfig{Url: cp.URL, InternalServiceSecret: "s"})
	require.NoError(t, err)
	broker, ok := src.Broker(reliantcloud.BrokerID)
	require.True(t, ok)
	byCall, ok := broker.(connauth.CallScopedBroker)
	require.True(t, ok, "asked by what the call needs")

	for _, required := range [][]string{{"obs:read"}, {"vuln:read"}} {
		_, err := byCall.CallCredential(context.Background(), "alice", "org-1", required)
		require.NoError(t, err, "%v", required)
	}

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, [][]string{{"obs:read", "deploy:read", "tests:read"}, {"vuln:read"}}, scopes)
	require.Len(t, names, 2)
	assert.NotEqual(t, names[0], names[1])
}
