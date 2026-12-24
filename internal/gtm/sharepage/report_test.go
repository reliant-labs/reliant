// Copyright (c) 2026 Reliant Labs

package sharepage

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/gtm"
)

// report is a report on an invented product.
const report = `# Readiness report: Example Oven

**For:** Example Bakery & Co
**Prepared by:** Reliant Labs, 1 June 2026
**Covers:** the ` + "`oven`" + ` repository.

## Overall score: 38 out of 100

| Area | Score | Checks assessed | In one line |
|---|---|---|---|
| Testing | **67** | 7 of 7 | Every change is tested |
| Data | **Not scored** | 0 of 5 | Backups aren't visible |

## Fix these first

1. **Stop the release when a step fails.** It carried on last time.

## Testing: 67

| Check | Result | What we saw | Why it matters | How to fix |
|---|---|---|---|---|
| Tests run on every change (key) | **In place** | ` + "`make test`" + ` ([run](https://example.com/run/1)) | Catches mistakes | Keep |
| Flaky tests are tracked | **Gap** | Nothing records them | People ignore failures | |
`

const reportItemTitle = "Readiness report: Example Oven"

func TestReport_Parts(t *testing.T) {
	got, err := renderMarkdown(report, reportItemTitle, true)
	require.NoError(t, err)
	assert.True(t, got.Wide)
	assert.True(t, got.Letterhead)
	assert.Equal(t, "Example Bakery & Co", got.For)
	assert.NotContains(t, got.HTML, "Example Bakery", "the For line moved to the letterhead")
	assert.Contains(t, got.HTML, "<p><strong>Prepared by:</strong> Reliant Labs, 1 June 2026<br>")
	assert.Contains(t, got.HTML, "<h2>Overall score: 38 out of 100</h2>")

	assert.Contains(t, got.HTML, `<th role="columnheader" scope="col">Why it matters</th>`)
	assert.Contains(t, got.HTML, `<th role="rowheader" scope="row">Tests run on every change (key)</th><td role="cell"><span class="result ok">In place</span></td>`)
	assert.Contains(t, got.HTML, `<td role="cell"><span class="result bad">Gap</span></td>`)
	assert.Contains(t, got.HTML, `<td role="cell"><span class="result none">Not scored</span></td>`)
	assert.Contains(t, got.HTML, `<td role="cell" data-label="Score"><strong>67</strong></td>`)
	assert.Contains(t, got.HTML, `<td role="cell" data-label="What we saw"><code>make test</code> (<a href="https://example.com/run/1" rel="noopener noreferrer nofollow">run</a>)</td>`)

	fix := got.HTML[strings.Index(got.HTML, `<section class="fix">`):strings.Index(got.HTML, "</section>")]
	assert.Contains(t, fix, "<h2>Fix these first</h2>")
	assert.Contains(t, fix, "<strong>Stop the release when a step fails.</strong>")
	assert.NotContains(t, fix, "Testing: 67")
}

func TestReport_LabelsAreBounded(t *testing.T) {
	got, err := renderMarkdown("| a | Result | "+strings.Repeat("x", 5000)+" |\n|---|---|---|\n| b | Gap | c |", "", false)
	require.NoError(t, err)
	assert.Contains(t, got.HTML, `data-label="`+strings.Repeat("x", maxLabel-1)+`…"`)
}

// Only an org the deployment itself names may publish under our letterhead:
// any org with GTM can write that Reliant Labs prepared its item.
func TestReport_LetterheadIsOurOrgsOnly(t *testing.T) {
	page := func(own bool, md string) string {
		o := &fakeOpener{share: gtm.SharedContent{Kind: gtm.ShareTargetItem, Title: reportItemTitle, BodyMD: md, DeploymentOrg: own}}
		rec := serve(t, o, http.MethodGet, "share.example.com", "/s/"+token, browser)
		require.Equal(t, http.StatusOK, rec.Code)
		return rec.Body.String()
	}
	const logo = `aria-label="Reliant"`

	ours := page(true, report)
	assert.Contains(t, ours, logo)
	assert.Contains(t, ours, "<p>Prepared for Example Bakery &amp; Co</p>")
	assert.Contains(t, ours, "<title>"+reportTitle+"</title>", "a tab does not name the report")
	assert.Equal(t, 1, strings.Count(ours, "<h1>"))
	assert.Contains(t, ours, "The sender can see when this link is opened.")

	theirs := page(false, report)
	assert.NotContains(t, theirs, logo)
	assert.Contains(t, theirs, "<strong>For:</strong> Example Bakery &amp; Co")
	assert.Equal(t, 1, strings.Count(theirs, "<h1>"))

	assert.NotContains(t, page(true, "Our news.\n\nNothing here is a report."), logo)
}
