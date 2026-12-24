// Copyright (c) 2025 Reliant Labs

package reliantcloud

import (
	"strings"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
)

// familyReadScopes is, per event family, the access-token scopes any one of
// which reads its events, as control-plane decides it for a machine
// credential (internal/handlers/platform_events/authz.go, familyRules: the
// family's own scope, or events:read on a feed family) and, for
// vulnerability.found, VulnerabilityService (vuln:read). A family missing
// here is read by no scope this build knows of.
var familyReadScopes = map[string][]string{
	"release":       {"deploy:read", "events:read"},
	"promotion":     {"deploy:read", "events:read"},
	"gate":          {"deploy:read", "events:read"},
	"deploy":        {"deploy:read", "events:read"},
	"preview":       {"deploy:read", "events:read"},
	"freeze":        {"deploy:read", "events:read"},
	"alert":         {"obs:read", "events:read"},
	"issue":         {"obs:read", "events:read"},
	"test_run":      {"tests:read", "events:read"},
	"test":          {"tests:read", "events:read"},
	"vulnerability": {"vuln:read"},
	"sbom":          {"vuln:read"},
	"site_audit":    {"deploy:read"},
	"admin_action":  {"admin:read", "admin:invoke"},
}

// ScopesReadEvents reports whether a token holding scopes (as forge reads
// them: a scope that implies another permits it) reads every event
// of events (types such as "alert.firing", or family patterns such as
// "issue.*"). The control plane leaves a family the token cannot read out of
// a read without an error, so a trigger through such a token would hear
// nothing: this is how a caller checks first. A pattern naming no family
// ("*", or one this build does not know) is not known to be read.
func ScopesReadEvents(scopes, events []string) bool {
	if len(events) == 0 {
		return false
	}
	held := fat.KnownScopes(scopes)
	for _, ev := range events {
		family, _, ok := strings.Cut(strings.TrimSpace(ev), ".")
		if !ok || family == "" || family == "*" {
			return false
		}
		readable := false
		for _, s := range familyReadScopes[family] {
			if held.Permits(fat.Scope(s)) {
				readable = true
				break
			}
		}
		if !readable {
			return false
		}
	}
	return true
}
