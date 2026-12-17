package generator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	yaml "gopkg.in/yaml.v3"

	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// scaffoldDevMain is the shape of the scaffolded dev env's object-storage
// switch, off: forge.Bucket and the compose services appear only in comments
// and in a typed empty list, none of which declares anything.
const scaffoldDevMain = `"""dev env"""
import forge

# Turn it on and declare the buckets:
#
#     _object_storage = True
#     _buckets = [forge.Bucket {name = "uploads", runtime = _minio}]
#
# A store on compose: forge.KeyValueStore {name = "cache"}, service = "valkey"
_object_storage = False
_minio = forge.BucketOnMinIO {port = 9000} if _object_storage else None
_buckets: [forge.Bucket] = []
_label = "not # a comment"
workloads = ([forge.minio_workload(_minio, _buckets)] if _object_storage else [])
`

func writeKCL(t *testing.T, dir, rel, body string) {
	t.Helper()
	p := filepath.Join(dir, "deploy", "kcl", rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDeriveComposeServiceUse(t *testing.T) {
	cases := []struct {
		name          string
		kcl           map[string]string // deploy/kcl-relative path -> body; nil: no deploy/kcl at all
		observability bool
		identity      bool
		want          composeServiceUse
	}{
		{
			name:          "no deploy/kcl keeps every service",
			observability: true,
			want:          composeServiceUse{Observability: true, ObjectStorage: true, KeyValueStore: true, MailCatcher: true},
		},
		{
			name: "the scaffold's switches, off, declare nothing",
			kcl:  map[string]string{"dev/main.k": scaffoldDevMain},
			want: composeServiceUse{},
		},
		{
			name:          "observability is the feature",
			kcl:           map[string]string{"dev/main.k": scaffoldDevMain},
			observability: true,
			want:          composeServiceUse{Observability: true},
		},
		{
			name: "a declared bucket brings MinIO",
			kcl: map[string]string{"dev/main.k": strings.Replace(scaffoldDevMain,
				"_buckets: [forge.Bucket] = []", `_buckets = [forge.Bucket {name = "uploads", runtime = _minio}]`, 1)},
			want: composeServiceUse{ObjectStorage: true},
		},
		{
			name: "a bucket declared in a staging env counts too",
			kcl: map[string]string{
				"dev/main.k":     scaffoldDevMain,
				"staging/main.k": "_b = forge.Bucket{name = \"uploads\", runtime = forge.OnHosted {}}\n",
			},
			want: composeServiceUse{ObjectStorage: true},
		},
		{
			name: "binding the compose minio by name brings it",
			kcl:  map[string]string{"dev/main.k": `_w = fw.Workload {name = "s3", runtime = forge.OnCompose {service = "minio"}}` + "\n"},
			want: composeServiceUse{ObjectStorage: true},
		},
		{
			name: "a declared key-value store brings Valkey",
			kcl:  map[string]string{"dev/main.k": `_kv = forge.KeyValueStore {name = "cache"}` + "\n"},
			want: composeServiceUse{KeyValueStore: true},
		},
		{
			name:     "users bring the mail catcher",
			kcl:      map[string]string{"dev/main.k": scaffoldDevMain},
			identity: true,
			want:     composeServiceUse{MailCatcher: true},
		},
		{
			name: "binding the compose mailpit by name brings it",
			kcl:  map[string]string{"dev/main.k": `_m = forge.OnCompose {service = "mailpit"}` + "\n"},
			want: composeServiceUse{MailCatcher: true},
		},
		{
			name: "testdata under deploy/kcl declares nothing",
			kcl: map[string]string{
				"dev/main.k":           scaffoldDevMain,
				"testdata/fixture.k":   `_b = forge.Bucket {name = "x"}` + "\n",
				".cache/vendor/mod.k":  `_kv = forge.KeyValueStore {name = "x"}` + "\n",
				"dev/notes/readme.txt": `forge.Bucket {`,
			},
			want: composeServiceUse{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for rel, body := range tc.kcl {
				writeKCL(t, dir, rel, body)
			}
			if got := deriveComposeServiceUse(dir, tc.observability, tc.identity); got != tc.want {
				t.Errorf("deriveComposeServiceUse = %+v, want %+v", got, tc.want)
			}
		})
	}
	if got := deriveComposeServiceUse("", false, false); !got.ObjectStorage || !got.KeyValueStore || !got.MailCatcher {
		t.Errorf("no project dir: %+v, want every service kept", got)
	}
}

func TestStripKCLComment(t *testing.T) {
	for in, want := range map[string]string{
		`x = 1 # forge.Bucket {`:           `x = 1 `,
		`# forge.Bucket {`:                 ``,
		`s = "a # b" # c`:                  `s = "a # b" `,
		`s = 'it''s # x'`:                  `s = 'it''s # x'`,
		`s = "esc \" # still" # gone`:      `s = "esc \" # still" `,
		`_b = forge.Bucket {name = "u#1"}`: `_b = forge.Bucket {name = "u#1"}`,
	} {
		if got := stripKCLComment(in); got != want {
			t.Errorf("stripKCLComment(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestUpgradeComposeFollowsTheTree is the upgrade lane's half: the render an
// unedited docker-compose.yml converges to reads the live tree, so the first
// bucket a project declares brings MinIO back.
func TestUpgradeComposeFollowsTheTree(t *testing.T) {
	dir := t.TempDir()
	writeKCL(t, dir, "dev/main.k", scaffoldDevMain)
	cfg := &config.ProjectConfig{Name: "shop", ModulePath: "example.com/shop"}

	if d := forUpgrade(cfg, dir); !d.NoObjectStorage || !d.NoKeyValueStore || d.NoObservability {
		t.Fatalf("forUpgrade without a bucket = NoObjectStorage %v NoKeyValueStore %v NoObservability %v, want true true false",
			d.NoObjectStorage, d.NoKeyValueStore, d.NoObservability)
	}
	writeKCL(t, dir, "dev/main.k", strings.Replace(scaffoldDevMain,
		"_buckets: [forge.Bucket] = []", `_buckets = [forge.Bucket {name = "uploads", runtime = _minio}]`, 1))
	if d := forUpgrade(cfg, dir); d.NoObjectStorage {
		t.Fatal("forUpgrade after the first bucket still drops MinIO")
	}
	off, _ := cfg.Features.Pin(config.FeatureObservability, false)
	cfg.Features = off
	if d := forUpgrade(cfg, dir); !d.NoObservability {
		t.Fatal("forUpgrade with observability pinned off still renders the telemetry services")
	}
}

// TestScaffoldComposeCarriesOnlyWhatTheProjectUses scaffolds the two shapes a
// backend that serves an API takes — observability on (derived) and pinned
// off — and checks the compose file and the dev env agree on what runs.
func TestScaffoldComposeCarriesOnlyWhatTheProjectUses(t *testing.T) {
	testkit.Slow(t, "scaffolds two projects")
	telemetry := []string{"clickstack", "otel-forwarder", "profiles-schema", "otel-profiles", "alertmanager"}
	for _, tc := range []struct {
		name          string
		observability bool
	}{{"observability on", true}, {"observability off", false}} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "ranger")
			g := NewProjectGenerator("ranger", root, "example.com/ranger")
			g.ServiceName = "api"
			if !tc.observability {
				off, ok := g.Features.Pin(config.FeatureObservability, false)
				if !ok {
					t.Fatal("cannot pin observability off")
				}
				g.Features = off
			}
			if err := g.Generate(); err != nil {
				t.Fatalf("Generate: %v", err)
			}
			raw := readFile(t, filepath.Join(root, "docker-compose.yml"))
			var cf struct {
				Services map[string]any `yaml:"services"`
				Volumes  map[string]any `yaml:"volumes"`
			}
			if err := yaml.Unmarshal([]byte(raw), &cf); err != nil {
				t.Fatalf("docker-compose.yml is not YAML: %v\n%s", err, raw)
			}
			for _, svc := range []string{"postgres", "app", "app-debug"} {
				if _, ok := cf.Services[svc]; !ok {
					t.Errorf("compose lacks %s", svc)
				}
			}
			for _, svc := range []string{"idp", "idp-db", "minio", "mailpit", "valkey"} {
				if _, ok := cf.Services[svc]; ok {
					t.Errorf("a backend with no users, buckets or stores is handed %s", svc)
				}
			}
			for _, svc := range telemetry {
				if _, ok := cf.Services[svc]; ok != tc.observability {
					t.Errorf("compose has %s = %v, want %v (observability %v)", svc, ok, tc.observability, tc.observability)
				}
			}
			for _, vol := range []string{"minio_data", "mailpit_data", "valkey_data"} {
				if _, ok := cf.Volumes[vol]; ok {
					t.Errorf("compose declares volume %s for a service it does not carry", vol)
				}
			}
			if got := strings.Contains(raw, "clickstack"); got != tc.observability {
				t.Errorf("compose mentions clickstack = %v, want %v", got, tc.observability)
			}

			devMain := readFile(t, filepath.Join(root, "deploy", "kcl", "dev", "main.k"))
			want := "\n_observability = True\n"
			if !tc.observability {
				want = "\n_observability = False\n"
			}
			if !strings.Contains(devMain, want) {
				t.Errorf("dev/main.k does not scaffold %q, so `forge env up` would bind services compose lacks", strings.TrimSpace(want))
			}
		})
	}
}
