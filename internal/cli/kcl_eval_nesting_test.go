package cli

// The evaluation cache takes name.replace("/", "") for one name of a directory
// only when name is a str parameter (strParams). Which of several bindings of a
// name is read is easy to get wrong, so the nestings are generated here.

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// kclBinding binds a name around an expression. A str is "a"; anything else is
// a dict whose replace answers "../other", which leaves the directory.
type kclBinding struct{ name, open, end string }

var kclBindings = func() []kclBinding {
	const out = `{replace = lambda a, b { "../other" }}`
	all := []kclBinding{{"lambda", "(lambda { ", " })()"}}
	for _, v := range []string{"n", "m"} {
		all = append(all,
			kclBinding{v + ": str", "(lambda " + v + ": str { ", ` })("a")`},
			kclBinding{v, "(lambda " + v + " { ", " })(" + out + ")"},
			kclBinding{v + " in list", "[", " for " + v + " in [" + out + "]][0]"})
	}
	return append(all,
		kclBinding{"n: any", "(lambda n: any { ", " })(" + out + ")"},
		kclBinding{"n =", "(lambda {\nn = " + out + "\n", "\n})()"},
		kclBinding{"n in dict", `{"x": `, " for n in [" + out + `]}["x"]`},
		kclBinding{"map n", "(map n in [" + out + "] { ", " })[0]"})
}()

type kclNesting struct {
	name, expr string
	bindsN     bool
}

// kclNestings is every nesting of up to depth bindings around body.
func kclNestings(body string, depth int) []kclNesting {
	all := []kclNesting{{expr: body}}
	for last := all; depth > 0; depth-- {
		var next []kclNesting
		for _, in := range last {
			for _, b := range kclBindings {
				next = append(next, kclNesting{strings.TrimSuffix(b.name+" > "+in.name, " > "),
					b.open + in.expr + b.end, in.bindsN || strings.HasPrefix(b.name, "n") || b.name == "map n"})
			}
		}
		all, last = append(all, next...), next
	}
	return all
}

// Every nesting the cache accepts is evaluated with it on. A file outside the
// directory changes, then one inside: the output must each time be that of a
// fresh evaluation.
func TestKCLEvalCache_GeneratedNestings(t *testing.T) {
	testkit.Slow(t, "evaluates a few hundred KCL programs four times")
	resetDevStackGlobals(t)
	app := kclInputsProject(t)
	t.Setenv(kclEvalCacheEnv, kclEvalOn)

	accepted := map[string]string{}
	var main strings.Builder
	main.WriteString("import file\noutput = {\n")
	for _, path := range []string{`"alerts/" + n.replace("/", "") + ".sql"`, `"alerts/${n.replace('/', '')}.sql"`} {
		for _, p := range kclNestings("file.read("+path+")", 3) {
			if !p.bindsN {
				continue
			}
			facts, err := kclFactsOf("import file\noutput = " + p.expr + "\n")
			if err != nil {
				t.Fatalf("%s does not parse: %v\n%s", p.name, err, p.expr)
			}
			if facts.refuse == "" {
				key := fmt.Sprintf("p%d", len(accepted))
				accepted[key] = p.name + " > " + path
				fmt.Fprintf(&main, "%s = %s\n", key, p.expr)
			}
		}
		// Refusing everything would pass too.
		for _, want := range []string{"n: str", "m > n: str", "n: str > m in list", "n > lambda > n: str"} {
			if !slices.Contains(slices.Collect(maps.Values(accepted)), want+" > "+path) {
				t.Errorf("%s > %s is refused", want, path)
			}
		}
	}
	main.WriteString("}\n")

	outputs := func(ctx context.Context) map[string]string {
		t.Helper()
		raw, err := evalProd(ctx, app)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct{ Output map[string]string }
		if err := json.Unmarshal([]byte(raw), &doc); err != nil || len(doc.Output) != len(accepted) {
			t.Fatalf("%d outputs, want %d (%v)", len(doc.Output), len(accepted), err)
		}
		return doc.Output
	}
	ctx := withKCLEvalCache(t.Context())
	writeKCLFiles(t, app, map[string]string{"deploy/kcl/prod/main.k": main.String(), "alerts/a.sql": "in 1", "other.sql": "out 1"})
	outputs(ctx)
	for _, change := range []map[string]string{{"other.sql": "out 2"}, {"alerts/a.sql": "in 2"}} {
		writeKCLFiles(t, app, change)
		cached, fresh := outputs(ctx), outputs(t.Context())
		for key, name := range accepted {
			if cached[key] != fresh[key] {
				t.Errorf("%s: cached %q, fresh %q", name, cached[key], fresh[key])
			}
		}
	}
	if got, want := kclEvalCacheFrom(ctx).summary(), "KCL evaluations: 3 asked for, 2 run"; got != want {
		t.Errorf("summary = %q, want %q: only the change inside the directory is a new evaluation", got, want)
	}
}
