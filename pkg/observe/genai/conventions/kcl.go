package conventions

import (
	"fmt"
	"strings"
)

// kclFile is kcl/genai_normalize_gen.k: OTTL() as a KCL list, so a collector
// config written in KCL reads forge.GENAI_NORMALIZE_SPAN_STATEMENTS instead
// of a copy of this table.
func kclFile() string {
	var b strings.Builder
	b.WriteString(`# GENERATED from pkg/observe/genai/conventions. DO NOT EDIT.
# Regenerate: go test ./pkg/observe/genai/conventions -run TestKCLStatements -update
#
# The LLM span conventions (OpenInference, OpenLLMetry, Langfuse, the GenAI
# names the OpenTelemetry conventions renamed) normalised onto forge's canonical
# gen_ai.* and forge.ai.* keys, as transform-processor statements for a span
# context. Each statement only ADDS a canonical key the span lacks; nothing is
# overwritten or deleted. Run them with error_mode = "ignore":
#
#     "transform/genai_normalize" = {
#         error_mode = "ignore"
#         trace_statements = [{context = "span", statements = forge.GENAI_NORMALIZE_SPAN_STATEMENTS}]
#     }
#
# GENAI_NORMALIZE_VERSION is the table's version (conventions.Version).

`)
	fmt.Fprintf(&b, "GENAI_NORMALIZE_VERSION: int = %d\n\n", Version)
	b.WriteString("GENAI_NORMALIZE_SPAN_STATEMENTS: [str] = [\n")
	for _, s := range OTTL() {
		fmt.Fprintf(&b, "    '%s'\n", s)
	}
	b.WriteString("]\n")
	return b.String()
}

// kclContentFile is kcl/genai_content_gen.k: the content key table as KCL
// lists, so a collector config written in KCL reads
// forge.GENAI_CONTENT_* instead of a copy of ContentKeys.
func kclContentFile() string {
	var b strings.Builder
	b.WriteString(`# GENERATED from pkg/observe/genai/conventions. DO NOT EDIT.
# Regenerate: go test ./pkg/observe/genai/conventions -run TestKCLContent -update
#
# The attribute keys that carry GenAI content (prompts, completions, tool
# arguments and results) in every convention forge reads, as anchored RE2
# patterns. A literal dot is [.], so no pattern holds a backslash or quote:
# each embeds as is in KCL, YAML and an OTTL string literal.
#
# GENAI_CONTENT_MESSAGES_KEY_PATTERNS and GENAI_CONTENT_TOOL_IO_KEY_PATTERNS
# are the two switches' keys (forge.Observability.genai_content.messages and
# .tool_io). On a tool span (gen_ai.operation.name == "execute_tool") EVERY
# content key is tool I/O (conventions.ContentCategory).
#
# GENAI_CONTENT_STRIP_STATEMENTS deletes every content key unconditionally,
# for a pipeline that never captures content (span, spanevent or log
# context):
#
#     "transform/genai_content_strip" = {
#         error_mode = "ignore"
#         trace_statements = [{context = "span", statements = forge.GENAI_CONTENT_STRIP_STATEMENTS}]
#     }
#
# GENAI_CONTENT_VERSION is the table's version (conventions.ContentVersion).

`)
	fmt.Fprintf(&b, "GENAI_CONTENT_VERSION: int = %d\n\n", ContentVersion)
	list := func(name string, items []string) {
		fmt.Fprintf(&b, "%s: [str] = [\n", name)
		for _, s := range items {
			fmt.Fprintf(&b, "    '%s'\n", s)
		}
		b.WriteString("]\n")
	}
	list("GENAI_CONTENT_MESSAGES_KEY_PATTERNS", ContentKeyPatterns(CategoryMessages))
	b.WriteString("\n")
	list("GENAI_CONTENT_TOOL_IO_KEY_PATTERNS", ContentKeyPatterns(CategoryToolIO))
	b.WriteString("\n")
	list("GENAI_CONTENT_STRIP_STATEMENTS", ContentStripOTTL())
	return b.String()
}
