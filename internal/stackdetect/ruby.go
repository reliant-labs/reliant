package stackdetect

import "regexp"

var (
	gemRailsRE = regexp.MustCompile(`(?m)^\s*gem\s+["']rails["']`)
)

func detectRails(s *scan) (Unit, bool, string) {
	if !s.file("config/application.rb") && !(s.file("Gemfile") && gemRailsRE.MatchString(s.read("Gemfile"))) {
		return Unit{}, false, ""
	}
	marker := "Gemfile"
	if !s.file("Gemfile") {
		marker = "config/application.rb"
	}
	u := s.unit(marker, "a Rails app", Stack{ID: "rails", Language: "ruby", Framework: "Ruby on Rails"})
	u.Build = Build{Kind: BuildNone}
	u.External = externalRuby
	templateBuild(&u, s, "rails")
	setProcfile(&u, s, "bin/rails server -b 0.0.0.0 -p 3000", 3000)
	return u, true, ""
}

func detectRuby(s *scan) (Unit, bool, string) {
	if !s.file("Gemfile") && !s.file("config.ru") {
		return Unit{}, false, ""
	}
	marker := s.first("Gemfile", "config.ru")
	u := s.unit(marker, "a Ruby app", Stack{ID: "ruby", Language: "ruby", Framework: "Ruby"})
	u.Build = Build{Kind: BuildNone}
	u.Runtime = Runtime{Kind: RuntimeService, Note: "forge builds and hosts a service from a Dockerfile: add one"}
	u.External = externalRuby
	if s.file("config.ru") {
		u.What = "a Ruby app (a Rack app)"
		u.Stack.Framework = "Rack"
		templateBuild(&u, s, "ruby")
		setProcfile(&u, s, "bundle exec rackup -o 0.0.0.0 -p 9292", 9292)
	} else {
		setProcfile(&u, s, "", 0)
	}
	return u, true, ""
}
