package obssnippet

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEveryLanguageRendersTheContract(t *testing.T) {
	for _, name := range Languages() {
		l, ok := Get(name)
		if !ok {
			t.Fatalf("%s listed but not found", name)
		}
		src, err := l.Render("checkout-api")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		s := string(src)
		if strings.Contains(s, servicePlaceholder) || !strings.Contains(s, "checkout-api") {
			t.Errorf("%s: service not rendered", name)
		}
		for _, want := range []string{"service.version", "deployment.environment.name", "GIT_SHA"} {
			if !strings.Contains(s, want) {
				t.Errorf("%s lacks %q", name, want)
			}
		}
	}
}

func TestGoSnippetParses(t *testing.T) {
	l, _ := Get("go")
	src, err := l.Render("x")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "observability.go", src, parser.AllErrors); err != nil {
		t.Fatal(err)
	}
}

func TestRenderRefusesAServiceNameThatCouldBreakOutOfAStringLiteral(t *testing.T) {
	l, _ := Get("python")
	for _, bad := range []string{`a"b`, "a b", "", "$(x)", "a\nb"} {
		if _, err := l.Render(bad); err == nil {
			t.Errorf("Render(%q) accepted", bad)
		}
	}
}

func TestDetect(t *testing.T) {
	for name, c := range map[string]struct {
		files []string
		want  string
		err   bool
	}{
		"none":     {nil, "", false},
		"go":       {[]string{"go.mod"}, "go", false},
		"csproj":   {[]string{"App.csproj"}, "dotnet", false},
		"monorepo": {[]string{"go.mod", "package.json"}, "", true},
	} {
		dir := t.TempDir()
		for _, f := range c.files {
			if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		got, err := Detect(dir)
		if got != c.want || (err != nil) != c.err {
			t.Errorf("%s: Detect = %q, %v", name, got, err)
		}
	}
}
