// Copyright (c) 2025 Reliant Labs

package connections

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
)

// graphManifest is a GraphQL provider in Linear's shape: one endpoint, a raw
// API key in Authorization, and a "who am I" that is a POSTed query.
const graphManifest = `
id: graph
version: 1
display_name: Graph
connection:
  base_url: https://api.graph.example
  auth:
    - api_key: { in: header, name: Authorization, label: API key }
  probe:
    method: POST
    path: /graphql
    body:
      query: "{ viewer { id name } organization { id name urlKey } }"
    external_id: response.data.organization.id
    label: response.data.organization.name
    sender_id: response.data.viewer.id
`

const graphSecret = "lin_api_canary_7f3a"

func graphProvider(t *testing.T, doc string) *Provider {
	t.Helper()
	m, err := manifest.Parse([]byte(doc), manifest.TrustCurated)
	require.NoError(t, err)
	reg, err := ProvidersFromCatalog([]*reliantv1.IntegrationManifest{m}, OAuthClientsFromEnv(func(string) string { return "" }))
	require.NoError(t, err)
	prov, ok := reg.Get("graph")
	require.True(t, ok)
	return prov
}

// sent is what the fake provider saw of one probe request.
type sent struct {
	method, url, contentType, auth string
	body                           []byte
	hasBody                        bool
}

// answering is a provider that records the request and answers status/body.
func answering(got *sent, status int, body string) doerFunc {
	return func(r *http.Request) (*http.Response, error) {
		*got = sent{method: r.Method, url: r.URL.String(), contentType: r.Header.Get("Content-Type"), auth: r.Header.Get("Authorization")}
		if r.Body != nil && r.Body != http.NoBody {
			got.hasBody = true
			got.body, _ = io.ReadAll(r.Body)
		}
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
}

func withKey(r *http.Request) error {
	r.Header.Set("Authorization", graphSecret)
	return nil
}

// A probe that declares a body POSTs exactly that JSON, as
// application/json, to the declared host, and reads the account from the
// GraphQL answer.
func TestProbePostsItsLiteralBody(t *testing.T) {
	prov := graphProvider(t, graphManifest)
	var got sent
	who, err := prov.identify(context.Background(), answering(&got, http.StatusOK,
		`{"data":{"viewer":{"id":"u-1","name":"Ada"},"organization":{"id":"o-9","name":"Acme","urlKey":"acme"}}}`), nil, withKey)
	require.NoError(t, err)
	assert.Equal(t, "POST", got.method)
	assert.Equal(t, "https://api.graph.example/graphql", got.url)
	assert.Equal(t, "application/json", got.contentType)
	assert.Equal(t, graphSecret, got.auth)
	assert.Equal(t, `{"query":"{ viewer { id name } organization { id name urlKey } }"}`, string(got.body))
	assert.Equal(t, Identity{ExternalAccountID: "o-9", AccountLabel: "Acme", SenderID: "u-1"}, who)
}

// A probe without a body is sent as before: GitHub's GET /user carries no
// body and no Content-Type, and a bodiless POST stays bodiless.
func TestProbeWithoutABodyIsUnchanged(t *testing.T) {
	reg, err := ProvidersFromCatalog(catalog.MustBuiltin().Manifests(), OAuthClientsFromEnv(func(string) string { return "" }))
	require.NoError(t, err)
	gh, ok := reg.Get("github")
	require.True(t, ok)
	var got sent
	_, err = gh.identify(context.Background(), answering(&got, http.StatusOK, `{"login":"octo","id":1}`), nil, withKey)
	require.NoError(t, err)
	assert.Equal(t, sent{method: "GET", url: "https://api.github.com/user", auth: graphSecret}, got)

	bare := strings.Replace(graphManifest, "    body:\n      query: \"{ viewer { id name } organization { id name urlKey } }\"\n", "", 1)
	require.NotEqual(t, graphManifest, bare)
	_, err = graphProvider(t, bare).identify(context.Background(), answering(&got, http.StatusOK, `{"data":{"organization":{"id":"o"}}}`), nil, withKey)
	require.NoError(t, err)
	assert.Equal(t, sent{method: "POST", url: "https://api.graph.example/graphql", auth: graphSecret}, got)
}

// GraphQL answers a refused or failed query with HTTP 200 and an errors
// array, and data null. The probe's expressions read fields that are then
// absent, so the probe fails rather than recording an empty account; with
// an ok expression on errors it fails as a refused credential.
func TestProbeFailsOnGraphQLErrorsWithStatus200(t *testing.T) {
	refused := `{"data":null,"errors":[{"message":"Authentication required","extensions":{"code":"AUTHENTICATION_ERROR"}}]}`
	partial := `{"data":{"viewer":{"id":"u-1"},"organization":null},"errors":[{"message":"forbidden"}]}`
	for name, body := range map[string]string{"data null": refused, "field null": partial, "no data": `{"errors":[{"message":"x"}]}`} {
		_, err := graphProvider(t, graphManifest).identify(context.Background(), answering(&sent{}, http.StatusOK, body), nil, withKey)
		var pe *probeError
		require.ErrorAs(t, err, &pe, name)
		assert.Equal(t, "unreachable", pe.class, name)
	}

	withOK := strings.Replace(graphManifest, "    external_id:", "    ok: \"!has(response.errors)\"\n    external_id:", 1)
	for name, body := range map[string]string{"data null": refused, "field null": partial} {
		_, err := graphProvider(t, withOK).identify(context.Background(), answering(&sent{}, http.StatusOK, body), nil, withKey)
		var pe *probeError
		require.ErrorAs(t, err, &pe, name)
		assert.Equal(t, "unauthorized", pe.class, name)
	}
	_, err := graphProvider(t, withOK).identify(context.Background(), answering(&sent{}, http.StatusOK,
		`{"data":{"viewer":{"id":"u"},"organization":{"id":"o","name":"n"}}}`), nil, withKey)
	require.NoError(t, err, "ok passes when there are no errors")
}

// Whatever the provider answers, even an error that echoes the credential
// back, the probe's error names only a class.
func TestProbeErrorNeverCarriesTheCredential(t *testing.T) {
	echo := `{"errors":[{"message":"invalid key ` + graphSecret + `"}],"key":"` + graphSecret + `"}`
	for _, tc := range []struct {
		status int
		body   string
	}{
		{http.StatusOK, echo},
		{http.StatusBadRequest, echo},
		{http.StatusUnauthorized, echo},
		{http.StatusInternalServerError, echo},
		{http.StatusOK, "not json " + graphSecret},
	} {
		_, err := graphProvider(t, graphManifest).identify(context.Background(), answering(&sent{}, tc.status, tc.body), nil, withKey)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), graphSecret, "status %d", tc.status)
		assert.NotContains(t, err.Error(), "lin_api", "status %d", tc.status)
	}
}
