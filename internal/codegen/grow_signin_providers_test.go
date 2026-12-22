package codegen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/connectmajor"
)

// growProject is a graph project dir whose providers.go was born without the
// login broker (features.sign_in off at birth), with a database.
func growProject(t *testing.T) (dir, providersPath string) {
	t.Helper()
	dir = t.TempDir()
	for _, f := range []struct{ rel, body string }{
		{"go.mod", "module example.com/acme\n\ngo 1.24\n"},
		{"forge.yaml", "name: acme\nmodule_path: example.com/acme\n"},
	} {
		if err := os.WriteFile(filepath.Join(dir, f.rel), []byte(f.body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "db", "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := GenerateGraphProviders("example.com/acme", "postgres", dir, connectmajor.Default, false); err != nil {
		t.Fatal(err)
	}
	providersPath = filepath.Join(dir, "internal", "app", "providers.go")
	b, err := os.ReadFile(providersPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "RegisterLoginBroker") {
		t.Fatal("precondition: providers.go born with sign-in off wires the broker")
	}
	return dir, providersPath
}

// Pristine providers.go (as forge birthed it without sign-in) gets the
// broker's wiring and the auth_sessions migration, once.
func TestGrowSignInProviders_WiresAPristineProvidersFile(t *testing.T) {
	dir, path := growProject(t)
	changed, err := GrowSignInProviders("example.com/acme", "postgres", dir, connectmajor.Default)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v; want changed", changed, err)
	}
	b, _ := os.ReadFile(path)
	for _, want := range []string{"NewSessions", "RegisterLoginBroker"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("grown providers.go lacks %s", want)
		}
	}
	if migs, _ := filepath.Glob(filepath.Join(dir, "db", "migrations", "*_create_auth_sessions.up.sql")); len(migs) != 1 {
		t.Errorf("want one auth_sessions migration, got %v", migs)
	}
	again, err := GrowSignInProviders("example.com/acme", "postgres", dir, connectmajor.Default)
	if err != nil || again {
		t.Errorf("second run: changed=%v err=%v; want a no-op", again, err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(b) {
		t.Error("second run rewrote providers.go")
	}
	if migs, _ := filepath.Glob(filepath.Join(dir, "db", "migrations", "*_create_auth_sessions.up.sql")); len(migs) != 1 {
		t.Errorf("second run wrote another migration: %v", migs)
	}
}

// providers.go is the project's file: one the author edited is never
// rewritten.
func TestGrowSignInProviders_LeavesAnEditedProvidersFile(t *testing.T) {
	dir, path := growProject(t)
	b, _ := os.ReadFile(path)
	edited := string(b) + "\n// the author's own provider\nvar _ = 1\n"
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := GrowSignInProviders("example.com/acme", "postgres", dir, connectmajor.Default)
	if err != nil || changed {
		t.Fatalf("changed=%v err=%v; want an edited file left alone", changed, err)
	}
	if after, _ := os.ReadFile(path); string(after) != edited {
		t.Error("an edited providers.go was rewritten")
	}
	if migs, _ := filepath.Glob(filepath.Join(dir, "db", "migrations", "*_create_auth_sessions.up.sql")); len(migs) != 0 {
		t.Errorf("a migration was written for a providers.go forge did not wire: %v", migs)
	}
}
