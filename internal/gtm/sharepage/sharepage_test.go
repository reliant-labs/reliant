// Copyright (c) 2026 Reliant Labs

package sharepage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/middleware"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/gtm"
)

type fakeOpener struct {
	got   []gtm.OpenShareInput
	share gtm.SharedContent
	err   error
}

func (f *fakeOpener) OpenShare(_ context.Context, in gtm.OpenShareInput) (gtm.SharedContent, error) {
	f.got = append(f.got, in)
	return f.share, f.err
}

const token = "AAAAAAAAAAAAAAAAAAAAAA"

func serve(t *testing.T, o *fakeOpener, method, host, path, ua string) *httptest.ResponseRecorder {
	t.Helper()
	h := New(o, Config{Origin: "https://share.example.com"})
	require.NotNil(t, h)
	mux := http.NewServeMux()
	h.Register(mux, nil)
	req := httptest.NewRequest(method, path, nil)
	req.Host = host
	req.Header.Set("User-Agent", ua)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

const browser = "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15"

func TestOff(t *testing.T) {
	assert.Nil(t, New(&fakeOpener{}, Config{}))
	assert.Nil(t, New(nil, Config{Origin: "https://share.example.com"}))
	var h *Handler
	h.Register(http.NewServeMux(), nil) // a nil handler mounts nothing
}

func TestItemPage(t *testing.T) {
	o := &fakeOpener{share: gtm.SharedContent{Kind: gtm.ShareTargetItem, Title: "November <update>", BodyMD: "Revenue **grew**.\n\n<script>alert(1)</script>\n\n[site](https://acme.dev) ![x](https://evil.example/p.png)", PerRecipient: true}}
	rec := serve(t, o, http.MethodGet, "share.example.com", "/s/"+token, browser)
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, "<strong>grew</strong>")
	assert.NotContains(t, body, "<script>", "raw HTML is text, never markup")
	assert.Contains(t, body, "&lt;script&gt;")
	assert.Contains(t, body, "November &lt;update&gt;")
	assert.NotContains(t, body, "<img", "images are never loaded")
	assert.Contains(t, body, "This link was made for you. The sender can see when it is opened.")
	require.Len(t, o.got, 1)
	assert.Equal(t, gtm.OpenShareInput{Token: token, Kind: gtm.ShareViewPage, Client: gtm.ShareClientBrowser, Record: true}, o.got[0])

	h := rec.Header()
	assert.Equal(t, "noindex, nofollow, noarchive", h.Get("X-Robots-Tag"))
	assert.Equal(t, "no-referrer", h.Get("Referrer-Policy"))
	assert.Equal(t, "no-store", h.Get("Cache-Control"))
	assert.Equal(t, "nosniff", h.Get("X-Content-Type-Options"))
	assert.Equal(t, "DENY", h.Get("X-Frame-Options"))
	csp := h.Get("Content-Security-Policy")
	assert.Contains(t, csp, "default-src 'none'")
	assert.NotContains(t, csp, "script-src")
	assert.NotContains(t, csp, "unsafe")

	// The CSP admits the page's one style by its hash: the hash of exactly
	// what the page carries.
	m := regexp.MustCompile(`(?s)<style>(.*?)</style>`).FindStringSubmatch(body)
	require.Len(t, m, 2)
	sum := sha256.Sum256([]byte(m[1]))
	assert.Contains(t, csp, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
}

func TestMobileTableLabels(t *testing.T) {
	for _, tc := range []struct {
		name string
		md   string
	}{
		{"single column", "| Status |\n| --- |\n| Pending |"},
		{"first column needs a label", "| Status | Count |\n| --- | --- |\n| Pending | 4 |"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := &fakeOpener{share: gtm.SharedContent{Kind: gtm.ShareTargetItem, Title: "Shared", BodyMD: tc.md}}
			rec := serve(t, o, http.MethodGet, "share.example.com", "/s/"+token, browser)
			require.Equal(t, http.StatusOK, rec.Code)
			body := rec.Body.String()
			assert.Contains(t, body, `<td role="cell" data-label="Status">Pending</td>`)
			// When the header is hidden, every labeled cell (including the
			// first) must display its heading, in both light and dark themes.
			assert.Contains(t, body, `td[data-label]::before{content:attr(data-label) ": ";`)
			assert.Contains(t, body, `td[data-label]::before{color:#a8a29e}`)
			assert.NotContains(t, body, `td+td[data-label]::before`)
		})
	}
}

func TestRefusals(t *testing.T) {
	t.Run("another host is the not-found page, with no read", func(t *testing.T) {
		o := &fakeOpener{}
		rec := serve(t, o, http.MethodGet, "app.example.com", "/s/"+token, browser)
		assert.Equal(t, http.StatusNotFound, rec.Code)
		assert.Empty(t, o.got)
		assert.NotEmpty(t, rec.Header().Get("Content-Security-Policy"))
	})
	t.Run("not found is one page for every cause", func(t *testing.T) {
		rec := serve(t, &fakeOpener{err: gtm.ErrNotFound}, http.MethodGet, "share.example.com", "/s/"+token, browser)
		assert.Equal(t, http.StatusNotFound, rec.Code)
		assert.Contains(t, rec.Body.String(), "Link not available")
	})
	t.Run("storage down is unavailable", func(t *testing.T) {
		rec := serve(t, &fakeOpener{err: gtm.ErrAssetsUnavailable}, http.MethodGet, "share.example.com", "/s/"+token+"/file", browser)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	})
	t.Run("a client over its budget is refused before any read", func(t *testing.T) {
		o := &fakeOpener{err: gtm.ErrNotFound}
		h := New(o, Config{Origin: "https://share.example.com", Now: func() time.Time { return time.Unix(0, 0) }})
		mux := http.NewServeMux()
		h.Register(mux, nil)
		codes := map[int]int{}
		for range burst + 5 {
			req := httptest.NewRequest(http.MethodGet, "/s/"+token, nil)
			req.Host = "share.example.com"
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			codes[rec.Code]++
		}
		assert.Equal(t, map[int]int{http.StatusNotFound: burst, http.StatusTooManyRequests: 5}, codes)
		assert.Len(t, o.got, burst)
	})
}

func TestAssetPageAndFile(t *testing.T) {
	o := &fakeOpener{share: gtm.SharedContent{Kind: gtm.ShareTargetAsset, Title: "deck.pdf", Filename: "deck.pdf", SizeBytes: 3 << 20, AllowDownload: true}}
	rec := serve(t, o, http.MethodGet, "share.example.com", "/s/"+token, browser)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `href="`+token+`/file"`)
	assert.Contains(t, rec.Body.String(), "Download")
	assert.Contains(t, rec.Body.String(), "3.0 MB")

	o.share.DownloadURL = "https://bucket.example/gtm/o/a?sig"
	rec = serve(t, o, http.MethodGet, "share.example.com", "/s/"+token+"/file", browser)
	assert.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Equal(t, "https://bucket.example/gtm/o/a?sig", rec.Header().Get("Location"))
	assert.Equal(t, gtm.ShareViewDownload, o.got[len(o.got)-1].Kind)

	o.share.DownloadURL = ""
	rec = serve(t, o, http.MethodHead, "share.example.com", "/s/"+token+"/file", browser)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.False(t, o.got[len(o.got)-1].Record, "a HEAD records nothing")
}

func TestProductionStackPrivacy(t *testing.T) {
	for _, suffix := range []string{"", "/file"} {
		t.Run("route"+suffix, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			o := &fakeOpener{share: gtm.SharedContent{Kind: gtm.ShareTargetItem, Title: "Shared", BodyMD: "Hello"}}
			h := New(o, Config{Origin: "https://share.example.com", Logger: logger, TrustedProxyHops: 1})
			mux := http.NewServeMux()
			h.Register(mux, middleware.HTTPStack(logger, nil))
			req := httptest.NewRequest(http.MethodGet, "https://share.example.com/s/"+token+suffix+"?secret="+token, nil)
			req.RemoteAddr = "192.0.2.17:1234"
			req.Header.Set("X-Forwarded-For", "198.51.100.42")
			req.Header.Set("User-Agent", browser)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code)
			require.Len(t, o.got, 1)
			assert.Equal(t, token, o.got[0].Token)
			assert.Equal(t, gtm.ShareClientBrowser, o.got[0].Client)
			assert.Contains(t, logs.String(), "http request")
			assert.Contains(t, logs.String(), "audit")
			for _, secret := range []string{token, "192.0.2.17", "198.51.100.42"} {
				assert.NotContains(t, logs.String(), secret)
			}
		})
	}
}

func TestClassify(t *testing.T) {
	for ua, want := range map[string]gtm.ShareClient{
		browser: gtm.ShareClientBrowser,
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36": gtm.ShareClientBrowser,
		"Slackbot-LinkExpanding 1.0 (+https://api.slack.com/robots)":                                                  gtm.ShareClientLinkPreview,
		"facebookexternalhit/1.1": gtm.ShareClientLinkPreview,
		"LinkedInBot/1.0 (compatible; Mozilla/5.0; Apache-HttpClient +http://www.linkedin.com)": gtm.ShareClientLinkPreview,
		"Mozilla/5.0 (compatible; Barracuda Sentinel)":                                          gtm.ShareClientMailScanner,
		"Mozilla/5.0 (Windows NT 10.0) Proofpoint URL Defense":                                  gtm.ShareClientMailScanner,
		"curl/8.4.0": gtm.ShareClientOther,
		"Mozilla/5.0 (compatible; Googlebot/2.1)": gtm.ShareClientOther,
		"": gtm.ShareClientOther,
	} {
		assert.Equal(t, want, Classify(ua), ua)
	}
	assert.False(t, strings.Contains(csp, "script"))
}
