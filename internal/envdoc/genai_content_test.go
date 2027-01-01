package envdoc

import (
	"encoding/json"
	"strings"
	"testing"
)

// A declared genai_content takes GenAIContent's defaults: off unless a
// switch says on.
func TestGenAIContentTakesTheSchemaDefaults(t *testing.T) {
	dir := t.TempDir()
	writeDoc(t, dir, "prod.yaml", monitoringOnly+"  genai_content: {messages: \"on\", redact: ['sk-[A-Za-z0-9]+']}\n")
	o := loadOutput(t, dir, "prod")["observability"].(map[string]any)
	c, _ := o["genai_content"].(map[string]any)
	want := map[string]any{"messages": "on", "tool_io": "off", "sample": json.Number("1"),
		"max_attribute_bytes": json.Number("65536"), "retention_days": json.Number("14"), "redact": []any{"sk-[A-Za-z0-9]+"}}
	for k, v := range want {
		if got := c[k]; strings.TrimSpace(jsonOf(t, got)) != strings.TrimSpace(jsonOf(t, v)) {
			t.Errorf("genai_content.%s = %v, want %v", k, got, v)
		}
	}
	if _, ok := loadOutput(t, func() string { d := t.TempDir(); writeDoc(t, d, "prod.yaml", monitoringOnly); return d }(), "prod")["observability"].(map[string]any)["genai_content"]; ok {
		t.Error("an undeclared genai_content was filled in")
	}
}

func TestGenAIContentIsHeldToTheSchemaChecks(t *testing.T) {
	for _, bad := range []string{
		`{messages: "yes"}`, `{tool_io: true}`, `{sample: 0}`, `{sample: 1.5}`,
		`{max_attribute_bytes: 100}`, `{retention_days: 401}`, `{redact: [""]}`, `{redact: ["(?=x)"]}`,
	} {
		dir := t.TempDir()
		writeDoc(t, dir, "prod.yaml", monitoringOnly+"  genai_content: "+bad+"\n")
		if _, _, err := Load(dir, "prod", Options{}); err == nil || !strings.Contains(err.Error(), "genai_content") {
			t.Errorf("%s: Load err = %v, want a genai_content refusal", bad, err)
		}
	}
}
