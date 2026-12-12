// Copyright (c) 2026 Reliant Labs

package blogsite_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/xml"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/gtm/blogsite"
)

func TestRenderMarkdownIsAClosedSet(t *testing.T) {
	for md, want := range map[string]string{
		"# Title\n\ntext":                        "<h2>Title</h2>\n<p>text</p>",
		"### Deep\n\n###### Deeper":              "<h4>Deep</h4>\n<h4>Deeper</h4>",
		"<script>alert(1)</script>":              "<p>&lt;script&gt;alert(1)&lt;/script&gt;</p>",
		"hi <b onclick=x>there</b>":              "<p>hi &lt;b onclick=x&gt;there&lt;/b&gt;</p>",
		"[a](javascript:alert(1))":               "<p>a</p>",
		"[a](https://x.com/p)":                   `<p><a href="https://x.com/p" rel="noopener">a</a></p>`,
		"[a](https://u:p@x.com)":                 "<p>a</p>",
		"![logo](https://cdn.x.com/l.png)":       `<p><img src="https://cdn.x.com/l.png" alt="logo" loading="lazy"></p>`,
		"![logo](http://cdn.x.com/l.png)":        "<p>logo</p>",
		"![x\"onerror=alert(1)](data:image/png)": "<p>x&#34;onerror=alert(1)</p>",
		"```go\nfmt.Println(\"<x>\")\n```":       `<pre><code class="language-go">fmt.Println(&#34;&lt;x&gt;&#34;)</code></pre>`,
		"```\" onload=x\nz\n```":                 "<pre><code>z</code></pre>",
		"- a\n- b":                               "<ul>\n<li>a</li>\n<li>b</li>\n</ul>",
		"> quoted":                               "<blockquote>\n<p>quoted</p>\n</blockquote>",
	} {
		got, err := blogsite.RenderMarkdown(md)
		require.NoError(t, err, md)
		assert.Equal(t, want, got, md)
	}
	_, err := blogsite.RenderMarkdown("\xff")
	assert.True(t, errors.Is(err, blogsite.ErrNotRenderable))
}

func TestSlug(t *testing.T) {
	for title, want := range map[string]string{
		"Launch week: what we shipped!": "launch-week-what-we-shipped",
		"Crème brûlée & Ünïcode":        "creme-brulee-unicode",
		"   ":                           "post",
		"日本語":                           "post",
		strings.Repeat("ab ", 60):       strings.TrimRight(strings.Repeat("ab-", 27), "-"),
	} {
		got := blogsite.Slug(title)
		assert.Equal(t, want, got, title)
		assert.True(t, blogsite.ValidSlug(got), got)
	}
	assert.False(t, blogsite.ValidSlug("../x"))
	assert.False(t, blogsite.ValidSlug("A"))
}

func TestSummary(t *testing.T) {
	assert.Equal(t, "Today we ship the thing.", blogsite.Summary("# Title\n\nToday we **ship** the `thing`.\n\nMore."))
	long := strings.Repeat("word ", 100)
	assert.LessOrEqual(t, len([]rune(blogsite.Summary(long))), 200)
}

var day = time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

func blog() (blogsite.Blog, []blogsite.Post) {
	return blogsite.Blog{Title: "Acme <Notes>", Description: "What we build", Author: "Ada", BaseURL: "https://blog.acme.com"},
		[]blogsite.Post{
			{Slug: "older", Title: "Older post", BodyMD: "First words.", PublishedAt: day.Add(-48 * time.Hour)},
			{Slug: "newer", Title: "Newer \"post\"", BodyMD: "Newest words.\n\n<script>x</script>", PublishedAt: day},
		}
}

func TestRender(t *testing.T) {
	b, posts := blog()
	files, err := blogsite.Render(b, posts)
	require.NoError(t, err)
	var names []string
	for n := range files {
		names = append(names, n)
	}
	assert.ElementsMatch(t, []string{"index.html", "older/index.html", "newer/index.html", "404.html", "style.css", "robots.txt", "feed.xml", "sitemap.xml"}, names)

	index := string(files["index.html"])
	assert.Less(t, strings.Index(index, "newer/"), strings.Index(index, "older/"), "newest first")
	assert.Contains(t, index, "<title>Acme &lt;Notes&gt;</title>", "the title is escaped")
	assert.Contains(t, index, `<link rel="canonical" href="https://blog.acme.com/">`)

	post := string(files["newer/index.html"])
	for _, want := range []string{
		`<link rel="canonical" href="https://blog.acme.com/newer/">`,
		`<meta property="og:type" content="article">`,
		`<meta property="og:title" content="Newer &#34;post&#34;">`,
		`<meta name="description" content="Newest words.">`,
		`<meta property="article:published_time" content="2026-12-11T09:00:00Z">`,
		"<h1>Newer &#34;post&#34;</h1>", "11 December 2026</time> · Ada", "&lt;script&gt;x&lt;/script&gt;",
		`href="../style.css"`,
	} {
		assert.Contains(t, post, want)
	}
	assert.NotContains(t, post, "<script")

	var feed struct {
		Channel struct {
			Items []struct {
				Link string `xml:"link"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	require.NoError(t, xml.Unmarshal(files["feed.xml"], &feed))
	require.Len(t, feed.Channel.Items, 2)
	assert.Equal(t, "https://blog.acme.com/newer/", feed.Channel.Items[0].Link)
	assert.Contains(t, string(files["sitemap.xml"]), "<loc>https://blog.acme.com/older/</loc>")
	assert.Contains(t, string(files["robots.txt"]), "Sitemap: https://blog.acme.com/sitemap.xml")

	// The same blog renders the same bytes, and packs the same.
	again, err := blogsite.Render(b, posts)
	require.NoError(t, err)
	a, err := blogsite.Pack(files)
	require.NoError(t, err)
	c, err := blogsite.Pack(again)
	require.NoError(t, err)
	assert.Equal(t, a, c)
	assert.Equal(t, []string{"404.html", "feed.xml", "index.html", "newer/index.html", "older/index.html", "robots.txt", "sitemap.xml", "style.css"}, firstTarNames(t, a), "sorted")
}

// Before its address is known the site has no absolute links: no canonical,
// feed or sitemap.
func TestRenderWithoutAnAddress(t *testing.T) {
	b, posts := blog()
	b.BaseURL = ""
	files, err := blogsite.Render(b, posts)
	require.NoError(t, err)
	assert.NotContains(t, files, "feed.xml")
	assert.NotContains(t, files, "sitemap.xml")
	assert.NotContains(t, string(files["index.html"]), "canonical")
}

func TestRenderRefuses(t *testing.T) {
	b, posts := blog()
	posts[1].Slug = "older"
	_, err := blogsite.Render(b, posts)
	assert.Error(t, err, "a duplicate slug")
	b2, posts2 := blog()
	b2.BaseURL = "http://blog.acme.com"
	_, err = blogsite.Render(b2, posts2)
	assert.Error(t, err, "not https")
	_, err = blogsite.Render(blogsite.Blog{}, nil)
	assert.Error(t, err, "no title")
	empty, err := blogsite.Render(blogsite.Blog{Title: "T"}, nil)
	require.NoError(t, err)
	assert.Contains(t, string(empty["index.html"]), "No posts yet.")
}

func firstTarNames(t *testing.T, tgz []byte) []string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(tgz))
	require.NoError(t, err)
	tr := tar.NewReader(gz)
	var out []string
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		require.NoError(t, err)
		out = append(out, h.Name)
	}
}
