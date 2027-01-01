package siteaudit

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// redirectStub is a redirect as a static host's build writes one.
func redirectStub(refresh, canonical string) string {
	return `<!doctype html><html lang="en"><head><meta name="robots" content="noindex">` +
		`<meta http-equiv="refresh" content="` + refresh + `"><link rel="canonical" href="` + canonical + `">` +
		`<title>Moved</title></head><body><p>This page is at <a href="` + canonical + `">here</a>.</p></body></html>`
}

func TestRedirectTarget(t *testing.T) {
	for _, tc := range []struct{ page, refresh, want string }{
		{"https://good.example/aup", "0; url=https://good.example/acceptable-use", "https://good.example/acceptable-use"},
		{"https://good.example/pricing/", "0; url=https://good.example/pricing", "https://good.example/pricing"},
		{"https://good.example/pricing/", "0; url=/pricing", "https://good.example/pricing"},
		{"https://good.example/docs", "0;URL='https://docs.good.example/'", "https://docs.good.example/"},
		{"https://good.example/a", "0, /b", "https://good.example/b"},
		{"https://good.example/a", "0 url=/b", "https://good.example/b"},
		{"https://good.example/a", "0.0; url=/b", "https://good.example/b"},
		// Not a redirect: it waits, reloads itself, or names no page.
		{"https://good.example/a", "5; url=/b", ""},
		{"https://good.example/a", "05; url=/b", ""},
		{"https://good.example/a", "0", ""},
		{"https://good.example/a", "0;", ""},
		{"https://good.example/a", "0; url=", ""},
		{"https://good.example/a", "0; url=''", ""},
		{"https://good.example/a", "0; url=/a", ""},
		{"https://good.example/a", "0; url=#top", ""},
		{"https://good.example/a", "0; url=javascript:void(0)", ""},
		{"https://good.example/a", "", ""},
	} {
		page, err := url.Parse(tc.page)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if u := parseDocument(redirectStub(tc.refresh, "https://good.example/b")).redirectTarget(page); u != nil {
			got = u.String()
		}
		if got != tc.want {
			t.Errorf("%s refreshing %q goes to %q, want %q", tc.page, tc.refresh, got, tc.want)
		}
	}
	page := &url.URL{Scheme: "https", Host: "good.example", Path: "/a"}
	if u := parseDocument(`<html><head></head><body><p>x</p><meta http-equiv="refresh" content="0; url=/b"></body></html>`).redirectTarget(page); u != nil {
		t.Errorf("a refresh outside the head read as a redirect to %s", u)
	}
}

// TestRedirectStubsAreNotJudgedAsPages: a static host publishes a redirect as
// a noindex document that refreshes to its target, whose canonical names it.
// Removing that noindex, or pointing the canonical back at this host, would
// be wrong. A page that only looks like one keeps its findings.
func TestRedirectStubsAreNotJudgedAsPages(t *testing.T) {
	for _, tc := range []struct {
		name, url, html string
		want            []string // of the two rules, those that must fire
	}{
		{"moved page", "https://good.example/aup", redirectStub("0; url=https://good.example/acceptable-use", "https://good.example/acceptable-use"), nil},
		{"trailing slash", "https://good.example/pricing/", redirectStub("0; url=https://good.example/pricing", "https://good.example/pricing"), nil},
		{"another host", "https://good.example/docs/", redirectStub("0; url=https://docs.good.example/", "https://docs.good.example/"), nil},
		{"noindex page", "https://good.example/a", strings.Replace(goodPage, "<title>", `<meta name="robots" content="noindex"><title>`, 1), []string{"indexing_mismatch"}},
		{"foreign canonical", "https://good.example/a", strings.Replace(goodPage, `href="https://good.example/"`, `href="https://other.example/"`, 1), []string{"canonical_foreign_host"}},
		{"delayed refresh", "https://good.example/docs", redirectStub("5; url=https://docs.good.example/", "https://docs.good.example/"), []string{"indexing_mismatch", "canonical_foreign_host"}},
		{"refreshes itself", "https://good.example/a", redirectStub("0; url=https://good.example/a", "https://good.example/a"), []string{"indexing_mismatch"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := Input{Site: "https://good.example", Pages: []Page{{URL: tc.url, Status: 200, RawHTML: tc.html}}}
			for lane, rep := range map[string]Report{"raw": EvaluateRaw(in), "full": Evaluate(in)} {
				got := codes(rep)
				if len(tc.want) == 0 && len(rep.Findings) != 0 {
					t.Errorf("%s: a redirect has findings: %+v", lane, rep.Findings)
				}
				for _, code := range tc.want {
					if got[code] != 1 {
						t.Errorf("%s: want one %s, got %v", lane, code, got)
					}
				}
			}
		})
	}
}

// TestRedirectInAnAudit: a redirect keeps its facts (not indexable) and has
// no score, so it cannot move the site's; the DOM a browser rendered after
// following it is the target's; and a redirect to a page that is gone, or a
// sitemap that lists one, is still reported.
func TestRedirectInAnAudit(t *testing.T) {
	home := Page{URL: "https://good.example/", Status: 200, RawHTML: goodPage}
	stub := Page{URL: "https://good.example/old", Status: 200, RawHTML: redirectStub("0; url=/gone", "https://good.example/gone"),
		RenderedHTML: "<html><head></head><body></body></html>",
		Axe:          &AxeResult{Violations: []AxeRule{{ID: "label", Impact: "critical"}}}}
	rep := Evaluate(Input{Site: "https://good.example", Pages: []Page{home, stub},
		Robots:      &Fetched{Status: http.StatusOK, Body: "User-agent: *\nAllow: /\nSitemap: https://good.example/sitemap.xml\n"},
		Sitemaps:    []Fetched{{URL: "https://good.example/sitemap.xml", Status: 200, Body: `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>https://good.example/old</loc></url></urlset>`}},
		LinkResults: []LinkResult{{URL: "https://good.example/gone", Status: 404}},
	})
	got := codes(rep)
	if len(got) != 2 || got["link_broken"] != 1 || got["sitemap_url_noindex"] != 1 {
		t.Errorf("findings = %+v, want the broken target and the sitemap entry", rep.Findings)
	}
	r := rep.Routes[1]
	if r.Route != "/old" || r.Head.Indexable || r.Rendered || r.Score.SEO != nil || r.Score.A11y != nil {
		t.Errorf("redirect route = %+v, want not indexable, not rendered, unscored", r)
	}
	if s := rep.Site.Score.SEO; s == nil || *s != 100 {
		t.Errorf("site SEO = %v, want the page's 100", s)
	}
}

// TestRedirectOnAPreviewHost: a redirect is no page of a preview that search
// engines could list, with or without a noindex; a page beside it is.
func TestRedirectOnAPreviewHost(t *testing.T) {
	stub := Page{URL: "https://pr-1.good.example/old", Status: 200, RawHTML: `<html lang="en"><head><meta http-equiv="refresh" content="0; url=/new"><title>Moved</title></head></html>`}
	in := Input{Site: "https://pr-1.good.example", Pages: []Page{stub}, Expect: Expect{Indexing: IndexingNoindex}}
	for lane, eval := range map[string]func(Input) Report{"raw": EvaluateRaw, "full": Evaluate} {
		rep := eval(in)
		if len(rep.Findings) != 0 {
			t.Errorf("%s: a preview's redirect has findings: %+v", lane, rep.Findings)
		}
		if !rep.Routes[0].Head.Indexable {
			t.Errorf("%s: nothing keeps the document out of search, so its fact stays indexable", lane)
		}
	}
	in.Pages = append(in.Pages, Page{URL: "https://pr-1.good.example/", Status: 200, RawHTML: goodPage})
	var preview []Finding
	for _, f := range Evaluate(in).Findings {
		if f.Code == "preview_indexable" {
			preview = append(preview, f)
		}
	}
	if len(preview) != 1 || preview[0].Evidence["indexable_routes"] != "1" || preview[0].Evidence["examples"] != "/" {
		t.Errorf("preview_indexable = %+v, want one naming the page alone", preview)
	}
}

func TestDiscoverLinksFollowsARedirect(t *testing.T) {
	stub := func(refresh, body string) string {
		return `<html><head><base href="/docs/"><meta http-equiv="refresh" content="` + refresh + `"></head><body>` + body + `</body></html>`
	}
	for _, tc := range []struct{ html, want string }{
		{stub("0; url=new", ""), "https://a.example/docs/new"},
		{stub("0; url=new", `<a href="new">new</a><a href="/x">x</a>`), "https://a.example/docs/new https://a.example/x"},
		{stub("5; url=new", ""), ""},
	} {
		if got := strings.Join(DiscoverLinks("https://a.example/old", tc.html), " "); got != tc.want {
			t.Errorf("DiscoverLinks = %q, want %q", got, tc.want)
		}
	}
}
