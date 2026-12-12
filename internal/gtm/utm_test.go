// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTagLinks_InlineHTMLContents(t *testing.T) {
	for _, content := range []string{
		"<code>curl https://acme.dev/install.sh</code>",
		"<CODE class=\"shell\">curl https://acme.dev/install.sh</CODE>",
		"<span>https://acme.dev/page</span>",
		"<span><code>curl https://acme.dev/install.sh</code> https://acme.dev/other</span>",
		"<script>fetch('https://acme.dev/api')</script>",
		"<style>url(https://acme.dev/style)</style>",
		"<textarea>https://acme.dev/example</textarea>",
		"<code>curl\nhttps://acme.dev/install.sh</code>",
		"<br>",
		"<img src=\"https://acme.dev/image\">",
		"<span />",
	} {
		t.Run(content, func(t *testing.T) {
			body := "Run " + content + ". Then https://acme.dev/docs"
			got := TagLinks(body, []string{"acme.dev"}, UTMParams{Source: "test"})
			assert.Equal(t, body+"?utm_source=test", got.Body)
			assert.Equal(t, 1, got.Tagged)
			assert.Equal(t, 1, CountTaggedLinks(got.Body, []string{"acme.dev"}))
		})
	}
}

func TestTagLinks(t *testing.T) {
	domains := []string{"acme.dev"}
	p := UTMParams{Source: "linkedin", Medium: "social", Campaign: "launch", Content: "01JF"}
	const q = "utm_source=linkedin&utm_medium=social&utm_campaign=launch&utm_content=01JF"
	cases := []struct {
		name, in, want string
		tagged         int
	}{
		{"inline link", "See [the docs](https://acme.dev/docs) now.", "See [the docs](https://acme.dev/docs?" + q + ") now.", 1},
		{"autolink", "Read <https://acme.dev/blog>.", "Read <https://acme.dev/blog?" + q + ">.", 1},
		{"bare URL, sentence full stop kept outside", "Try https://acme.dev/forge.", "Try https://acme.dev/forge?" + q + ".", 1},
		{"bare URL in parentheses", "(see https://acme.dev)", "(see https://acme.dev?" + q + ")", 1},
		{"subdomain", "https://app.acme.dev/x", "https://app.acme.dev/x?" + q, 1},
		{"upper-case scheme and host", "HTTPS://ACME.DEV/x", "HTTPS://ACME.DEV/x?" + q, 1},
		{"port", "https://acme.dev:8443/x", "https://acme.dev:8443/x?" + q, 1},
		{"existing query", "https://acme.dev/x?a=1", "https://acme.dev/x?a=1&" + q, 1},
		{"fragment kept, params before it", "https://acme.dev/x?a=1#top", "https://acme.dev/x?a=1&" + q + "#top", 1},
		{"empty query", "https://acme.dev/x?#top", "https://acme.dev/x?" + q + "#top", 1},
		{"third-party host", "https://example.com/acme.dev", "https://example.com/acme.dev", 0},
		{"lookalike host", "https://notacme.dev/x", "https://notacme.dev/x", 0},
		{"a host that ends in the domain only as a suffix of a label", "https://acme.dev.evil.com/", "https://acme.dev.evil.com/", 0},
		{"user info", "https://acme.dev@evil.com/", "https://acme.dev@evil.com/", 0},
		{"http is left alone", "http://acme.dev/x", "http://acme.dev/x", 0},
		{"mailto is left alone", "[mail](mailto:hi@acme.dev)", "[mail](mailto:hi@acme.dev)", 0},
		{"a link with its own utm is the override", "https://acme.dev/x?utm_source=hn", "https://acme.dev/x?utm_source=hn", 0},
		{"its own UTM in capitals too", "https://acme.dev/x?a=1&UTM_Campaign=mine", "https://acme.dev/x?a=1&UTM_Campaign=mine", 0},
		{"code span", "Run `curl https://acme.dev/install.sh | sh`.", "Run `curl https://acme.dev/install.sh | sh`.", 0},
		{"fenced code", "```\ncurl https://acme.dev/i.sh\n```\nhttps://acme.dev", "```\ncurl https://acme.dev/i.sh\n```\nhttps://acme.dev?" + q, 1},
		{"escaped parentheses in an inline link", `[x](https://acme.dev/a\(b\))`, `[x](https://acme.dev/a\(b\)?` + q + `)`, 1},
		{"balanced parentheses in an inline link", "[x](https://acme.dev/a_(b))", "[x](https://acme.dev/a_(b)?" + q + ")", 1},
		{"link title", `[x](https://acme.dev/a "Title")`, `[x](https://acme.dev/a?` + q + ` "Title")`, 1},
		{"label and destination both", "[https://acme.dev](https://acme.dev)", "[https://acme.dev?" + q + "](https://acme.dev?" + q + ")", 2},
		{"a URL in another URL's query is part of it", "https://example.com/?u=https://acme.dev/", "https://example.com/?u=https://acme.dev/", 0},
		{"a scheme glued to a word", "xhttps://acme.dev/", "xhttps://acme.dev/", 0},
		{"several", "https://acme.dev/a and https://acme.dev/b", "https://acme.dev/a?" + q + " and https://acme.dev/b?" + q, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := TagLinks(c.in, domains, p)
			assert.Equal(t, c.want, got.Body)
			assert.Equal(t, c.tagged, got.Tagged)
			assert.Empty(t, got.Notes)
		})
	}
}

func TestTagLinks_Idempotent(t *testing.T) {
	domains := []string{"acme.dev"}
	p := UTMParams{Source: "x", Medium: "social", Content: "01JF"}
	for _, body := range []string{
		"See [docs](https://acme.dev/docs#a), <https://acme.dev>, https://app.acme.dev/x?y=1.",
		"(https://acme.dev) and `https://acme.dev` and [x](https://acme.dev/a\\(b\\))",
	} {
		once := TagLinks(body, domains, p)
		twice := TagLinks(once.Body, domains, p)
		assert.Equal(t, once.Body, twice.Body, "tagging a tagged body changes nothing")
		assert.Zero(t, twice.Tagged)
		assert.Equal(t, once.Tagged, CountTaggedLinks(once.Body, domains))
		// Other parameters a second time change nothing either.
		other := TagLinks(once.Body, domains, UTMParams{Source: "y", Content: "z"})
		assert.Equal(t, once.Body, other.Body)
	}
}

func TestTagLinks_Limits(t *testing.T) {
	domains := []string{"acme.dev"}
	p := UTMParams{Source: "x", Content: "01JF"}
	t.Run("a link tagged past MaxURLLen is left alone", func(t *testing.T) {
		long := "https://acme.dev/" + strings.Repeat("a", MaxURLLen-len("https://acme.dev/")-5)
		got := TagLinks(long+" https://acme.dev/b", domains, p)
		assert.Equal(t, long+" https://acme.dev/b?utm_source=x&utm_content=01JF", got.Body)
		assert.Equal(t, 1, got.Tagged)
		assert.Equal(t, []string{noteURLTooLong}, got.Notes)
	})
	t.Run("a body tagged past MaxBodyLen is left as it was", func(t *testing.T) {
		body := strings.Repeat("x", MaxBodyLen-30) + " https://acme.dev/a"
		got := TagLinks(body, domains, p)
		assert.Equal(t, body, got.Body)
		assert.Zero(t, got.Tagged)
		assert.Equal(t, []string{noteBodyTooLong}, got.Notes)
	})
	t.Run("invalid UTF-8 is left as it was", func(t *testing.T) {
		body := "https://acme.dev/a \xff"
		got := TagLinks(body, domains, p)
		assert.Equal(t, body, got.Body)
		assert.Equal(t, []string{noteNotUTF8}, got.Notes)
	})
	t.Run("no domains or no parameters tag nothing", func(t *testing.T) {
		assert.Equal(t, "https://acme.dev", TagLinks("https://acme.dev", nil, p).Body)
		assert.Equal(t, "https://acme.dev", TagLinks("https://acme.dev", domains, UTMParams{}).Body)
	})
}

func TestTagLinks_EmailBodyStaysNormalized(t *testing.T) {
	body := NormalizeEmailText("  Hi,\n\nhttps://acme.dev  ")
	got := TagLinks(body, []string{"acme.dev"}, UTMParams{Source: "email", Medium: "email", Content: "step-1"})
	assert.Equal(t, "Hi,\n\nhttps://acme.dev?utm_source=email&utm_medium=email&utm_content=step-1", got.Body)
	assert.Equal(t, NormalizeEmailText(got.Body), got.Body)
}

func TestDeriveMedium(t *testing.T) {
	for _, c := range []struct {
		types  []string
		format ItemFormat
		want   string
	}{
		{[]string{"email", "newsletter"}, FormatColdOutreach, "email"},
		{[]string{"social"}, FormatShortPost, "social"},
		{[]string{"social"}, FormatAd, "paid_social"},
		{[]string{"search"}, FormatAd, "cpc"},
		{[]string{"video"}, FormatVideo, "social"},
		{[]string{"forum", "community"}, FormatLongPost, "social"},
		{nil, FormatMediaPitch, "pr"},
		{[]string{"podcast"}, FormatOther, "referral"},
	} {
		assert.Equal(t, c.want, deriveMedium(c.types, c.format), "%v %s", c.types, c.format)
	}
}

func TestSlugCampaignKey(t *testing.T) {
	assert.Equal(t, "agentic-cloud", slugCampaignKey("Agentic Cloud!"))
	assert.Equal(t, "q1-2027-launch", slugCampaignKey("  Q1 2027 -- Launch  "))
	assert.Equal(t, "campaign", slugCampaignKey("日本語"))
	long := slugCampaignKey(strings.Repeat("ab ", 50))
	assert.LessOrEqual(t, len(long), maxCampaignKeyBase)
	assert.Regexp(t, utmCampaignKey, long)
}
