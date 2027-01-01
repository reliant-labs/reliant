---
name: readiness/web-page
description: Optional last step of the readiness review. Turns the finished Markdown report card into one private, self-contained HTML file with no scripts and no outside requests, results written as words, and tables that stack on a phone. Includes the template, how to check the file, and why it must not go on a public URL.
emit: both
applies: any
---

# The readiness report as a web page

Step 6 of `readiness`, and only if the owner wants it. Finish the Markdown
report first: it's the real one, and it must make sense without the page.

## Keep it private

**A report can describe security problems. Never put the page on a public URL.**

- Give the file only to the owner, to open on their own machine. They decide who
  else sees it, and should send it privately.
- A link that's hard to guess is still public. Sites hosted on Reliant Cloud can
  be opened by anyone with the link today, so don't deploy the report there.
- The `noindex` tag asks search engines to stay away. It doesn't stop anyone from
  opening the page.
- Save the file outside the repo, so nobody commits it by accident.

## Rules for the page

| Rule | Why |
|---|---|
| One HTML file, with its styles inside | It opens anywhere, even offline |
| No scripts, and nothing loaded from elsewhere: no fonts, images or trackers | Opening it tells nobody |
| Same words, results and numbers as the Markdown | Two versions that differ can't be trusted |
| Every result is written as a word. Colour is optional | Some readers can't tell the colours apart, and some will print it |
| Tables stack on a phone | Five columns don't fit on a small screen |
| Text from the repo is escaped: `&`, `<`, `>` and `"` | A code sample must show as text, not become part of the page |
| Links start with `https://` | Other kinds can run code |

If the report changes, change the Markdown first, then build the page again.

## Template

Add one row per check and one section per area. Give every cell a `data-label`
that matches its column heading: the phone layout shows it beside the value. The
`role` attributes keep the tables readable for screen readers when they stack.

```html
<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<meta name="referrer" content="no-referrer">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<title>Production readiness report card: Acme Invoices</title>
<style>
  body { margin: 0 auto; max-width: 70rem; padding: 1rem; font: 1rem/1.5 system-ui, sans-serif; color: #1a1a1a; background: #fff; }
  .score { font-size: 1.5rem; }
  table { width: 100%; border-collapse: collapse; margin: 1rem 0; }
  th, td { padding: .5rem; border: 1px solid #767676; text-align: left; vertical-align: top; overflow-wrap: anywhere; }
  @media (max-width: 45rem) {
    table, tbody, tr, td { display: block; }
    thead { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }
    tr { margin-bottom: 1rem; border: 1px solid #767676; }
    td { border: 0; }
    td::before { content: attr(data-label) ": "; font-weight: 700; }
  }
</style>
</head>
<body>
<main>
<h1>Production readiness report card: Acme Invoices</h1>
<p><strong>Private.</strong> This report may describe security problems. Don't publish it.</p>
<p class="score"><strong>Overall: 54 out of 100, based on 8 of 11 checks</strong> (6.5 of 12 points)</p>
<p><strong>Unanswered questions:</strong> None.</p>

<!-- date and scope, "At a glance" and "Fix these first" go here, in the same order as the Markdown -->

<h2>Details</h2>
<h3>Data: 60</h3>
<table role="table">
<thead role="rowgroup">
<tr role="row"><th role="columnheader">Check</th><th role="columnheader">Result</th><th role="columnheader">What we saw</th><th role="columnheader">Why it matters</th><th role="columnheader">How to fix</th></tr>
</thead>
<tbody role="rowgroup">
<tr role="row">
<td role="cell" data-label="Check">A restore has been tested (key)</td>
<td role="cell" data-label="Result"><strong>Gap</strong></td>
<td role="cell" data-label="What we saw">The owner told us nobody has tried one</td>
<td role="cell" data-label="Why it matters">If the data is lost, nobody knows whether the backup works, or how long customers would wait</td>
<td role="cell" data-label="How to fix">Restore last night's backup to a new database and time it</td>
</tr>
</tbody>
</table>

<!-- the other areas, security findings and "How sure we are" go here -->
</main>
</body>
</html>
```

The security policy line makes the browser block scripts, and images, fonts and
other files from outside. It doesn't stop a link or a `<meta>` refresh from
opening another site, so do the search below.

## Check it before you hand it over

1. Search the file. This should print nothing, unless the report quotes such
   code. Then make sure that it's escaped:

   ```bash
   grep -niE '<(script|link|img|iframe|object|embed|form|base)|http-equiv=.?refresh|[[:space:]]on[a-z]+=|@import|url\(|javascript:' report.html
   ```

2. Compare the scores, the counts and every result with the Markdown.
3. Open it in a browser and make the window narrow. Each table row should become
   a block with a label on every line.
4. Read it without colour, for example in a black and white print preview.
5. Check that no secret values, passwords or customer data appear.

Then give the owner the file's location, and remind them that it's private.
