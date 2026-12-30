package deadcodeguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// writeModule writes files (slash paths) under a temp directory.
func writeModule(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// A package the scan cannot type-check hides uses, so every load error refuses
// the scan, on whichever target OS it is and in a dependency too.
func TestScanRefusesWhatDoesNotTypeCheck(t *testing.T) {
	if testing.Short() {
		t.Skip("type-checks modules with go/packages, once per target OS; runs in task test")
	}
	const (
		mod    = "module example.com/m\n\ngo 1.24\n"
		depMod = mod + "\nrequire example.com/dep v0.0.0\n\nreplace example.com/dep => ./dep\n"
		// fmt is used in a body alone, which is not checked in a dependency.
		dep = "package dep\n\nimport \"fmt\"\n\nfunc init() { fmt.Print() }\n\nfunc Name() string { return fmt.Sprint(1) }\n"
		use = "package a\n\nimport \"example.com/dep\"\n\nfunc A() string { return dep.Name() }\n"
	)
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  []string // in the error; none: the scan passes
	}{
		{"a dependency whose imports only bodies use", map[string]string{
			"go.mod": depMod, "internal/a/a.go": use,
			"dep/go.mod": "module example.com/dep\n\ngo 1.24\n", "dep/dep.go": dep,
		}, nil},
		{"a test file that breaks on Windows alone", map[string]string{
			"go.mod": mod, "internal/a/a.go": "package a\n",
			"internal/broken/broken.go":              "package broken\n",
			"internal/broken/broken_windows_test.go": "package broken\n\nvar _ = onlyOnUnix\n",
		}, []string{"example.com/m/internal/broken", "broken_windows_test.go:3", "undefined: onlyOnUnix"}},
		{"a function body of the module", map[string]string{
			"go.mod": mod, "internal/a/a.go": "package a\n\nfunc A() int { return missing }\n",
		}, []string{"example.com/m/internal/a", "undefined: missing"}},
		{"a syntax error in the module", map[string]string{
			"go.mod": mod, "internal/a/a.go": "package a\n\nfunc A( {\n",
		}, []string{"example.com/m/internal/a"}},
		{"an import that does not exist", map[string]string{
			"go.mod": mod, "internal/a/a.go": "package a\n\nimport _ \"example.com/m/internal/gone\"\n",
		}, []string{"example.com/m/internal/gone"}},
		{"a declaration of a dependency", map[string]string{
			"go.mod": depMod, "internal/a/a.go": use,
			"dep/go.mod": "module example.com/dep\n\ngo 1.24\n", "dep/dep.go": dep, "dep/bad.go": "package dep\n\nvar Bad missingType\n",
		}, []string{"example.com/dep", "undefined: missingType"}},
		{"a syntax error in a dependency", map[string]string{
			"go.mod": depMod, "internal/a/a.go": use,
			"dep/go.mod": "module example.com/dep\n\ngo 1.24\n", "dep/dep.go": dep, "dep/bad.go": "package dep\n\nfunc Bad() { if }\n",
		}, []string{"example.com/dep"}},
		{"a judged package of another module", map[string]string{
			"go.mod":          mod + "\nrequire example.com/m/internal/other v0.0.0\n\nreplace example.com/m/internal/other => ./other\n",
			"internal/a/a.go": "package a\n\nimport _ \"example.com/m/internal/other\"\n",
			"other/go.mod":    "module example.com/m/internal/other\n\ngo 1.24\n", "other/other.go": "package other\n",
		}, []string{"example.com/m/internal/other", "its function bodies would go unread"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ScanStandalone(writeModule(t, tc.files), "example.com/m/internal/")
			if len(tc.want) == 0 {
				if err != nil {
					t.Fatalf("scan refused a sound module: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("the scan passed a module it could not type-check")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not say %q:\n%v", want, err)
				}
			}
		})
	}
}

// A module reached through a symlink is judged as it is by its real path: the
// module's own packages are never told apart by comparing paths.
func TestScanThroughASymlinkFindsTheSame(t *testing.T) {
	if testing.Short() {
		t.Skip("type-checks the testdata fixture module with go/packages; runs in task test")
	}
	fixture := fixtureDir(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(fixture, link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	want, err := ScanStandalone(fixture, "deadcodeguardfixture/internal/")
	if err != nil {
		t.Fatal(err)
	}
	if len(want) == 0 {
		t.Fatal("the fixture has planted defects, but its scan found none")
	}
	got, err := ScanStandalone(link, "deadcodeguardfixture/internal/")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("through the symlink:\n%v\nby its real path:\n%v", got, want)
	}
}

func TestUnreadBodies(t *testing.T) {
	const src = `package p

type T struct{ F int }

func empty()      {}
func blank()      { _ = 1 }
func reads(t T) int { return t.F }
`
	for _, skipBodies := range []bool{false, true} {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "p.go", src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		info := &types.Info{Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}}
		conf := types.Config{IgnoreFuncBodies: skipBodies}
		if _, err := conf.Check("p", fset, []*ast.File{f}, info); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, fd := range unreadBodies([]*ast.File{f}, info) {
			got = append(got, fd.Name.Name)
		}
		var want []string
		if skipBodies {
			want = []string{"reads"}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("bodies skipped=%v: unread %v, want %v", skipBodies, got, want)
		}
	}
}
