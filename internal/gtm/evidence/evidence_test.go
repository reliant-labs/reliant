// Copyright (c) 2026 Reliant Labs

package evidence

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/netguard"
)

const sha = "0123456789abcdef0123456789abcdef01234567"

// page is one canned answer.
type page struct {
	status int
	ctype  string
	body   string
	// location, with status 30x, is where it redirects.
	location string
}

// web answers requests from pages by URL, and records what was asked.
type web struct {
	pages map[string]page
	asked []string
	err   error
}

func (w *web) RoundTrip(r *http.Request) (*http.Response, error) {
	w.asked = append(w.asked, r.URL.String())
	if w.err != nil {
		return nil, w.err
	}
	p, ok := w.pages[r.URL.String()]
	if !ok {
		p = page{status: http.StatusNotFound}
	}
	h := http.Header{}
	if p.ctype != "" {
		h.Set("Content-Type", p.ctype)
	}
	if p.location != "" {
		h.Set("Location", p.location)
	}
	return &http.Response{StatusCode: p.status, Header: h, Body: io.NopCloser(strings.NewReader(p.body)), Request: r}, nil
}

func check(t *testing.T, w *web, url, excerpt string) (gtm.VerificationMethod, error) {
	t.Helper()
	return newChecker(w).CheckQuote(context.Background(), url, excerpt)
}

func reason(t *testing.T, err error) string {
	t.Helper()
	var ee *gtm.EvidenceError
	require.ErrorAs(t, err, &ee)
	require.ErrorIs(t, err, gtm.ErrEvidenceNotFound)
	return ee.Reason
}

const pricing = `<!doctype html><html><head><title>Pricing</title><style>.p{content:"$1 a month"}</style>
<script>var price = "Starter $1 per month";</script></head>
<body><h1>Plans</h1><p>The <b>Starter</b> plan costs&nbsp;$7&nbsp;per month,
billed   monthly.</p><p>It&rsquo;s free for 14&ndash;day trials.</p></body></html>`

func TestCheckQuote_Page(t *testing.T) {
	w := &web{pages: map[string]page{"https://render.example/pricing": {status: 200, ctype: "text/html; charset=utf-8", body: pricing}}}
	for name, excerpt := range map[string]string{
		"verbatim":                        "The Starter plan costs $7 per month",
		"spacing aside, across tags":      "The Starter plan costs $7 per month, billed monthly.",
		"markdown emphasis a fetch added": "The **Starter** plan costs $7 per month",
		"typographic forms folded":        "It's free for 14-day trials.",
		"typographic forms as written":    "It’s free for 14–day trials.",
	} {
		t.Run(name, func(t *testing.T) {
			m, err := check(t, w, "https://render.example/pricing", excerpt)
			require.NoError(t, err)
			assert.Equal(t, gtm.VerifiedQuoteFound, m)
		})
	}
	for name, excerpt := range map[string]string{
		"different words":       "The Starter plan costs $5 per month",
		"text only in a script": "Starter $1 per month",
		"text only in a style":  "$1 a month",
		"case differs":          "the starter plan costs $7 per month",
		"only spacing":          "   ",
	} {
		t.Run("refused/"+name, func(t *testing.T) {
			_, err := check(t, w, "https://render.example/pricing", excerpt)
			assert.Contains(t, reason(t, err), "not on that page")
		})
	}
}

func TestCheckQuote_PlainTextAndJSON(t *testing.T) {
	w := &web{pages: map[string]page{
		"https://acme.example/llms.txt":   {status: 200, ctype: "text/plain", body: "Acme supports *SAML* SSO on every plan."},
		"https://acme.example/plans.json": {status: 200, ctype: "application/json", body: `{"pro":{"seats":"up to 50 seats"}}`},
		"https://acme.example/logo.png":   {status: 200, ctype: "image/png", body: "\x89PNG"},
	}}
	m, err := check(t, w, "https://acme.example/llms.txt", "supports *SAML* SSO on every plan")
	require.NoError(t, err)
	assert.Equal(t, gtm.VerifiedQuoteFound, m)
	_, err = check(t, w, "https://acme.example/llms.txt", "supports SAML SSO on every plan")
	assert.Contains(t, reason(t, err), "not on that page", "markdown markers are ignored only in HTML")
	_, err = check(t, w, "https://acme.example/plans.json", "up to 50 seats")
	require.NoError(t, err)
	_, err = check(t, w, "https://acme.example/logo.png", "anything at all")
	assert.Contains(t, reason(t, err), "not a page of text")
}

func TestCheckQuote_CodePermalink(t *testing.T) {
	src := "package sso\n\n// EnableSAML turns on SAML single sign-on.\nfunc EnableSAML(org string) error {\n\treturn nil\n}\n"
	w := &web{pages: map[string]page{
		"https://raw.githubusercontent.com/acme/app/" + sha + "/internal/sso/saml.go": {status: 200, ctype: "text/plain; charset=utf-8", body: src},
		"https://gitlab.com/acme/group/app/-/raw/" + sha + "/saml.go":                 {status: 200, ctype: "text/plain", body: src},
		"https://bitbucket.org/acme/app/raw/" + sha + "/saml.go":                      {status: 200, ctype: "text/plain", body: src},
	}}
	for name, url := range map[string]string{
		"github, a line range": "https://github.com/acme/app/blob/" + sha + "/internal/sso/saml.go#L3-L4",
		"github, no range":     "https://github.com/acme/app/blob/" + sha + "/internal/sso/saml.go",
		"gitlab":               "https://gitlab.com/acme/group/app/-/blob/" + sha + "/saml.go#L3-4",
		"bitbucket":            "https://bitbucket.org/acme/app/src/" + sha + "/saml.go#lines-3:4",
	} {
		t.Run(name, func(t *testing.T) {
			m, err := check(t, w, url, "// EnableSAML turns on SAML single sign-on. func EnableSAML(")
			require.NoError(t, err)
			assert.Equal(t, gtm.VerifiedCodePermalink, m)
		})
	}
	t.Run("the raw file at the commit is what is read", func(t *testing.T) {
		w.asked = nil
		_, err := check(t, w, "https://github.com/acme/app/blob/"+sha+"/internal/sso/saml.go#L3", "EnableSAML turns on")
		require.NoError(t, err)
		assert.Equal(t, []string{"https://raw.githubusercontent.com/acme/app/" + sha + "/internal/sso/saml.go"}, w.asked)
	})
	t.Run("outside the line range is refused", func(t *testing.T) {
		_, err := check(t, w, "https://github.com/acme/app/blob/"+sha+"/internal/sso/saml.go#L1", "EnableSAML turns on")
		assert.Contains(t, reason(t, err), "internal/sso/saml.go line 1")
	})
	t.Run("a branch link is read as a page, and says to pin the commit", func(t *testing.T) {
		w.pages["https://github.com/acme/app/blob/main/internal/sso/saml.go"] = page{status: 200, ctype: "text/html", body: `<html><script>{"rawLines":["func EnableSAML("]}</script></html>`}
		_, err := check(t, w, "https://github.com/acme/app/blob/main/internal/sso/saml.go", "func EnableSAML(")
		assert.Contains(t, reason(t, err), "permalink pinned to a full commit SHA")
	})
}

func TestCheckQuote_Refusals(t *testing.T) {
	w := &web{pages: map[string]page{
		"https://acme.example/private": {status: 403},
		"https://acme.example/gone":    {status: 410},
		"https://acme.example/busy":    {status: 503},
		"https://acme.example/hop":     {status: 302, location: "http://acme.example/plain"},
		"https://acme.example/big":     {status: 200, ctype: "text/plain", body: strings.Repeat("a", MaxBodyBytes+1)},
	}}
	for url, want := range map[string]string{
		"http://acme.example/docs":         "must be an https URL",
		"https://user:pw@acme.example/":    "user name or password",
		"https://acme.example:8443/docs":   "no port",
		"https://127.0.0.1/docs":           "not an IP address",
		"https://[::1]/docs":               "not an IP address",
		"https://acme.example/private":     "only a public page",
		"https://acme.example/gone":        "not found (HTTP 410)",
		"https://acme.example/busy":        "HTTP 503",
		"https://acme.example/hop":         "redirected off https",
		"https://acme.example/big":         "larger than 5 MiB",
		"https://acme.example/not-there-1": "not found (HTTP 404)",
	} {
		t.Run(url, func(t *testing.T) {
			_, err := check(t, w, url, "some words to find")
			assert.Contains(t, reason(t, err), want)
		})
	}
	t.Run("an address the egress guard refuses", func(t *testing.T) {
		_, err := check(t, &web{err: netguard.ErrBlockedAddress}, "https://internal.example/", "some words to find")
		assert.Contains(t, reason(t, err), "not public")
	})
	t.Run("any other failure says nothing of its cause", func(t *testing.T) {
		_, err := check(t, &web{err: errors.New("dial tcp 10.1.2.3:443: secret detail")}, "https://acme.example/", "some words to find")
		assert.NotContains(t, reason(t, err), "10.1.2.3")
	})
}

// The real checker refuses a private address at the socket, through the
// deployment's policy.
func TestNew_GuardsEgress(t *testing.T) {
	c := New(Deps{Network: &configv1.NetworkConfig{}})
	_, err := c.CheckQuote(context.Background(), "https://localhost./", "some words to find")
	assert.Contains(t, reason(t, err), "not public")
}
