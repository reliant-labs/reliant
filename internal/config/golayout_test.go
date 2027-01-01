package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeLayoutTree writes files (project-relative slash path → content)
// under a fresh project directory.
func writeLayoutTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const layoutForgeYAML = "name: demo\nmodule_path: example.com/demo\n"

func TestResolveGoLayout(t *testing.T) {
	reexportConfig := "package config\n\nimport cfg \"example.com/demo/internal/config\"\n\ntype Config = cfg.Config\n"
	reexportMiddleware := "package middleware\n\nimport mw \"example.com/demo/internal/middleware\"\n\nvar UnauthenticatedProcedures = mw.UnauthenticatedProcedures\n"
	cases := []struct {
		name    string
		files   map[string]string
		want    GoLayout
		wantErr string
	}{
		{
			name:  "a new project resolves to internal/",
			files: map[string]string{"forge.yaml": layoutForgeYAML},
			want:  DefaultGoLayout(),
		},
		{
			name:  "no forge.yaml and no tree resolves to internal/",
			files: map[string]string{},
			want:  DefaultGoLayout(),
		},
		{
			name: "a project on internal/ stays there",
			files: map[string]string{
				"forge.yaml":                            layoutForgeYAML,
				"internal/config/config_gen.go":         "package config\n",
				"internal/middleware/middleware.go":     "package middleware\n",
				"internal/middleware/procedures_gen.go": "package middleware\n",
			},
			want: DefaultGoLayout(),
		},
		{
			name: "a legacy project's generated files keep it on pkg/",
			files: map[string]string{
				"forge.yaml":                       layoutForgeYAML,
				"pkg/config/config_gen.go":         "package config\n",
				"pkg/middleware/middleware.go":     "package middleware\n",
				"pkg/middleware/procedures_gen.go": "package middleware\n",
			},
			want: LegacyGoLayout(),
		},
		{
			name: "a legacy CLI project's hand-grown config stub keeps it on pkg/",
			files: map[string]string{
				"forge.yaml":           layoutForgeYAML,
				"pkg/config/config.go": "// Package config holds runtime configuration for the CLI.\npackage config\n\ntype Config struct{}\n",
			},
			want: GoLayout{ConfigDir: ConfigPackageLegacy, MiddlewareDir: MiddlewarePackageInternal},
		},
		{
			name: "a re-export under pkg/ is not the legacy layout",
			files: map[string]string{
				"forge.yaml":                            layoutForgeYAML,
				"pkg/config/config.go":                  reexportConfig,
				"pkg/middleware/middleware.go":          reexportMiddleware,
				"internal/config/config_gen.go":         "package config\n",
				"internal/middleware/procedures_gen.go": "package middleware\n",
			},
			want: DefaultGoLayout(),
		},
		{
			name: "a pin wins over the tree",
			files: map[string]string{
				"forge.yaml":               layoutForgeYAML + "layout:\n  config_package: internal/config\n  middleware_package: pkg/middleware\n",
				"pkg/config/config_gen.go": "package config\n",
			},
			want: GoLayout{ConfigDir: ConfigPackageInternal, MiddlewareDir: MiddlewarePackageLegacy},
		},
		{
			name: "a pin is normalized",
			files: map[string]string{
				"forge.yaml": layoutForgeYAML + "layout:\n  config_package: ./pkg/config/\n",
			},
			want: GoLayout{ConfigDir: ConfigPackageLegacy, MiddlewareDir: MiddlewarePackageInternal},
		},
		{
			name: "a half-finished config move is reported and resolves to pkg/",
			files: map[string]string{
				"forge.yaml":                    layoutForgeYAML,
				"pkg/config/config_gen.go":      "package config\n",
				"internal/config/config_gen.go": "package config\n",
			},
			want:    GoLayout{ConfigDir: ConfigPackageLegacy, MiddlewareDir: MiddlewarePackageInternal},
			wantErr: "forge fix internal-packages",
		},
		{
			name: "a half-finished middleware move is reported and resolves to pkg/",
			files: map[string]string{
				"forge.yaml":                            layoutForgeYAML,
				"pkg/middleware/middleware.go":          "package middleware\n",
				"internal/middleware/procedures_gen.go": "package middleware\n",
			},
			want:    GoLayout{ConfigDir: ConfigPackageInternal, MiddlewareDir: MiddlewarePackageLegacy},
			wantErr: "internal/middleware/procedures_gen.go",
		},
		{
			name: "a pin settles a half-finished move",
			files: map[string]string{
				"forge.yaml":                    layoutForgeYAML + "layout:\n  config_package: pkg/config\n",
				"pkg/config/config_gen.go":      "package config\n",
				"internal/config/config_gen.go": "package config\n",
			},
			want: GoLayout{ConfigDir: ConfigPackageLegacy, MiddlewareDir: MiddlewarePackageInternal},
		},
		{
			name: "a forge.yaml that fails to load still pins",
			files: map[string]string{
				"forge.yaml":               "name: demo\nmodule_path: example.com/demo\nnot_a_key: 1\nlayout:\n  config_package: internal/config\n",
				"pkg/config/config_gen.go": "package config\n",
			},
			want: GoLayout{ConfigDir: ConfigPackageInternal, MiddlewareDir: MiddlewarePackageInternal},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeLayoutTree(t, tc.files)
			got, err := ResolveGoLayout(dir)
			if got != tc.want {
				t.Errorf("layout = %+v, want %+v", got, tc.want)
			}
			if tc.wantErr == "" && err != nil {
				t.Errorf("unexpected error: %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Errorf("error = %v, want one containing %q", err, tc.wantErr)
			}
			if lenient := GoLayoutFor(dir); lenient != tc.want {
				t.Errorf("GoLayoutFor = %+v, want %+v", lenient, tc.want)
			}
		})
	}
}

func TestGoLayoutPaths(t *testing.T) {
	l := DefaultGoLayout()
	if got := l.ConfigImport("example.com/demo"); got != "example.com/demo/internal/config" {
		t.Errorf("ConfigImport = %q", got)
	}
	if got := l.MiddlewareImport("example.com/demo"); got != "example.com/demo/internal/middleware" {
		t.Errorf("MiddlewareImport = %q", got)
	}
	if got := filepath.ToSlash(l.ConfigFile("config_gen.go")); got != "internal/config/config_gen.go" {
		t.Errorf("ConfigFile = %q", got)
	}
	if got := filepath.ToSlash(LegacyGoLayout().MiddlewarePath("/p", "middleware.go")); got != "/p/pkg/middleware/middleware.go" {
		t.Errorf("MiddlewarePath = %q", got)
	}
	if !l.IsConfigImport("example.com/demo", "example.com/demo/internal/config") || l.IsConfigImport("example.com/demo", "example.com/demo/pkg/config") {
		t.Error("IsConfigImport must match the layout's import path only")
	}
}

func TestLoadProject_LayoutValidation(t *testing.T) {
	for _, tc := range []struct {
		yaml    string
		wantErr string
	}{
		{yaml: "layout:\n  config_package: internal/config\n  middleware_package: internal/middleware\n"},
		{yaml: "layout:\n  config_package: pkg/config\n  middleware_package: pkg/middleware\n"},
		{yaml: "layout:\n  config_package: internal/cfg\n", wantErr: "layout.config_package"},
		{yaml: "layout:\n  middleware_package: pkg/config\n", wantErr: "layout.middleware_package"},
		{yaml: "layout:\n  handlers_package: internal/h\n", wantErr: "handlers_package"},
	} {
		_, err := LoadProject([]byte(validBaseYAML+tc.yaml), "forge.yaml")
		if tc.wantErr == "" && err != nil {
			t.Errorf("%q: unexpected error: %v", tc.yaml, err)
		}
		if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
			t.Errorf("%q: error = %v, want one naming %q", tc.yaml, err, tc.wantErr)
		}
	}
}
