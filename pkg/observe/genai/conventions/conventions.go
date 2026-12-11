package conventions

import "github.com/reliant-labs/forge/pkg/observe/genai"

// Version is the table's version. It moves whenever Rules changes what a
// span becomes, so a consumer that generated its collector config from an
// older table can say which one it runs.
const Version = 3

// The values of genai.AttrConvention.
const (
	// GenAI is the OpenTelemetry GenAI conventions, forge's own.
	GenAI = "genai"
	// OpenInference is Arize's OpenInference.
	OpenInference = "openinference"
	// OpenLLMetry is Traceloop's OpenLLMetry.
	OpenLLMetry = "openllmetry"
	// Langfuse is the Langfuse SDKs' OpenTelemetry attributes (langfuse.*).
	Langfuse = "langfuse"
)

// TraceID is the Rule.Copy source that means the span's trace id (lowercase
// hex) rather than an attribute.
const TraceID = "$trace_id"

// Cond is one condition on a span attribute: present, when Equals is empty,
// else equal to Equals.
type Cond struct {
	Key    string
	Equals string
}

// Number is the OTLP type a JSONNumber is set as.
type Number string

const (
	// NumberInt sets an int64, the number truncated toward zero (OTTL's
	// Int): a token count.
	NumberInt Number = "int"
	// NumberDouble sets a float64 (OTTL's Double): a cost.
	NumberDouble Number = "double"
)

// JSONNumber is a rule source inside a string attribute that holds a JSON
// object: the member Key of the object in Attr, which must be a JSON number.
// A rule with this source applies only when Attr is a string that parses as
// a JSON object whose member Key is a number; anything else (no attribute,
// invalid JSON, a missing member, a string or null member) leaves the span
// as it is.
type JSONNumber struct {
	// Attr is the string attribute holding the JSON object.
	Attr string
	// Key is the object's member the rule reads.
	Key string
	// As is the type the number is set as.
	As Number
	// Add names optional numeric members added before conversion. A present
	// non-number prevents the rule from applying.
	Add []string
	// OnlyKeys, when set, rejects objects with any other member: an unknown
	// exclusive usage category could otherwise make a reconstructed total partial.
	OnlyKeys []string
}

// Rule adds one canonical attribute. It applies when the span does not carry
// Set yet and every When condition holds; it then copies the value of the
// attribute Copy (and applies only when Copy is present), reads the number
// JSON names, or sets the constant Value. Exactly one of Copy, JSON and
// Value is set.
//
// A reader that interprets Rules itself (rather than through OTTL or
// NormalizeAttributes) must honour JSON: a rule with JSON set has neither
// Copy nor Value, so a reader that knows only those two adds nothing for it.
type Rule struct {
	// Set is the canonical key the rule adds.
	Set string
	// Copy is the source attribute, or TraceID.
	Copy string
	// JSON is the source when it is a number inside a JSON-object string
	// attribute (Langfuse's usage_details and cost_details).
	JSON *JSONNumber
	// Value is the constant the rule sets.
	Value string
	// When are the conditions, all of which must hold.
	When []Cond
	// Unverified marks a source name forge could not check against the
	// convention's own source; Note says what.
	Unverified bool
	// Note explains the rule where its name alone does not.
	Note string
}

// The attribute names this table reads, by convention. Only those the rules
// below use are named.
const (
	oiSpanKind          = "openinference.span.kind"
	oiModelName         = "llm.model_name"
	oiRequestModelName  = "llm.request.model_name"
	oiResponseModelName = "llm.response.model_name"
	oiProvider          = "llm.provider"
	oiSystem            = "llm.system"
	oiTokensPrompt      = "llm.token_count.prompt"
	oiTokensCompletion  = "llm.token_count.completion"
	oiTokensCacheRead   = "llm.token_count.prompt_details.cache_read"
	oiTokensCacheWrite  = "llm.token_count.prompt_details.cache_write"
	oiTokensReasoning   = "llm.token_count.completion_details.reasoning"
	oiCostTotal         = "llm.cost.total"
	oiSessionID         = "session.id"
	oiAgentName         = "agent.name"
	oiToolName          = "tool.name"
	oiToolCallID        = "tool_call.id"
	oiGraphNodeID       = "graph.node.id"

	tlSpanKind     = "traceloop.span.kind"
	tlEntityName   = "traceloop.entity.name"
	tlWorkflowName = "traceloop.workflow.name"
	tlRequestType  = "llm.request.type"
	tlReasoning    = "llm.usage.reasoning_tokens"
	tlAssocSession = "traceloop.association.properties.session_id"
	tlAssocUser    = "traceloop.association.properties.user_id"

	// Langfuse's LangfuseOtelSpanAttributes (langfuse-python
	// langfuse/_client/attributes.py, langfuse-js packages/core
	// src/constants.ts). The SDKs send the trace's session and user as the
	// generic session.id and user.id; langfuse.session.id and
	// langfuse.user.id are the names Langfuse documented first and still
	// reads (the JS SDK's TRACE_COMPAT_* names).
	lfObservationType = "langfuse.observation.type"
	lfModelName       = "langfuse.observation.model.name"
	lfUsageDetails    = "langfuse.observation.usage_details"
	lfCostDetails     = "langfuse.observation.cost_details"
	lfTraceName       = "langfuse.trace.name"
	lfSessionID       = "session.id"
	lfCompatSessionID = "langfuse.session.id"
	lfCompatUserID    = "langfuse.user.id"

	// The GenAI conventions' renamed and draft names.
	gaPromptTokens     = "gen_ai.usage.prompt_tokens"
	gaCompletionTokens = "gen_ai.usage.completion_tokens"
	gaReasoningTokens  = "gen_ai.usage.reasoning_tokens"
	gaCacheWrite       = "gen_ai.usage.cache_write.input_tokens"
)

// Rules is the mapping, in the order it is applied. Order matters twice:
// the convention is detected first, from the span's original attributes, so
// the later rules can be confined to one convention; and of several sources
// for one key, the first present wins (every rule skips a key already set).
func Rules() []Rule {
	var r []Rule
	add := func(rs ...Rule) { r = append(r, rs...) }
	isOI := Cond{Key: genai.AttrConvention, Equals: OpenInference}
	isTL := Cond{Key: genai.AttrConvention, Equals: OpenLLMetry}
	isLF := Cond{Key: genai.AttrConvention, Equals: Langfuse}
	// isAI is any span a detection rule named: the condition for a
	// convention's own namespaced keys that other SDKs' spans carry too.
	isAI := Cond{Key: genai.AttrConvention}

	// 1. Which convention the span arrived in. OpenLLMetry and Langfuse
	// before GenAI: their spans carry gen_ai.* names too, and only their
	// own rows read their attributes. Langfuse after OpenInference and
	// OpenLLMetry: langfuse.observation.type is set only on the spans the
	// Langfuse SDK starts itself, so a span carrying both it and another
	// convention's kind is not one the Langfuse SDK described alone, and
	// the instrumentation's kind (with its richer rows) wins; the Langfuse
	// trace-level keys still apply to it (isAI rows below).
	add(
		detect(OpenInference, oiSpanKind),
		detect(OpenLLMetry, tlSpanKind),
		detect(OpenLLMetry, tlRequestType),
		detect(OpenLLMetry, tlWorkflowName),
		detect(Langfuse, lfObservationType),
		detect(GenAI, genai.AttrOperationName),
		detect(GenAI, genai.AttrProviderName),
		detect(GenAI, genai.AttrSystem),
		detect(GenAI, genai.AttrRequestModel),
	)

	// 2. The operation, which is what makes a span an AI span to every
	// reader (and to the gateway's keep-AI-traces sampling policy).
	add(
		mapValues(genai.AttrOperationName, oiSpanKind, []Cond{isOI}, map[string]string{
			"LLM": genai.OpChat, "EMBEDDING": genai.OpEmbeddings,
			"AGENT": genai.OpInvokeAgent, "TOOL": genai.OpExecuteTool,
		}, "CHAIN, RETRIEVER, RERANKER, GUARDRAIL, EVALUATOR and the other kinds have no GenAI operation and stay unmapped")...,
	)
	add(
		mapValues(genai.AttrOperationName, tlRequestType, []Cond{isTL}, map[string]string{
			"chat": genai.OpChat, "completion": genai.OpTextCompletion, "embedding": genai.OpEmbeddings,
		}, "rerank has no GenAI operation")...,
	)
	add(
		mapValues(genai.AttrOperationName, tlSpanKind, []Cond{isTL}, map[string]string{
			"workflow": genai.OpInvokeWorkflow, "agent": genai.OpInvokeAgent, "tool": genai.OpExecuteTool,
		}, "task has no GenAI operation")...,
	)
	add(
		mapValues(genai.AttrOperationName, lfObservationType, []Cond{isLF}, map[string]string{
			"generation": genai.OpChat, "embedding": genai.OpEmbeddings,
			"agent": genai.OpInvokeAgent, "tool": genai.OpExecuteTool,
		}, "a generation does not say chat or text completion and is read as chat; span, event, chain, retriever, evaluator and guardrail have no GenAI operation and stay unmapped")...,
	)

	// 3. The provider. gen_ai.system's renamed values first (the
	// conventions' deprecated registry), then the rest as they are.
	add(mapValues(genai.AttrProviderName, genai.AttrSystem, nil, map[string]string{
		"az.ai.inference": "azure.ai.inference", "az.ai.openai": "azure.ai.openai",
		"vertex_ai": "gcp.vertex_ai", "gemini": "gcp.gemini",
	}, "the values gen_ai.system renamed when it became gen_ai.provider.name")...)
	add(copyRule(genai.AttrProviderName, genai.AttrSystem))
	// OpenInference names the hosting provider (llm.provider) and the API
	// shape (llm.system); the provider wins. Values with no single GenAI
	// equivalent (azure) are copied as they are.
	oiProviders := map[string]string{
		"aws": "aws.bedrock", "google": "gcp.gen_ai", "vertexai": "gcp.vertex_ai",
		"xai": "x_ai", "mistralai": "mistral",
	}
	add(mapValues(genai.AttrProviderName, oiProvider, []Cond{isOI}, oiProviders, "")...)
	add(copyRule(genai.AttrProviderName, oiProvider, isOI))
	add(mapValues(genai.AttrProviderName, oiSystem, []Cond{isOI}, oiProviders, "")...)
	add(copyRule(genai.AttrProviderName, oiSystem, isOI))

	// 4. The model.
	add(
		copyRule(genai.AttrRequestModel, oiRequestModelName, isOI),
		copyRule(genai.AttrRequestModel, oiModelName, isOI),
		copyRule(genai.AttrResponseModel, oiResponseModelName, isOI),
		copyRule(genai.AttrRequestModel, lfModelName, isLF),
	)

	// 5. Tokens.
	add(
		copyRule(genai.AttrUsageInputTokens, gaPromptTokens),
		copyRule(genai.AttrUsageInputTokens, oiTokensPrompt, isOI),
		copyRule(genai.AttrUsageOutputTokens, gaCompletionTokens),
		copyRule(genai.AttrUsageOutputTokens, oiTokensCompletion, isOI),
		copyRule(genai.AttrUsageCacheReadInputTokens, genai.AttrUsageCacheReadInputTokensLegacy),
		copyRule(genai.AttrUsageCacheReadInputTokens, oiTokensCacheRead, isOI),
		copyRule(genai.AttrUsageCacheCreationInputTokens, genai.AttrUsageCacheCreationInputTokensLegacy),
		Rule{Set: genai.AttrUsageCacheCreationInputTokens, Copy: gaCacheWrite, Unverified: true,
			Note: "the GenAI conventions' own repository (semantic-conventions-genai) names the cache-write count cache_write.input_tokens where semconv v1.40.0 named it cache_creation.input_tokens; whether that is a formal rename is unverified"},
		copyRule(genai.AttrUsageCacheCreationInputTokens, oiTokensCacheWrite, isOI),
		copyRule(genai.AttrUsageReasoningOutputTokens, gaReasoningTokens),
		copyRule(genai.AttrUsageReasoningOutputTokens, tlReasoning, isTL),
		copyRule(genai.AttrUsageReasoningOutputTokens, oiTokensReasoning, isOI),
	)
	// Langfuse sends usage as one JSON-object string. Its own keys are
	// input, output and total; its OpenAI integration passes the
	// provider's usage through as it is (prompt_tokens and
	// completion_tokens from Chat Completions, input_tokens and
	// output_tokens from Responses); its LangChain integration names each
	// token detail input_<detail> or output_<detail>.
	lfExclusive := "Langfuse counts usage types exclusively; inclusive totals add the known cache or reasoning details to the remainder, and are left unset for unknown usage categories or nonnumeric details"
	lfTotal := func(set, key string, details ...string) Rule {
		r := jsonRule(set, lfUsageDetails, key, NumberInt, lfExclusive, isLF)
		r.JSON.Add = details
		r.JSON.OnlyKeys = []string{"input", "output", "total", "input_cache_read", "input_cache_creation", "output_reasoning"}
		return r
	}
	lfRaw := "the OpenAI integration's usage, passed through as the provider sent it"
	add(
		lfTotal(genai.AttrUsageInputTokens, "input", "input_cache_read", "input_cache_creation"),
		jsonRule(genai.AttrUsageInputTokens, lfUsageDetails, "prompt_tokens", NumberInt, lfRaw, isLF),
		jsonRule(genai.AttrUsageInputTokens, lfUsageDetails, "input_tokens", NumberInt, lfRaw, isLF),
		lfTotal(genai.AttrUsageOutputTokens, "output", "output_reasoning"),
		jsonRule(genai.AttrUsageOutputTokens, lfUsageDetails, "completion_tokens", NumberInt, lfRaw, isLF),
		jsonRule(genai.AttrUsageOutputTokens, lfUsageDetails, "output_tokens", NumberInt, lfRaw, isLF),
		jsonRule(genai.AttrUsageCacheReadInputTokens, lfUsageDetails, "input_cache_read", NumberInt, lfExclusive, isLF),
		jsonRule(genai.AttrUsageCacheCreationInputTokens, lfUsageDetails, "input_cache_creation", NumberInt, lfExclusive, isLF),
		jsonRule(genai.AttrUsageReasoningOutputTokens, lfUsageDetails, "output_reasoning", NumberInt, lfExclusive, isLF),
	)

	// 6. A cost the instrumentation reported. Reported cost always wins
	// over an estimate, which readers compute at query time.
	add(copyRule(genai.AttrCostUSD, oiCostTotal, isOI))
	add(jsonRule(genai.AttrCostUSD, lfCostDetails, "total", NumberDouble,
		"Langfuse's cost_details are US dollars; only their total is read, a breakdown without one adds no cost", isLF))

	// 7. Agents, tools, workflows and nodes.
	add(
		copyRule(genai.AttrAgentName, oiAgentName, isOI),
		copyRule(genai.AttrAgentName, tlEntityName, isTL, Cond{Key: tlSpanKind, Equals: "agent"}),
		copyRule(genai.AttrToolName, oiToolName, isOI),
		copyRule(genai.AttrToolName, tlEntityName, isTL, Cond{Key: tlSpanKind, Equals: "tool"}),
		copyRule(genai.AttrToolCallID, oiToolCallID, isOI),
		copyRule(genai.AttrNodeID, oiGraphNodeID, isOI),
		copyRule(genai.AttrWorkflowName, tlWorkflowName, isTL),
		Rule{Set: genai.AttrRunID, Copy: TraceID, When: []Cond{isTL, {Key: tlWorkflowName}},
			Note: "OpenLLMetry has no run id: a workflow run is one trace, so the trace id groups it the way the AI hub groups a run"},
		Rule{Set: genai.AttrWorkflowName, Copy: lfTraceName, When: []Cond{isAI},
			Note: "the Langfuse trace's name; on any AI span, since Langfuse propagates trace attributes onto the spans other instrumentations start under it"},
	)

	// 8. Who the call was for.
	add(
		copyRule(genai.AttrConversationID, oiSessionID, isOI),
		Rule{Set: genai.AttrConversationID, Copy: tlAssocSession, When: []Cond{isTL}, Unverified: true,
			Note: "OpenLLMetry's association properties: the traceloop.association.properties prefix is verified, the session_id key name is not"},
		Rule{Set: genai.AttrUserID, Copy: tlAssocUser, When: []Cond{isTL}, Unverified: true,
			Note: "OpenLLMetry's association properties: the traceloop.association.properties prefix is verified, the user_id key name is not"},
		copyRule(genai.AttrConversationID, lfSessionID, isLF),
		Rule{Set: genai.AttrConversationID, Copy: lfCompatSessionID, When: []Cond{isAI},
			Note: "Langfuse's documented name for setting a session from any OpenTelemetry instrumentation; namespaced, so read on any AI span"},
		Rule{Set: genai.AttrUserID, Copy: lfCompatUserID, When: []Cond{isAI},
			Note: "Langfuse's documented name for setting a user from any OpenTelemetry instrumentation; namespaced, so read on any AI span"},
	)
	// OpenInference's and the Langfuse SDKs' user.id is already the
	// canonical key: nothing to add. Langfuse's prompt
	// (langfuse.observation.prompt.name, .version), langfuse.release and
	// langfuse.environment stay as they are, unmapped.
	return r
}

// jsonRule reads the number key of the JSON object in attr into set.
func jsonRule(set, attr, key string, as Number, note string, when ...Cond) Rule {
	return Rule{Set: set, JSON: &JSONNumber{Attr: attr, Key: key, As: as}, When: when, Note: note}
}

// detect is the rule that names a span's convention when key is present.
func detect(convention, key string) Rule {
	return Rule{Set: genai.AttrConvention, Value: convention, When: []Cond{{Key: key}}}
}

// copyRule copies from into set when the conditions hold.
func copyRule(set, from string, when ...Cond) Rule {
	return Rule{Set: set, Copy: from, When: when}
}

// mapValues is one constant rule per value of from: set gets values[v] when
// from equals v. Values are applied in sorted order so the table is stable.
func mapValues(set, from string, when []Cond, values map[string]string, note string) []Rule {
	out := make([]Rule, 0, len(values))
	for _, v := range sortedKeys(values) {
		w := append(append([]Cond(nil), when...), Cond{Key: from, Equals: v})
		out = append(out, Rule{Set: set, Value: values[v], When: w, Note: note})
	}
	return out
}
