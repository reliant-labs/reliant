"""GenAI span helpers: the Python twin of forge's Go ``pkg/observe/genai``.

They give an app's model calls, agent turns, tool calls and workflow runs the
span shape of the OpenTelemetry GenAI semantic conventions, so forge's built-in
AI dashboards draw them with nothing else to configure. They are a thin layer
over upstream OpenTelemetry: every span goes to the global tracer provider.

The span tree, every level optional::

    invoke_workflow <workflow>    start_workflow   one segment of a run
      workflow.node <node>        start_node
        invoke_agent <agent>      start_agent      one agent turn
          chat <model>            start_chat       one model call
          execute_tool <tool>     start_tool       one tool call

Each helper puts what it names (the workflow, run, node, agent) into the
context its block runs in, so a chat span three levels down still answers
"which workflow, which run, which node". ``with_scope`` / ``scoped`` add the
caller's own (ATTR_USER_ID, ATTR_ORG_ID).

Calling Anthropic. From 1.14.0 its client writes a chat span of its own; beside
this one every call would count twice, so turn it off::

    from reliant_forge import genai

    client = anthropic.Anthropic(open_telemetry=False)
    with genai.start_chat(provider="anthropic", model=model) as span:
        msg = client.messages.create(model=model, max_tokens=1024, messages=messages)
        u = msg.usage
        genai.set_response(span, genai.Response(
            model=msg.model, id=msg.id, finish_reasons=[msg.stop_reason],
            # Anthropic's input_tokens leaves out cache reads and writes;
            # the conventions count them in.
            usage=genai.Usage(
                input_tokens=u.input_tokens + (u.cache_read_input_tokens or 0)
                + (u.cache_creation_input_tokens or 0),
                output_tokens=u.output_tokens,
                cache_read_input_tokens=u.cache_read_input_tokens or 0,
                cache_creation_input_tokens=u.cache_creation_input_tokens or 0,
            ),
        ))

Exporting: ``configure()`` builds a tracer provider from the OTEL_* variables
``forge obs init`` prints, with ``KeepSampler``. No helper records a prompt or
a completion: a span carries metadata only (models, tokens, timings, tool
names, errors).
"""

from ._attrs import *  # noqa: F401,F403
from ._sampler import SAMPLER_ENTRY_POINT, KeepSampler, is_ai_span, keep_sampler_from_env
from ._setup import configure
from ._spans import (
    TRACER_NAME,
    AISpan,
    Response,
    Retry,
    Usage,
    change_attrs,
    end,
    error_type,
    first_token,
    retry_wait,
    scope,
    scoped,
    set_response,
    set_usage,
    start_agent,
    start_chat,
    start_node,
    start_tool,
    start_workflow,
    with_scope,
)
from . import _attrs

__all__ = [
    "TRACER_NAME",
    "SAMPLER_ENTRY_POINT",
    "AISpan",
    "KeepSampler",
    "Response",
    "Retry",
    "Usage",
    "change_attrs",
    "configure",
    "end",
    "error_type",
    "first_token",
    "is_ai_span",
    "keep_sampler_from_env",
    "retry_wait",
    "scope",
    "scoped",
    "set_response",
    "set_usage",
    "start_agent",
    "start_chat",
    "start_node",
    "start_tool",
    "start_workflow",
    "with_scope",
] + [n for n in dir(_attrs) if n.isupper()]
