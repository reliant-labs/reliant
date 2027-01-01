package codegen

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/internal/kclvendor"
)

// mixedProbeProject is a legacy project that adopted one root, tick: a probe
// whose process loads TickConfig and never AppConfig. rbc's other commands
// are the legacy composition's.
func mixedProbeProject(t *testing.T) (string, []ConfigMessage) {
	t.Helper()
	dir, _ := mixedConfigProject(t, `package app

import "context"

type ClockDeps struct{ Every string }

type Clock struct{ every string }

func NewClock(d ClockDeps) (*Clock, error) { return &Clock{every: d.Every}, nil }

func (*Clock) Run(context.Context) error { return nil }

// Tick runs the clock on the graph.
//
//forge:root tick command=tick adopt
type Tick struct{ Clock *Clock }
`)
	str := func(name, goName, env string) ConfigField {
		return ConfigField{Name: name, GoName: goName, GoType: "string", ProtoType: "string", EnvVar: env, DefaultValue: "x"}
	}
	secret := ConfigField{Name: "secret", GoName: "Secret", GoType: "string", ProtoType: "string", EnvVar: "SECRET", Sensitive: true, Required: true}
	messages := []ConfigMessage{
		{Name: "AppConfig", Fields: []ConfigField{secret, str("region", "Region", "REGION")}},
		{Name: "TickConfig", Binary: "rbc", Command: []string{"tick"}, Fields: []ConfigField{str("every", "Every", "TICK_EVERY"), str("unread", "Unread", "TICK_UNREAD")}},
	}
	descriptor, err := json.Marshal(ForgeDescriptor{Configs: messages})
	if err != nil {
		t.Fatal(err)
	}
	for name, src := range map[string]string{
		DescriptorDir + "/config.json":     string(descriptor),
		"internal/app/" + MixedComposeFile: "package app\n\nfunc (g *Graph) newClock() (*Clock, error) {\n\treturn NewClock(ClockDeps{Every: g.TickConfig.Every})\n}\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir, messages
}

func mixedConfigModule(t *testing.T, dir string, messages []ConfigMessage, roots []GraphRoot) string {
	t.Helper()
	kclDir := filepath.Join(dir, "deploy", "kcl")
	if err := os.MkdirAll(kclDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := GenerateConfigNativeSharedPerBinaryRoots(configFieldsOf(messages), BinaryConfigFieldsFrom(messages), roots, "rbc", dir, kclDir, nil); err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(kclDir, ConfigSchemaModule+".k"))
	if err != nil {
		t.Fatal(err)
	}
	return string(src)
}

// An adopted root is in ROOTS and roots_gen.go with what its process reaches:
// the probe's own config and nothing of AppConfig, which it never loads. A
// workload bound to it renders that env alone, and one on a legacy command
// renders the env it had, through either lambda.
func TestAdoptedRoots_ABoundWorkloadGetsOnlyItsRootsEnv(t *testing.T) {
	if testing.Short() {
		t.Skip("graph assembly loads Go packages and the env renders through KCL; runs in task test")
	}
	t.Cleanup(kclvendor.SetCacheDirForTest(t.TempDir()))
	dir, messages := mixedProbeProject(t)
	generatedConfig(t, dir, messages)
	var roots []GraphRoot
	in := GraphGenInput{GenContext: GenContext{ProjectDir: dir, ModulePath: "example.com/rbc", Checksums: &checksums.FileChecksums{}}, Warnings: &strings.Builder{}, Mixed: true, Roots: &roots}
	if err := GenerateGraph(in); err != nil {
		t.Fatal(err)
	}
	if read, err := GraphRoots(dir); err != nil || len(read) != 1 || read[0].Name != "tick" {
		t.Errorf("GraphRoots = %+v, %v; want the adopted root generate composed", read, err)
	}

	module := mixedConfigModule(t, dir, messages, roots)
	wantRootList(t, module, "tick", "env", "TICK_EVERY")
	wantRootList(t, module, "tick", "secrets")
	if strings.Contains(module, `"server" = Root`) {
		t.Error("ROOTS lists a server root: beside a legacy composition the server is not on the graph")
	}

	if err := GenerateRootsGo(dir, roots, &checksums.FileChecksums{}); err != nil {
		t.Fatal(err)
	}
	rootsGo, err := os.ReadFile(filepath.Join(dir, rootsGoFile(dir)))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`Name: "tick"`, `"TICK_EVERY"`, "{Message: &Config{}, Reach: []string{}}", `{Message: &TickConfig{}, Reach: []string{"every"}}`} {
		if !strings.Contains(strings.Join(strings.Fields(string(rootsGo)), " "), want) {
			t.Errorf("roots_gen.go lacks %s:\n%s", want, rootsGo)
		}
	}
	if strings.Contains(string(rootsGo), "SECRET") {
		t.Error("roots_gen.go gives the probe AppConfig's credential")
	}

	kclDir := filepath.Join(dir, "deploy", "kcl")
	if _, err := GenerateConfigKScaffoldPerBinary(configFieldsOf(messages), BinaryConfigFieldsFrom(messages), "rbc", kclDir, "dev"); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"kcl.mod": "[package]\nname = \"adopted_roots\"\n",
		"dev/main.k": `import config_gen
import .config as appcfg

_probe = {name = "tick"} | config_gen.root_of("tick")
_legacy = {name = "api", args = ["api"], config_secrets = ["SECRET"]}
probe = config_gen.workloadEnvMap(appcfg.app_config, _probe, appcfg.rbc_process)
legacy = config_gen.appConfigEnvMap(appcfg.app_config, _legacy.config_secrets)
legacy_through_roots = config_gen.workloadEnvMap(appcfg.app_config, _legacy, appcfg.rbc_process)
`,
	} {
		p := filepath.Join(kclDir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err := kclrender.Run(kclDir, filepath.Join(kclDir, "dev"), nil)
	if err != nil {
		t.Fatalf("render: %v\n%s", err, module)
	}
	var got map[string]map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode: %v\n%s", err, out)
	}
	for name, want := range map[string]string{"probe": "TICK_EVERY", "legacy": "REGION,SECRET", "legacy_through_roots": "REGION,SECRET"} {
		if keys := strings.Join(slices.Sorted(maps.Keys(got[name])), ","); keys != want {
			t.Errorf("%s env = %s, want %s", name, keys, want)
		}
	}
}

// Adopting a root only adds to config_gen.k: every schema and lambda the
// legacy workloads render through is byte for byte what it was.
func TestAdoptedRoots_TheLegacyConfigModuleIsUnchanged(t *testing.T) {
	dir, messages := mixedProbeProject(t)
	rootsFile := filepath.Join(dir, "internal", "app", "roots.go")
	adopted, err := os.ReadFile(rootsFile)
	if err != nil {
		t.Fatal(err)
	}
	mixed := mixedConfigModule(t, dir, messages, []GraphRoot{{Name: "tick", Args: []string{"tick"}, Config: []ConfigLeaf{}}})
	unread := mixedConfigModule(t, dir, messages, nil)
	if !strings.Contains(unread, "could not read the graph of the adopted roots") {
		t.Error("adopted roots generate could not read must fail a bound workload's render saying so")
	}
	if err := os.WriteFile(rootsFile, []byte(strings.Replace(string(adopted), " adopt", "", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	legacy := mixedConfigModule(t, dir, messages, nil)
	if strings.Contains(legacy, "ROOTS") {
		t.Error("a project with no adopted root gained ROOTS")
	}
	for name, src := range map[string]string{"adopted": mixed, "unread": unread} {
		if !strings.HasPrefix(src, legacy) || src == legacy {
			t.Errorf("%s: config_gen.k is not the legacy module with ROOTS after it", name)
		}
	}
}
