package codegen

import (
	"regexp"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/configproto"
	"github.com/reliant-labs/forge/internal/templates"
)

// BUILTIN_AUTH_PAGES is derived by kcl/render.k for a mobile-only env only
// while the author left it unset. config_gen.k projects every non-optional
// bool as an explicit "false", which render.k reads as set, so the scaffolded
// field must be `optional: true`: config_gen.k then leaves the variable out
// at its default and render.k can derive it.
func TestBuiltinAuthPagesIsOmittedFromTheEnvMapAtItsDefault(t *testing.T) {
	out, err := templates.ProjectTemplates().Render("config.proto.tmpl", configproto.For("proj").TemplateData("example.com/proj"))
	if err != nil {
		t.Fatalf("render config.proto.tmpl: %v", err)
	}
	src := string(out)
	idx := strings.Index(src, "bool builtin_auth_pages = ")
	if idx < 0 {
		t.Fatal("the rendered config.proto declares no builtin_auth_pages")
	}
	block := src[idx : idx+strings.Index(src[idx:], "}];")]
	if !strings.Contains(block, `env_var: "BUILTIN_AUTH_PAGES"`) {
		t.Fatalf("builtin_auth_pages is not bound to BUILTIN_AUTH_PAGES:\n%s", block)
	}
	if !regexp.MustCompile(`(?m)^\s*optional:\s*true\s*$`).MatchString(block) {
		t.Fatalf("builtin_auth_pages must be optional: true, or config_gen.k always sets BUILTIN_AUTH_PAGES and a mobile-only env never gets the built-in pages:\n%s", block)
	}

	got, err := GenerateConfigKCL([]ConfigField{{
		Name: "builtin_auth_pages", ProtoType: "bool", GoType: "bool",
		EnvVar: "BUILTIN_AUTH_PAGES", DefaultValue: "false", Optional: true,
	}}, "proj")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "if c.builtin_auth_pages != False:\n            \"BUILTIN_AUTH_PAGES\" = ") {
		t.Fatalf("an optional bool at its default must be left out of the env map:\n%s", got[strings.Index(got, "appConfigEnvMap = lambda"):])
	}
}
