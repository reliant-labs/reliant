// Copyright (c) 2026 Reliant Labs

// Package blogsite renders an org's hosted GTM blog: every file of the static
// site (the index, one page per post, the RSS feed, the sitemap, robots.txt,
// a stylesheet and a 404 page) from the blog's settings and its published
// posts, and packs them into the gzip tar control-plane publishes
// (research/gtm/phase4/design-repo-free-gtm.md §2.4).
//
// It is pure: no clock, no I/O, no randomness. The same blog and posts always
// render the same bytes, so republishing an unchanged blog is the same
// release.
package blogsite

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/xml"
	"fmt"
	"html/template"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Blog is what the site shows about itself.
type Blog struct {
	Title       string
	Description string
	// Author is the author line each post shows; "" shows none.
	Author string
	// BaseURL is the site's canonical https origin ("https://blog.acme.com",
	// no trailing slash); "" before its address is known, when pages carry no
	// canonical or og:url and the feed and sitemap, which need absolute
	// addresses, are left out.
	BaseURL string
}

// Post is one published post.
type Post struct {
	// Slug is its path on the site: /<slug>/.
	Slug   string
	Title  string
	BodyMD string
	// PublishedAt is when it went on the blog; the index is newest first.
	PublishedAt time.Time
}

// Files is a rendered site: path → bytes, paths relative to the root.
type Files map[string][]byte

var slugPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ValidSlug reports whether s can be a post's path segment.
func ValidSlug(s string) bool { return len(s) <= 80 && slugPattern.MatchString(s) }

// Slug is a post title as a path segment: lowercase ASCII letters and digits
// joined by single hyphens, accents folded, at most 80 characters, never
// empty ("post" for a title with no letter or digit).
func Slug(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range norm.NFKD.String(title) {
		switch {
		case unicode.Is(unicode.Mn, r):
			continue
		case r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(unicode.ToLower(r))
		default:
			dash = true
		}
		if b.Len() >= 80 {
			break
		}
	}
	s := strings.Trim(b.String(), "-")
	if len(s) > 80 {
		s = strings.TrimRight(s[:80], "-")
	}
	if s == "" {
		return "post"
	}
	return s
}

// Summary is a post's first paragraph as plain text, at most 200
// characters: its description in the index, the feed and its meta tags.
func Summary(md string) string {
	for _, para := range strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n\n") {
		p := strings.TrimSpace(para)
		if p == "" || strings.HasPrefix(p, "#") || strings.HasPrefix(p, "```") || strings.HasPrefix(p, "!") || strings.HasPrefix(p, "<") {
			continue
		}
		p = plainMarkdown.Replace(strings.Join(strings.Fields(p), " "))
		if r := []rune(p); len(r) > 200 {
			p = strings.TrimSpace(string(r[:199])) + "…"
		}
		return p
	}
	return ""
}

var plainMarkdown = strings.NewReplacer("**", "", "__", "", "`", "", "*", "", "_", " ", "[", "", "](", " (")

// Render renders the whole site. Posts are shown newest first; a post whose
// markdown cannot be rendered is an error naming it, never a page left out.
func Render(b Blog, posts []Post) (Files, error) {
	if strings.TrimSpace(b.Title) == "" {
		return nil, fmt.Errorf("blogsite: the blog has no title")
	}
	if b.BaseURL != "" && (!strings.HasPrefix(b.BaseURL, "https://") || strings.HasSuffix(b.BaseURL, "/")) {
		return nil, fmt.Errorf("blogsite: base URL %q is not an https origin", b.BaseURL)
	}
	sorted := append([]Post(nil), posts...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if !sorted[i].PublishedAt.Equal(sorted[j].PublishedAt) {
			return sorted[i].PublishedAt.After(sorted[j].PublishedAt)
		}
		return sorted[i].Slug < sorted[j].Slug
	})
	files := Files{}
	seen := map[string]bool{}
	var entries []indexEntry
	for _, p := range sorted {
		if !ValidSlug(p.Slug) || seen[p.Slug] {
			return nil, fmt.Errorf("blogsite: post %q has an invalid or duplicate slug %q", p.Title, p.Slug)
		}
		seen[p.Slug] = true
		body, err := RenderMarkdown(p.BodyMD)
		if err != nil {
			return nil, fmt.Errorf("post %q: %w", p.Title, err)
		}
		summary := Summary(p.BodyMD)
		page := pageData{
			Blog: b, Title: p.Title + " · " + b.Title, Description: summary, Type: "article",
			Path: "/" + p.Slug + "/", Root: "../",
			Post: &postData{Title: p.Title, Date: p.PublishedAt.UTC().Format("2 January 2006"), ISODate: p.PublishedAt.UTC().Format(time.RFC3339), Body: template.HTML(body)}, //nolint:gosec // body is RenderMarkdown's closed-set output
		}
		out, err := renderPage(page)
		if err != nil {
			return nil, err
		}
		files[p.Slug+"/index.html"] = out
		entries = append(entries, indexEntry{Slug: p.Slug, Title: p.Title, Summary: summary, Date: page.Post.Date, ISODate: page.Post.ISODate, Published: p.PublishedAt})
	}
	index, err := renderPage(pageData{Blog: b, Title: b.Title, Description: b.Description, Type: "website", Path: "/", Root: "", Index: entries})
	if err != nil {
		return nil, err
	}
	files["index.html"] = index
	notFound, err := renderPage(pageData{Blog: b, Title: "Not found · " + b.Title, Path: "", Root: "/", NotFound: true})
	if err != nil {
		return nil, err
	}
	files["404.html"] = notFound
	files["style.css"] = []byte(stylesheet)
	robots := "User-agent: *\nAllow: /\n"
	if b.BaseURL != "" {
		feed, err := renderFeed(b, entries)
		if err != nil {
			return nil, err
		}
		files["feed.xml"] = feed
		sitemap, err := renderSitemap(b, entries)
		if err != nil {
			return nil, err
		}
		files["sitemap.xml"] = sitemap
		robots += "Sitemap: " + b.BaseURL + "/sitemap.xml\n"
	}
	files["robots.txt"] = []byte(robots)
	return files, nil
}

type indexEntry struct {
	Slug, Title, Summary, Date, ISODate string
	Published                           time.Time
}

type postData struct {
	Title, Date, ISODate string
	Body                 template.HTML
}

type pageData struct {
	Blog        Blog
	Title       string
	Description string
	Type        string
	// Path is the page's path on the site, for its canonical address; ""
	// for none (the 404 page).
	Path string
	// Root is the relative path from the page to the site root.
	Root     string
	Post     *postData
	Index    []indexEntry
	NotFound bool
}

func (p pageData) Canonical() string {
	if p.Blog.BaseURL == "" || p.Path == "" {
		return ""
	}
	return p.Blog.BaseURL + p.Path
}

var pageTemplate = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title>
{{- if .Description}}
<meta name="description" content="{{.Description}}">
{{- end}}
{{- with .Canonical}}
<link rel="canonical" href="{{.}}">
<meta property="og:url" content="{{.}}">
{{- end}}
<meta property="og:site_name" content="{{.Blog.Title}}">
<meta property="og:title" content="{{if .Post}}{{.Post.Title}}{{else}}{{.Title}}{{end}}">
{{- if .Description}}
<meta property="og:description" content="{{.Description}}">
{{- end}}
{{- if .Type}}
<meta property="og:type" content="{{.Type}}">
{{- end}}
{{- if .Post}}
<meta property="article:published_time" content="{{.Post.ISODate}}">
{{- end}}
<meta name="twitter:card" content="summary">
<meta name="twitter:title" content="{{if .Post}}{{.Post.Title}}{{else}}{{.Title}}{{end}}">
{{- if .Description}}
<meta name="twitter:description" content="{{.Description}}">
{{- end}}
{{- if .Blog.BaseURL}}
<link rel="alternate" type="application/rss+xml" title="{{.Blog.Title}}" href="{{.Blog.BaseURL}}/feed.xml">
{{- end}}
<link rel="stylesheet" href="{{.Root}}style.css">
</head>
<body>
<header class="site"><a href="{{if .Root}}{{.Root}}{{else}}./{{end}}">{{.Blog.Title}}</a>{{if and .Blog.Description (not .Post)}}<p>{{.Blog.Description}}</p>{{end}}</header>
<main>
{{- if .Post}}
<article>
<h1>{{.Post.Title}}</h1>
<p class="meta"><time datetime="{{.Post.ISODate}}">{{.Post.Date}}</time>{{if .Blog.Author}} · {{.Blog.Author}}{{end}}</p>
{{.Post.Body}}
</article>
{{- else if .NotFound}}
<h1>Not found</h1>
<p>There is no page here. <a href="/">See every post.</a></p>
{{- else}}
{{- if .Index}}
<ul class="posts">
{{- range .Index}}
<li><a href="{{.Slug}}/">{{.Title}}</a> <time datetime="{{.ISODate}}">{{.Date}}</time>{{if .Summary}}<p>{{.Summary}}</p>{{end}}</li>
{{- end}}
</ul>
{{- else}}
<p>No posts yet.</p>
{{- end}}
{{- end}}
</main>
<footer class="site">{{if .Blog.BaseURL}}<a href="{{.Blog.BaseURL}}/feed.xml">RSS</a>{{end}}</footer>
</body>
</html>
`))

func renderPage(p pageData) ([]byte, error) {
	var buf bytes.Buffer
	if err := pageTemplate.Execute(&buf, p); err != nil {
		return nil, fmt.Errorf("blogsite: render %s: %w", p.Path, err)
	}
	return buf.Bytes(), nil
}

type rss struct {
	XMLName xml.Name   `xml:"rss"`
	Version string     `xml:"version,attr"`
	Channel rssChannel `xml:"channel"`
}

type rssChannel struct {
	Title       string    `xml:"title"`
	Link        string    `xml:"link"`
	Description string    `xml:"description"`
	Items       []rssItem `xml:"item"`
}

type rssItem struct {
	Title       string  `xml:"title"`
	Link        string  `xml:"link"`
	GUID        rssGUID `xml:"guid"`
	PubDate     string  `xml:"pubDate"`
	Description string  `xml:"description,omitempty"`
}

type rssGUID struct {
	Value       string `xml:",chardata"`
	IsPermaLink bool   `xml:"isPermaLink,attr"`
}

func renderFeed(b Blog, entries []indexEntry) ([]byte, error) {
	doc := rss{Version: "2.0", Channel: rssChannel{Title: b.Title, Link: b.BaseURL + "/", Description: b.Description}}
	if doc.Channel.Description == "" {
		doc.Channel.Description = b.Title
	}
	for _, e := range entries {
		link := b.BaseURL + "/" + e.Slug + "/"
		doc.Channel.Items = append(doc.Channel.Items, rssItem{
			Title: e.Title, Link: link, GUID: rssGUID{Value: link, IsPermaLink: true},
			PubDate: e.Published.UTC().Format(time.RFC1123Z), Description: e.Summary,
		})
	}
	return marshalXML(doc)
}

type urlset struct {
	XMLName xml.Name `xml:"urlset"`
	XMLNS   string   `xml:"xmlns,attr"`
	URLs    []smURL  `xml:"url"`
}

type smURL struct {
	Loc     string `xml:"loc"`
	LastMod string `xml:"lastmod,omitempty"`
}

func renderSitemap(b Blog, entries []indexEntry) ([]byte, error) {
	doc := urlset{XMLNS: "http://www.sitemaps.org/schemas/sitemap/0.9", URLs: []smURL{{Loc: b.BaseURL + "/"}}}
	for _, e := range entries {
		doc.URLs = append(doc.URLs, smURL{Loc: b.BaseURL + "/" + e.Slug + "/", LastMod: e.Published.UTC().Format("2006-01-02")})
	}
	return marshalXML(doc)
}

func marshalXML(v any) ([]byte, error) {
	out, err := xml.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), append(out, '\n')...), nil
}

// Pack is files as the gzip tar control-plane publishes: regular files,
// sorted, mode 0644, no times or owners, so the same files always pack to
// the same bytes.
func Pack(files Files) ([]byte, error) {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	tw := tar.NewWriter(gz)
	for _, name := range names {
		data := files[name]
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

const stylesheet = `:root{color-scheme:light dark;--fg:#1f2328;--muted:#59636e;--bg:#fff;--accent:#0969da;--rule:#d1d9e0}
@media (prefers-color-scheme:dark){:root{--fg:#e6edf3;--muted:#9198a1;--bg:#0d1117;--accent:#4493f8;--rule:#3d444d}}
*{box-sizing:border-box}
body{margin:0 auto;max-width:42rem;padding:2rem 1.25rem 4rem;font:17px/1.65 system-ui,-apple-system,"Segoe UI",sans-serif;color:var(--fg);background:var(--bg)}
a{color:var(--accent)}
header.site{margin-bottom:2.5rem}
header.site>a{font-weight:700;font-size:1.15rem;color:var(--fg);text-decoration:none}
header.site p{margin:.25rem 0 0;color:var(--muted)}
h1{font-size:2rem;line-height:1.25;margin:0 0 .5rem}
h2{font-size:1.4rem;margin-top:2rem}
h3{font-size:1.15rem;margin-top:1.75rem}
h4{font-size:1rem;margin-top:1.5rem}
.meta,time{color:var(--muted);font-size:.9rem}
.posts{list-style:none;padding:0}
.posts li{margin:0 0 1.75rem}
.posts li>a{font-size:1.15rem;font-weight:600;margin-right:.5rem}
.posts p{margin:.25rem 0 0}
img{max-width:100%;height:auto}
pre{overflow-x:auto;padding:1rem;border:1px solid var(--rule);border-radius:6px}
code{font:.9em ui-monospace,SFMono-Regular,Menlo,monospace}
blockquote{margin:0;padding-left:1rem;border-left:3px solid var(--rule);color:var(--muted)}
hr{border:0;border-top:1px solid var(--rule);margin:2rem 0}
footer.site{margin-top:4rem;font-size:.9rem;color:var(--muted)}
`
