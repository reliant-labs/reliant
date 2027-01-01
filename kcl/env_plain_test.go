package kcl

import (
	"regexp"
	"strings"
	"testing"
)

// TestPlainEnvEntriesFollowTheEnvVarSchema fails when tiers.EnvVar's rules and
// render.k's _env_is_plain part ways.
//
// _env_is_plain says which env entries are written without an EnvVar instance,
// so it has to know every rule that schema has for a name and a value. The
// schema is generated from the Go types: a rule added there would otherwise go
// unchecked for nearly every env entry of every environment.
func TestPlainEnvEntriesFollowTheEnvVarSchema(t *testing.T) {
	read := func(name string) string {
		b, err := Module.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	between := func(s, from, to string) string {
		_, rest, ok := strings.Cut(s, from)
		body, _, ok2 := strings.Cut(rest, to)
		if !ok || !ok2 {
			t.Fatalf("no %q … %q in the module: move this test with it", from, to)
		}
		return body
	}
	schema := between(read("tiers/tiers_gen.k"), "\nschema EnvVar:", "\nenv_var_json = ")
	plain := between(read("render.k"), "\n_env_is_plain = ", "\n}\n")

	// `<field> == Undefined or <rule>, "<message>"`, one per line.
	rules := regexp.MustCompile(`(?m)^        (name|value) == Undefined or (.*), "EnvVar\.`).FindAllStringSubmatch(schema, -1)
	if checks := strings.Count(between(schema+"\x00", "check:\n", "\x00"), "\n        ") + 1; len(rules) != checks {
		t.Fatalf("read %d of tiers.EnvVar's %d checks: one is not about a name or a value alone, so decide what it means for _env_is_plain", len(rules), checks)
	}
	for _, r := range rules {
		rule := r[2]
		if rule == "len(name) >= 1" {
			continue // the name pattern already needs a first character
		}
		if r[1] == "value" {
			rule = strings.ReplaceAll(rule, "(value)", "(v)")
		}
		if !strings.Contains(plain, rule) {
			t.Errorf("tiers.EnvVar requires `%s`, which _env_is_plain in render.k does not check", rule)
		}
	}
}
