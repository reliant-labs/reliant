// Copyright (c) 2026 Reliant Labs

// Package sharepage serves GTM share links: GET /s/{token} (the page) and
// GET /s/{token}/file (an asset link's file), on the share origin only
// (GtmConfig.share_origin; design-repo-free-gtm.md §2.3).
//
// The routes are public by design: the token is the only credential. So:
//
//   - They answer only a request for the share origin's host, never the
//     app's or the API's, so a shared page never shares an origin with a
//     session.
//   - Every failure to open a link (malformed token, unknown, DRAFT,
//     revoked, expired, an org without GTM) is the same 404 page, and every
//     client address is rate limited before any read.
//   - A page carries nothing of the org beyond the shared object, runs no
//     script (a CSP with no script source, its one style by hash), loads
//     nothing from anywhere, is never indexed, cached or framed, and sends
//     no referrer.
//   - An item's markdown is rendered by renderMarkdown: a closed set of
//     elements, raw HTML shown as text, links http(s) and mailto only, no
//     images.
//   - A link preview says only that something was shared. The page's preview
//     tags are the same for every link, and a client known to unfurl links
//     (Classify) gets a page with neither the title nor the content.
//   - An asset's file is never proxied: /file redirects to a fresh
//     short-lived presigned GET of the bucket object.
//   - Each page says that the sender can see when the link is opened. An
//     open is recorded as its time, page or file, and a coarse client class
//     from the user agent (Classify); no address, cookie or user agent is
//     stored.
//
//forge:exclude-contract: an HTTP route mounter with no outbound I/O of its own; its seam is the Opener (gtm.Service.OpenShare) it consumes, which tests fake
package sharepage

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/reliant-labs/forge/pkg/devidp"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/gtm"
)

// Paths the handler serves.
const (
	PagePattern = "GET /s/{token}"
	FilePattern = "GET /s/{token}/file"
)

// Rate limits per client address: generous for a person reading and
// re-reading a page, far below a token guesser.
const (
	perMinute = 30
	burst     = 20
	// maxClients bounds the limiter's memory; past it, idle entries go.
	maxClients = 50_000
	clientIdle = 10 * time.Minute
)

// Opener is the domain read a page makes: gtm.Service.OpenShare.
type Opener interface {
	OpenShare(ctx context.Context, in gtm.OpenShareInput) (gtm.SharedContent, error)
}

// Config is where links are served and how a client is told apart.
type Config struct {
	// Origin is the share origin (gtm.ShareOrigin's canonical form). ""
	// serves nothing.
	Origin string
	// TrustedProxyHops is how many trusted reverse proxies append to
	// X-Forwarded-For (devidp.ClientKey); 0 keys on the connection's peer.
	TrustedProxyHops int
	Logger           *slog.Logger
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// Handler serves share links.
type Handler struct {
	opener Opener
	host   string
	hops   int
	log    *slog.Logger
	now    func() time.Time

	mu      sync.Mutex
	clients map[string]*client
}

type client struct {
	lim  *rate.Limiter
	seen time.Time
}

// New is the handler, or nil when there is no opener or no valid origin
// (share links off: nothing is mounted).
func New(opener Opener, cfg Config) *Handler {
	if opener == nil || cfg.Origin == "" {
		return nil
	}
	u, err := url.Parse(cfg.Origin)
	if err != nil || u.Host == "" {
		return nil
	}
	log := cfg.Logger
	if log == nil {
		log = slog.Default()
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Handler{opener: opener, host: strings.ToLower(u.Host), hops: cfg.TrustedProxyHops, log: log, now: now, clients: map[string]*client{}}
}

// Register mounts the routes on mux, each wrapped in stack (the API's
// plain-HTTP stack: recovery and logging). A nil handler mounts nothing.
func (h *Handler) Register(mux *http.ServeMux, stack func(http.Handler) http.Handler) {
	if h == nil {
		return
	}
	if stack == nil {
		stack = func(next http.Handler) http.Handler { return next }
	}
	mux.Handle(PagePattern, privateStack(stack, http.HandlerFunc(h.page), "/s/[redacted]"))
	mux.Handle(FilePattern, privateStack(stack, http.HandlerFunc(h.file), "/s/[redacted]/file"))
}

// Only the endpoint sees the original request. Request, audit and recovery
// middleware see a separate, sanitized copy even while unwinding a panic.
// Keeping the original intact also preserves proxy-aware rate limiting.
func privateStack(stack func(http.Handler) http.Handler, next http.Handler, path string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		safe := r.Clone(r.Context())
		safe.URL = &url.URL{Path: path}
		safe.RequestURI = path
		safe.RemoteAddr = "[redacted]"
		safe.Header = make(http.Header)
		safe.SetPathValue("token", "[redacted]")
		stack(http.HandlerFunc(func(w http.ResponseWriter, logged *http.Request) {
			next.ServeHTTP(w, r.WithContext(logged.Context()))
		})).ServeHTTP(w, safe)
	})
}

// admit is every request's first step: the share host, and the client's
// budget. It writes the refusal and reports false.
func (h *Handler) admit(w http.ResponseWriter, r *http.Request) bool {
	secureHeaders(w)
	if !strings.EqualFold(r.Host, h.host) {
		writePage(w, http.StatusNotFound, notFoundPage)
		return false
	}
	if !h.allow(devidp.ClientKey(r, h.hops)) {
		w.Header().Set("Retry-After", "60")
		writePage(w, http.StatusTooManyRequests, pageData{Title: "Too many requests", Message: "Too many requests from your network. Wait a minute, then try again."})
		return false
	}
	return true
}

func (h *Handler) allow(key string) bool {
	now := h.now()
	h.mu.Lock()
	defer h.mu.Unlock()
	c, ok := h.clients[key]
	if !ok {
		if len(h.clients) >= maxClients {
			for k, v := range h.clients {
				if now.Sub(v.seen) > clientIdle {
					delete(h.clients, k)
				}
			}
			if len(h.clients) >= maxClients {
				// Every entry is recent: a flood. Refuse new clients until
				// some go idle rather than grow without bound.
				return false
			}
		}
		c = &client{lim: rate.NewLimiter(rate.Limit(float64(perMinute)/60), burst)}
		h.clients[key] = c
	}
	c.seen = now
	return c.lim.AllowN(now, 1)
}

func (h *Handler) open(w http.ResponseWriter, r *http.Request, kind gtm.ShareViewKind) (gtm.SharedContent, bool) {
	got, err := h.opener.OpenShare(r.Context(), gtm.OpenShareInput{
		Token:  r.PathValue("token"),
		Kind:   kind,
		Client: Classify(r.UserAgent()),
		Record: r.Method == http.MethodGet,
	})
	switch {
	case err == nil:
		return got, true
	case errors.Is(err, gtm.ErrNotFound):
		writePage(w, http.StatusNotFound, notFoundPage)
	case errors.Is(err, gtm.ErrAssetsUnavailable), errors.Is(err, gtm.ErrAssetNotReady), errors.Is(err, gtm.ErrAssetStorageFailed):
		writePage(w, http.StatusServiceUnavailable, pageData{Title: "Not available right now", Message: "This file cannot be opened right now. Try again later."})
	default:
		h.log.ErrorContext(r.Context(), "sharepage: opening a share link failed", "error", err, "code", svcerr.Code(err).String())
		writePage(w, http.StatusServiceUnavailable, pageData{Title: "Not available right now", Message: "This page cannot be shown right now. Try again later."})
	}
	return gtm.SharedContent{}, false
}

func (h *Handler) page(w http.ResponseWriter, r *http.Request) {
	if !h.admit(w, r) {
		return
	}
	got, ok := h.open(w, r, gtm.ShareViewPage)
	if !ok {
		return
	}
	if Classify(r.UserAgent()) == gtm.ShareClientLinkPreview {
		writePage(w, http.StatusOK, previewPage)
		return
	}
	data := pageData{Title: got.Title, Notice: disclosure(got.PerRecipient), Expires: expiry(got.ExpiresAt)}
	switch got.Kind {
	case gtm.ShareTargetItem:
		body, err := renderMarkdown(got.BodyMD, got.Title)
		if err != nil {
			h.log.WarnContext(r.Context(), "sharepage: a shared item does not render", "error", err)
			data.Message = "This page cannot be shown."
			break
		}
		data.Body = template.HTML(body) //nolint:gosec // renderMarkdown escapes all text and emits only its fixed element set
	case gtm.ShareTargetAsset:
		data.File = &fileData{
			Name:     got.Filename,
			Size:     size(got.SizeBytes),
			Href:     r.PathValue("token") + "/file",
			Action:   fileAction(got),
			Viewable: got.AllowDownload || got.Inline,
		}
	}
	writePage(w, http.StatusOK, data)
}

func (h *Handler) file(w http.ResponseWriter, r *http.Request) {
	if !h.admit(w, r) {
		return
	}
	got, ok := h.open(w, r, gtm.ShareViewDownload)
	if !ok {
		return
	}
	if got.DownloadURL == "" {
		// A HEAD: nothing minted, nothing recorded.
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, got.DownloadURL, http.StatusSeeOther)
}

func fileAction(got gtm.SharedContent) string {
	if got.Inline {
		return "Open"
	}
	return "Download"
}

func disclosure(perRecipient bool) string {
	if perRecipient {
		return "This link was made for you. The sender can see when it is opened."
	}
	return "The sender can see when this link is opened."
}

func expiry(at *time.Time) string {
	if at == nil {
		return ""
	}
	return "This link stops working on " + at.UTC().Format("2 January 2006") + "."
}

func size(n int64) string {
	switch {
	case n <= 0:
		return ""
	case n >= 1024*1024:
		return strconv.FormatFloat(float64(n)/(1024*1024), 'f', 1, 64) + " MB"
	default:
		return strconv.FormatInt(max(1, (n+512)/1024), 10) + " KB"
	}
}

// Classify reads a coarse client class from a user agent: a link preview
// (chat and social apps unfurling the link), a mail scanner (a provider's
// or security gateway's link check), a browser, or other (a script or a
// crawler). Coarse by design: a scanner that presents a browser's user
// agent reads as a browser.
func Classify(ua string) gtm.ShareClient {
	l := strings.ToLower(ua)
	switch {
	case l == "":
		return gtm.ShareClientOther
	case containsAny(l, linkPreviewAgents):
		return gtm.ShareClientLinkPreview
	case containsAny(l, mailScannerAgents):
		return gtm.ShareClientMailScanner
	case containsAny(l, otherAgents):
		return gtm.ShareClientOther
	case strings.HasPrefix(l, "mozilla/"):
		return gtm.ShareClientBrowser
	}
	return gtm.ShareClientOther
}

var (
	linkPreviewAgents = []string{
		"slackbot", "slack-imgproxy", "twitterbot", "facebookexternalhit", "facebookcatalog", "linkedinbot",
		"discordbot", "whatsapp", "telegrambot", "skypeuripreview", "microsoftpreview", "iframely", "embedly",
		"redditbot", "mastodon", "bluesky", "cardyb", "google-pagerenderer", "vkshare", "pinterestbot",
	}
	mailScannerAgents = []string{
		"barracuda", "mimecast", "proofpoint", "ironport", "symantec", "forcepoint", "trendmicro", "fortiguard",
		"safelinks", "ms-office", "microsoft office", "googleimageproxy", "google-safety", "yahoomailproxy",
		"virustotal", "sophos", "zscaler", "avanan",
	}
	otherAgents = []string{
		"bot", "crawler", "spider", "curl/", "wget/", "python-", "go-http-client", "java/", "okhttp", "headless",
		"axios/", "node-fetch", "libwww",
	}
)

func containsAny(s string, subs []string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// --- the page ---

type pageData struct {
	Title   string
	Notice  string
	Expires string
	Message string
	Body    template.HTML
	File    *fileData
}

type fileData struct {
	Name     string
	Size     string
	Href     string
	Action   string
	Viewable bool
}

var notFoundPage = pageData{Title: "Link not available", Message: "This link does not exist, has expired, or was turned off by the person who shared it."}

// previewPage is what a link preview is made from.
var previewPage = pageData{Title: previewTitle, Message: previewText}

// The link preview's words, the same for every link.
const (
	previewTitle = "Shared with you"
	previewText  = "Open the link in your browser to see it."
)

// pageCSS is the page's only style; the CSP admits it by its hash. Text keeps
// to a readable width and a table may take more of the page. On a narrow
// screen a table's rows stack; paper gets the light page.
const pageCSS = `body{margin:0;background:#fafaf9;color:#1c1917;font:16px/1.6 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,Helvetica,Arial,sans-serif}` +
	`main{max-width:72rem;margin:0 auto;padding:2.5rem 1.25rem 4rem}main>*,article>*{box-sizing:border-box;max-width:42rem;margin-left:auto;margin-right:auto}main>article{max-width:none}` +
	`h1{font-size:1.75rem;line-height:1.25;margin:0 auto 1.5rem}` +
	`article{overflow-wrap:anywhere}article pre{overflow-x:auto;background:#f5f5f4;padding:.75rem;border-radius:.375rem}` +
	`article blockquote{margin:0 auto;padding-left:1rem;border-left:3px solid #d6d3d1;color:#44403c}a{color:#1d4ed8}` +
	`article :is(h2,h3,h4,h5,h6){line-height:1.3;margin:2rem auto .75rem}article h2{font-size:1.375rem}article h3{font-size:1.125rem}article :is(h4,h5,h6){font-size:1rem}` +
	`article .table{overflow-x:auto;width:fit-content;min-width:min(100%,42rem);max-width:100%;margin:1rem auto}` +
	`table{position:relative;min-width:100%;border-collapse:collapse;overflow-wrap:break-word;font-size:.9375rem;line-height:1.5}table code{overflow-wrap:anywhere}` +
	`th,td{min-width:5rem;padding:.5rem .75rem;border:1px solid #d6d3d1;text-align:left;vertical-align:top}th{background:#f5f5f4}` +
	`.right{text-align:right}.center{text-align:center}` +
	`.file{border:1px solid #e7e5e4;border-radius:.5rem;padding:1rem;background:#fff}.file a{font-weight:600}` +
	`footer{margin-top:3rem;padding-top:1rem;border-top:1px solid #e7e5e4;color:#57534e;font-size:.875rem}` +
	`@media screen and (max-width:48em){table,tbody,tr,td{display:block}thead{position:absolute;width:1px;height:1px;overflow:hidden;clip-path:inset(50%)}` +
	`tr{padding:.75rem 0;border-top:1px solid #a8a29e}tbody td{padding:0;border:0;text-align:left}td+td{margin-top:.375rem}td:first-child{font-size:1rem;font-weight:600}td:empty{display:none}` +
	`td+td[data-label]::before{content:attr(data-label) ": ";content:attr(data-label) ": " / "";color:#57534e;font-weight:600}}` +
	`@media screen and (prefers-color-scheme:dark){body{background:#1c1917;color:#f5f5f4}a{color:#93c5fd}` +
	`.file{background:#292524;border-color:#44403c}article pre,th{background:#292524}th,td{border-color:#57534e}article blockquote{color:#d6d3d1}` +
	`td+td[data-label]::before{color:#a8a29e}footer{border-color:#44403c;color:#a8a29e}}` +
	`@page{margin:16mm 14mm}@media print{main{max-width:none;padding:0}article .table{overflow:visible}article pre{white-space:pre-wrap}table{font-size:8.5pt}` +
	`h1,h2,h3,h4{break-after:avoid}thead{display:table-header-group}tr{break-inside:avoid}` +
	`article a[href^="http"]::after{content:" (" attr(href) ")";overflow-wrap:anywhere}}`

// csp is every response's Content-Security-Policy: nothing but the page's
// one style, admitted by its hash.
var csp = func() string {
	sum := sha256.Sum256([]byte(pageCSS))
	return "default-src 'none'; style-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'; " +
		"img-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
}()

var pageTemplate = template.Must(template.New("share").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex,nofollow,noarchive"><meta name="referrer" content="no-referrer">
<meta name="description" content="` + previewText + `"><meta name="twitter:card" content="summary">
<meta property="og:type" content="website"><meta property="og:title" content="` + previewTitle + `"><meta property="og:description" content="` + previewText + `">
<title>{{.Title}}</title><style>{{.CSS}}</style></head>
<body><main>
<h1>{{.Title}}</h1>
{{- if .Message}}<p>{{.Message}}</p>{{end}}
{{- if .Body}}<article>{{.Body}}</article>{{end}}
{{- with .File}}<div class="file"><p>{{.Name}}{{if .Size}} · {{.Size}}{{end}}</p>{{if .Viewable}}<p><a href="{{.Href}}" rel="noopener noreferrer">{{.Action}}</a></p>{{end}}</div>{{end}}
{{- if or .Notice .Expires}}<footer>{{if .Notice}}<p>{{.Notice}}</p>{{end}}{{if .Expires}}<p>{{.Expires}}</p>{{end}}</footer>{{end}}
</main></body></html>
`))

// secureHeaders are on every response, refusals included.
func secureHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", csp)
	h.Set("X-Robots-Tag", "noindex, nofollow, noarchive")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cache-Control", "no-store")
}

func writePage(w http.ResponseWriter, status int, data pageData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = pageTemplate.Execute(w, struct {
		pageData
		CSS template.CSS
	}{data, template.CSS(pageCSS)}) //nolint:gosec // a constant
}
