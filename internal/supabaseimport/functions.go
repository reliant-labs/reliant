package supabaseimport

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// Function is one Supabase Edge Function found in the source tree.
type Function struct {
	Name string `json:"name"`
	// Entry is the entrypoint, relative to the source directory.
	Entry string `json:"entry"`
	// Dir is the function's directory, relative to the source directory.
	Dir string `json:"dir"`
	// Env are the variables it reads (Deno.env.get).
	Env []string `json:"env,omitempty"`
	// Imports are its npm:, jsr: and URL imports.
	Imports []string `json:"imports,omitempty"`
	// UsesSupabase is true when it calls Supabase itself (supabase-js, the
	// project URL or a key): after the import, those calls reach a project
	// that no longer holds the data.
	UsesSupabase bool `json:"uses_supabase"`
	// VerifyJWT is config.toml's verify_jwt (nil: Supabase's default, true).
	VerifyJWT *bool `json:"verify_jwt,omitempty"`
}

var (
	envGetRE   = regexp.MustCompile(`Deno\.env\.get\(\s*["'\x60]([A-Za-z_][A-Za-z0-9_]*)["'\x60]\s*\)`)
	importRE   = regexp.MustCompile(`(?m)(?:from\s+|import\s*\(\s*|import\s+)["']((?:npm:|jsr:|https?://)[^"']+)["']`)
	supabaseRE = regexp.MustCompile(`@supabase/supabase-js|\bcreateClient\s*\(|SUPABASE_URL|SUPABASE_SERVICE_ROLE_KEY|SUPABASE_ANON_KEY|SUPABASE_DB_URL`)
	entryNames = []string{"index.ts", "index.tsx", "index.js", "index.mjs"}
)

// functionsConfig is the slice of supabase/config.toml the scan reads.
type functionsConfig struct {
	Functions map[string]struct {
		VerifyJWT  *bool  `toml:"verify_jwt"`
		Entrypoint string `toml:"entrypoint"`
	} `toml:"functions"`
}

// ScanFunctions finds the Edge Functions under source: every directory of
// functionsDir (default supabase/functions) with an index entrypoint, plus
// config.toml's [functions.<name>] entrypoints. Directories starting with `_`
// (`_shared`) are shared code, not functions.
func ScanFunctions(source, functionsDir string) ([]Function, error) {
	if functionsDir == "" {
		functionsDir = filepath.Join("supabase", "functions")
	}
	cfg := functionsConfig{}
	if raw, err := os.ReadFile(filepath.Join(source, "supabase", "config.toml")); err == nil {
		if _, err := toml.Decode(string(raw), &cfg); err != nil {
			return nil, fmt.Errorf("read supabase/config.toml: %w", err)
		}
	}
	found := map[string]*Function{}
	entries, err := os.ReadDir(filepath.Join(source, functionsDir))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), "_") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		for _, n := range entryNames {
			rel := filepath.Join(functionsDir, e.Name(), n)
			if _, err := os.Stat(filepath.Join(source, rel)); err == nil {
				found[e.Name()] = &Function{Name: e.Name(), Entry: filepath.ToSlash(rel), Dir: filepath.ToSlash(filepath.Join(functionsDir, e.Name()))}
				break
			}
		}
	}
	for name, fc := range cfg.Functions {
		f := found[name]
		if f == nil && fc.Entrypoint != "" {
			// config.toml paths are relative to the supabase/ directory.
			rel := filepath.Clean(filepath.Join("supabase", fc.Entrypoint))
			if _, err := os.Stat(filepath.Join(source, rel)); err == nil {
				f = &Function{Name: name, Entry: filepath.ToSlash(rel), Dir: filepath.ToSlash(filepath.Dir(rel))}
				found[name] = f
			}
		}
		if f != nil {
			f.VerifyJWT = fc.VerifyJWT
		}
	}
	out := make([]Function, 0, len(found))
	for _, f := range found {
		if err := readFunctionSource(source, f); err != nil {
			return nil, err
		}
		out = append(out, *f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// readFunctionSource reads every source file of the function's directory.
func readFunctionSource(source string, f *Function) error {
	env, imports := map[string]bool{}, map[string]bool{}
	err := filepath.WalkDir(filepath.Join(source, f.Dir), func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		switch filepath.Ext(p) {
		case ".ts", ".tsx", ".js", ".mjs", ".jsx":
		default:
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		src := string(raw)
		for _, m := range envGetRE.FindAllStringSubmatch(src, -1) {
			env[m[1]] = true
		}
		for _, m := range importRE.FindAllStringSubmatch(src, -1) {
			imports[m[1]] = true
		}
		if supabaseRE.MatchString(src) {
			f.UsesSupabase = true
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("read function %s: %w", f.Name, err)
	}
	f.Env, f.Imports = sortedKeys(env), sortedKeys(imports)
	return nil
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// FunctionsKCL is the keep-Supabase declaration: the functions stay on
// Supabase's edge runtime, shipped and recorded by forge through the
// forge.platforms.supabase preset (the forge skill adopt/supabase, rung 2).
func FunctionsKCL(fns []Function) string {
	names := make([]string, len(fns))
	for i, f := range fns {
		names[i] = fmt.Sprintf("%q", f.Name)
	}
	return `import forge.platforms.supabase

# deploy/kcl/<env>/main.k: forge builds the bundle, cuts the release, then runs
# ` + "`supabase functions deploy`" + ` on exactly that bundle.
wl.edge | {runtime = supabase.Functions {
    project_ref = "<your project ref>"
    functions = [` + strings.Join(names, ", ") + `]
}}
`
}
