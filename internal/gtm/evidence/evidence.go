// Copyright (c) 2026 Reliant Labs

package evidence

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/netguard"
)

const (
	// MaxBodyBytes bounds one source read, after decompression.
	MaxBodyBytes = 5 << 20
	// FetchTimeout bounds one source read, redirects included.
	FetchTimeout = 20 * time.Second
	// MaxRedirects is the most redirects a read follows.
	MaxRedirects = 3
	// userAgent names the check to the site it reads.
	userAgent = "Mozilla/5.0 (compatible; ReliantEvidenceCheck/1.0; +https://reliantlabs.io)"
)

// Deps is what the checker reads the web under.
type Deps struct {
	// Network is ServerProcessConfig.network. The checker reads under
	// netguard.ForDeployment of its allow_private_egress: a transport that
	// refuses a private, loopback, link-local or metadata address at the
	// socket, whatever name or redirect led there, unless an operator opted
	// a self-hosted deployment in. nil is the default, refused.
	Network *configv1.NetworkConfig
}

// checker is gtm.EvidenceChecker over public https.
type checker struct {
	client *http.Client
}

// New is the checker under d.Network's egress policy.
func New(d Deps) Service {
	return newChecker(netguard.ForDeployment(d.Network.GetAllowPrivateEgress()).Transport())
}

// newChecker is the checker over rt (tests route it in process).
func newChecker(rt http.RoundTripper) *checker {
	return &checker{client: &http.Client{Timeout: FetchTimeout, Transport: rt, CheckRedirect: checkRedirect}}
}

var (
	errTooManyRedirects = errors.New("too many redirects")
	errRedirectNotHTTPS = errors.New("a redirect off https")
)

// checkRedirect follows at most MaxRedirects redirects, each to a plain
// https URL.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > MaxRedirects {
		return errTooManyRedirects
	}
	if publicHTTPS(req.URL) != nil {
		return errRedirectNotHTTPS
	}
	return nil
}

// refused is a check that did not confirm the evidence, saying why.
func refused(format string, args ...any) error {
	return &gtm.EvidenceError{Reason: fmt.Sprintf(format, args...)}
}

// publicHTTPS refuses a URL the check never reads: not https, a user name
// or password, a port, or an IP address for a host.
func publicHTTPS(u *url.URL) error {
	host := u.Hostname()
	switch {
	case !strings.EqualFold(u.Scheme, "https") || u.Opaque != "":
		return refused("the source must be an https URL")
	case u.User != nil:
		return refused("the source URL must not carry a user name or password")
	case host == "" || (u.Port() != "" && u.Port() != "443"):
		return refused("the source URL must name a host, and no port")
	case net.ParseIP(host) != nil:
		return refused("the source URL must name a host, not an IP address")
	}
	return nil
}

// CheckQuote implements gtm.EvidenceChecker.
func (c *checker) CheckQuote(ctx context.Context, sourceURL, excerpt string) (gtm.VerificationMethod, error) {
	u, err := url.Parse(strings.TrimSpace(sourceURL))
	if err != nil {
		return "", refused("the source URL does not parse")
	}
	if err := publicHTTPS(u); err != nil {
		return "", err
	}
	if p, ok := parsePermalink(u); ok {
		body, _, err := c.get(ctx, p.raw)
		if err != nil {
			return "", err
		}
		if !contains(p.lines(string(body)), excerpt, false) {
			return "", refused("the excerpt is not in %s at that commit: quote the file's words exactly as they are there", p.where())
		}
		return gtm.VerifiedCodePermalink, nil
	}
	body, ctype, err := c.get(ctx, u)
	if err != nil {
		return "", err
	}
	text, isHTML, err := pageText(body, ctype)
	if err != nil {
		return "", err
	}
	if !contains(text, excerpt, isHTML) {
		if codeHost(u.Hostname()) {
			return "", refused("the excerpt is not on that page. A repo file is checked through a permalink pinned to a full commit SHA (…/blob/<40-hex sha>/path#L10-L20); a branch link or a repo page is not")
		}
		return "", refused("the excerpt is not on that page. Quote the page's words exactly as it shows them (plain words, no markdown or link syntax); a page that renders its text with JavaScript cannot be checked")
	}
	return gtm.VerifiedQuoteFound, nil
}

// get reads u: a 200 answer's body, at most MaxBodyBytes, and its media
// type. Anything else is a refusal saying why.
func (c *checker) get(ctx context.Context, u *url.URL) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", refused("the source URL is not a valid request")
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain;q=0.9,*/*;q=0.5")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, "", fetchRefusal(err)
	}
	defer resp.Body.Close()
	switch code := resp.StatusCode; code {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, "", refused("the source refused the server (HTTP %d): only a public page can be checked", code)
	case http.StatusNotFound, http.StatusGone:
		return nil, "", refused("the source was not found (HTTP %d)", code)
	default:
		return nil, "", refused("the source answered HTTP %d, not 200; try again later", code)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBodyBytes+1))
	if err != nil {
		return nil, "", refused("the source could not be read in full; try again later")
	}
	if len(body) > MaxBodyBytes {
		return nil, "", refused("the source is larger than %d MiB", MaxBodyBytes>>20)
	}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return body, strings.ToLower(mediaType), nil
}

// fetchRefusal says why a read failed, in fixed words.
func fetchRefusal(err error) error {
	var ne net.Error
	switch {
	case errors.Is(err, netguard.ErrBlockedAddress):
		return refused("the source's address is not public: only public https pages can be checked")
	case errors.Is(err, errTooManyRedirects):
		return refused("the source redirected more than %d times", MaxRedirects)
	case errors.Is(err, errRedirectNotHTTPS):
		return refused("the source redirected off https")
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return refused("the source did not answer in time; try again later")
	}
	return refused("the source could not be fetched; check the URL, or try again later")
}

// codeHost reports whether host is a code host whose pages are checked only
// through a commit-pinned permalink.
func codeHost(host string) bool {
	host = strings.ToLower(host)
	return host == "github.com" || host == "www.github.com" || host == "gitlab.com" || host == "bitbucket.org"
}

var (
	reSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)
	// Line fragments: GitHub's L10 / L10-L20, GitLab's L10 / L10-20,
	// Bitbucket's lines-10 / lines-10:20.
	reGitHubLines    = regexp.MustCompile(`^L(\d+)(?:-L(\d+))?$`)
	reGitLabLines    = regexp.MustCompile(`^L(\d+)(?:-(\d+))?$`)
	reBitbucketLines = regexp.MustCompile(`^lines-(\d+)(?::(\d+))?$`)
)

// permalink is a repo file at a commit: its raw text's URL, and the line
// range the link names (0, 0 for the whole file).
type permalink struct {
	raw        *url.URL
	path       string
	start, end int
}

// where names the file and lines, for a refusal.
func (p permalink) where() string {
	switch {
	case p.start == 0:
		return p.path
	case p.end == p.start:
		return fmt.Sprintf("%s line %d", p.path, p.start)
	}
	return fmt.Sprintf("%s lines %d-%d", p.path, p.start, p.end)
}

// lines is the link's line range of text (the whole text without one).
func (p permalink) lines(text string) string {
	if p.start == 0 {
		return text
	}
	all := strings.Split(text, "\n")
	if p.start > len(all) {
		return ""
	}
	return strings.Join(all[p.start-1:min(p.end, len(all))], "\n")
}

// parsePermalink is u as a repo file pinned to a full commit SHA on
// github.com, gitlab.com or bitbucket.org, or false.
func parsePermalink(u *url.URL) (permalink, bool) {
	host := strings.ToLower(u.Hostname())
	if u.RawQuery != "" || !codeHost(host) {
		return permalink{}, false
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return permalink{}, false
		}
	}
	esc := func(ss []string) string {
		out := make([]string, len(ss))
		for i, s := range ss {
			out[i] = url.PathEscape(s)
		}
		return strings.Join(out, "/")
	}
	var (
		raw  string
		path []string
		re   *regexp.Regexp
	)
	switch host {
	case "github.com", "www.github.com":
		// owner/repo/blob/<sha>/path
		if len(segs) < 5 || segs[2] != "blob" || !reSHA.MatchString(segs[3]) {
			return permalink{}, false
		}
		path, re = segs[4:], reGitHubLines
		raw = "https://raw.githubusercontent.com/" + esc(segs[:2]) + "/" + segs[3] + "/" + esc(path)
	case "bitbucket.org":
		// owner/repo/src/<sha>/path
		if len(segs) < 5 || segs[2] != "src" || !reSHA.MatchString(segs[3]) {
			return permalink{}, false
		}
		path, re = segs[4:], reBitbucketLines
		raw = "https://bitbucket.org/" + esc(segs[:2]) + "/raw/" + segs[3] + "/" + esc(path)
	default:
		// group[/subgroup…]/project/-/blob/<sha>/path
		i := -1
		for j, s := range segs {
			if s == "-" {
				i = j
				break
			}
		}
		if i < 2 || len(segs) < i+4 || segs[i+1] != "blob" || !reSHA.MatchString(segs[i+2]) {
			return permalink{}, false
		}
		path, re = segs[i+3:], reGitLabLines
		raw = "https://gitlab.com/" + esc(segs[:i]) + "/-/raw/" + segs[i+2] + "/" + esc(path)
	}
	ru, err := url.Parse(raw)
	if err != nil {
		return permalink{}, false
	}
	p := permalink{raw: ru, path: strings.Join(path, "/")}
	if u.Fragment != "" {
		m := re.FindStringSubmatch(u.Fragment)
		if m == nil {
			return permalink{}, false
		}
		p.start, _ = strconv.Atoi(m[1])
		p.end = p.start
		if m[2] != "" {
			p.end, _ = strconv.Atoi(m[2])
		}
		if p.start < 1 || p.end < p.start {
			return permalink{}, false
		}
	}
	return p, true
}
