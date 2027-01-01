package kclrender

import (
	"path/filepath"
	"testing"

	kcl "kcl-lang.io/kcl-go"
	kclapi "kcl-lang.io/kcl-go/pkg/kcl"

	"github.com/reliant-labs/forge/internal/kclplugin"
)

// TestEvalJSONIsKCLGosJSONWithoutTheYAML pins both halves of evalJSON: the JSON
// (or the refusal) is what kcl-go returns when it asks for both encodings, and
// the runtime wrote no YAML for kcl-go to parse back.
func TestEvalJSONIsKCLGosJSONWithoutTheYAML(t *testing.T) {
	for name, tc := range map[string]struct {
		main, settings string
		refused        bool
	}{
		"scalars and order": {main: "z = 1\na = 1.50\nn = None\ns = \"é \\\"q\\\" \\n---\\n<&>\"\nl = [{b = True, a = []}]\n"},
		"schema":            {main: "schema P:\n    x: int = 3\n    _h = 1\np = P {}\n"},
		"stream":            {main: "import manifests\nmanifests.yaml_stream([{b = 1, a = 2}, {c = \"---\"}])\n"},
		"nothing exported":  {main: "_x = 1\n"},
		"settings":          {main: "z = 1\na = None\nb = option(\"env\")\n", settings: "kcl_cli_configs:\n  sort_keys: true\n  disable_none: true\n"},
		"assert":            {main: "assert False, \"refused: é\"\n", refused: true},
		"compile error":     {main: "a = nope\n", refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"kcl.mod": testPkg, "main.k": tc.main}
			if tc.settings != "" {
				files["kcl.yaml"] = tc.settings
			}
			root := writeTree(t, files)
			opts := kcl.NewOption()
			opts.Merge(kcl.WithWorkDir(root), kcl.WithKFilenames(filepath.Join(root, "main.k")), kcl.WithOptions("env=dev"))
			opts.Merge(*settingsOptions(root))

			eval := func(fn func(kcl.Option) (*kcl.KCLResultList, error)) (*kcl.KCLResultList, error) {
				return kclplugin.Serialized(func() (*kcl.KCLResultList, error) { return fn(*opts) })
			}
			want, wantErr := eval(func(o kcl.Option) (*kcl.KCLResultList, error) { return kclapi.RunWithOpts(o) })
			got, gotErr := eval(evalJSON)

			if (wantErr != nil) != tc.refused {
				t.Fatalf("kcl-go's own evaluation: err = %v, want refused = %v", wantErr, tc.refused)
			}
			if tc.refused {
				if gotErr == nil || gotErr.Error() != wantErr.Error() {
					t.Fatalf("refusal = %v, want %v", gotErr, wantErr)
				}
				return
			}
			if gotErr != nil {
				t.Fatal(gotErr)
			}
			if got.GetRawJsonResult() != want.GetRawJsonResult() {
				t.Errorf("JSON = %q, want %q", got.GetRawJsonResult(), want.GetRawJsonResult())
			}
			if y := got.GetRawYamlResult(); y != "" {
				t.Errorf("the runtime also wrote YAML: %q", y)
			}
		})
	}
}
