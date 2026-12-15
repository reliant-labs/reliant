// Copyright (c) 2025 Reliant Labs

package secretasks

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

func lit(v string) *reliantv1.CelString {
	return &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: v}}
}

func TestOfNormalizesWhatIsAsked(t *testing.T) {
	a, err := Of("CP", &reliantv1.SecretDeclaration{
		Environment: lit(" reliant/prod "),
		Mint: &reliantv1.SecretDeclarationMint{
			AccessToken: &reliantv1.SecretDeclarationAccessToken{Scopes: []string{"obs:read", "deploy:read", "obs:read"}},
			Hosts:       []string{"API.Reliantlabs.io"},
			Reason:      "  analytics ",
		},
	})
	require.NoError(t, err)
	assert.Equal(t, Ask{
		Name: "CP", Environment: "reliant/prod", Kind: KindMint,
		Scopes: []string{"deploy:read", "obs:read"}, TTLDays: DefaultTTLDays,
		Hosts: []string{"api.reliantlabs.io"}, Reason: "analytics",
	}, *a)
	assert.Equal(t, "CP in reliant/prod: sent only to api.reliantlabs.io; the control plane mints a token with deploy:read, obs:read, replaced every 30 days", a.Describe())

	g, err := Of("ATTIO", &reliantv1.SecretDeclaration{Environment: lit("reliant/prod"), Request: &reliantv1.SecretDeclarationRequest{Hosts: []string{"api.attio.com"}}})
	require.NoError(t, err)
	assert.Equal(t, KindGrant, g.Kind, "a request is a grant unless it says provide")
	assert.Empty(t, g.Scopes)
	assert.Zero(t, g.TTLDays)

	none, err := Of("PLAIN", &reliantv1.SecretDeclaration{Environment: lit("ops/prod")})
	require.NoError(t, err)
	assert.Nil(t, none, "a declaration without mint: or request: asks for nothing")
}

func TestOfRefusesAReasonWithControlCharacters(t *testing.T) {
	_, err := Of("A", &reliantv1.SecretDeclaration{Environment: lit("p/e"), Request: &reliantv1.SecretDeclarationRequest{Hosts: []string{"api.attio.com"}, Reason: "x\x1b[2Jy"}})
	var refused *Error
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "request.reason", refused.Field)
}

func TestAllSkipsRefusedDeclarations(t *testing.T) {
	asks, refused := All(&reliantv1.Workflow{Secrets: map[string]*reliantv1.SecretDeclaration{
		"B":   {Environment: lit("p/e"), Request: &reliantv1.SecretDeclarationRequest{Kind: "provide", Hosts: []string{"api.b.com"}}},
		"A":   {Environment: lit("p/e"), Request: &reliantv1.SecretDeclarationRequest{Hosts: []string{"api.a.com"}}},
		"BAD": {Environment: lit("p/e"), Request: &reliantv1.SecretDeclarationRequest{}},
		"NO":  {Environment: lit("p/e")},
	}})
	require.Len(t, asks, 2)
	assert.Equal(t, "A", asks[0].Name)
	assert.Equal(t, "B", asks[1].Name)
	assert.Equal(t, KindProvide, asks[1].Kind)
	assert.Contains(t, refused, "BAD")
	assert.NotContains(t, refused, "NO")
}
