package schema

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gojsonschema "github.com/google/jsonschema-go/jsonschema"

	"github.com/reliant-labs/reliant/internal/integrations/manifest"
)

// The checked-in schema files are generated; this fails when they are stale.
// Fix: go generate ./internal/integrations/manifest/schema (make
// generate-manifest-schema).
func TestPublishedSchemasAreCurrent(t *testing.T) {
	want, err := Generate(ProtoGoFile)
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range want {
		got, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("%s: %v (run go generate ./internal/integrations/manifest/schema)", name, err)
		}
		if !bytes.Equal(got, b) {
			t.Errorf("%s is stale: run go generate ./internal/integrations/manifest/schema (task generate:forge)", name)
		}
	}
}

func compile(t *testing.T) *gojsonschema.Resolved {
	t.Helper()
	b, err := os.ReadFile(ManifestFile)
	if err != nil {
		t.Fatal(err)
	}
	var s gojsonschema.Schema
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	r, err := s.Resolve(nil)
	if err != nil {
		t.Fatalf("the published schema does not resolve: %v", err)
	}
	return r
}

func validate(t *testing.T, r *gojsonschema.Resolved, doc []byte) error {
	t.Helper()
	var v any
	if err := json.Unmarshal(doc, &v); err != nil {
		t.Fatal(err)
	}
	return r.Validate(v)
}

// Every embedded manifest, assembled from its fragments, satisfies the
// published schema: the schema describes what the loader accepts.
func TestCatalogManifestsSatisfyTheSchema(t *testing.T) {
	r := compile(t)
	catalogDir := filepath.Join("..", "..", "catalog")
	files, err := filepath.Glob(filepath.Join(catalogDir, "*", "manifest.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no manifests under %s: %v", catalogDir, err)
	}
	for _, f := range files {
		rel, _ := filepath.Rel(catalogDir, f)
		doc, err := manifest.AssembledJSONDir(catalogDir, filepath.ToSlash(rel))
		if err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		if err := validate(t, r, doc); err != nil {
			t.Errorf("%s: %v", rel, err)
		}
	}
}

// The loader's mcp fixtures satisfy the schema too: an mcp block with a
// snapshot fragment, mcp_oauth with a tool probe, and a grant-only manifest.
func TestMcpFixturesSatisfyTheSchema(t *testing.T) {
	r := compile(t)
	dir := filepath.Join("..", "testdata", "mcp")
	for _, id := range []string{"attio", "google"} {
		doc, err := manifest.AssembledJSONDir(dir, id+"/manifest.yaml")
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if err := validate(t, r, doc); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
}

func TestSchemaRejectsWhatTheLoaderRejects(t *testing.T) {
	r := compile(t)
	const base = `{"id":"demo","version":1,"connection":{"base_url":"https://api.example.com"},
	  "actions":[{"id":"thing.get","placement":"server","request":{"method":"GET","path":"/x"}}]}`
	if err := validate(t, r, []byte(base)); err != nil {
		t.Fatalf("base manifest: %v", err)
	}
	const overrides = `{"id":"demo","version":1,"mcp":{"url":"https://x","include":["*"],"snapshot":[{"name":"t"}],
	  "tools":{"t":{"params":{"a[].content":{"from_attachment":{"param":"attachment_id","filename":"filename",
	  "mime_type":"mimeType","encoding":"base64url","max_bytes":26214400}}}}}},
	  "actions":[{"id":"a","placement":"server","tool":{"expose":true,"deprecated":"Use demo__b."}}]}`
	if err := validate(t, r, []byte(overrides)); err != nil {
		t.Fatalf("param overrides and tool.deprecated: %v", err)
	}
	cases := map[string]string{
		"unknown field":      `{"id":"demo","version":1,"bogus":1}`,
		"bad id":             `{"id":"Demo","version":1}`,
		"version 0":          `{"id":"demo","version":0}`,
		"bad placement":      `{"id":"demo","version":1,"actions":[{"id":"a","placement":"cloud"}]}`,
		"bad method":         `{"id":"demo","version":1,"actions":[{"id":"a","placement":"server","request":{"method":"FETCH","path":"/"}}]}`,
		"params not obj":     `{"id":"demo","version":1,"actions":[{"id":"a","placement":"server","params":{"type":"string"}}]}`,
		"two auth arms":      `{"id":"demo","version":1,"connection":{"auth":[{"basic":{},"delegated":{"broker":"b"}}]}}`,
		"trigger no events":  `{"id":"demo","version":1,"triggers":[{"id":"t","data":{"type":"object"}}]}`,
		"bad pkce":           `{"id":"demo","version":1,"connection":{"auth":[{"oauth2":{"pkce":"S512"}}]}}`,
		"bad keyword":        `{"id":"demo","version":1,"keywords":["Upper"]}`,
		"param_order set":    `{"id":"demo","version":1,"actions":[{"id":"a","placement":"server","param_order":["x"]}]}`,
		"action confirm":     `{"id":"demo","version":1,"actions":[{"id":"a","placement":"server","confirm":"mutating"}]}`,
		"mcp no url":         `{"id":"demo","version":1,"mcp":{"include":["*"],"snapshot":[{"name":"t"}]}}`,
		"mcp empty include":  `{"id":"demo","version":1,"mcp":{"url":"https://x","include":[],"snapshot":[{"name":"t"}]}}`,
		"mcp transport":      `{"id":"demo","version":1,"mcp":{"url":"https://x","include":["*"],"snapshot":[{"name":"t"}],"transport":"sse"}}`,
		"mcp confirm":        `{"id":"demo","version":1,"mcp":{"url":"https://x","include":["*"],"snapshot":[{"name":"t"}],"confirm":"sometimes"}}`,
		"mcp timeout":        `{"id":"demo","version":1,"mcp":{"url":"https://x","include":["*"],"snapshot":[{"name":"t"}],"timeout_seconds":121}}`,
		"override confirm":   `{"id":"demo","version":1,"mcp":{"url":"https://x","include":["*"],"snapshot":[{"name":"t"}],"tools":{"t":{"confirm":"mutating"}}}}`,
		"use no scopes":      `{"id":"demo","version":1,"connection":{"use":{"integration":"google","scopes":[]}}}`,
		"mcp_oauth resource": `{"id":"demo","version":1,"connection":{"auth":[{"mcp_oauth":{"resource":"maybe"}}]}}`,
		"mcp_oauth client":   `{"id":"demo","version":1,"connection":{"auth":[{"mcp_oauth":{"client_registration":["magic"]}}]}}`,
		"attachment encoding": `{"id":"demo","version":1,"mcp":{"url":"https://x","include":["*"],"snapshot":[{"name":"t"}],
		  "tools":{"t":{"params":{"a[].content":{"from_attachment":{"encoding":"hex"}}}}}}}`,
		"attachment param": `{"id":"demo","version":1,"mcp":{"url":"https://x","include":["*"],"snapshot":[{"name":"t"}],
		  "tools":{"t":{"params":{"a[].content":{"from_attachment":{"param":"file-id"}}}}}}}`,
		"attachment max_bytes": `{"id":"demo","version":1,"mcp":{"url":"https://x","include":["*"],"snapshot":[{"name":"t"}],
		  "tools":{"t":{"params":{"a[].content":{"from_attachment":{"max_bytes":26214401}}}}}}}`,
		"deprecated too long": `{"id":"demo","version":1,"actions":[{"id":"a","placement":"server","tool":{"expose":true,"deprecated":"` + strings.Repeat("x", manifest.MaxToolDeprecated+1) + `"}}]}`,
	}
	for name, doc := range cases {
		if err := validate(t, r, []byte(doc)); err == nil {
			t.Errorf("%s: the schema accepted %s", name, strings.Join(strings.Fields(doc), " "))
		}
	}
}
