package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

// `skill list --json` is the contract a pinned-forge harness builds its
// catalog from (reliant runs it against the project's pinned forge), so a
// renamed skill's former name stays in it, marked with where it went.
func TestSkillListJSONCarriesRenamedSkillsFormerName(t *testing.T) {
	var listed []jsonSkill
	if err := json.Unmarshal([]byte(runSkillList(t, "--json")), &listed); err != nil {
		t.Fatal(err)
	}
	byPath := map[string]jsonSkill{}
	for _, s := range listed {
		byPath[s.Path] = s
	}
	if got := byPath["migration"].AliasOf; got != "migration/port-go" {
		t.Errorf("skill list --json: migration alias_of = %q, want migration/port-go", got)
	}
	if s, ok := byPath["migration/port-go"]; !ok || s.AliasOf != "" {
		t.Errorf("skill list --json: migration/port-go = %+v (present %v), want a real skill", s, ok)
	}
}

// Search scores a skill once, under its current path: a former name would
// only repeat the same body as a second hit.
func TestSkillSearchSkipsFormerNames(t *testing.T) {
	results, err := searchSkills("port go codebase")
	if err != nil {
		t.Fatal(err)
	}
	sawTarget := false
	for _, r := range results {
		if r.Skill.AliasOf != "" {
			t.Errorf("search returned former name %q (alias of %q)", r.Skill.Path, r.Skill.AliasOf)
		}
		if r.Skill.Path == "migration/port-go" {
			sawTarget = true
		}
	}
	if !sawTarget {
		var paths []string
		for _, r := range results {
			paths = append(paths, r.Skill.Path)
		}
		t.Errorf("search for the port did not find migration/port-go: %s", strings.Join(paths, ", "))
	}
}
