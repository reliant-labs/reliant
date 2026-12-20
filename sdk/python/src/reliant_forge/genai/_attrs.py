"""The attribute contract of an AI span.

The same names, with the same values, as forge's Go package
``pkg/observe/genai`` (attrs.go): what forge's helpers stamp and what the
built-in AI dashboards read. Every name is a public API (semver 1) and is never
renamed in place. ``tests/test_contract.py`` holds this module to
``pkg/observe/genai/testdata/attrs.json``, which is generated from attrs.go, so
the two cannot drift.

The ``gen_ai.*`` names are the OpenTelemetry GenAI semantic conventions; the
``forge.ai.*`` names cover what the conventions do not name yet: the workflow,
its run and its nodes, the tool's location and a gateway-reported cost.
"""

# Operation names (gen_ai.operation.name). Every AI span carries one, and the
# span name begins with it ("chat claude-sonnet-5", "execute_tool grep").
OP_CHAT = "chat"
OP_TEXT_COMPLETION = "text_completion"
OP_GENERATE_CONTENT = "generate_content"
OP_EMBEDDINGS = "embeddings"
OP_INVOKE_AGENT = "invoke_agent"
OP_CREATE_AGENT = "create_agent"
OP_EXECUTE_TOOL = "execute_tool"
#: One segment of a workflow run: forge's, the conventions have none yet.
OP_INVOKE_WORKFLOW = "invoke_workflow"

# gen_ai.* attributes (OTel GenAI semantic conventions).
ATTR_OPERATION_NAME = "gen_ai.operation.name"
ATTR_PROVIDER_NAME = "gen_ai.provider.name"
#: The conventions' older name for ATTR_PROVIDER_NAME. Read, never emitted.
ATTR_SYSTEM = "gen_ai.system"

ATTR_REQUEST_MODEL = "gen_ai.request.model"
ATTR_REQUEST_MAX_TOKENS = "gen_ai.request.max_tokens"
ATTR_REQUEST_TEMPERATURE = "gen_ai.request.temperature"
ATTR_REQUEST_STREAM = "gen_ai.request.stream"

ATTR_RESPONSE_MODEL = "gen_ai.response.model"
ATTR_RESPONSE_ID = "gen_ai.response.id"
ATTR_RESPONSE_FINISH_REASONS = "gen_ai.response.finish_reasons"

ATTR_USAGE_INPUT_TOKENS = "gen_ai.usage.input_tokens"
ATTR_USAGE_OUTPUT_TOKENS = "gen_ai.usage.output_tokens"
ATTR_USAGE_CACHE_READ_INPUT_TOKENS = "gen_ai.usage.cache_read.input_tokens"
#: An earlier draft's spelling. Read, never emitted.
ATTR_USAGE_CACHE_READ_INPUT_TOKENS_LEGACY = "gen_ai.usage.cache_read_input_tokens"
ATTR_USAGE_CACHE_CREATION_INPUT_TOKENS = "gen_ai.usage.cache_creation.input_tokens"
#: An earlier draft's spelling. Read, never emitted.
ATTR_USAGE_CACHE_CREATION_INPUT_TOKENS_LEGACY = "gen_ai.usage.cache_creation_input_tokens"
ATTR_USAGE_REASONING_OUTPUT_TOKENS = "gen_ai.usage.reasoning.output_tokens"

ATTR_AGENT_ID = "gen_ai.agent.id"
ATTR_AGENT_NAME = "gen_ai.agent.name"
ATTR_CONVERSATION_ID = "gen_ai.conversation.id"

ATTR_TOOL_NAME = "gen_ai.tool.name"
ATTR_TOOL_CALL_ID = "gen_ai.tool.call.id"
ATTR_TOOL_TYPE = "gen_ai.tool.type"
#: Tool arguments and result: content (tool I/O), never emitted by a helper.
ATTR_TOOL_CALL_ARGUMENTS = "gen_ai.tool.call.arguments"
ATTR_TOOL_CALL_RESULT = "gen_ai.tool.call.result"

ATTR_RETRIES = "gen_ai.retries"

#: The class of a failure ("rate_limit", "timeout", an exception type).
#: ERROR_TYPE_CANCELED is a cancellation, never an error.
ATTR_ERROR_TYPE = "error.type"

# Span events.
EVENT_RETRY_WAIT = "gen_ai.retry_wait"
EVENT_FIRST_TOKEN = "gen_ai.first_token"

# The attributes of an EVENT_RETRY_WAIT event.
ATTR_RETRY_ATTEMPT = "attempt"
ATTR_HTTP_STATUS_CODE = "http.response.status_code"
ATTR_RETRY_REASON = "reason"
ATTR_RETRY_DELAY_MS = "delay_ms"

#: The ATTR_ERROR_TYPE of a call the caller cancelled. The span's status stays
#: unset: a cancellation is not a failure.
ERROR_TYPE_CANCELED = "canceled"

# forge.ai.* attributes: what the conventions do not name yet.
ATTR_WORKFLOW_NAME = "forge.ai.workflow.name"
ATTR_WORKFLOW_REF = "forge.ai.workflow.ref"
ATTR_WORKFLOW_TRIGGER = "forge.ai.workflow.trigger"

ATTR_RUN_ID = "forge.ai.run.id"
ATTR_ROOT_RUN_ID = "forge.ai.root_run_id"
ATTR_PARENT_RUN_ID = "forge.ai.parent_run_id"

ATTR_NODE_ID = "forge.ai.node.id"
ATTR_NODE_TYPE = "forge.ai.node.type"
ATTR_NODE_ITERATION = "forge.ai.node.iteration"

ATTR_TOOL_LOCATION = "forge.ai.tool.location"

#: The call's cost in US dollars AS REPORTED by the provider or gateway. Never
#: an estimate: a call with no reported cost has none.
ATTR_COST_USD = "forge.ai.cost.usd"
#: The name Reliant reported ATTR_COST_USD under before forge named it. Read,
#: never emitted.
ATTR_COST_USD_RELIANT = "reliant.cost_usd"

#: The span convention an AI span arrived in, stamped at ingest. Never emitted
#: by an SDK helper.
ATTR_CONVENTION = "forge.ai.convention"
#: Whether the span's content was captured, and whether any body was cut,
#: stamped at ingest by the hosted gateway. Never emitted by an SDK helper.
ATTR_CONTENT_CAPTURED = "forge.ai.content.captured"
ATTR_CONTENT_TRUNCATED = "forge.ai.content.truncated"

# The Forge Change a call ran under (a prompt shipped as a Change): put them
# on the scope with change_attrs() so the chat span and everything under it
# can be cut by prompt variant.
ATTR_CHANGE_KEY = "forge.change.key"
ATTR_CHANGE_VARIANT = "forge.change.variant"
ATTR_CHANGE_RUN = "forge.change.run"

# Who a span is for: the keys forge stamps on product events too. Opaque ids
# only, never an email.
ATTR_USER_ID = "user.id"
ATTR_ORG_ID = "org.id"
