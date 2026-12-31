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
	// gemfileRubyRE reads the Gemfile's `ruby` line: its operator, major,
	// minor and patch, and what follows the version (a second requirement).
	gemfileRubyRE = regexp.MustCompile(`(?m)^\s*ruby\s+["']\s*(~>|>=)?\s*(\d+)\.(\d+)(?:\.(\d+))?\s*["']\s*(,\s*["'])?`)
	// gemfileRubyFileRE is `ruby file: ".ruby-version"`: that file, enforced.
	gemfileRubyFileRE = regexp.MustCompile(`(?m)^\s*ruby\s+file:\s*["']\.ruby-version["']`)
	rubyPatchRE       = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	gemPathRE         = regexp.MustCompile(`(?m)^\s*(?:gem\s+["'][^"']+["'].*(?:path|git):|gemspec\b)`)
	gemNamedRE        = func(name string) *regexp.Regexp {
		return regexp.MustCompile(`(?m)^\s*gem\s+["']` + regexp.QuoteMeta(name) + `["']`)
	}
	// rubyVersions are the lines forge builds, and whether each still gets
	// security fixes (ruby-lang.org/en/downloads/branches). An unsupported one
	// is built only for an app that names it.
	rubyVersions = map[string]bool{"3.2": false, "3.3": true, "3.4": true, "4.0": true}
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

	d.RubyVersion = rubyVersionFor(in, gemfile)

	files := []string{"Gemfile"}
	if in.exists("Gemfile.lock") {
		files = append(files, "Gemfile.lock")
	} else {
		in.assume("no Gemfile.lock: the image resolves gem versions at build time (commit a lockfile for reproducible builds)")
	}
	if gemfileRubyFileRE.MatchString(gemfile) {
		files = append(files, ".ruby-version")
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

// rubyVersionFor is the ruby image tag for the app. Bundler refuses to run on a
// Ruby the Gemfile does not allow, so an exact patch there is that patch's
// image; otherwise .ruby-version names the line, then the Gemfile's range does.
func rubyVersionFor(in *input, gemfile string) string {
	file := strings.TrimPrefix(strings.TrimSpace(in.read(".ruby-version")), "ruby-")
	m := gemfileRubyRE.FindStringSubmatch(gemfile)
	switch {
	case len(m) > 4 && m[1] == "" && m[4] != "":
		return exactRuby(in, m[2]+"."+m[3]+"."+m[4], "the Gemfile's `ruby` line")
	case gemfileRubyFileRE.MatchString(gemfile) && rubyPatchRE.MatchString(file):
		return exactRuby(in, file, "the Gemfile, through .ruby-version,")
	case file != "":
		return pinRuby(in, file, ".ruby-version")
	case m == nil:
		return rubyDefault
	}
	line := m[2] + "." + m[3]
	// `>= 3.2` and `~> 3.2` allow every later 3.x. A second requirement may
	// not, so the line the first one names is kept there.
	open := m[1] == ">=" || (m[1] == "~>" && m[4] == "")
	if open && m[5] == "" && m[2] == rubyDefault[:1] && line < rubyDefault {
		return rubyDefault
	}
	return pinRuby(in, line, "the Gemfile's `ruby` line")
}

// exactRuby is the image of one patch release, which the Gemfile demands.
func exactRuby(in *input, version, source string) string {
	line := version[:strings.LastIndexByte(version, '.')]
	in.assume("%s asks for exactly Ruby %s, and Bundler runs on no other: the image is ruby:%s-slim, which gets no later fixes. `~> %s.0` would take them", source, version, version, line)
	return version
}

// pinRuby maps a requested Ruby to an image line forge maintains; anything
// else falls back to the default and says so.
func pinRuby(in *input, want, source string) string {
	major := want
	if parts := strings.Split(want, "."); len(parts) >= 2 {
		major = parts[0] + "." + parts[1]
	}
	if supported, ok := rubyVersions[major]; ok {
		if !supported {
			in.assume("%s asks for Ruby %s, which gets no more security fixes: the image is ruby:%s-slim as asked; move the app to %s or later", source, major, major, rubyDefault)
		}
		return major
	}
	in.assume("%s asks for Ruby %s, which forge has no image line for: the image is ruby:%s-slim", source, want, rubyDefault)
	return rubyDefault
}
