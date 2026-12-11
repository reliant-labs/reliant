// Copyright (c) 2026 Reliant Labs

package deck

import (
	"crypto/sha256"
	"encoding/base64"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sample = "# Reliant Labs\n\nShip what your agent built.\n\nNote: Open with the one-liner.\n\n---\n\n## The shift\n\n- 84% use or plan to use AI tools\n- Trust in accuracy: 29%\n\nSource: Stack Overflow Developer Survey 2025, https://survey.stackoverflow.co/2025\nSources: fact 01M9E31NWNWE3YT013WS1EH0FY\n\nNote:\nSay the survey year.\n\nKeep it short.\n\n---\n\n```\n---\nNote: not a note\n```\n"

func TestParse(t *testing.T) {
	slides := Parse(sample)
	require.Len(t, slides, 3)
	assert.Equal(t, "# Reliant Labs\n\nShip what your agent built.", slides[0].BodyMD)
	assert.Equal(t, "Open with the one-liner.", slides[0].Notes)
	assert.Empty(t, slides[0].Sources)

	assert.Contains(t, slides[1].BodyMD, "## The shift")
	assert.NotContains(t, slides[1].BodyMD, "Source")
	assert.Equal(t, []string{"Stack Overflow Developer Survey 2025, https://survey.stackoverflow.co/2025", "fact 01M9E31NWNWE3YT013WS1EH0FY"}, slides[1].Sources)
	assert.Equal(t, "Say the survey year.\n\nKeep it short.", slides[1].Notes)

	assert.Equal(t, "```\n---\nNote: not a note\n```", slides[2].BodyMD, "a fence keeps its separators and notes as code")
	assert.Empty(t, slides[2].Notes)

	assert.Empty(t, Parse("\n---\n\n---\n"), "empty slides are dropped")
	assert.Len(t, Parse("a\r\n---\r\nb"), 2, "CRLF")
	assert.Len(t, Parse("a\n  ---\nb"), 1, "an indented --- is not a separator")
}

func TestParseLongFences(t *testing.T) {
	for _, marker := range []string{"`", "~"} {
		for _, close := range []string{strings.Repeat(marker, 4), strings.Repeat(marker, 5) + " \t"} {
			t.Run(marker+close, func(t *testing.T) {
				code := strings.Join([]string{
					strings.Repeat(marker, 4) + "text",
					strings.Repeat(marker, 3),
					"---",
					"Note: code, not notes",
					"Source: code, not a footnote",
					strings.Repeat(marker, 4) + " not a closing fence",
					"---",
					"Sources: still code",
					close,
				}, "\n")
				slides := Parse(code + "\nSource: real source\nNote: real note\n---\n# Next")
				require.Len(t, slides, 2)
				assert.Equal(t, strings.TrimSpace(code), slides[0].BodyMD)
				assert.Equal(t, []string{"real source"}, slides[0].Sources)
				assert.Equal(t, "real note", slides[0].Notes)
				assert.Equal(t, "# Next", slides[1].BodyMD)
			})
		}
	}
}

func TestRender(t *testing.T) {
	page, err := Render("Seed deck <draft>", sample, Options{})
	require.NoError(t, err)
	assert.Equal(t, 3, page.Slides)
	h := page.HTML
	assert.True(t, strings.HasPrefix(h, "<!doctype html>"))
	assert.Contains(t, h, "<title>Seed deck &lt;draft&gt;</title>")
	assert.Equal(t, 3, strings.Count(h, `<section class="slide"`))
	assert.Equal(t, 2, strings.Count(h, ` hidden>`), "only the first slide shows before the script runs")
	assert.Contains(t, h, `<h1>Reliant Labs</h1>`)
	assert.Contains(t, h, `<footer class="sources">`)
	assert.Contains(t, h, `<aside class="notes" aria-label="Speaker notes">`)
	assert.Contains(t, h, "@media print", "one slide per printed page")
	assert.Contains(t, h, "1 / 3")
	assert.Contains(t, h, `data-print`)

	public, err := Render("Seed deck", sample, Options{OmitNotes: true})
	require.NoError(t, err)
	assert.NotContains(t, public.HTML, "Open with the one-liner", "notes are left out, not hidden")
	assert.NotContains(t, public.HTML, "data-notes aria-pressed")
}

func TestRender_Refuses(t *testing.T) {
	for name, md := range map[string]string{
		"no slides":   "\n---\n",
		"not UTF-8":   "\xff\xfe",
		"too many":    strings.Repeat("x\n---\n", MaxSlides+1),
		"empty input": "",
	} {
		_, err := Render("t", md, Options{})
		assert.ErrorIs(t, err, ErrNotRenderable, name)
	}
}

func TestRender_Safe(t *testing.T) {
	md := strings.Join([]string{
		`<script>alert(1)</script>`,
		`<img src=x onerror=alert(1)>`,
		`[js](javascript:alert(1)) [JS](JaVaScRiPt:alert(1)) [data](data:text/html,x) [user](https://u:p@example.com/) [ok](https://example.com/a?b=1)`,
		`[mail](mailto:a@example.com) <https://example.com/auto> <javascript:alert(1)>`,
		`![http](http://example.com/a.png) ![ok](https://example.com/a.png) ![svg](data:image/svg+xml,<svg/>) ![png](data:image/png;base64,iVBORw0KGgo=)`,
		`Source: <b>bold</b> [x](javascript:alert(2))`,
		`"quotes" & <tags>`,
	}, "\n\n")
	page, err := Render(`"><script>alert(3)</script>`, md, Options{})
	require.NoError(t, err)
	h := page.HTML
	// The deck's own script is the only one.
	assert.Equal(t, 1, strings.Count(h, "<script>"))
	assert.NotContains(t, h, "alert(1)</script>")
	assert.NotContains(t, h, "onerror")
	assert.NotRegexp(t, `(?i)(href|src)="\s*javascript`, h, "a javascript: address is text, never a link")
	assert.NotContains(t, h, "data:text/html")
	assert.NotContains(t, h, "u:p@")
	assert.NotContains(t, h, "<b>bold</b>")
	assert.NotContains(t, h, "http://example.com/a.png")
	assert.NotContains(t, h, "data:image/svg")
	assert.Contains(t, h, `href="https://example.com/a?b=1"`)
	assert.Contains(t, h, `href="mailto:a@example.com"`)
	assert.Contains(t, h, `href="https://example.com/auto"`)
	assert.Contains(t, h, `src="https://example.com/a.png"`)
	assert.Contains(t, h, `src="data:image/png;base64,iVBORw0KGgo="`)
	assert.Contains(t, h, `&quot;quotes&quot; &amp; `)
	assert.Contains(t, h, "<title>&#34;&gt;&lt;script&gt;alert(3)&lt;/script&gt;</title>")
}

// The page's CSP names the script by its hash: an edit to the script that
// forgets the hash would leave the deck without navigation.
func TestRender_CSPMatchesScript(t *testing.T) {
	page, err := Render("t", "a", Options{})
	require.NoError(t, err)
	m := regexp.MustCompile(`<script>(.*)</script>`).FindStringSubmatch(page.HTML)
	require.Len(t, m, 2)
	sum := sha256.Sum256([]byte(m[1]))
	want := "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
	assert.Equal(t, want, ScriptHash())
	assert.Contains(t, page.HTML, "script-src '"+want+"'")
	assert.Contains(t, page.HTML, "default-src 'none'")
}
