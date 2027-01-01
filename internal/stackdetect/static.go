package stackdetect

import "regexp"

var hugoConfigs = []string{"hugo.toml", "hugo.yaml", "hugo.yml", "hugo.json"}

// Hugo's own site config names; config.* is Hugo's only with a content/
// directory beside it (the name is generic).
var hugoLegacyConfigs = []string{"config.toml", "config.yaml", "config.yml", "config.json"}

func detectHugo(s *scan) (Unit, bool, string) {
	marker := s.first(hugoConfigs...)
	if marker == "" && s.dirExists("content") {
		marker = s.first(hugoLegacyConfigs...)
	}
	if marker == "" {
		// A Hugo config can also be a hugo/ or config/ directory.
		if s.dirExists("config/_default") && s.dirExists("content") {
			marker = "config/_default"
		} else {
			return Unit{}, false, ""
		}
	}
	u := s.unit(marker, "a Hugo site", Stack{ID: "hugo", Language: "go", Framework: "Hugo"})
	output := "public"
	if m := regexp.MustCompile(`(?m)^\s*publishDir\s*[:=]\s*["']?([^"'\s]+)["']?`).FindStringSubmatch(s.read(marker)); m != nil {
		output = m[1]
	}
	staticSite(&u, "hugo", "hugo --minify", output)
	u.Notes = append(u.Notes, "the build runs the `hugo` binary: it must be installed where forge builds (your machine, or CI)")
	u.External = externalStaticHTML
	return u, true, ""
}

// htmlSkipDirs are top-level directories whose index.html is not a site of
// its own: output (a coverage report, a built site) or a template a
// framework renders (Hugo's layouts/, Jekyll's _includes/).
var htmlSkipDirs = map[string]bool{
	"coverage": true, "htmlcov": true, "public": true, "static": true, "assets": true, "site": true, "_site": true,
	"layouts": true, "_layouts": true, "_includes": true, "templates": true, "template": true, "views": true, "partials": true, "themes": true,
}

func detectHTML(s *scan) (Unit, bool, string) {
	if !s.file("index.html") || (s.dir != "." && htmlSkipDirs[s.dir]) {
		return Unit{}, false, ""
	}
	u := s.unit("index.html", "a plain HTML site (index.html, no build)", Stack{ID: "html", Language: "html", Framework: "Plain HTML"})
	staticSite(&u, "html", "", ".")
	u.External = externalStaticHTML
	return u, true, ""
}
