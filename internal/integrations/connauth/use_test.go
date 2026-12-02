// Copyright (c) 2025 Reliant Labs

package connauth_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

const docsScope = "https://www.googleapis.com/auth/documents"

func docsSpec() *reliantv1.ConnectionSpec {
	return &reliantv1.ConnectionSpec{
		BaseUrl: "https://docsmcp.googleapis.com",
		Use:     &reliantv1.ConnectionUse{Integration: "google", Scopes: []string{docsScope}},
	}
}

func missingScopes() error {
	return &connections.Error{Code: connections.CodeFailedPrecondition, Reason: connections.ReasonMissingScopes, Message: "allow access"}
}

// A use's ref carries the integration it connects through and the scopes it
// needs, from the connection spec's `use`, at every door; an integration with
// connections of its own sends the ref as before.
func TestUse_RefCarriesViaAndScopes(t *testing.T) {
	ctx := context.Background()
	want := connections.Ref{IntegrationID: "google_docs", Via: "google", RequiredScopes: connections.NewScopes(docsScope)}
	m := &connauth.MockResolver{
		ForCallFunc: func(context.Context, connections.CallSite, connections.Ref) (*connections.Resolved, error) {
			return nil, missingScopes()
		},
		ForUserFunc: func(context.Context, string, connections.Ref) (*connections.Resolved, error) {
			return nil, missingScopes()
		},
		UsableFunc: func(_ context.Context, _ connections.CallSite, refs []connections.Ref) (map[connections.Ref]error, error) {
			out := map[connections.Ref]error{}
			for _, r := range refs {
				if r.Via != "" {
					out[r] = missingScopes()
				} else {
					out[r] = nil
				}
			}
			return out, nil
		},
	}
	src := connauth.New(connauth.Deps{Resolver: m, Broker: connauth.NewBrokers().Get})

	_, err := src.Credential(ctx, httpaction.CredentialRequest{RunID: "r", IntegrationID: "google_docs", Connection: docsSpec(), ServerPlaced: true})
	var ce *httpaction.CredentialError
	require.ErrorAs(t, err, &ce)
	require.Equal(t, httpaction.CodeFailedPrecondition, ce.Code)
	require.Equal(t, connections.ReasonMissingScopes, ce.Reason, "missing_scopes reaches the caller as its reason")
	require.Equal(t, want, m.ForCallCalls()[0].Ref)

	_, err = src.ForUser("alice").Credential(ctx, httpaction.CredentialRequest{IntegrationID: "google_docs", Connection: docsSpec(), ServerPlaced: true})
	require.ErrorAs(t, err, &ce)
	require.Equal(t, want, m.ForUserCalls()[0].Ref)

	usable, err := src.UsableIntegrations(ctx, "r", map[string]*reliantv1.ConnectionSpec{
		"google_docs": docsSpec(),
		"github":      {BaseUrl: "https://api.github.com"},
	})
	require.NoError(t, err)
	require.Equal(t, map[string]bool{"github": true}, usable, "Docs tools stay hidden until documents is granted")
	refs := m.UsableCalls()[0].Refs
	require.ElementsMatch(t, []connections.Ref{want, {IntegrationID: "github"}}, refs)
}
