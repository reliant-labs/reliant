// Copyright (c) 2026 Reliant Labs

package assetrelay_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/gtm/assetrelay"
)

const key = "gtm/org-a/01ASSET"

func sign() (string, error) { return "internal-token", nil }

// seen is one request the stub API server received.
type seen struct {
	path, auth, query string
	body              []byte
}

func stub(t *testing.T, status int) (assetrelay.Service, *[]seen) {
	t.Helper()
	var got []seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, seen{path: r.URL.Path, auth: r.Header.Get("Authorization"), query: r.URL.RawQuery, body: b})
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	svc, err := assetrelay.New(assetrelay.Deps{Worker: &configv1.WorkerConfig{GtmAssetsApiUrl: srv.URL}, Sign: sign})
	require.NoError(t, err)
	return svc, &got
}

// Put sends the bytes, the asset's org, key, type and size, with the
// internal-service bearer, to the API server's PutPath.
func TestPutCallsTheAPIServer(t *testing.T) {
	svc, got := stub(t, http.StatusNoContent)
	require.NoError(t, svc.Put(context.Background(), key, strings.NewReader("hello"), gtm.PutOptions{ContentType: "text/plain", Size: 5}))
	require.Len(t, *got, 1)
	r := (*got)[0]
	assert.Equal(t, assetrelay.PutPath, r.path)
	assert.Equal(t, "Bearer internal-token", r.auth)
	assert.Equal(t, "content_type=text%2Fplain&key=gtm%2Forg-a%2F01ASSET&org_id=org-a&size=5", r.query)
	assert.Equal(t, "hello", string(r.body))
}

func TestDeleteCallsTheAPIServer(t *testing.T) {
	svc, got := stub(t, http.StatusNoContent)
	require.NoError(t, svc.Delete(context.Background(), key+".upload"))
	require.Len(t, *got, 1)
	var req assetrelay.DeleteRequest
	require.NoError(t, json.Unmarshal((*got)[0].body, &req))
	assert.Equal(t, assetrelay.DeleteRequest{OrgID: "org-a", Key: key + ".upload"}, req)
	assert.Equal(t, assetrelay.DeletePath, (*got)[0].path)
}

func TestRefusalsAreErrors(t *testing.T) {
	off, _ := stub(t, http.StatusServiceUnavailable)
	require.ErrorIs(t, off.Delete(context.Background(), key), gtm.ErrAssetsUnavailable, "no bucket on the API server")
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusBadRequest, http.StatusFound} {
		svc, _ := stub(t, status)
		require.Error(t, svc.Put(context.Background(), key, strings.NewReader("x"), gtm.PutOptions{ContentType: "text/plain", Size: 1}), "status %d", status)
	}
}

func TestNewRefusesWhatIsNotAnAPIServerBaseURL(t *testing.T) {
	for _, u := range []string{"", "reliant-api-server:9090", "ftp://host", "http://", "http://u:p@host", "http://host/path", "http://host?x=1"} {
		_, err := assetrelay.New(assetrelay.Deps{Worker: &configv1.WorkerConfig{GtmAssetsApiUrl: u}, Sign: sign})
		assert.Error(t, err, "%q", u)
	}
	ok := &configv1.WorkerConfig{GtmAssetsApiUrl: "http://reliant-api-server.ns.svc.cluster.local:9090"}
	_, err := assetrelay.New(assetrelay.Deps{Worker: ok, Sign: nil})
	require.Error(t, err, "no signer")
	_, err = assetrelay.New(assetrelay.Deps{Worker: ok, Sign: sign})
	require.NoError(t, err)
}
