package conventions

import (
	"regexp"
	"slices"

	"github.com/reliant-labs/forge/pkg/observe/genai"
)

// ContentVersion is the content key table's version. It moves whenever
// ContentKeys or the tool-span rule changes which attribute is content, so a
// collector generated from an older table can say which one it runs.
const ContentVersion = 1

// VercelAI is the Vercel AI SDK's telemetry (ai.*). Its content keys are
// stripped or captured, but no Rules row normalises its metadata yet.
const VercelAI = "vercel-ai"

// Category is which content switch an attribute falls under
// (forge.Observability.genai_content.messages or .tool_io).
type Category string

const (
	// CategoryMessages is prompts, system instructions and completions.
	CategoryMessages Category = "messages"
	// CategoryToolIO is tool arguments and tool results.
	CategoryToolIO Category = "tool_io"
)

// ContentKey is one row of the content table: an anchored RE2 pattern over
// attribute keys, the convention that emits it and its category off a tool
// span (ContentCategory).
//
// The pattern spells a literal dot as [.], never \., so it holds no
// backslash or quote: the same string is valid RE2 in Go, in a KCL or YAML
// single-quoted string and inside an OTTL string literal, whose unquoting
// (Go's strconv.Unquote) rejects \. as an invalid escape.
type ContentKey struct {
	// Pattern is the anchored RE2 pattern a content attribute key matches.
	Pattern string
	// Convention is the convention that emits it (GenAI, OpenInference, ...).
	Convention string
	// Category is the key's category on a span that is not a tool span.
	Category Category
	// Unverified marks a name forge could not check against the
	// convention's own source; Note says what.
	Unverified bool
	// Note explains the row where its pattern alone does not.
	Note string
}

// ContentKeys is the table of every attribute that carries GenAI content,
// by convention. The hosted gateway deletes every match unless the env's
// declared genai_content switch for its category is on (fail closed), and
// strips every match unconditionally where content is never captured.
func ContentKeys() []ContentKey {
	m, t := CategoryMessages, CategoryToolIO
	return []ContentKey{
		{Pattern: `^gen_ai[.]input[.]messages$`, Convention: GenAI, Category: m},
		{Pattern: `^gen_ai[.]output[.]messages$`, Convention: GenAI, Category: m},
		{Pattern: `^gen_ai[.]system_instructions$`, Convention: GenAI, Category: m},
		{Pattern: `^gen_ai[.]prompt$`, Convention: GenAI, Category: m,
			Note: "deprecated: the gen_ai.content.prompt event's attribute"},
		{Pattern: `^gen_ai[.]completion$`, Convention: GenAI, Category: m,
			Note: "deprecated: the gen_ai.content.completion event's attribute"},
		{Pattern: `^gen_ai[.]tool[.]call[.]arguments$`, Convention: GenAI, Category: t},
		{Pattern: `^gen_ai[.]tool[.]call[.]result$`, Convention: GenAI, Category: t},

		{Pattern: `^llm[.]input_messages[.]`, Convention: OpenInference, Category: m},
		{Pattern: `^llm[.]output_messages[.]`, Convention: OpenInference, Category: m},
		{Pattern: `^input[.]value$`, Convention: OpenInference, Category: m},
		{Pattern: `^output[.]value$`, Convention: OpenInference, Category: m},
		{Pattern: `^llm[.]prompts([.]|$)`, Convention: OpenInference, Category: m,
			Note: "llm.prompts, a string list, or flattened as llm.prompts.<i>"},
		{Pattern: `^llm[.]prompt_template[.](template|variables)$`, Convention: OpenInference, Category: m},
		{Pattern: `^retrieval[.]documents[.]`, Convention: OpenInference, Category: m},
		{Pattern: `^reranker[.](input|output)_documents[.]`, Convention: OpenInference, Category: m},
		{Pattern: `^embedding[.]embeddings[.][0-9]+[.]embedding[.]text$`, Convention: OpenInference, Category: m},

		{Pattern: `^gen_ai[.]prompt[.][0-9]+[.]`, Convention: OpenLLMetry, Category: m,
			Note: "gen_ai.prompt.<i>.role/content; indexed so the GenAI gen_ai.prompt.name (a template name) is not content"},
		{Pattern: `^gen_ai[.]completion[.][0-9]+[.]`, Convention: OpenLLMetry, Category: m},
		{Pattern: `^traceloop[.]entity[.]input$`, Convention: OpenLLMetry, Category: m},
		{Pattern: `^traceloop[.]entity[.]output$`, Convention: OpenLLMetry, Category: m},

		{Pattern: `^langfuse[.]observation[.]input$`, Convention: Langfuse, Category: m, Unverified: true,
			Note: "from Langfuse's OpenTelemetry property mapping docs; not checked against its source"},
		{Pattern: `^langfuse[.]observation[.]output$`, Convention: Langfuse, Category: m, Unverified: true,
			Note: "as langfuse.observation.input"},
		{Pattern: `^langfuse[.]trace[.]input$`, Convention: Langfuse, Category: m, Unverified: true,
			Note: "as langfuse.observation.input"},
		{Pattern: `^langfuse[.]trace[.]output$`, Convention: Langfuse, Category: m, Unverified: true,
			Note: "as langfuse.observation.input"},

		{Pattern: `^ai[.]prompt([.]messages)?$`, Convention: VercelAI, Category: m},
		{Pattern: `^ai[.]response[.](text|object|toolCalls)$`, Convention: VercelAI, Category: m},
		{Pattern: `^ai[.]toolCall[.](args|result)$`, Convention: VercelAI, Category: t},
	}
}

var contentRes = func() []*regexp.Regexp {
	keys := ContentKeys()
	out := make([]*regexp.Regexp, len(keys))
	for i, k := range keys {
		out[i] = regexp.MustCompile(k.Pattern)
	}
	return out
}()

// IsToolSpan reports whether a span is a tool call, given its normalised
// gen_ai.operation.name.
func IsToolSpan(operationName string) bool { return operationName == genai.OpExecuteTool }

// ContentCategory classifies one attribute key: ok is false when the key is
// not content. On a tool span (IsToolSpan, after normalisation) EVERY
// content key is CategoryToolIO: there input.value, traceloop.entity.input,
// langfuse.observation.output and the rest are a tool's arguments and
// result. Elsewhere a key has its table category. A key two rows match takes
// the first.
func ContentCategory(key string, isToolSpan bool) (cat Category, ok bool) {
	for i, re := range contentRes {
		if re.MatchString(key) {
			if isToolSpan {
				return CategoryToolIO, true
			}
			return ContentKeys()[i].Category, true
		}
	}
	return "", false
}

// ContentKeyPatterns is the table's patterns of one category, in table
// order, without duplicates.
func ContentKeyPatterns(cat Category) []string {
	var out []string
	for _, k := range ContentKeys() {
		if k.Category == cat && !slices.Contains(out, k.Pattern) {
			out = append(out, k.Pattern)
		}
	}
	return out
}

// ContentStripOTTL is one stock transform-processor statement per content
// key pattern, deleting every match unconditionally:
//
//	delete_matching_keys(attributes, "^gen_ai[.]input[.]messages$")
//
// They are valid in the span, spanevent and log contexts, and hold no single
// quote or backslash, so they embed in KCL or YAML single-quoted strings as
// is.
func ContentStripOTTL() []string {
	keys := ContentKeys()
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, "delete_matching_keys(attributes, "+lit(k.Pattern)+")")
	}
	return out
}

// KeepContent is the reference semantics of the two switches over one
// span's attributes: a copy without every content key whose category is off.
// The span is a tool span when its gen_ai.operation.name says so. Sampling,
// redaction and truncation are the gateway's and are not modelled here; the
// golden vectors (ContentVectors) pin this function.
func KeepContent(attrs map[string]string, messages, toolIO bool) map[string]string {
	tool := IsToolSpan(attrs[genai.AttrOperationName])
	out := make(map[string]string, len(attrs))
	for k, v := range attrs {
		if cat, ok := ContentCategory(k, tool); ok {
			if (cat == CategoryMessages && !messages) || (cat == CategoryToolIO && !toolIO) {
				continue
			}
		}
		out[k] = v
	}
	return out
}
