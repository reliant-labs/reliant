package staticexport

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/reliant-labs/forge/internal/linter/finding"
)

// nextConfigNames are the files Next.js loads its config from, in the order
// it looks.
var nextConfigNames = []string{"next.config.ts", "next.config.mts", "next.config.mjs", "next.config.js", "next.config.cjs"}

// loadNextConfig reads the frontend's next.config, nil when it has none.
func loadNextConfig(dir string) *sourceFile {
	for _, name := range nextConfigNames {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err == nil {
			return newSourceFile(name, string(raw))
		}
	}
	return nil
}

var (
	// outputExportRE matches an `output:` key whose value can be "export" —
	// a literal, or one arm of a conditional (`isProd ? "export" : …`).
	outputExportRE = regexp.MustCompile("\\boutput\\s*:\\s*[^,}\\n]*[\"'`]export[\"'`]")
	outputKeyRE    = regexp.MustCompile(`\boutput\s*:`)
	imagesKeyRE    = regexp.MustCompile(`\bimages\s*:`)
	// unoptimizedRE / customLoaderRE: the two ways next/image survives an
	// export — the optimizer off, or a loader that is not Next's server.
	unoptimizedRE  = regexp.MustCompile(`\bunoptimized\s*:\s*true\b`)
	customLoaderRE = regexp.MustCompile(`\bloader(File)?\s*:\s*["'` + "`" + `]`)
	// configRouteRE finds a rewrites / redirects / headers entry, written as
	// a method (`async rewrites() {`) or a property whose value is a function
	// (`rewrites: async () =>`) — Next.js accepts nothing else there. That is
	// also what keeps the `headers: [...]` INSIDE a header rule from
	// matching.
	configRouteRE = regexp.MustCompile(`\b(rewrites|redirects|headers)\s*(\(|:\s*(?:async\b|function\b|\(|[A-Za-z_$][\w$]*\s*=>))`)
	// devOnlyConditionRE is a condition that holds only in development.
	devOnlyConditionRE = regexp.MustCompile(`NODE_ENV\s*(===?\s*["']development["']|!==?\s*["']production["'])`)
	// prodEarlyReturnRE is a function body that returns before doing
	// anything in production: `if (process.env.NODE_ENV === "production") return …`.
	prodEarlyReturnRE = regexp.MustCompile(`^\s*\{?\s*if\s*\(\s*process\.env\.NODE_ENV\s*(===?\s*["']production["']|!==?\s*["']development["'])\s*\)\s*\{?\s*return\b`)
)

// configLine is the line to anchor a next.config finding on: the given key
// if present, else the line declaring the config object, else 1.
func configLine(cfg *sourceFile, key *regexp.Regexp) int {
	if loc := key.FindStringIndex(cfg.code); loc != nil {
		return cfg.lineAt(loc[0])
	}
	if loc := configObjectRE.FindStringIndex(cfg.code); loc != nil {
		return cfg.lineAt(loc[0])
	}
	return 1
}

// configObjectRE is the declaration of the config object itself:
// `const nextConfig: NextConfig = {` or `export default {`.
var configObjectRE = regexp.MustCompile(`\b(?:const|let|var)\s+[\w$]+\s*(?::\s*NextConfig\s*)?=\s*\{|\bexport\s+default\s*\{|\bmodule\.exports\s*=\s*\{`)

// checkExported: the production build must BE an export before anything else
// about it matters. This is the lint twin of the render-time refusal
// (kcl/render.k _not_static_export); next.config is the one source of the
// build shape for both.
func (c *checker) checkExported() {
	cfg := c.nextConfig
	if cfg == nil {
		// No next.config at all is Next's default: a server build.
		c.add(RuleNotExported, finding.SeverityError, c.fe.RelDir, 0,
			fmt.Sprintf("%s, but it has no next.config, so its production build is a Next.js server, not a static export — there is nothing for a static runtime to publish", c.why()),
			"add a next.config.ts whose production build sets `output: \"export\"`"+c.exportTemplateHint())
		return
	}
	file := c.rel(cfg.rel)
	if outputExportRE.MatchString(cfg.code) {
		return
	}
	c.add(RuleNotExported, finding.SeverityError, file, configLine(cfg, outputKeyRE),
		fmt.Sprintf("%s, but its build is not a static export: %s does not set `output: \"export\"`, so there is nothing to publish — `forge env render` refuses this binding", c.why(), cfg.rel),
		fmt.Sprintf("either switch %s to the static export%s and fix the other static-export findings for this frontend; or bind it elsewhere — a Next.js server is a process, so it ships as a workload (fw.Workload with build = forge.DockerBuild {dockerfile = %q})",
			cfg.rel, c.exportTemplateHint(), path.Join(c.fe.RelDir, "Dockerfile")))
}

// exportTemplateHint points at the scaffold's own static next.config, which
// `forge project upgrade` renders. A frontend at the project root is a
// static site (`forge project new --kind site`, most often an adopted app):
// its forge.yaml declares no frontend output, so there is no scaffold
// next.config to upgrade to, and the fix is the one-line edit itself.
func (c *checker) exportTemplateHint() string {
	if c.fe.RelDir == "" || c.fe.RelDir == "." {
		return " (add `output: \"export\"` to the config object it exports, e.g. `const nextConfig: NextConfig = { output: \"export\" }`)"
	}
	p := c.rel("next.config.ts")
	return fmt.Sprintf(" (with forge.yaml at `output: static`, `forge project upgrade --check %s` shows the scaffold's static next.config, and `forge project upgrade --force %s` adopts it)", p, p)
}

// checkNextImage: next/image's default loader is a server endpoint. The
// export refuses it unless the optimizer is off or a custom loader is set.
func (c *checker) checkNextImage() {
	cfg := c.nextConfig
	if cfg != nil && (unoptimizedRE.MatchString(cfg.code) || customLoaderRE.MatchString(cfg.code)) {
		return
	}
	var sites []string
	for _, f := range c.files {
		for _, imp := range importsOf(f, "next/image", "next/legacy/image") {
			sites = append(sites, fmt.Sprintf("%s:%d", c.rel(f.rel), imp.line))
		}
	}
	if len(sites) == 0 {
		return
	}
	file, line := c.fe.RelDir, 0
	if cfg != nil {
		file, line = c.rel(cfg.rel), configLine(cfg, imagesKeyRE)
	}
	shown := sites
	more := ""
	if len(shown) > 3 {
		more = fmt.Sprintf(" and %d more", len(shown)-3)
		shown = shown[:3]
	}
	c.add(RuleNextImage, finding.SeverityError, file, line,
		fmt.Sprintf("next/image is imported (%s%s), and its default loader is a server-side optimizer: the export fails with \"Image Optimization using the default loader is not compatible with export\"", strings.Join(shown, ", "), more),
		"set `images: { unoptimized: true }` in the next.config object (forge's static scaffold does), or a custom `images.loader` that resizes at a CDN"+authoritativeNote)
}

// partialPrerenderRE matches the next.config switches that turn on partial
// prerendering: `cacheComponents: true` (Next.js 16, which create-next-app
// writes by default; `experimental.cacheComponents` in 15.x canaries) and
// `experimental.ppr` (Next.js 15, `true` or "incremental"). Only a literal
// on is matched — a computed value is not guessed (see the package doc).
var partialPrerenderRE = regexp.MustCompile(`\b(cacheComponents|ppr)\s*:\s*(true\b|["']incremental["'])`)

// checkPartialPrerender: an export cannot carry partial prerendering. With
// it on, `next build` prerenders and then refuses to write the export
// ("Invariant: PPR cannot be enabled in export mode", next's
// export/index.ts), and nothing earlier says why.
func (c *checker) checkPartialPrerender() {
	cfg := c.nextConfig
	if cfg == nil {
		return
	}
	for _, loc := range partialPrerenderRE.FindAllStringSubmatchIndex(cfg.code, -1) {
		key := cfg.code[loc[2]:loc[3]]
		if !isObjectKey(cfg.code, loc[0]) {
			continue
		}
		c.add(RulePartialPrerender, finding.SeverityError, c.rel(cfg.rel), cfg.lineAt(loc[0]),
			fmt.Sprintf("%s turns on partial prerendering (%#q), which a static export cannot carry: `next build` fails with \"Invariant: PPR cannot be enabled in export mode\"", cfg.rel, cfg.code[loc[0]:loc[1]]),
			fmt.Sprintf("remove %#q from %s (a static host serves no dynamic holes for it to fill); a frontend that needs it is a Next.js server and ships as a workload instead%s", key, cfg.rel, authoritativeNote))
	}
}

// checkConfigRoutes: rewrites, redirects and headers are applied by the
// Next.js server. A static host applies none of them, so each is a
// difference between `next dev` and production unless it is gated to dev.
func (c *checker) checkConfigRoutes() {
	cfg := c.nextConfig
	if cfg == nil {
		return
	}
	for _, loc := range configRouteRE.FindAllStringSubmatchIndex(cfg.code, -1) {
		key := cfg.code[loc[2]:loc[3]]
		if !isObjectKey(cfg.code, loc[0]) || devGated(cfg.code, loc[0], loc[1]) {
			continue
		}
		c.add(RuleConfigRoutes, finding.SeverityWarning, c.rel(cfg.rel), cfg.lineAt(loc[0]),
			fmt.Sprintf("next.config %#q is not gated to development: a static host applies no %s, so every path it maps works under `next dev` and 404s (or loses its headers) in production — the export only warns", key, key),
			fmt.Sprintf("serve it from the backend or your CDN instead, or make the dev-only intent explicit: `...(process.env.NODE_ENV === \"development\" ? { async %s() { … } } : {})`", key))
	}
}

// trailingSlashRE is the next.config switch that makes the export write
// `<route>/index.html` instead of `<route>.html`.
var trailingSlashRE = regexp.MustCompile(`\btrailingSlash\s*:\s*true\b`)

// checkTrailingSlash: a bucket resolves no `.html`. With Next's default
// (`trailingSlash: false`) the export writes `books/view.html` for
// `/books/view`; the hosted origin tries `<path>.html`, but a bucket serves
// objects by exact name (and a bucket website maps only directories to
// index.html), so every route but `/` 404s there. Only the frontend's
// OnBucket bindings are judged: forge.OnHosted resolves the `.html` itself.
func (c *checker) checkTrailingSlash() {
	cfg := c.nextConfig
	if cfg == nil || trailingSlashRE.MatchString(cfg.code) {
		return
	}
	var buckets []Binding
	for _, b := range c.fe.Bindings {
		if b.Runtime == "bucket" {
			buckets = append(buckets, b)
		}
	}
	if len(buckets) == 0 {
		return
	}
	example := ""
	for _, rf := range c.appRouteFiles() {
		if rf.kind == "page" && urlOf(rf.segments) != "/" {
			example = urlOf(rf.segments)
			break
		}
	}
	if example == "" {
		return // a single-page site: index.html is all there is
	}
	c.add(RuleTrailingSlash, finding.SeverityWarning, c.rel(cfg.rel), configLine(cfg, trailingSlashKeyRE),
		fmt.Sprintf("frontend %q is bound to %s, and %s leaves `trailingSlash` off: the export writes %s.html for %s, and a bucket resolves no `.html` (forge.OnHosted tries <path>.html; a bucket serves objects by exact name), so every route but / 404s there — the export builds fine",
			c.fe.Name, describeBindings(buckets), cfg.rel, strings.TrimPrefix(example, "/"), example),
		fmt.Sprintf("set `trailingSlash: true` in %s: the export then writes %s/index.html, which a bucket website serves for %s/, and Next adds the slash to every link (the entity-route helpers need no change). A CDN in front that maps /x to x.html works too", cfg.rel, strings.TrimPrefix(example, "/"), example))
}

// trailingSlashKeyRE anchors the finding on an existing `trailingSlash:` key.
var trailingSlashKeyRE = regexp.MustCompile(`\btrailingSlash\s*:`)

// isObjectKey reports whether the match at off begins an object member — the
// previous non-space character is `{`, `,` or the `async` keyword — rather
// than a call such as `headers()` from next/headers.
func isObjectKey(code string, off int) bool {
	before := strings.TrimRight(code[:off], " \t\r\n")
	if strings.HasSuffix(before, "async") {
		before = strings.TrimRight(strings.TrimSuffix(before, "async"), " \t\r\n")
	}
	return strings.HasSuffix(before, "{") || strings.HasSuffix(before, ",")
}

// devGated reports whether the member at [start,end) only exists, or only
// does anything, in development. Two shapes are recognised:
//
//   - its enclosing object literal is the true arm of a dev-only condition:
//     `...(process.env.NODE_ENV === "development" ? { rewrites() {…} } : {})`
//     or `...(isDev && { … })` where the condition names NODE_ENV;
//   - its body opens with a production early return:
//     `async rewrites() { if (process.env.NODE_ENV === "production") return []; …`.
func devGated(code string, start, end int) bool {
	if open := enclosingBrace(code, start); open > 0 {
		head := strings.TrimRight(code[:open], " \t\r\n")
		if strings.HasSuffix(head, "?") || strings.HasSuffix(head, "&&") {
			cond := head
			if i := strings.LastIndexAny(cond, ";{"); i >= 0 {
				cond = cond[i+1:]
			}
			if devOnlyConditionRE.MatchString(cond) {
				return true
			}
		}
	}
	// The member's body: from the first `{` after the key.
	rest := code[end:]
	if i := strings.Index(rest, "{"); i >= 0 && i < 200 {
		body := rest[i:]
		if len(body) > 300 {
			body = body[:300]
		}
		if prodEarlyReturnRE.MatchString(body) {
			return true
		}
	}
	return false
}

// enclosingBrace is the offset of the `{` that opens the object containing
// off, or -1. Strings are not tracked: config keys sit outside them.
func enclosingBrace(code string, off int) int {
	depth := 0
	for i := off - 1; i >= 0; i-- {
		switch code[i] {
		case '}':
			depth++
		case '{':
			if depth == 0 {
				return i
			}
			depth--
		}
	}
	return -1
}

// NextConfigExport reads dir's next.config: file is its name ("" when the
// frontend has none, which is Next's default server build), exports whether it
// sets `output: "export"` (a conditional arm counts, as in the lint). It is
// the one reading of that setting, for callers outside the lint that need to
// tell a static export from a server build.
func NextConfigExport(dir string) (file string, exports bool) {
	cfg := loadNextConfig(dir)
	if cfg == nil {
		return "", false
	}
	return cfg.rel, outputExportRE.MatchString(cfg.code)
}
