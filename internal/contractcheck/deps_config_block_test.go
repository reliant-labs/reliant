package contractcheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// The two Deps rules used to contradict each other, with no way out.
//
// forge-config-deps rejects naked scalars on a Deps struct (`BaseURL string`)
// because a scalar has no type for the composition to resolve against, so it
// is silently wired to a zero value; the remedy it prints is to group the
// scalars into a config message and take `Cfg config.FooConfig`. Doing that
// produced a Deps field whose type is a protobuf message — which carries
// generated getters, so it missed the method-less-data exemption and
// forge-deps-are-interfaces rejected it instead. This rule supports no
// suppression, so an author who followed the first rule's instructions had no
// way to make the tree lint.
func TestDepsAreInterfaces_AllowsGeneratedConfigBlock(t *testing.T) {
	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "internal", "idp")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}

	src := `package idp

import (
	"log/slog"
	"net/http"

	configv1 "github.com/acme/proj/gen/config/v1"
)

type Deps struct {
	Logger     *slog.Logger
	HTTPClient *http.Client
	Cfg        *configv1.IdpConfig
}
`
	if err := os.WriteFile(filepath.Join(pkgDir, "adapter.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := lintDepsAreInterfaces(dir)
	if err != nil {
		t.Fatalf("lint: %v", err)
	}
	findings := res.Findings
	for _, f := range findings {
		if strings.Contains(f.Message, `"Cfg"`) {
			t.Errorf("config block flagged, leaving the author stuck between two rules: %s", f.Message)
		}
	}
}

// The exemption is keyed on the generated-config IMPORT PATH, not on the type
// name, so a repository does not slip through by being called *FooConfig.
func TestDepsAreInterfaces_StillFlagsConcreteNonConfig(t *testing.T) {
	testkit.Slow(t, "execs go")
	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "internal", "orders")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}

	src := `package orders

import (
	"log/slog"

	"github.com/acme/proj/internal/db"
)

type Deps struct {
	Logger *slog.Logger
	Repo   *db.PostgresConfig
}
`
	if err := os.WriteFile(filepath.Join(pkgDir, "service.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := lintDepsAreInterfaces(dir)
	if err != nil {
		t.Fatalf("lint: %v", err)
	}
	findings := res.Findings
	var flagged bool
	for _, f := range findings {
		if strings.Contains(f.Message, `"Repo"`) {
			flagged = true
		}
	}
	if !flagged {
		t.Error("a concrete type from a non-config package should still be flagged")
	}
}

// The project's config package is exempt as the generated config it is, at
// whichever directory the layout puts it: pkg/config on the legacy layout, and
// internal/config once forge's generated files are in it. A hand-written
// internal/config is an ordinary package and stays subject to the rule.
func TestDepsAreInterfaces_ConfigPackageFollowsTheLayout(t *testing.T) {
	cases := []struct {
		name      string
		cfgDir    string
		cfgFile   string
		wantFlags bool
	}{
		{"legacy pkg/config", "pkg/config", "config_gen.go", false},
		{"generated internal/config", "internal/config", "config_gen.go", false},
		{"hand-written internal/config", "internal/config", "config.go", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			write := func(rel, body string) {
				p := filepath.Join(dir, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			write("go.mod", "module github.com/acme/proj\n\ngo 1.24\n")
			write(tc.cfgDir+"/"+tc.cfgFile, "package config\n\ntype Config struct{ Port int }\n\nfunc (c *Config) Run() { go func() {}() }\n")
			write("internal/orders/service.go", "package orders\n\nimport \"github.com/acme/proj/"+tc.cfgDir+"\"\n\ntype Deps struct {\n\tCfg *config.Config\n}\n")

			res, err := lintDepsAreInterfaces(dir)
			if err != nil {
				t.Fatalf("lint: %v", err)
			}
			var flagged bool
			for _, f := range res.Findings {
				flagged = flagged || strings.Contains(f.Message, `"Cfg"`)
			}
			if flagged != tc.wantFlags {
				t.Errorf("Cfg flagged = %v, want %v: %+v", flagged, tc.wantFlags, res.Findings)
			}
		})
	}
}
