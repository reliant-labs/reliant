package stackdocker

import (
	"errors"
	"regexp"
	"strings"
)

// rubyData is what the Ruby templates render.
type rubyData struct {
	Label           string
	RubyVersion     string
	Manifest        string
	CopyAll         bool
	Precompile      bool
	BuildPackages   []string
	RuntimePackages []string
	WritableDirs    []string
	Env             []string
	Port            int
	Start           string
}

var (
	gemfileRubyRE = regexp.MustCompile(`(?m)^\s*ruby\s+["'](?:~>\s*|>=\s*)?(\d+\.\d+)`)
	gemPathRE     = regexp.MustCompile(`(?m)^\s*(?:gem\s+["'][^"']+["'].*(?:path|git):|gemspec\b)`)
	gemNamedRE    = func(name string) *regexp.Regexp {
		return regexp.MustCompile(`(?m)^\s*gem\s+["']` + regexp.QuoteMeta(name) + `["']`)
	}
	rubyVersions = map[string]bool{"3.2": true, "3.3": true, "3.4": true}
)

func rubyBuilder(id string) func(*input) (any, error) {
	return func(in *input) (any, error) { return buildRuby(in, id) }
}

func buildRuby(in *input, id string) (any, error) {
	if !in.exists("Gemfile") {
		return nil, errors.New("no Gemfile in the build context")
	}
	gemfile := in.read("Gemfile")
	d := &rubyData{Label: in.unit.Stack.Framework, RubyVersion: rubyDefault, Port: in.resolvePort()}

	if v := strings.TrimSpace(in.read(".ruby-version")); v != "" {
		d.RubyVersion = pinRuby(in, strings.TrimPrefix(v, "ruby-"), ".ruby-version")
	} else if m := gemfileRubyRE.FindStringSubmatch(gemfile); m != nil {
		d.RubyVersion = pinRuby(in, m[1], "the Gemfile's `ruby` line")
	}

	files := []string{"Gemfile"}
	if in.exists("Gemfile.lock") {
		files = append(files, "Gemfile.lock")
	} else {
		in.assume("no Gemfile.lock: the image resolves gem versions at build time (commit a lockfile for reproducible builds)")
	}
	if gemPathRE.MatchString(gemfile) {
		d.CopyAll = true
	}
	d.Manifest = strings.Join(files, " ")

	for gem, pkgs := range map[string][2][]string{
		"pg":      {{"libpq-dev"}, {"libpq5"}},
		"mysql2":  {{"default-libmysqlclient-dev"}, {"default-mysql-client"}},
		"sqlite3": {{"libsqlite3-dev"}, {"libsqlite3-0"}},
	} {
		if gemNamedRE(gem).MatchString(gemfile) {
			d.BuildPackages = append(d.BuildPackages, pkgs[0]...)
			d.RuntimePackages = append(d.RuntimePackages, pkgs[1]...)
		}
	}

	start := in.unit.Runtime.Start
	if id == "rails" {
		d.Precompile = in.exists("config/initializers/assets.rb") || in.exists("app/assets") || in.exists("app/javascript")
		d.WritableDirs = []string{"log", "tmp", "storage", "db"}
		d.Env = []string{"RAILS_ENV=production", "RAILS_LOG_TO_STDOUT=1", "RAILS_SERVE_STATIC_FILES=1"}
		if in.unit.Runtime.StartSource != "procfile_web" {
			start = "bin/rails server -b 0.0.0.0 -p $PORT"
			in.assume("start command is `%s`, not detected from a Procfile", start)
		}
		in.assume("the image sets RAILS_ENV=production: the app needs SECRET_KEY_BASE (or credentials) and a database URL at run time, set as environment on the workload")
		if d.Precompile {
			in.assume("assets are precompiled with `rails assets:precompile` and a dummy SECRET_KEY_BASE; a JavaScript toolchain (node) is not installed, so an app that needs one to build assets must bring its own Dockerfile")
		}
	} else if in.unit.Runtime.StartSource != "procfile_web" {
		start = "bundle exec rackup -o 0.0.0.0 -p $PORT config.ru"
		in.assume("start command is `%s` (a config.ru was found), not detected from a Procfile", start)
		if !gemNamedRE("rackup").MatchString(gemfile) && !gemNamedRE("puma").MatchString(gemfile) && !gemNamedRE("webrick").MatchString(gemfile) && !gemNamedRE("thin").MatchString(gemfile) && !gemNamedRE("unicorn").MatchString(gemfile) {
			in.assume("the Gemfile names no Rack server (puma, thin, webrick, unicorn): rackup falls back to what the base image ships")
		}
	}
	if start == "" {
		return nil, errors.New("no start command: add a Procfile `web:` line")
	}
	d.Start = shellCmd(start)
	return d, nil
}

// pinRuby maps a requested Ruby to an image line forge maintains; anything
// else falls back to the default and says so.
func pinRuby(in *input, want, source string) string {
	major := want
	if parts := strings.Split(want, "."); len(parts) >= 2 {
		major = parts[0] + "." + parts[1]
	}
	if rubyVersions[major] {
		return major
	}
	in.assume("%s asks for Ruby %s, which forge has no image line for: the image is ruby:%s-slim", source, want, rubyDefault)
	return rubyDefault
}
