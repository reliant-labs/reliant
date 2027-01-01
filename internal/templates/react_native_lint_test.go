package templates

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// TestNativeScaffoldLintsClean lints the files a new Expo app is scaffolded
// from, with the app's own eslint config and no warning allowed.
// It installs the linter alone and neither generates nor builds an app, so it
// takes seconds where TestE2EMobileConsumerConformance, which lints whole
// generated apps, takes minutes and first runs on main
// (reliant-labs/control-plane#6326).
//
// What it does not see: files `forge generate` adds. The template imports
// some of them, so import/no-unresolved is off. Nor the newest linter versions
// the app's ranges allow: the test takes the lowest, the conformance test the
// newest.
func TestNativeScaffoldLintsClean(t *testing.T) {
	testkit.Slow(t, "installs eslint-config-expo and lints the Expo scaffold")
	for _, tool := range []string{"node", "pnpm"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not on PATH", tool)
		}
	}

	files, err := ListFrontendTree("react-native")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(rel string, content []byte) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	data := FrontendTemplateData{FrontendName: "mobile", ProjectName: "fixture", Platform: "react-native"}
	var manifest struct {
		PackageManager  string            `json:"packageManager"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	for _, f := range files {
		content, err := FrontendTemplates().Render(f.Path, data)
		if err != nil {
			t.Fatal(err)
		}
		switch rel := strings.TrimSuffix(f.Rel, ".tmpl"); rel {
		case "package.json":
			if err := json.Unmarshal(content, &manifest); err != nil {
				t.Fatal(err)
			}
		case "pnpm-workspace.yaml":
			// The lowest version each range allows, and dependencies as of
			// that day: a new eslint release must not fail an unrelated PR.
			write(rel, append(content, "\nresolutionMode: time-based\nregistrySupportsTimeField: true\n"...))
		case "tsconfig.json": // extends the expo package's, which is not installed
		default:
			write(rel, content)
		}
	}
	write("tsconfig.json", []byte(`{"compilerOptions": {"paths": {"@/*": ["./src/*"]}}}`))
	linter := map[string]string{}
	for _, name := range []string{"eslint", "eslint-config-expo", "typescript"} {
		if linter[name] = manifest.DevDependencies[name]; linter[name] == "" {
			t.Fatalf("the Expo scaffold's package.json declares no %s", name)
		}
	}
	pkg, err := json.Marshal(map[string]any{"name": "lint", "private": true, "packageManager": manifest.PackageManager, "devDependencies": linter})
	if err != nil {
		t.Fatal(err)
	}
	write("package.json", pkg)

	run := func(args ...string) (string, error) {
		cmd := exec.Command("pnpm", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "CI=1")
		out, err := cmd.CombinedOutput()
		return strings.ReplaceAll(string(out), dir+string(filepath.Separator), ""), err
	}
	if out, err := run("install", "--no-frozen-lockfile", "--ignore-scripts", "--prefer-offline"); err != nil {
		t.Fatalf("installing eslint from the npm registry failed, so nothing was linted; this may be the registry and not the change under test: %v\n%s", err, out)
	}
	lint := []string{"exec", "eslint", ".", "--max-warnings", "0", "--rule", `{"import/no-unresolved": "off"}`}
	if out, err := run(lint...); err != nil {
		t.Errorf("a new Expo app fails its own lint: %v\n%s", err, out)
	}

	// The lint can fail: control-plane#6326's two findings, planted.
	write("planted.cjs", []byte("module.exports = Buffer.from(\"\");\n"))
	write("tests/planted.test.ts", []byte("export const first = 1;\nimport \"../src/lib/devlog\";\n"))
	out, err := run(lint...)
	if err == nil || !strings.Contains(out, "no-undef") || !strings.Contains(out, "import/first") {
		t.Errorf("eslint missed the planted findings (%v):\n%s", err, out)
	}
}
