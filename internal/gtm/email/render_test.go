// Copyright (c) 2026 Reliant Labs

package email_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/gtm/email"
)

func render(t *testing.T, md string) email.Rendered {
	t.Helper()
	r, err := email.RenderBody(md)
	require.NoError(t, err)
	return r
}

func TestRenderBody_ParagraphsAndLineBreaks(t *testing.T) {
	r := render(t, "Hi Ann,\n\nSecond paragraph\nsame paragraph, next line.\n\nBest,\nBo")
	assert.Equal(t, "<p>Hi Ann,</p>\n<p>Second paragraph<br>\nsame paragraph, next line.</p>\n<p>Best,<br>\nBo</p>", r.HTML)
	assert.Equal(t, "Hi Ann,\n\nSecond paragraph\nsame paragraph, next line.\n\nBest,\nBo", r.Text, "plain text keeps paragraphs and lines as written")
}

func TestRenderBody_LinksAreClickableInHTMLAndReadableInText(t *testing.T) {
	r := render(t, "Try the [demo](https://example.com/demo?a=1&b=2) or write <ann@example.com> or [us](mailto:hi@example.com) or <https://example.com/x>.")
	assert.Contains(t, r.HTML, `<a href="https://example.com/demo?a=1&amp;b=2">demo</a>`)
	assert.Contains(t, r.HTML, `<a href="mailto:ann@example.com">ann@example.com</a>`)
	assert.Contains(t, r.HTML, `<a href="mailto:hi@example.com">us</a>`)
	assert.Contains(t, r.HTML, `<a href="https://example.com/x">https://example.com/x</a>`)
	assert.Equal(t, "Try the demo (https://example.com/demo?a=1&b=2) or write ann@example.com or us (mailto:hi@example.com) or https://example.com/x.", r.Text)
	assert.Zero(t, r.Dropped)

	same := render(t, "[https://example.com](https://example.com)")
	assert.Equal(t, "https://example.com", same.Text, "a link whose text is its address is not written twice")
	empty := render(t, "see [](https://example.com/a)")
	assert.Equal(t, "see https://example.com/a", empty.Text)
	assert.Contains(t, empty.HTML, `<a href="https://example.com/a">https://example.com/a</a>`)

	bare := render(t, "Visit https://example.com/bare today")
	assert.NotContains(t, bare.HTML, "<a ", "a bare URL is not linked")
}

func TestRenderBody_InlineStyles(t *testing.T) {
	r := render(t, "We **shipped** it, *finally*, as `x < y`.")
	assert.Equal(t, "<p>We <strong>shipped</strong> it, <em>finally</em>, as <code>x &lt; y</code>.</p>", r.HTML)
	assert.Equal(t, "We shipped it, finally, as x < y.", r.Text)
}

func TestRenderBody_Lists(t *testing.T) {
	r := render(t, "Why:\n\n- fast\n- **safe**\n  - nested\n\n3. three\n4. four\n")
	assert.Equal(t, "<p>Why:</p>\n<ul>\n<li>fast</li>\n<li><strong>safe</strong>\n<ul>\n<li>nested</li>\n</ul></li>\n</ul>\n<ol start=\"3\">\n<li>three</li>\n<li>four</li>\n</ol>", r.HTML)
	assert.Equal(t, "Why:\n\n- fast\n- safe\n  - nested\n\n3. three\n4. four", r.Text)
}

func TestRenderBody_QuoteCodeHeadingRule(t *testing.T) {
	r := render(t, "# Title\n\n> quoted\n\n```\ncode <b>\n```\n\n---\n\nend")
	assert.Equal(t, "<p><strong>Title</strong></p>\n<blockquote>\n<p>quoted</p>\n</blockquote>\n<pre><code>code &lt;b&gt;</code></pre>\n<hr>\n<p>end</p>", r.HTML)
	assert.Equal(t, "Title\n\n> quoted\n\n    code <b>\n\n---\n\nend", r.Text)
}

func TestRenderBody_EscapesScriptAndRawHTML(t *testing.T) {
	r := render(t, "<script>alert(1)</script>\n\nhello <b>bold</b> <img src=x onerror=alert(1)> & \"q\" 'a'\n\n<div onclick=\"x()\">block</div>")
	assert.NotContains(t, r.HTML, "<script")
	assert.NotContains(t, r.HTML, "<b>")
	assert.NotContains(t, r.HTML, "<img")
	assert.NotContains(t, r.HTML, "<div")
	assert.Contains(t, r.HTML, "&lt;script&gt;alert(1)&lt;/script&gt;")
	assert.Contains(t, r.HTML, "hello &lt;b&gt;bold&lt;/b&gt; &lt;img src=x onerror=alert(1)&gt; &amp; &#34;q&#34; &#39;a&#39;")
	assert.Contains(t, r.HTML, "&lt;div onclick=&#34;x()&#34;&gt;block&lt;/div&gt;")
	assert.Contains(t, r.Text, "<script>alert(1)</script>", "the text part shows the raw HTML as the literal text it is")
}

func TestRenderBody_CharacterReferencesAreTextNotMarkup(t *testing.T) {
	r := render(t, "&lt;script&gt; &amp; &#60;b&#62; \\<i\\> \\*not em\\*")
	assert.Equal(t, "<p>&lt;script&gt; &amp; &lt;b&gt; &lt;i&gt; *not em*</p>", r.HTML)
	assert.Equal(t, "<script> & <b> <i> *not em*", r.Text)
}

func TestRenderBody_OnlyHTTPHTTPSMailtoLinksSurvive(t *testing.T) {
	for name, tc := range map[string]struct{ md, text string }{
		"javascript":          {"[click](javascript:alert(1))", "click"},
		"javascript mixed":    {"[click](JaVaScRiPt:alert(1))", "click"},
		"javascript encoded":  {"[click](&#106;avascript:alert(1))", "click"},
		"javascript tab":      {"[click](java&#9;script:alert(1))", "click"},
		"data":                {"[click](data:text/html;base64,PHNjcmlwdD4=)", "click"},
		"vbscript":            {"[click](vbscript:msgbox)", "click"},
		"file":                {"[click](file:///etc/passwd)", "click"},
		"ftp":                 {"[click](ftp://example.com/x)", "click"},
		"tel":                 {"[click](tel:+15551230000)", "click"},
		"relative":            {"[click](/path)", "click"},
		"scheme relative":     {"[click](//example.com/x)", "click"},
		"fragment":            {"[click](#top)", "click"},
		"no host":             {"[click](https:///x)", "click"},
		"port without host":   {"[click](https://:443/x)", "click"},
		"user info":           {"[click](https://good.example@evil.example/)", "click"},
		"autolink javascript": {"<javascript:alert(1)>", "javascript:alert(1)"},
	} {
		t.Run(name, func(t *testing.T) {
			r := render(t, tc.md)
			assert.NotContains(t, r.HTML, "<a ", "no anchor")
			assert.NotContains(t, strings.ToLower(r.HTML), "href")
			assert.Equal(t, tc.text, r.Text)
			assert.Equal(t, 1, r.Dropped, "counted, so the card can say a link went out as text")
		})
	}
}

func TestRenderBody_RejectsEncodedWhitespaceInDestinations(t *testing.T) {
	for _, suffix := range []string{"%0d%0aheader", "%0A", "%09", "%20", "%7f", "%C2%85", "%E2%80%A8"} {
		for _, dest := range []string{
			"https://good.example/" + suffix,
			"https://good.example/?q=" + suffix,
			"https://good.example/#" + suffix,
			"mailto:ann@example.com?subject=" + suffix,
		} {
			for _, md := range []string{
				"[click](" + dest + ")",
				"[click][ref]\n\n[ref]: " + dest,
			} {
				t.Run(md, func(t *testing.T) {
					if strings.Contains(md, "[ref]") {
						// Reference definitions are currently unsupported: fail
						// closed rather than emitting any destination.
						r, err := email.RenderBody(md)
						require.ErrorIs(t, err, email.ErrBodyNotRenderable)
						assert.Empty(t, r.HTML)
						return
					}
					r := render(t, md)
					assert.Equal(t, "<p>click</p>", r.HTML)
					assert.Equal(t, "click", r.Text)
					assert.Equal(t, 1, r.Dropped)
				})
			}
		}
	}
}

func TestRenderBody_NormalizedDestinationIsShownInBothParts(t *testing.T) {
	for _, tc := range []struct{ md, dest, label string }{
		{"[demo](HTTPS://example.com/café?q=1&x=2)", "https://example.com/caf%C3%A9?q=1&x=2", "demo"},
		{"<HTTPS://example.com/café>", "https://example.com/caf%C3%A9", "HTTPS://example.com/café"},
		{"[ann](MAILTO:ann@example.com)", "mailto:ann@example.com", "ann"},
		{"[https://example.com/café](https://example.com/café)", "https://example.com/caf%C3%A9", "https://example.com/café"},
	} {
		t.Run(tc.md, func(t *testing.T) {
			r := render(t, tc.md)
			assert.Contains(t, r.HTML, `href="`+strings.ReplaceAll(tc.dest, "&", "&amp;")+`"`)
			assert.Equal(t, tc.label+" ("+tc.dest+")", r.Text)
			assert.Zero(t, r.Dropped)
		})
	}
}

func TestRenderBody_ImagesAreNeverSent(t *testing.T) {
	r := render(t, "Look: ![the logo](https://tracker.example/pixel.gif?u=ann) and ![](https://tracker.example/p2.gif) end")
	assert.NotContains(t, r.HTML, "<img")
	assert.NotContains(t, r.HTML, "tracker.example")
	assert.NotContains(t, r.Text, "tracker.example")
	assert.Equal(t, "Look: the logo and  end", r.Text)
	assert.Equal(t, 2, r.Dropped)
}

func TestRenderBody_OutputUsesOnlyAllowedMarkup(t *testing.T) {
	r := render(t, "# h\n\n[a](https://e.example/?x=\"1\"&y='2')\n\n1. one\n\n> q **b** *i* `c`\n\n- [x](javascript:1)\n\n![i](https://e.example/i.png) <u onmouseover=1>u</u>")
	tags := regexp.MustCompile(`</?([a-zA-Z0-9]+)([^>]*)>`).FindAllStringSubmatch(r.HTML, -1)
	require.NotEmpty(t, tags)
	allowed := map[string]bool{"p": true, "br": true, "strong": true, "em": true, "code": true, "pre": true, "ul": true, "ol": true, "li": true, "blockquote": true, "hr": true, "a": true}
	for _, m := range tags {
		assert.True(t, allowed[m[1]], "tag %q is not allowed: %s", m[1], m[0])
		if strings.HasPrefix(m[0], "</") {
			continue
		}
		attrs := strings.TrimSpace(m[2])
		switch m[1] {
		case "a":
			assert.Regexp(t, `^href="[^"<>]*"$`, attrs, "an anchor has an href and nothing else")
			assert.Regexp(t, `^href="(https?://|mailto:)`, attrs)
		case "ol":
			assert.Regexp(t, `^(start="\d+")?$`, attrs)
		default:
			assert.Empty(t, attrs, "no attributes on %s", m[0])
		}
	}
	assert.NotContains(t, r.HTML, "style=")
}

func TestRenderBody_QuotesInAnAddressCannotEscapeTheAttribute(t *testing.T) {
	r := render(t, `[x](https://example.com/?a="onmouseover="alert(1)&b=<script>)`)
	assert.Equal(t, 1, strings.Count(r.HTML, `href="`), r.HTML)
	assert.NotContains(t, r.HTML, `onmouseover="`)
	assert.NotContains(t, r.HTML, "<script")
}

func TestRenderBody_IsDeterministic(t *testing.T) {
	md := "Hi,\n\n[demo](https://example.com/?a=1&b=2) and **bold**\n\n- a\n- b\n\n<b>raw</b> ![i](x) [j](javascript:1)\n"
	first := render(t, md)
	for i := 0; i < 50; i++ {
		assert.Equal(t, first, render(t, md))
	}
	assert.Equal(t, first, render(t, strings.ReplaceAll(md, "\n", "\r\n")), "CRLF and LF are the same email")
}

func TestRenderBody_TextHasNoTrailingWhiteSpace(t *testing.T) {
	r := render(t, "line with trailing spaces   \nnext\t\n\nend  ")
	for _, line := range strings.Split(r.Text, "\n") {
		assert.Equal(t, strings.TrimRight(line, " \t"), line)
	}
	assert.Equal(t, strings.TrimSpace(r.Text), r.Text, "what the Gmail executor trims is already trimmed")
}

func TestRenderBody_RefusesWhatItCannotRender(t *testing.T) {
	for name, md := range map[string]string{
		"not utf-8":       "bad \xff byte",
		"empty":           "",
		"only an image":   "![](https://example.com/logo.png)",
		"nested too deep": strings.Repeat("> ", 500) + "x",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := email.RenderBody(md)
			require.ErrorIs(t, err, email.ErrBodyNotRenderable)
		})
	}
}
