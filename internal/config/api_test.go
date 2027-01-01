package config

import (
	"strings"
	"testing"
)

// TestAPIConfigRoundTrip verifies the new api: block parses correctly
// under LoadProject and that an unknown sub-key (e.g. typo) is reported
// with a suggestion. This is a load-bearing sanity check: forge.yaml
// validation rides on the reflect walk picking up the APIConfig fields.
func TestAPIConfigRoundTrip(t *testing.T) {
	data := []byte(`name: test
module_path: github.com/foo/bar
version: 0.1.0
api:
  openapi: true
  rest: false
`)
	cfg, err := LoadProject(data, "t.yaml")
	if err != nil {
		t.Fatalf("LoadProject: %v", err)
	}
	if !cfg.API.OpenAPI {
		t.Errorf("api.openapi = false, want true")
	}
	if cfg.API.REST {
		t.Errorf("api.rest = true, want false")
	}
}

// TestAPIConfigRejectsUnknownKey ensures a typo in an api: sub-field
// is caught by the unknown-keys walker so users get an actionable
// validation error rather than a silently-ignored setting.
func TestAPIConfigRejectsUnknownKey(t *testing.T) {
	data := []byte(`name: test
module_path: github.com/foo/bar
version: 0.1.0
api:
  openpi: true
`)
	_, err := LoadProject(data, "t.yaml")
	if err == nil {
		t.Fatal("expected validation error for unknown key 'openpi', got nil")
	}
	if !contains(err.Error(), "openpi") {
		t.Errorf("error should mention the unknown key 'openpi': %v", err)
	}
}

// api.proto_package is the override for the scaffolded service's proto
// package. Both forms — a fixed package and a {service} pattern — must load,
// and a value that is not a proto package must fail at load time, naming the
// key, rather than surface later as a buf parse error in a file forge wrote.
func TestAPIConfigProtoPackage(t *testing.T) {
	for _, ok := range []string{"controlplane.v1", "acme.{service}.v1", "{service}.v1"} {
		data := []byte("name: test\nmodule_path: github.com/foo/bar\napi:\n  proto_package: \"" + ok + "\"\n")
		cfg, err := LoadProject(data, "t.yaml")
		if err != nil {
			t.Fatalf("api.proto_package %q should load: %v", ok, err)
		}
		if cfg.API.ProtoPackage != ok {
			t.Errorf("api.proto_package = %q, want %q", cfg.API.ProtoPackage, ok)
		}
	}
	for _, bad := range []string{"control-plane.v1", "acme..v1", "acme.{svc}.v1", ".v1"} {
		data := []byte("name: test\nmodule_path: github.com/foo/bar\napi:\n  proto_package: \"" + bad + "\"\n")
		_, err := LoadProject(data, "t.yaml")
		if err == nil {
			t.Errorf("api.proto_package %q should be rejected", bad)
			continue
		}
		if !contains(err.Error(), "api.proto_package") {
			t.Errorf("error for %q should name the key: %v", bad, err)
		}
	}
}

// api.openapi_specs declares the specs for protos outside proto/services/.
// A good list loads; each malformed entry fails the load naming its key; a
// list with openapi off loads with a warning (it is read only when on).
func TestAPIConfigOpenAPISpecs(t *testing.T) {
	const head = "name: test\nmodule_path: github.com/foo/bar\napi:\n"
	cfg, err := LoadProject([]byte(head+`  openapi: true
  openapi_specs:
    - name: engine
      path: proto/reliant/engine/v1
    - name: reliant
      path: proto/reliant/v1/
`), "t.yaml")
	if err != nil {
		t.Fatalf("LoadProject: %v", err)
	}
	want := []OpenAPISpec{{Name: "engine", Path: "proto/reliant/engine/v1"}, {Name: "reliant", Path: "proto/reliant/v1/"}}
	if len(cfg.API.OpenAPISpecs) != len(want) {
		t.Fatalf("api.openapi_specs = %+v, want %+v", cfg.API.OpenAPISpecs, want)
	}
	for i := range want {
		if cfg.API.OpenAPISpecs[i] != want[i] {
			t.Errorf("api.openapi_specs[%d] = %+v, want %+v", i, cfg.API.OpenAPISpecs[i], want[i])
		}
	}

	for _, tt := range []struct {
		name, specs, wantErr string
	}{
		{"missing name", "    - path: proto/a/v1\n", "api.openapi_specs[0].name is required"},
		{"name with a directory", "    - name: a/b\n      path: proto/a/v1\n", "is not a spec file name"},
		{"name with the extension", "    - name: a.yaml\n      path: proto/a/v1\n", "is not a spec file name"},
		{"duplicate name", "    - name: a\n      path: proto/a/v1\n    - name: a\n      path: proto/b/v1\n", "api.openapi_specs[1].name \"a\" is used by an earlier entry"},
		{"missing path", "    - name: a\n", "api.openapi_specs[0].path is required"},
		{"path outside the project", "    - name: a\n      path: ../other/proto\n", "is not a directory inside the project"},
		{"absolute path", "    - name: a\n      path: /proto/a\n", "is not a directory inside the project"},
		{"project root", "    - name: a\n      path: .\n", "is not a directory inside the project"},
		{"unknown key", "    - name: a\n      paht: proto/a/v1\n", "paht"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := LoadProject([]byte(head+"  openapi: true\n  openapi_specs:\n"+tt.specs), "t.yaml")
			if err == nil || !contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}

	var sink strings.Builder
	prev := SetConfigWarningSink(&sink)
	defer SetConfigWarningSink(prev)
	if _, err := LoadProject([]byte(head+"  openapi_specs:\n    - name: a\n      path: proto/a/v1\n"), "t.yaml"); err != nil {
		t.Fatalf("specs with openapi off must load: %v", err)
	}
	if !contains(sink.String(), "api.openapi is not true") {
		t.Errorf("specs with openapi off should warn, got %q", sink.String())
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
