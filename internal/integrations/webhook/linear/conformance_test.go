// Copyright (c) 2025 Reliant Labs
package linear

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	gojsonschema "github.com/google/jsonschema-go/jsonschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/catalog"
)

// Every fixture's emitted data validates against the data schema its event's
// trigger declares in the shipped manifest (closed objects at every level),
// every declared property is produced by some fixture of some event, every declared event
// is emitted by some fixture, and every emitted attribute is declared.
func TestEmittedDataConformsToTheManifest(t *testing.T) {
	schemas := map[string]map[string]any{}
	attrs := map[string]map[string]bool{}
	for _, m := range catalog.MustBuiltin().Manifests() {
		if m.GetId() != ProviderID {
			continue
		}
		for _, tr := range m.GetTriggers() {
			for _, ev := range tr.GetEvents() {
				schemas[ev] = tr.GetData().AsMap()
				attrs[ev] = map[string]bool{}
				for _, a := range tr.GetAttributes() {
					attrs[ev][a.GetName()] = true
				}
			}
		}
	}
	require.Len(t, schemas, 6)

	files, err := filepath.Glob(filepath.Join("testdata", "*.json"))
	require.NoError(t, err)
	produced := map[string]bool{}
	emitted := map[string]bool{}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".json")
		p, err := Parse(fixture(t, name))
		require.NoError(t, err, name)
		for _, ev := range p.Events {
			emitted[ev.Type] = true
			raw, ok := schemas[ev.Type]
			require.True(t, ok, "%s emits %q, which no trigger declares", name, ev.Type)
			b, err := json.Marshal(raw)
			require.NoError(t, err)
			var s gojsonschema.Schema
			require.NoError(t, json.Unmarshal(b, &s))
			resolved, err := s.Resolve(nil)
			require.NoError(t, err)
			var data any
			require.NoError(t, json.Unmarshal(mustJSON(t, ev.Data), &data))
			assert.NoError(t, resolved.Validate(data), "%s: %s", name, ev.Type)
			collect("", data, produced)

			// Closed: an undeclared key must fail, or the check proves nothing.
			data.(map[string]any)["zz_undeclared"] = true
			assert.Error(t, resolved.Validate(data), "%s accepts an undeclared key", ev.Type)

			for k := range ev.Attributes {
				assert.True(t, attrs[ev.Type][k], "%s: attribute %q is not declared", ev.Type, k)
			}
			for k := range attrs[ev.Type] {
				_, ok := ev.Attributes[k]
				assert.True(t, ok, "%s: declared attribute %q is not always set", ev.Type, k)
			}
		}
	}
	for ev := range schemas {
		assert.True(t, emitted[ev], "no fixture emits %s", ev)
	}
	var missing []string
	// A property is covered when any event that declares it produces it: the
	// issue schema is shared, and no single update changes every field.
	for _, raw := range schemas {
		declared := map[string]bool{}
		collectSchema("", raw, declared)
		for p := range declared {
			if !produced[p] && !slices.Contains(missing, p) {
				missing = append(missing, p)
			}
		}
	}
	sort.Strings(missing)
	assert.Empty(t, missing, "declared data properties no fixture produces")
}

func collect(prefix string, v any, out map[string]bool) {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			out[prefix+"."+k] = true
			collect(prefix+"."+k, val, out)
		}
	case []any:
		for _, e := range t {
			collect(prefix+"[]", e, out)
		}
	}
}

func collectSchema(prefix string, schema map[string]any, out map[string]bool) {
	if props, ok := schema["properties"].(map[string]any); ok {
		for k, v := range props {
			out[prefix+"."+k] = true
			if sub, ok := v.(map[string]any); ok {
				collectSchema(prefix+"."+k, sub, out)
			}
		}
	}
	if items, ok := schema["items"].(map[string]any); ok {
		collectSchema(prefix+"[]", items, out)
	}
}
