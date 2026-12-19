package kcl

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	kclgo "kcl-lang.io/kcl-go"

	"github.com/reliant-labs/forge/pkg/observe/genai/conventions"
)

// TestGenAIContentPatternsEvaluate: genai_content_gen.k is valid KCL, and
// what a config reads from forge.GENAI_CONTENT_* is exactly the content
// table's patterns and strip statements, byte for byte (no KCL string
// escaping alters them).
func TestGenAIContentPatternsEvaluate(t *testing.T) {
	// The native runtime reads the file outside the test process's view;
	// reading it here keys Go's test cache on it.
	if _, err := os.ReadFile("genai_content_gen.k"); err != nil {
		t.Fatal(err)
	}
	res, err := kclgo.Run("genai_content_gen.k")
	if err != nil {
		t.Fatalf("evaluate genai_content_gen.k: %v", err)
	}
	var out struct {
		Version  int      `json:"GENAI_CONTENT_VERSION"`
		Messages []string `json:"GENAI_CONTENT_MESSAGES_KEY_PATTERNS"`
		ToolIO   []string `json:"GENAI_CONTENT_TOOL_IO_KEY_PATTERNS"`
		Strip    []string `json:"GENAI_CONTENT_STRIP_STATEMENTS"`
	}
	if err := json.Unmarshal([]byte(res.GetRawJsonResult()), &out); err != nil {
		t.Fatalf("decode: %v\n%s", err, res.GetRawJsonResult())
	}
	if out.Version != conventions.ContentVersion {
		t.Errorf("GENAI_CONTENT_VERSION = %d, want %d", out.Version, conventions.ContentVersion)
	}
	for name, c := range map[string]struct{ got, want []string }{
		"GENAI_CONTENT_MESSAGES_KEY_PATTERNS": {out.Messages, conventions.ContentKeyPatterns(conventions.CategoryMessages)},
		"GENAI_CONTENT_TOOL_IO_KEY_PATTERNS":  {out.ToolIO, conventions.ContentKeyPatterns(conventions.CategoryToolIO)},
		"GENAI_CONTENT_STRIP_STATEMENTS":      {out.Strip, conventions.ContentStripOTTL()},
	} {
		if len(c.want) == 0 || !slices.Equal(c.got, c.want) {
			t.Errorf("%s evaluates to\n%q\nwant\n%q", name, c.got, c.want)
		}
	}
}
