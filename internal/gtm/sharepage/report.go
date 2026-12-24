// Copyright (c) 2026 Reliant Labs

package sharepage

import (
	"strings"

	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
)

// The parts of a page that make a report readable. Each is read from the
// markdown's own words, so a report is an item like any other:
//
//   - a table with a Result or Score column is a table of results: its first
//     column names its rows, a result in it is a label, and on a narrow
//     screen each row stacks;
//   - the section headed "Fix these first" is set apart;
//   - "**Prepared by:** Reliant Labs" in the opening paragraph asks for the
//     letterhead (renderMarkdown), and "**For:** a name" is who it is for.

// rendering is an item's body as its page shows it.
type rendering struct {
	HTML string
	// Wide is whether it holds a table of results, which needs the room.
	Wide bool
	// Letterhead is whether the page carries the Reliant letterhead, and
	// For the name on it ("" for none), as plain text.
	Letterhead bool
	For        string
}

const fixFirst = "Fix these first"

// results are the words shown as a label and the class each takes. The class
// only adds a mark (a full, half, empty or dashed disc): the word is always
// there.
var results = map[string]string{
	"strong": "ok", "good": "ok", "in place": "ok", "pass": "ok",
	"needs attention": "warn", "partly": "warn", "partly visible": "warn",
	"gap": "bad", "fail": "bad",
	"not visible": "none", "not covered here": "none", "does not apply": "none", "not scored": "none",
}

// maxLabel bounds a column's name where every row repeats it.
const maxLabel = 60

// document renders doc's blocks, with the fixFirst section in a box: from
// its heading to the next one at its level or above.
func (r *renderer) document(doc ast.Node) (string, error) {
	var out []string
	boxed := 0
	for c := doc.FirstChild(); c != nil; c = c.NextSibling() {
		if h, ok := c.(*ast.Heading); ok {
			if boxed > 0 && h.Level <= boxed {
				out = append(out, "</section>")
				boxed = 0
			}
			if boxed == 0 && sameText(r.plain(h), fixFirst) {
				out = append(out, `<section class="fix">`)
				boxed = h.Level
			}
		}
		h, err := r.block(c, 1)
		if err != nil {
			return "", err
		}
		if h != "" {
			out = append(out, h)
		}
	}
	if boxed > 0 {
		out = append(out, "</section>")
	}
	return strings.Join(out, "\n"), nil
}

// field is the text after "**name:**" on a line of the opening paragraph
// (doc's first block, or its second under a heading), and the line's nodes.
func (r *renderer) field(doc ast.Node, name string) (string, []ast.Node) {
	first := doc.FirstChild()
	if h, ok := first.(*ast.Heading); ok {
		first = h.NextSibling()
	}
	p, ok := first.(*ast.Paragraph)
	if !ok {
		return "", nil
	}
	var line []ast.Node
	for c := p.FirstChild(); c != nil; c = c.NextSibling() {
		line = append(line, c)
		t, ok := c.(*ast.Text)
		if c.NextSibling() != nil && (!ok || (!t.SoftLineBreak() && !t.HardLineBreak())) {
			continue
		}
		if e, ok := line[0].(*ast.Emphasis); ok && e.Level == 2 && sameText(r.plain(e), name+":") {
			var b strings.Builder
			for _, n := range line[1:] {
				r.writePlainNode(&b, n, 0)
			}
			return strings.TrimSpace(b.String()), line
		}
		line = nil
	}
	return "", nil
}

func isResultColumn(name string) bool {
	return strings.EqualFold(name, "Result") || strings.EqualFold(name, "Score")
}

func (r *renderer) isGraded(t *extast.Table) bool {
	head, ok := t.FirstChild().(*extast.TableHeader)
	if !ok {
		return false
	}
	for c := head.FirstChild(); c != nil; c = c.NextSibling() {
		if isResultColumn(strings.TrimSpace(r.plain(c))) {
			return true
		}
	}
	return false
}

// gradedTable is a table of results. A stacked row is no table row to a
// browser, so the roles say what each part is; data-label is the column's
// name, which the stacked row shows beside the cell.
func (r *renderer) gradedTable(t *extast.Table, depth int) (string, error) {
	r.graded = true
	var names []string
	var head string
	var rows []string
	for row := t.FirstChild(); row != nil; row = row.NextSibling() {
		_, header := row.(*extast.TableHeader)
		var cells strings.Builder
		i := 0
		for c := row.FirstChild(); c != nil; c = c.NextSibling() {
			cell, ok := c.(*extast.TableCell)
			if !ok {
				return "", unsupported(c)
			}
			h, err := r.inlines(cell, depth+1)
			if err != nil {
				return "", err
			}
			text := strings.TrimSpace(r.plain(cell))
			align := alignClass(cell.Alignment)
			switch {
			case header:
				names = append(names, text)
				cells.WriteString(`<th role="columnheader" scope="col"` + align + ">" + h + "</th>")
			case i == 0:
				cells.WriteString(`<th role="rowheader" scope="row"` + align + ">" + h + "</th>")
			case i < len(names) && isResultColumn(names[i]) && results[strings.ToLower(text)] != "":
				cells.WriteString(`<td role="cell"` + align + `><span class="result ` + results[strings.ToLower(text)] + `">` + esc(text) + "</span></td>")
			default:
				label := ""
				if i < len(names) {
					label = clip(names[i], maxLabel)
				}
				cells.WriteString(`<td role="cell"` + align + ` data-label="` + esc(label) + `">` + h + "</td>")
			}
			i++
		}
		if header {
			head = `<thead role="rowgroup"><tr role="row">` + cells.String() + "</tr></thead>"
			continue
		}
		rows = append(rows, `<tr role="row">`+cells.String()+"</tr>")
	}
	return `<table class="graded" role="table">` + "\n" + head + "\n" + `<tbody role="rowgroup">` + "\n" + strings.Join(rows, "\n") + "\n</tbody>\n</table>", nil
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// reportTitle is a letterhead page's <title>: the item's own may name who
// the report is about, and a tab or a bookmark shows it to others.
const reportTitle = "A report from Reliant Labs"

// reportCSS is the report parts' share of pageCSS.
const reportCSS = `body{--line:#d6d3d1;--strong:#78716c;--panel:#f5f5f4;--muted:#57534e;--ok:#047857}` +
	`.report{--line:#dcdce2;--strong:#777781;--panel:#f6f6fa;--muted:#5a5a66;background:#fff;color:#2e2e38}.report a{color:#0961c4}` +
	`.report :is(h2,h3,h4,h5,h6,strong,tbody th){color:#0a0a0f}` +
	`.wide main,.letterhead div{max-width:72rem;margin:0 auto}.wide article>:is(p,ul,ol,blockquote){max-width:42rem}` +
	`.letterhead{background:#0a0a0f;color:#f4f4f5;padding:2rem 1.25rem 2.5rem}.letterhead svg{display:block;width:auto;height:1.75rem}` +
	`.letterhead h1{max-width:44rem;margin:2.5rem 0 0;font-size:clamp(2rem,1.5rem + 2.4vw,3rem);line-height:1.08;letter-spacing:-.04em}` +
	`.letterhead p{margin:1.25rem 0 0;font-size:1.25rem;overflow-wrap:anywhere}` +
	`.fix{margin:2.5rem 0;padding:.25rem 1.25rem 1rem;border:1px solid var(--line);border-top:0;background:linear-gradient(90deg,#0d8cff,#8f6bff) top/100% 4px no-repeat,var(--panel)}` +
	`article .fix :is(h2,h3){margin-top:1rem;font-size:1.625rem}.fix li{max-width:42rem;margin:.75rem 0}` +
	`.graded{position:relative;width:100%;margin:1rem 0;border-collapse:collapse;font-size:.9375rem;line-height:1.5;overflow-wrap:break-word}.graded code{overflow-wrap:anywhere}` +
	`.graded :is(th,td){padding:.75rem 1rem .75rem 0;border-bottom:1px solid var(--line);text-align:left;vertical-align:top}` +
	`.graded thead th{border-color:var(--strong);color:var(--muted);font-size:.875rem}.graded tbody th{min-width:8rem}` +
	`.result{font-weight:600;white-space:nowrap}` +
	`.result::before{content:"";display:inline-block;width:.6875rem;height:.6875rem;margin-right:.4375rem;border:1.5px solid;border-radius:50%}` +
	`.ok{color:var(--ok)}.ok::before{background:currentColor}.warn::before{background:linear-gradient(90deg,currentColor 50%,transparent 50%)}` +
	`.none{color:var(--muted)}.none::before{border-style:dashed}` +
	`@media screen and (max-width:60em){.graded,.graded :is(tbody,tr,th,td){display:block}` +
	`.graded thead{position:absolute;width:1px;height:1px;overflow:hidden;clip-path:inset(50%)}` +
	`.graded tbody tr{padding:1rem 0;border-top:1px solid var(--strong)}.graded tbody :is(th,td){padding:0;border:0}.graded tbody th{font-size:1rem}` +
	`.graded tbody td{margin-top:.5rem}.graded td:empty{display:none}` +
	`.graded td[data-label]::before{content:attr(data-label);content:attr(data-label) / "";display:block;color:var(--muted);font-size:.875rem;font-weight:600}}`

// reportDarkCSS and reportPrintCSS are its share of the dark and the print
// styles. Paper gets the light page, with each table's rows kept whole and
// its header on every sheet.
const (
	reportDarkCSS = `body{--line:#57534e;--strong:#a8a29e;--panel:#292524;--muted:#a8a29e;--ok:#6ee7b7}` +
		`.report{--line:#2e2e38;--strong:#6b6b78;--panel:#111118;--muted:#9d9da6;background:#0a0a0f;color:#b9b9c1}.report a{color:#5cb0ff}` +
		`.report :is(h2,h3,h4,h5,h6,strong,tbody th){color:#f4f4f5}.letterhead{border-bottom:1px solid #2e2e38}`
	reportPrintCSS = `@page{margin:16mm 14mm}@media print{.wide main{max-width:none;padding:0}.wide{font-size:10pt}.graded{font-size:8.5pt}` +
		`.letterhead{padding:0 0 1rem;background:none;color:#0a0a0f}.letterhead h1{margin-top:1.5rem;font-size:24pt}` +
		`.table{overflow:visible}h1,h2,h3{break-after:avoid}thead{display:table-header-group}tr,.fix li{break-inside:avoid}` +
		`.letterhead svg,.fix,.result::before{-webkit-print-color-adjust:exact;print-color-adjust:exact}` +
		`.report article a[href^="http"]::after{content:" (" attr(href) ")";overflow-wrap:anywhere}}`
)

// reliantLogo is the Reliant mark and wordmark, from the brand's own paths
// (frontends/web/src/assets/brand): inline, since the page loads nothing.
const reliantLogo = `<svg class="logo" viewBox="0 405 501 92" width="152" height="28" role="img" aria-label="Reliant" xmlns="http://www.w3.org/2000/svg">
<g transform="translate(0 405.9) scale(0.13195)">
<path fill="#0d8cff" d="M551.54,73.53l-98.13,98.13c-33.34-22.45-72.48-34.48-113.5-34.48-54.46,0-105.63,21.22-144.18,59.72-31.87,31.92-51.86,72.48-57.76,116.47H0c6.4-80.67,40.88-155.62,98.77-213.51C163.21,35.49,248.81,0,339.9,0c77.78,0,151.59,25.88,211.63,73.53Z"/>
<path fill="#0d8cff" d="M822.2,341.05l-241.13,241.13c-9.47,9.47-19.34,18.25-29.59,26.29-61.73,48.98-136.68,73.44-211.59,73.44-87.34,0-174.64-33.24-241.13-99.73C40.88,524.33,6.4,449.38,0,368.71h138.01c5.85,43.95,25.84,84.55,57.71,116.47,38.55,38.5,89.72,59.68,144.18,59.72,41.02,0,80.16-12.03,113.54-34.48,10.88-7.32,21.13-15.73,30.64-25.24l241.13-241.13,5.76,5.72,91.23,91.27Z"/>
<path fill="#6e39ff" d="M1187.07,368.71c-6.36,80.67-40.88,155.62-98.82,213.46-64.34,64.43-150.04,99.87-241.08,99.92-77.78,0-151.59-25.88-211.63-73.58l98.18-98.13c79.16,53.14,187.63,44.72,257.59-25.2,31.92-31.92,51.95-72.53,57.85-116.47h137.92Z"/>
<path fill="#6e39ff" d="M1187.07,313.38h-137.92c-5.9-43.99-25.93-84.55-57.85-116.47-38.5-38.5-89.67-59.72-144.14-59.72-41.02,0-80.21,12.03-113.5,34.48-10.88,7.32-21.13,15.73-30.68,25.24l-109.43,109.47-34.66,34.66-96.99,96.99-5.76-5.76-91.27-91.23,91.27-91.23,40.42-40.42,96.99-97.04,12.48-12.48c9.42-9.42,19.21-18.2,29.5-26.34C695.58,25.88,769.39,0,847.17,0c91.05,0,176.74,35.49,241.17,99.87,57.85,57.89,92.37,132.84,98.73,213.51Z"/>
</g>
<g fill="currentColor" transform="translate(-268.9 0)">
<path d="M453.48,414.69h32.23c13.96,0,24.57,10.18,24.57,23.73,0,10.39-6.51,18.69-16.06,21.63l18.16,27.09h-17.95l-16.59-25.83h-9.87v25.83h-14.49v-72.45ZM467.97,428.34v20.37h17.43c5.67,0,9.97-4.41,9.97-10.18s-4.31-10.18-9.97-10.18h-17.43Z"/>
<path d="M512.07,460.36c0-15.96,12.39-28.03,28.77-28.03s28.77,12.07,28.77,28.24c0,1.47-.1,3.15-.42,4.51h-42.52c1.79,6.93,7.35,11.44,14.7,11.44,5.56,0,10.18-2.52,12.6-5.98h14.8c-4.09,10.6-14.7,17.85-27.72,17.85-16.59,0-28.98-12.07-28.98-28.03ZM526.77,455.11h28.24c-1.68-6.51-7.14-10.92-14.17-10.92s-12.18,4.3-14.07,10.92Z"/>
<path d="M574.54,411.54h13.65v75.6h-13.65v-75.6Z"/>
<path d="M595.02,417.52c0-4.83,3.78-8.5,8.61-8.5s8.61,3.67,8.61,8.5-3.78,8.5-8.61,8.5-8.61-3.67-8.61-8.5ZM596.8,433.59h13.65v53.55h-13.65v-53.55Z"/>
<path d="M615.8,460.36c0-15.96,11.23-28.03,26.14-28.03,7.14,0,13.13,2.83,17.43,7.56v-6.3h13.65v53.55h-13.65v-6.3c-4.3,4.72-10.29,7.56-17.43,7.56-14.91,0-26.14-12.07-26.14-28.03ZM659.38,460.36c0-8.4-6.3-14.8-14.8-14.8s-14.7,6.4-14.7,14.8,6.3,14.8,14.7,14.8,14.8-6.4,14.8-14.8Z"/>
<path d="M681.22,433.59h13.65v5.98c4.2-4.72,10.08-7.24,17.01-7.24,12.6,0,20.89,8.19,20.89,20.79v34.02h-13.65v-29.61c0-7.25-4.62-11.97-11.65-11.97-7.56,0-12.6,4.83-12.6,12.18v29.4h-13.65v-53.55Z"/>
<path d="M743.59,470.23v-24.15h-8.5v-12.49h4.83c2.83,0,4.41-1.47,4.41-4.3v-9.97h12.91v14.28h12.39v12.49h-12.39v21.84c0,4.2,2.62,6.72,7.04,6.72h5.35v12.49h-7.35c-12.29,0-18.69-5.88-18.69-16.9Z"/>
</g>
</svg>`
