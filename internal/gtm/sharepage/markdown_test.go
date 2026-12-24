// Copyright (c) 2026 Reliant Labs

package sharepage

import (
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/gtm/email"
)

func rendered(t *testing.T, md string) string {
	t.Helper()
	out, err := renderMarkdown(md, "Title")
	require.NoError(t, err)
	return out
}

func TestRenderMarkdown_PlainItemsReadAsBefore(t *testing.T) {
	for _, md := range []string{
		"Hello",
		"Hi Ann,\n\nSecond paragraph\nsame paragraph, next line.\n\nBest,\nBo",
		"We **shipped** it, *finally*, as `x < y`.\n\n> quoted\n\n---\n\n```\ncode <b>\n```",
		"Why:\n\n- fast\n- **safe**\n  - nested\n\n3. three\n4. four",
		"a | b is not a table",
	} {
		want, err := email.RenderBody(md)
		require.NoError(t, err)
		assert.Equal(t, want.HTML, rendered(t, md))
	}
}

func TestRenderMarkdown_Table(t *testing.T) {
	out := rendered(t, "| Area | State | Count |\n|---|:-:|--:|\n| Testing | **Good** | 4 |\n| `a\\|b` | | <i>5</i> |")
	assert.Contains(t, out, `<div class="table" role="group" tabindex="0" aria-label="Table: Area, State, Count"><table role="table">`)
	assert.Contains(t, out, `<th role="columnheader" scope="col">Area</th><th role="columnheader" scope="col" class="center">State</th><th role="columnheader" scope="col" class="right">Count</th>`)
	assert.Contains(t, out, `<td role="cell" data-label="Area">Testing</td><td role="cell" class="center" data-label="State"><strong>Good</strong></td><td role="cell" class="right" data-label="Count">4</td>`)
	assert.Contains(t, out, `<td role="cell" data-label="Area"><code>a|b</code></td>`)
	assert.Contains(t, out, `<td role="cell" class="right" data-label="Count">&lt;i&gt;5&lt;/i&gt;</td>`)
	assert.NotContains(t, out, "style=", "the page's policy admits no style attribute")

	long := strings.Repeat("x", 5000)
	out = rendered(t, "| | "+long+" |\n|---|---|\n| a | b |")
	assert.Contains(t, out, `<td role="cell">a</td><td role="cell" data-label="`+strings.Repeat("x", maxLabel-1)+`…">b</td>`)
}

func TestRenderMarkdown_HeadingsNestWithNoLevelSkipped(t *testing.T) {
	tags := func(md string) string {
		return strings.Join(regexp.MustCompile(`<h\d>[^<]*`).FindAllString(rendered(t, md), -1), " ")
	}
	assert.Equal(t, "<h2>A <h3>B <h2>C", tags("# title\n\n## A\n\n### B\n\n## C"), "a first heading that repeats the title is left out")
	assert.Equal(t, "<h2>Other <h3>A <h4>B", tags("# Other\n\n## A\n\n#### B"))
	assert.Equal(t, "<h2>A <h2>B <h3>C", tags("### A\n\n## B\n\n###### C"))
}

func TestRenderMarkdown_LinksAndImages(t *testing.T) {
	out := rendered(t, "[run](https://example.com/a?b=1&c=2) <https://example.com/x> [ref][r] ![alt](https://example.com/p.png)\n\n[r]: https://example.com/ref")
	rel := ` rel="noopener noreferrer nofollow">`
	assert.Contains(t, out, `<a href="https://example.com/a?b=1&amp;c=2"`+rel+"run</a>")
	assert.Contains(t, out, `<a href="https://example.com/x"`+rel+"https://example.com/x</a>")
	assert.Contains(t, out, `<a href="https://example.com/ref"`+rel+"ref</a>")
	assert.NotContains(t, out, "<img")
	assert.Contains(t, out, "alt")
}

// hostile is markdown that tries to put markup, script or an unsafe address
// on the page, in every place text can go.
var hostile = []string{
	"<script>alert(1)</script>",
	"text <img src=x onerror=alert(1)> <svg/onload=alert(1)>",
	"<style>body{display:none}</style>\n\n<iframe src=\"https://evil.example\"></iframe>",
	"</article></main><form action=\"https://evil.example\"><input name=p>",
	"# <script>alert(1)</script>",
	"## \"><script>alert(1)</script>",
	"| \"><script>alert(1)</script> | b |\n|---|---|\n| <img src=x onerror=alert(1)> | [x](javascript:alert(1)) |",
	"| `\" onfocus=alert(1) x=\"` | b |\n|---|---|\n| 1 | 2 |",
	"| x | y | \"><script>alert(1)</script> |\n|---|---|---|\n| <b>x</b> | <script>Gap</script> | <img src=x onerror=alert(1)> |",
	"| x | y | a\" onclick=\"alert(1) |\n|---|---|--:|\n| [x](javascript:alert(1)) | **Gap** | y |",
	"```\"><script>\n</code></pre><script>alert(1)</script>\n```",
	"`</code><script>alert(1)</script>`",
	"&lt;script&gt;alert(1)&lt;/script&gt; &#60;script&#62;",
	"[x](javascript:alert(1)) [x](JaVaScRiPt:alert(1)) [x](java&#9;script:alert(1)) [x](&#106;avascript:alert(1))",
	"[x](data:text/html;base64,PHNjcmlwdD4=) [x](vbscript:x) [x](file:///etc/passwd) [x](//evil.example) [x](/s/other)",
	"[x](https://good.example@evil.example/) <javascript:alert(1)>",
	"[x](https://example.com/\"onmouseover=\"alert(1))",
	"[x](https://example.com \"\\\" onclick=alert(1)\")",
	"[x][r]\n\n[r]: javascript:alert(1)",
	"![\"><script>alert(1)</script>](javascript:alert(1))",
	"> - <b onclick=alert(1)>x</b>",
}

// safeTag is every tag renderMarkdown may write, attributes included.
var safeTag = regexp.MustCompile(`^</?(p|h[2-6]|strong|em|code|pre|ul|ol|li|blockquote)>$|^<(br|hr)>$|^</(a|div|table|thead|tbody|tr|th|td)>$` +
	`|^<ol start="\d+">$|^<div class="table" role="group" tabindex="0" aria-label="[^"<>]*">$|^<table role="table">$` +
	`|^<(thead|tbody) role="rowgroup">$|^<tr role="row">$|^<th role="columnheader" scope="col"( class="(right|center)")?>$` +
	`|^<td role="cell"( class="(right|center)")?( data-label="[^"<>]*")?>$` +
	`|^<a href="(https?://|mailto:)[^"<>\s]+" rel="noopener noreferrer nofollow">$`)

func TestRenderMarkdown_HostileMarkdownInjectsNothing(t *testing.T) {
	for _, md := range hostile {
		t.Run(md, func(t *testing.T) {
			out := rendered(t, md)
			for _, tag := range regexp.MustCompile(`<[^>]*>?`).FindAllString(out, -1) {
				assert.Regexp(t, safeTag, tag)
			}
			assert.NotContains(t, out, "good.example@")
		})
	}
}

func TestRenderMarkdown_Bounds(t *testing.T) {
	for name, md := range map[string]string{
		"nested too deeply": strings.Repeat("> ", 200) + "x",
		"not UTF-8":         "a\xffb",
		"no text":           " \n\n",
	} {
		_, err := renderMarkdown(md, "")
		require.ErrorIs(t, err, errNotRenderable, name)
	}

	// The parser pads every row to the header's width.
	wide := strings.Repeat("|a", 5000) + "|\n" + strings.Repeat("|-", 5000) + "|\n" + strings.Repeat("|b|\n", 5000)
	assert.NotContains(t, rendered(t, wide), "<table")
}

func TestLinkPreviewsRevealNothing(t *testing.T) {
	item := gtm.SharedContent{Kind: gtm.ShareTargetItem, Title: "Example Bakery report", BodyMD: "Backups have never been restored."}
	head := func(body string) string { return body[:strings.Index(body, "<title>")] }

	rec := serve(t, &fakeOpener{share: item}, http.MethodGet, "share.example.com", "/s/"+token, browser)
	assert.Contains(t, rec.Body.String(), "Backups have never been restored.")
	assert.Contains(t, head(rec.Body.String()), `<meta property="og:title" content="Shared with you">`)
	assert.NotContains(t, head(rec.Body.String()), "Bakery")

	file := gtm.SharedContent{Kind: gtm.ShareTargetAsset, Title: "bakery.pdf", Filename: "bakery.pdf", AllowDownload: true}
	for _, share := range []gtm.SharedContent{item, file} {
		o := &fakeOpener{share: share}
		rec = serve(t, o, http.MethodGet, "share.example.com", "/s/"+token, "Slackbot-LinkExpanding 1.0 (+https://api.slack.com/robots)")
		require.Equal(t, http.StatusOK, rec.Code)
		body := rec.Body.String()
		assert.Contains(t, body, "Shared with you")
		assert.NotContains(t, strings.ToLower(body), "bakery")
		assert.NotContains(t, body, "Backups")
		assert.Equal(t, "noindex, nofollow, noarchive", rec.Header().Get("X-Robots-Tag"))
		require.Len(t, o.got, 1)
		assert.Equal(t, gtm.ShareClientLinkPreview, o.got[0].Client, "still recorded, as a preview")
	}
}
