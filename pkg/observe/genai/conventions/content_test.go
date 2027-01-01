package conventions

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every pattern is anchored RE2 and needs no escaping in KCL, YAML or an
// OTTL string literal (strconv.Unquote rejects \.).
func TestContentKeysAreAnchoredAndNeedNoEscaping(t *testing.T) {
	seen := map[string]bool{}
	for _, k := range ContentKeys() {
		if _, err := regexp.Compile(k.Pattern); err != nil {
			t.Errorf("%q: %v", k.Pattern, err)
		}
		if !strings.HasPrefix(k.Pattern, "^") {
			t.Errorf("%q is not anchored at the start", k.Pattern)
		}
		if strings.ContainsAny(k.Pattern, "\\'\"") {
			t.Errorf("%q holds a backslash or quote", k.Pattern)
		}
		if seen[k.Pattern] {
			t.Errorf("%q is in the table twice", k.Pattern)
		}
		seen[k.Pattern] = true
		if k.Category != CategoryMessages && k.Category != CategoryToolIO {
			t.Errorf("%q has category %q", k.Pattern, k.Category)
		}
		if k.Convention == "" || (k.Unverified && k.Note == "") {
			t.Errorf("%q needs a convention, and a note when unverified", k.Pattern)
		}
	}
}

func TestContentCategory(t *testing.T) {
	for _, tc := range []struct {
		key  string
		tool bool
		want Category
		ok   bool
	}{
		{"gen_ai.input.messages", false, CategoryMessages, true},
		{"gen_ai.tool.call.arguments", false, CategoryToolIO, true},
		{"input.value", false, CategoryMessages, true},
		{"input.value", true, CategoryToolIO, true},
		{"traceloop.entity.output", true, CategoryToolIO, true},
		{"llm.input_messages.3.message.content", false, CategoryMessages, true},
		{"gen_ai.prompt.0.content", false, CategoryMessages, true},
		{"ai.toolCall.args", false, CategoryToolIO, true},
		// Metadata, never content.
		{"gen_ai.prompt.name", false, "", false},
		{"gen_ai.tool.name", true, "", false},
		{"llm.prompt_template.version", false, "", false},
		{"input.mime_type", false, "", false},
		{"gen_ai.input.messagesX", false, "", false},
		{"xgen_ai.input.messages", false, "", false},
	} {
		got, ok := ContentCategory(tc.key, tc.tool)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ContentCategory(%q, tool=%v) = %q, %v; want %q, %v", tc.key, tc.tool, got, ok, tc.want, tc.ok)
		}
	}
}

func TestContentVectors(t *testing.T) {
	vs := ContentVectors()
	conventions := map[string]bool{}
	for _, v := range vs {
		conventions[v.Convention] = true
		for _, c := range []struct {
			name             string
			messages, toolIO bool
			want             map[string]string
		}{
			{"off", false, false, v.Want.Off},
			{"messages", true, false, v.Want.Messages},
			{"tool_io", false, true, v.Want.ToolIO},
			{"both", true, true, v.Want.Both},
		} {
			if got := KeepContent(v.Input, c.messages, c.toolIO); !maps.Equal(got, c.want) {
				t.Errorf("%s [%s]:\n got %v\nwant %v", v.Name, c.name, got, c.want)
			}
		}
		if !maps.Equal(v.Want.Both, v.Input) {
			t.Errorf("%s: both switches on must keep every attribute", v.Name)
		}
		if maps.Equal(v.Want.Off, v.Input) {
			t.Errorf("%s: the vector carries no content", v.Name)
		}
	}
	for _, c := range []string{GenAI, OpenInference, OpenLLMetry, Langfuse, VercelAI} {
		if !conventions[c] {
			t.Errorf("no content vector for %s", c)
		}
	}
	// Every row is exercised by some vector.
	for _, k := range ContentKeys() {
		re := regexp.MustCompile(k.Pattern)
		hit := false
		for _, v := range vs {
			for key := range v.Input {
				hit = hit || re.MatchString(key)
			}
		}
		if !hit {
			t.Errorf("no content vector exercises %q", k.Pattern)
		}
	}
}

func TestContentStripOTTL(t *testing.T) {
	stmts := ContentStripOTTL()
	if len(stmts) != len(ContentKeys()) {
		t.Fatalf("%d statements for %d keys", len(stmts), len(ContentKeys()))
	}
	if stmts[0] != `delete_matching_keys(attributes, "^gen_ai[.]input[.]messages$")` {
		t.Errorf("first statement %s", stmts[0])
	}
	for _, s := range stmts {
		if strings.ContainsAny(s, `'\`) {
			t.Errorf("statement holds a quote or backslash: %s", s)
		}
	}
}

// kcl/genai_content_gen.k is the content table for the KCL module.
// `go test ./pkg/observe/genai/conventions -run TestKCLContent -update`
// rewrites it.
func TestKCLContentMatchesTheTable(t *testing.T) {
	path := filepath.Join("..", "..", "..", "..", "kcl", "genai_content_gen.k")
	want := kclContentFile()
	if *update {
		if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Errorf("%s is stale: run go test ./pkg/observe/genai/conventions -run TestKCLContent -update", path)
	}
}
