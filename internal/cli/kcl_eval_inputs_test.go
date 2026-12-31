package cli

// What the evaluation cache takes for the inputs of one env
// (kcl_eval_inputs.go): a change to any of them is a new key, and a file it
// cannot judge is a refusal.

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/gitsource"
	forgekcl "github.com/reliant-labs/forge/kcl"
)

func writeKCLFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// kclInputsProject is a project the text rules give up on: it imports another
// forge project, reads files by literal, constant and glob pattern, and has
// a field named key_file.
func kclInputsProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeKCLFiles(t, root, map[string]string{
		"app/forge.yaml":              "name: app\n",
		"app/go.mod":                  "module example.com/app\n\ngo 1.24\n\nrequire example.com/shared v0.0.0\n\nreplace example.com/shared => ../shared\n",
		"app/deploy/kcl/kcl.mod":      "[package]\nname = \"app\"\n\n[dependencies]\n\n[forge_projects]\nshared = { module = \"example.com/shared\" }\n",
		"app/deploy/kcl/kcl.mod.lock": "",
		"app/deploy/kcl/prod/main.k": `import file
import forge
import lib.alerts
import ..lib.paths
import shared.workloads as swl
import kcl_plugin.forge as fp

schema Key:
    key_file: str = "k"

_modpath = file.modpath()
version = file.read("go.mod")
stacks = fp.dev_stacks()
envs = file.glob(_modpath + "/*")
site = "../site/web"
`,
		"app/deploy/kcl/lib/alerts.k": "import file\n\n_alerts = file.glob(\"alerts/*\")\nalert = lambda name: str -> str {\n    file.read(\"alerts/a.sql\")\n}\n",
		"app/deploy/kcl/lib/paths.k":  "import file\n\nSQL: str = \"sql/schema.sql\"\nschema_sql = file.read(SQL)\nmaybe = file.exists(\"sql/absent.sql\")\n",
		"app/deploy/kcl/dev/main.k":   "import file\nhome = file.read_env(\"HOME\")\n",
		"app/alerts/a.sql":            "select 1",
		"app/sql/schema.sql":          "create table t",
		"shared/forge.yaml":           "name: shared\n",
		"shared/go.mod":               "module example.com/shared\n\ngo 1.24\n",
		"shared/deploy/kcl/kcl.mod":   "[package]\nname = \"shared\"\n",
		"shared/deploy/kcl/workloads.k": `import names
api = names.API
`,
		"shared/deploy/kcl/names.k": "API = \"api\"\n",
	})
	return filepath.Join(root, "app")
}

func kclProdFingerprint(t *testing.T, app string) (string, error) {
	t.Helper()
	return kclEnvFingerprint(t.Context(), app, filepath.Join(app, "deploy", "kcl", "prod"), kclFactsOf, func(string) {})
}

func TestKCLEnvFingerprint_EveryInputChangesTheKey(t *testing.T) {
	app := kclInputsProject(t)
	fp, err := kclProdFingerprint(t, app)
	if err != nil {
		t.Fatalf("the project must be covered: %v", err)
	}
	if again, err := kclProdFingerprint(t, app); err != nil || again != fp {
		t.Fatalf("unchanged inputs gave another key (%v)", err)
	}
	// What only dev reads is not an input of prod... but everything below
	// deploy/kcl is, through file.glob(file.modpath() + "/*").
	writeKCLFiles(t, app, map[string]string{"docs/notes.md": "x", "sql/other.sql": "x"})
	if again, err := kclProdFingerprint(t, app); err != nil || again != fp {
		t.Fatalf("files prod does not read gave another key (%v)", err)
	}
	for _, change := range []struct{ file, body string }{
		{"deploy/kcl/prod/main.k", "import file\nversion = file.read(\"go.mod\")\n"},
		{"deploy/kcl/prod/extra.k", "x = 1\n"},
		{"deploy/kcl/lib/paths.k", "x = 1\n"},
		{"deploy/kcl/lib/paths/x.k", "x = 1\n"},
		{"deploy/kcl/kcl.mod.lock", "x"},
		{"forge.yaml", "name: other\n"},
		{"go.mod", "module example.com/app\n\ngo 1.24\n\nrequire example.com/shared v0.0.1\n\nreplace example.com/shared => ../shared\n"},
		{"sql/schema.sql", "create table u"},
		{"sql/absent.sql", ""},
		{"alerts/b.sql", "select 2"},
		{"alerts/deep/c.sql", "select 3"},
		{"site/web.sql", "reached by ../site/web"},
		{"deploy/site/web", "reached by ../site/web"},
		{"../shared/deploy/kcl/names.k", "API = \"other\"\n"},
		{"../shared/deploy/kcl/kcl.mod", "[package]\nname = \"other\"\n"},
	} {
		t.Run(change.file, func(t *testing.T) {
			app := kclInputsProject(t)
			before, err := kclProdFingerprint(t, app)
			if err != nil {
				t.Fatal(err)
			}
			writeKCLFiles(t, app, map[string]string{change.file: change.body})
			after, err := kclProdFingerprint(t, app)
			if err != nil {
				t.Fatal(err)
			}
			if after == before {
				t.Errorf("a change to %s kept the key", change.file)
			}
		})
	}
}

// A path known up to the middle of a name can climb back into the same
// directory.
func TestKCLEnvFingerprint_ClimbFromTheMiddleOfAName(t *testing.T) {
	for name, body := range map[string]string{
		"slash first":          "s = file.glob(\"alerts/pre*/../x.sql\")\n",
		"name first":           "s = file.glob(\"alerts/pre*a/../x.sql\")\n",
		"pattern":              "s = file.glob(\"alerts/a*/../x.sql\")\n",
		"pattern after the ..": "s = file.glob(\"alerts/a*/../x*\")\n",
	} {
		t.Run(name, func(t *testing.T) {
			app := kclInputsProject(t)
			writeKCLFiles(t, app, map[string]string{"deploy/kcl/prod/main.k": "import file\n" + body})
			before, err := kclProdFingerprint(t, app)
			if err != nil {
				t.Fatal(err)
			}
			writeKCLFiles(t, app, map[string]string{"alerts/other.sql": "not read"})
			if again, err := kclProdFingerprint(t, app); err != nil || again != before {
				t.Fatalf("a file it cannot read gave another key (%v)", err)
			}
			writeKCLFiles(t, app, map[string]string{"alerts/x.sql": "select 1"})
			if after, err := kclProdFingerprint(t, app); err != nil || after == before {
				t.Errorf("a new alerts/x.sql kept the key (%v)", err)
			}
		})
	}
}

func TestKCLEnvFingerprint_UnknownSuffixRefused(t *testing.T) {
	for _, fn := range kclPathFuncs {
		for _, expr := range []string{
			`"alerts/" + option("p")`,
			`"alerts/${option('p')}"`,
			`"alerts/pre" + option("p")`,
			`"alerts/" + json.decode(file.read("paths.json"))["p"]`,
		} {
			t.Run(fn+"/"+expr, func(t *testing.T) {
				app := kclInputsProject(t)
				writeKCLFiles(t, app, map[string]string{
					"deploy/kcl/prod/main.k": "import file\nimport json\nx = file." + fn + "(" + expr + ")\n",
				})
				if _, err := kclProdFingerprint(t, app); err == nil || !strings.Contains(err.Error(), "only the evaluation knows") {
					t.Fatalf("refusal = %v, want an unknown-path refusal", err)
				}
			})
		}
	}
}

func TestKCLEnvFingerprint_Refusals(t *testing.T) {
	const main = "deploy/kcl/prod/main.k"
	for name, c := range map[string]struct{ file, body, want string }{
		"clock":            {main, "import datetime\nx = datetime.now()\n", "datetime.now"},
		"aliased clock":    {main, "import datetime as d\nx = d.today()\n", "datetime.today"},
		"random":           {main, "import crypto\nx = crypto.uuid()\n", "crypto.uuid"},
		"file hash":        {main, "import crypto\nx = crypto.filesha256(\"a\")\n", "crypto.filesha256"},
		"environment":      {main, "import file\nx = file.read_env(\"HOME\")\n", "file.read_env"},
		"write":            {main, "import file\nx = file.write(\"a\", \"b\")\n", "file.write"},
		"dump":             {main, "import json\nx = json.dump_to_file({}, \"a\")\n", "json.dump_to_file"},
		"lookup":           {main, "import net\nx = net.fqdn()\n", "net.fqdn"},
		"live plugin":      {main, "import kcl_plugin.forge as fp\nx = fp.resolve_port(\"a\", 1)\n", "resolve_port"},
		"unknown plugin":   {main, "import kcl_plugin.forge as fp\nx = fp.brand_new()\n", "brand_new"},
		"other plugin":     {main, "import kcl_plugin.other as o\nx = o.f()\n", "kcl_plugin.other"},
		"function value":   {main, "import file\nr = file.read\nx = r(\"a\")\n", "file.read"},
		"parenthesised":    {main, "import file\nx = (file.read)(\"a\")\n", "file.read"},
		"keyword path":     {main, "import file\nx = file.read(filepath=\"a\")\n", "arguments"},
		"parameter path":   {main, "import file\nx = lambda p: str -> str { file.read(p) }\n", "only the evaluation knows"},
		"option path":      {main, "import file\nx = file.read(option(\"p\"))\n", "only the evaluation knows"},
		"absolute path":    {main, "import file\nx = file.read(\"/etc/hostname\")\n", "absolute"},
		"climbing path":    {main, "import file\nx = file.read(\"../a\")\n", `".."`},
		"assembled climb":  {main, "import file\n_n = \".\" + \"./x\"\nx = file.glob(\"alerts/*\")\n", "put together"},
		"interpolated":     {main, "import file\n_n = \"a/.${'.'}/x\"\nx = file.glob(\"alerts/*\")\n", "put together"},
		"repeated dots":    {main, "import file\n_n = \".\" * 2\nx = file.glob(\"alerts/*\")\n", "put together"},
		"bare climb":       {main, "import file\n_n = \"..\"\nx = file.glob(\"alerts/*\")\n", "nothing after it"},
		"climb out":        {main, "import file\n_n = \"../../../x\"\nx = file.glob(\"alerts/*\")\n", "out of the project"},
		"rebound constant": {main, "import file\n_p = \"a\"\nx = lambda _p: str -> str { file.read(_p) }\n", "not constant"},
		"schema default":   {main, "import file\nschema S:\n    p: str = \"a\"\n    x: str = file.read(p)\n", "only the evaluation knows"},
		"does not parse":   {main, "x = = 1\n", "does not parse"},
		"missing import":   {main, "import lib.absent\n", "does not find its import"},
		"import above":     {main, "import ...outside\n", "outside its package"},
		"shadowed builtin": {"deploy/kcl/file.k", "x = 1\n", "name of a built-in module"},
		"kpm dependency":   {"deploy/kcl/kcl.mod", "[dependencies]\nk8s = \"1.31\"\n", "[dependencies]"},
		"profile":          {"deploy/kcl/kcl.mod", "[profile]\nentries = [\"x.k\"]\n", "[profile]"},
		"settings":         {"deploy/kcl/kcl.yaml", "kcl_options: []\n", "kcl.yaml"},
		"imported project": {"../shared/deploy/kcl/names.k", "import file\nAPI = file.read_env(\"A\")\n", "file.read_env"},
		"broken import":    {"go.mod", "module example.com/app\n", "[forge_projects]"},
	} {
		t.Run(name, func(t *testing.T) {
			app := kclInputsProject(t)
			writeKCLFiles(t, app, map[string]string{c.file: c.body})
			_, err := kclProdFingerprint(t, app)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("refusal = %v, want one naming %q", err, c.want)
			}
		})
	}
}

// A link the env goes through is a refusal; one it never touches is not (a
// checkout's git-ignored .tools/bin has two).
func TestKCLEnvFingerprint_Links(t *testing.T) {
	for _, c := range []struct {
		link    string
		refused bool
	}{{".tools/bin/forge", false}, {"alerts/linked.sql", true}, {"sql/schema.sql", true}, {"deploy/kcl/prod/linked.k", true}} {
		t.Run(c.link, func(t *testing.T) {
			app := kclInputsProject(t)
			target := filepath.Join(t.TempDir(), "target")
			if err := os.WriteFile(target, []byte("x = 1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(app, filepath.FromSlash(c.link))
			_ = os.Remove(link)
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, link); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			if _, err := kclProdFingerprint(t, app); (err != nil) != c.refused {
				t.Fatalf("refusal = %v, want refused = %t", err, c.refused)
			}
		})
	}
}

// Every evaluation imports forge's own KCL module, which the key covers by the
// binary alone. So it must read nothing.
func TestKCLForgeModuleReadsNothing(t *testing.T) {
	err := fs.WalkDir(forgekcl.Module, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(p) != ".k" {
			return err
		}
		src, err := fs.ReadFile(forgekcl.Module, p)
		if err != nil {
			return err
		}
		facts, err := kclFactsOf(string(src))
		if err != nil {
			return err
		}
		if facts.refuse != "" || len(facts.reads) > 0 {
			t.Errorf("%s: %s, %d file reads", p, facts.refuse, len(facts.reads))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// By default an evaluation only the env's own rules cover still runs every
// time; "on" shares it, "off" shares nothing.
func TestKCLEvalCache_Modes(t *testing.T) {
	for _, c := range []struct {
		mode     string
		children int64
		summary  string
	}{
		{"", 3, "KCL evaluations: 3 asked for, 3 run; 2 repeats compared, 0 differ"},
		{"verify", 3, "KCL evaluations: 3 asked for, 3 run; 2 repeats compared, 0 differ"},
		{"on", 1, "KCL evaluations: 3 asked for, 1 run"},
		{"off", 3, "KCL evaluations: 3 asked for, 3 run; not cacheable: 3 because FORGE_KCL_EVAL_CACHE=off"},
	} {
		t.Run("mode="+c.mode, func(t *testing.T) {
			resetDevStackGlobals(t)
			t.Setenv(kclEvalCacheEnv, c.mode)
			started := fakeKCLChildren(t, nil)
			app := kclInputsProject(t)
			ctx := withKCLEvalCache(t.Context())
			for range 3 {
				if out, err := evalProd(ctx, app, "env=prod"); err != nil || out != "env=prod" {
					t.Fatalf("evaluation = %q, %v", out, err)
				}
			}
			if n := started.Load(); n != c.children {
				t.Errorf("3 identical evaluations started %d children, want %d", n, c.children)
			}
			if got := kclEvalCacheFrom(ctx).summary(); got != c.summary {
				t.Errorf("summary = %q\nwant      %q", got, c.summary)
			}
		})
	}
	t.Run("a typo is refused", func(t *testing.T) {
		t.Setenv(kclEvalCacheEnv, "yes")
		if _, err := evalProd(withKCLEvalCache(t.Context()), kclInputsProject(t)); err == nil || !strings.Contains(err.Error(), "off, verify or on") {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestKCLEvalCache_VerifyUsesTheFreshResultAndReportsADifference(t *testing.T) {
	prev := kclEvalDifferenceFails
	kclEvalDifferenceFails = false
	t.Cleanup(func() { kclEvalDifferenceFails = prev })
	app := kclInputsProject(t)
	c := kclEvalCacheFrom(withKCLEvalCache(t.Context()))
	_, stderr := captureStdoutAndStderr(t, func() {
		for _, want := range []string{"one", "two"} {
			out, err := c.eval(t.Context(), app, filepath.Join(app, "deploy", "kcl", "prod"), nil, func() ([]byte, error) { return []byte(want), nil })
			if err != nil || string(out) != want {
				t.Errorf("result = %q, %v; want the fresh %q", out, err, want)
			}
		}
	})
	if n := strings.Count(stderr, "two evaluations with the same inputs differ"); n != 1 {
		t.Errorf("reported the difference %d times, want once:\n%s", n, stderr)
	}
	if s := c.summary(); !strings.Contains(s, "1 repeats compared, 1 differ") {
		t.Errorf("summary = %q", s)
	}
}

// What resolving a git-pinned import reports reaches the terminal once, however
// often the env is evaluated.
func TestKCLEvalCache_SaysOnceWhatAPinResolvedTo(t *testing.T) {
	resetDevStackGlobals(t)
	started := fakeKCLChildren(t, nil)
	app := kclInputsProject(t)
	writeKCLFiles(t, app, map[string]string{
		"deploy/kcl/kcl.mod": "[package]\nname = \"app\"\n\n[forge_projects]\nshared = { repo = \"github.com/acme/shared\", ref = \"v1.0.0\" }\n",
	})
	if err := gitsource.WriteOverrides(app, map[string]string{"https://github.com/acme/shared.git": "../shared"}); err != nil {
		t.Fatal(err)
	}
	ctx := withKCLEvalCache(t.Context())
	_, stderr := captureStdoutAndStderr(t, func() {
		for range 3 {
			if _, err := evalProd(ctx, app); err != nil {
				t.Error(err)
			}
		}
	})
	if n := strings.Count(stderr, `forge: KCL import "shared"`); n != 1 {
		t.Errorf("%d lines about the pin, want 1:\n%s", n, stderr)
	}
	if s := kclEvalCacheFrom(ctx).summary(); started.Load() != 3 || !strings.Contains(s, "2 repeats compared, 0 differ") {
		t.Errorf("summary = %q", s)
	}
}

// An input that changes while the evaluation runs: whichever version it read,
// the result is not kept.
func TestKCLEvalCache_InputChangedDuringTheEvaluation(t *testing.T) {
	t.Setenv(kclEvalCacheEnv, kclEvalOn)
	app := kclInputsProject(t)
	source := filepath.Join(app, "deploy", "kcl", "prod")
	c := kclEvalCacheFrom(withKCLEvalCache(t.Context()))
	schema := filepath.Join(app, "sql", "schema.sql")
	original, err := os.ReadFile(schema)
	if err != nil {
		t.Fatal(err)
	}
	ran := 0
	eval := func(during string) {
		t.Helper()
		_, err := c.eval(t.Context(), app, source, nil, func() ([]byte, error) {
			ran++
			return []byte("x"), os.WriteFile(schema, []byte(during), 0o644)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	eval("changed")
	if err := os.WriteFile(schema, original, 0o644); err != nil {
		t.Fatal(err)
	}
	eval(string(original))
	eval(string(original))
	if ran != 2 {
		t.Fatalf("ran %d evaluations, want 2: the first result must not be kept, the second must", ran)
	}
}

// Both keys carry what forge adds to an evaluation from outside the KCL.
func TestKCLHostInputs(t *testing.T) {
	resetDevStackGlobals(t)
	app := kclInputsProject(t)
	source := filepath.Join(app, "deploy", "kcl", "prod")
	seen := map[string]string{}
	note := func(what string) {
		t.Helper()
		k := kclHostInputs(app, source)
		if prev, ok := seen[k]; ok {
			t.Errorf("%s kept the key of: %s", what, prev)
		}
		seen[k] = what
	}
	note("start")
	for _, f := range []string{"deploy/kcl/prod/.forge-preview.json", ".forge/blocks.json", ".forge/host-ports.json", "deploy/kcl/kcl.yaml"} {
		writeKCLFiles(t, app, map[string]string{f: "{}"})
		note(f)
	}
	for k, v := range maps.All(map[string]string{"KUBECONFIG": "/elsewhere", "GOWORK": "off", "FORGE_ALLOW_IMPORT_SKEW": "1"}) {
		t.Setenv(k, v)
		note(k)
	}
}
