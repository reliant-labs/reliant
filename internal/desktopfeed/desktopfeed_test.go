// Copyright (c) 2026 Reliant Labs
package desktopfeed

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// latestMac is latest-mac.yml as electron-builder writes it.
const latestMac = `version: 1.53.10
files:
  - url: Reliant-1.53.10-mac-arm64.zip
    sha512: abc
    size: 321421115
path: Reliant-1.53.10-mac-x64.zip
sha512: abc
releaseDate: '2026-12-04T17:11:00.000Z'
`

func TestVersionReadsTheFeed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest-mac.yml":
			_, _ = io.WriteString(w, latestMac)
		case "/latest.yml":
			_, _ = io.WriteString(w, "files: []\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	feeds := New(Deps{BaseURL: srv.URL + "/", HTTPClient: srv.Client()})

	v, err := feeds.Version(context.Background(), "latest-mac.yml")
	require.NoError(t, err)
	assert.Equal(t, "1.53.10", v)

	_, err = feeds.Version(context.Background(), "latest.yml")
	assert.ErrorContains(t, err, "names no version")

	_, err = feeds.Version(context.Background(), "latest-linux.yml")
	assert.ErrorContains(t, err, "HTTP 404")
}

func TestParseVersion(t *testing.T) {
	v, err := ParseVersion("latest.yml", []byte("version: v1.54.1\n"))
	require.NoError(t, err)
	assert.Equal(t, "1.54.1", v, "a leading v is dropped")

	_, err = ParseVersion("latest.yml", []byte("version: [\n"))
	assert.Error(t, err)
}
