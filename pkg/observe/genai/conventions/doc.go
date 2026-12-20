// Package conventions maps the other LLM span conventions onto the
// canonical attributes of package genai (the OpenTelemetry GenAI semantic
// conventions plus forge.ai.*), so every reader — the AI hub, release
// health, the trace view — reads one shape whatever SDK emitted the span.
//
// The mapping is data: Rules, an ordered table. It is applied at INGEST, by
// the collector, never at query time:
//
//   - OTTL compiles the table into transform-processor statements. The
//     hosted gateway runs them (control-plane's transform/genai_normalize),
//     and forge's KCL module carries the same list as
//     forge.GENAI_NORMALIZE_SPAN_STATEMENTS (kcl/genai_normalize_gen.k), so
//     the collector config is generated from this table, never hand-copied.
//   - NormalizeAttributes applies the table to typed OTLP attributes in Go.
//     It is the reference semantics the golden vectors (TypedVectors) pin;
//     a consumer running the OTTL statements proves its collector agrees by
//     feeding it those same int64 token counts and float64 costs. Normalize
//     and Vectors remain available for legacy string-only callers.
//
// # Additive, never destructive
//
// A rule adds a canonical key only when the span does not carry it already.
// Nothing is overwritten, renamed or deleted: the original attributes stay,
// so a customer's own queries over OpenInference or OpenLLMetry names keep
// working, and a span that already carries a canonical key keeps its value.
// Every normalised span also gets genai.AttrConvention, naming the
// convention it arrived in.
//
// # Conventions read
//
//   - genai: the OpenTelemetry GenAI conventions, including the names they
//     renamed (gen_ai.system, gen_ai.usage.prompt_tokens, ...) and the draft
//     spellings of the cache and reasoning token counts.
//   - openinference: Arize's OpenInference (openinference.span.kind, llm.*,
//     session.id, agent.name, tool.name, graph.node.id).
//   - openllmetry: Traceloop's OpenLLMetry (traceloop.*, llm.request.type,
//     and the older gen_ai.* names it still emits).
//   - langfuse: the Langfuse SDKs' attributes (langfuse.observation.type,
//     .model.name, .usage_details, .cost_details, langfuse.trace.name,
//     session.id, and the older langfuse.session.id and langfuse.user.id).
//     Usage and cost arrive as one JSON-object string each; a Rule.JSON
//     source reads a number out of it (OTTL's ParseJSON), as an int64 token
//     count or a float64 cost. Inclusive token totals add the exclusive cache
//     and reasoning details to input/output; unknown usage categories or
//     nonnumeric details leave the affected totals unset rather than partial.
//
// A convention's generic keys (session.id, user.id, agent.name, tool.name)
// are mapped only on a span already identified as that convention, so a
// browser span's session.id never becomes a conversation id. Langfuse's
// namespaced trace keys (langfuse.trace.name, langfuse.session.id,
// langfuse.user.id) are read on any span some convention identified,
// because Langfuse propagates them onto the spans other instrumentations
// start under its trace; never on a span no convention identified.
//
// Names forge could not verify against the convention's own source are
// marked Rule.Unverified, with what is unverified in Rule.Note.
//
// # Content
//
// Message content is never normalised: Rules map metadata only. Which
// attributes ARE content is a second table, ContentKeys: anchored RE2 key
// patterns per convention (genai, openinference, openllmetry, langfuse,
// vercel-ai), each in a Category, messages or tool_io. On a tool span every
// content key is tool I/O (ContentCategory). The hosted gateway enforces it:
// content is OFF by default, kept only for an env that declared
// forge.Observability.genai_content, and stripped unconditionally where it is
// never captured. forge's KCL module carries the table as
// forge.GENAI_CONTENT_* (kcl/genai_content_gen.k), and ContentVectors pin
// what a span keeps under each combination of the two switches (KeepContent).
//
// # Not here yet
//
// Reassembling indexed message lists (llm.input_messages.<i>.*) into one
// document needs a custom OTTL function; the gateway carries each indexed
// key as its own captured item. Langfuse's prompt
// (langfuse.observation.prompt.name and .version), langfuse.release and
// langfuse.environment stay as they are: a prompt version becomes a change
// marker in a later phase, and the ingest token, not the span, decides the
// environment. A Langfuse agent or tool observation's name is the span's
// name, which no rule reads yet, and a Langfuse trace gets no
// forge.ai.run.id. The Vercel AI SDK's ai.* metadata attributes are later
// rows of Rules: today only its content keys are known.
package conventions
