"""Span helpers: the Python twin of forge's Go ``pkg/observe/genai``.

Every helper starts a plain OpenTelemetry span on the global tracer provider,
so whatever exports the app's other spans exports these too. Each one is a
context manager (sync and async) and a decorator::

    with genai.start_chat(provider="anthropic", model=model) as span:
        msg = client.messages.create(model=model, ...)
        genai.set_response(span, genai.Response(...))

    @genai.start_tool(name="grep")
    def grep(pattern): ...

Leaving the block ends the span with its outcome: an exception is a failed
call (its class as ``error.type``, an error status), a cancellation records
``error.type=canceled`` and stays a non-error span. ``.start()`` opens the
span without making it current, for code that ends it by hand with ``end``.
"""

from __future__ import annotations

import asyncio
import concurrent.futures
import functools
import inspect
from dataclasses import dataclass, field
from types import MappingProxyType
from typing import Any, Callable, Dict, Mapping, Optional, Sequence, TypeVar

from opentelemetry import context as context_api
from opentelemetry import trace
from opentelemetry.context import Context
from opentelemetry.trace import Link, Span, SpanKind, Status, StatusCode
from opentelemetry.util.types import AttributeValue

from . import _attrs as a

#: The instrumentation scope of the spans this module starts.
TRACER_NAME = "reliant_forge.genai"

Attributes = Mapping[str, AttributeValue]

_SCOPE_KEY = context_api.create_key("reliant_forge.genai.scope")

F = TypeVar("F", bound=Callable[..., Any])


def _tracer() -> trace.Tracer:
    # Read at span time, so a span started before the provider was set up
    # still reports once it has.
    return trace.get_tracer(TRACER_NAME)


def with_scope(attributes: Attributes, context: Optional[Context] = None) -> Context:
    """Return ``context`` (the current one when None) whose AI spans carry
    ``attributes``: the caller's identity (ATTR_USER_ID, ATTR_ORG_ID) or
    anything else a breakdown groups on. A later value for a key replaces an
    earlier one."""
    ctx = context if context is not None else context_api.get_current()
    if not attributes:
        return ctx
    merged = dict(scope(ctx))
    for k, v in attributes.items():
        merged.pop(k, None)
        merged[k] = v
    return context_api.set_value(_SCOPE_KEY, MappingProxyType(merged), ctx)


def scope(context: Optional[Context] = None) -> Mapping[str, AttributeValue]:
    """The attributes ``with_scope`` and the start helpers put in ``context``."""
    s = context_api.get_value(_SCOPE_KEY, context)
    return s if s is not None else MappingProxyType({})


class scoped:
    """Make the current context's AI spans carry ``attributes`` for a block::

    with genai.scoped({genai.ATTR_USER_ID: user.id}):
        ...
    """

    def __init__(self, attributes: Attributes) -> None:
        self._attributes = dict(attributes)
        self._tokens: list = []

    def __enter__(self) -> Context:
        ctx = with_scope(self._attributes)
        self._tokens.append(context_api.attach(ctx))
        return ctx

    def __exit__(self, *exc: Any) -> None:
        context_api.detach(self._tokens.pop())


def _non_empty(attrs: dict, key: str, value: Optional[str]) -> None:
    if value:
        attrs[key] = value


def change_attrs(key: str, variant: Optional[str], run: Optional[str] = None) -> Dict[str, str]:
    """The forge.change.* attributes of a call made under a Forge Change: its
    key, the variant the caller got (the declared default's name when it got
    the default) and the measured run that decided it. Empty values are left
    out. Put them on the scope so every span of the call carries them::

        with genai.scoped(genai.change_attrs("support-system-prompt", variant, run)):
            with genai.start_chat(provider="anthropic", model=p["model"]) as span:
                ...
    """
    attrs: Dict[str, str] = {}
    _non_empty(attrs, a.ATTR_CHANGE_KEY, key)
    _non_empty(attrs, a.ATTR_CHANGE_VARIANT, variant)
    _non_empty(attrs, a.ATTR_CHANGE_RUN, run)
    return attrs


def _span_name(op: str, subject: Optional[str]) -> str:
    return f"{op} {subject}" if subject else op


class AISpan:
    """One AI span, not yet started: a context manager and a decorator.

    As a context manager it starts the span in the current context (or the
    ``context`` the helper was given), makes it current, yields it, and ends it
    with the block's outcome. As a decorator each call of the function gets a
    span of its own. ``context`` is the context the span's children start
    from, set once the span starts.
    """

    def __init__(
        self,
        name: str,
        kind: SpanKind,
        own: Mapping[str, AttributeValue],
        scoped_attrs: Mapping[str, AttributeValue],
        extra: Optional[Attributes],
        links: Optional[Sequence[Link]],
        context: Optional[Context],
    ) -> None:
        self.name = name
        self._kind = kind
        self._own = dict(own)
        self._scoped = dict(scoped_attrs)
        self._extra = dict(extra or {})
        self._links = list(links or ())
        self._parent = context
        self.context: Optional[Context] = None
        self.span: Optional[Span] = None
        self._token: Any = None

    def _copy(self) -> "AISpan":
        return AISpan(self.name, self._kind, self._own, self._scoped, self._extra, self._links, self._parent)

    def start(self) -> Span:
        """Start the span without making it current; end it with ``end``. Its
        children start from ``self.context``."""
        if self.span is not None:
            raise RuntimeError(f"genai: span {self.name!r} already started; each AISpan starts once")
        ctx = with_scope(self._scoped, self._parent)
        # Everything is passed at start, so a sampler (KeepSampler) sees it.
        # Later keys win: the scope, then the span's own, then its extras.
        attrs: dict = {**scope(ctx), **self._own, **self._extra}
        self.span = _tracer().start_span(
            self.name,
            context=ctx,
            kind=self._kind,
            attributes=attrs,
            links=self._links,
            record_exception=False,
            set_status_on_exception=False,
        )
        self.context = trace.set_span_in_context(self.span, ctx)
        return self.span

    def __enter__(self) -> Span:
        span = self.start()
        self._token = context_api.attach(self.context)  # type: ignore[arg-type]
        return span

    def __exit__(self, exc_type: Any, exc: Optional[BaseException], tb: Any) -> bool:
        context_api.detach(self._token)
        end(self.span, exc)  # type: ignore[arg-type]
        return False

    async def __aenter__(self) -> Span:
        return self.__enter__()

    async def __aexit__(self, exc_type: Any, exc: Optional[BaseException], tb: Any) -> bool:
        return self.__exit__(exc_type, exc, tb)

    def __call__(self, fn: F) -> F:
        if inspect.iscoroutinefunction(fn):

            @functools.wraps(fn)
            async def async_wrapper(*args: Any, **kwargs: Any) -> Any:
                async with self._copy():
                    return await fn(*args, **kwargs)

            return async_wrapper  # type: ignore[return-value]

        @functools.wraps(fn)
        def wrapper(*args: Any, **kwargs: Any) -> Any:
            with self._copy():
                return fn(*args, **kwargs)

        return wrapper  # type: ignore[return-value]


def start_chat(
    *,
    provider: str = "",
    model: str = "",
    operation: str = "",
    stream: bool = False,
    max_tokens: int = 0,
    temperature: Optional[float] = None,
    attributes: Optional[Attributes] = None,
    links: Optional[Sequence[Link]] = None,
    context: Optional[Context] = None,
) -> AISpan:
    """The CLIENT span "chat <model>" for one model call. Record the response
    with ``set_response`` before it ends.

    ``provider`` is gen_ai.provider.name ("anthropic", "openai", or a gateway's
    own name); ``operation`` is OP_CHAT when empty, or OP_TEXT_COMPLETION,
    OP_GENERATE_CONTENT, OP_EMBEDDINGS; ``max_tokens`` 0 is unset."""
    op = operation or a.OP_CHAT
    own: dict = {a.ATTR_OPERATION_NAME: op}
    _non_empty(own, a.ATTR_PROVIDER_NAME, provider)
    _non_empty(own, a.ATTR_REQUEST_MODEL, model)
    if stream:
        own[a.ATTR_REQUEST_STREAM] = True
    if max_tokens > 0:
        own[a.ATTR_REQUEST_MAX_TOKENS] = int(max_tokens)
    if temperature is not None:
        own[a.ATTR_REQUEST_TEMPERATURE] = float(temperature)
    return AISpan(_span_name(op, model), SpanKind.CLIENT, own, {}, attributes, links, context)


def start_agent(
    *,
    name: str = "",
    id: str = "",
    conversation_id: str = "",
    attributes: Optional[Attributes] = None,
    links: Optional[Sequence[Link]] = None,
    context: Optional[Context] = None,
) -> AISpan:
    """The INTERNAL span "invoke_agent <name>" for one agent turn. The model
    and tool calls under it carry the agent's name and the conversation."""
    scoped_attrs: dict = {}
    _non_empty(scoped_attrs, a.ATTR_AGENT_NAME, name)
    _non_empty(scoped_attrs, a.ATTR_CONVERSATION_ID, conversation_id)
    own: dict = {a.ATTR_OPERATION_NAME: a.OP_INVOKE_AGENT}
    _non_empty(own, a.ATTR_AGENT_ID, id)
    return AISpan(_span_name(a.OP_INVOKE_AGENT, name), SpanKind.INTERNAL, own, scoped_attrs, attributes, links, context)


def start_tool(
    *,
    name: str = "",
    call_id: str = "",
    type: str = "",
    location: str = "",
    attributes: Optional[Attributes] = None,
    links: Optional[Sequence[Link]] = None,
    context: Optional[Context] = None,
) -> AISpan:
    """The INTERNAL span "execute_tool <name>" for one tool call. ``type`` is
    "function", "extension" or "datastore"; ``location`` is where it ran
    ("local", "daemon", "remote")."""
    own: dict = {a.ATTR_OPERATION_NAME: a.OP_EXECUTE_TOOL}
    _non_empty(own, a.ATTR_TOOL_NAME, name)
    _non_empty(own, a.ATTR_TOOL_CALL_ID, call_id)
    _non_empty(own, a.ATTR_TOOL_TYPE, type)
    _non_empty(own, a.ATTR_TOOL_LOCATION, location)
    return AISpan(_span_name(a.OP_EXECUTE_TOOL, name), SpanKind.INTERNAL, own, {}, attributes, links, context)


def start_workflow(
    *,
    name: str = "",
    ref: str = "",
    trigger: str = "",
    run_id: str = "",
    root_run_id: str = "",
    parent_run_id: str = "",
    attributes: Optional[Attributes] = None,
    links: Optional[Sequence[Link]] = None,
    context: Optional[Context] = None,
) -> AISpan:
    """The INTERNAL span "invoke_workflow <name>" for one segment of a run. A
    run that continues in a new trace opens another segment with the same
    ``run_id``. ``root_run_id`` empty is ``run_id`` (a top-level run)."""
    root = root_run_id or run_id
    scoped_attrs: dict = {}
    _non_empty(scoped_attrs, a.ATTR_WORKFLOW_NAME, name)
    _non_empty(scoped_attrs, a.ATTR_RUN_ID, run_id)
    _non_empty(scoped_attrs, a.ATTR_ROOT_RUN_ID, root)
    own: dict = {a.ATTR_OPERATION_NAME: a.OP_INVOKE_WORKFLOW}
    _non_empty(own, a.ATTR_WORKFLOW_REF, ref)
    _non_empty(own, a.ATTR_WORKFLOW_TRIGGER, trigger)
    _non_empty(own, a.ATTR_PARENT_RUN_ID, parent_run_id)
    return AISpan(
        _span_name(a.OP_INVOKE_WORKFLOW, name), SpanKind.INTERNAL, own, scoped_attrs, attributes, links, context
    )


def start_node(
    *,
    id: str = "",
    type: str = "",
    iteration: int = 0,
    attributes: Optional[Attributes] = None,
    links: Optional[Sequence[Link]] = None,
    context: Optional[Context] = None,
) -> AISpan:
    """The INTERNAL span "workflow.node <id>" for one execution of a node.
    ``iteration`` is the node's execution count in the run, from 0."""
    scoped_attrs: dict = {}
    _non_empty(scoped_attrs, a.ATTR_NODE_ID, id)
    own: dict = {}
    _non_empty(own, a.ATTR_NODE_TYPE, type)
    own[a.ATTR_NODE_ITERATION] = int(iteration)
    return AISpan(_span_name("workflow.node", id), SpanKind.INTERNAL, own, scoped_attrs, attributes, links, context)


@dataclass
class Usage:
    """A call's token usage. A zero field is not recorded, except the input
    and output counts, which always are."""

    #: Every prompt token, cache reads and writes included.
    input_tokens: int = 0
    #: Every completion token, reasoning included.
    output_tokens: int = 0
    #: The part of input_tokens read from the cache.
    cache_read_input_tokens: int = 0
    #: The part of input_tokens written to it.
    cache_creation_input_tokens: int = 0
    #: The part of output_tokens spent reasoning.
    reasoning_output_tokens: int = 0


@dataclass
class Response:
    """What a model call returned."""

    #: The model that served the call (gen_ai.response.model).
    model: str = ""
    #: The provider's response id.
    id: str = ""
    #: Why the model stopped, one per choice.
    finish_reasons: Sequence[str] = field(default_factory=list)
    usage: Usage = field(default_factory=Usage)
    #: The cost the provider or gateway REPORTED; None when it reported none.
    #: Never an estimate.
    cost_usd: Optional[float] = None
    #: How many times the call was retried before this response.
    retries: int = 0


@dataclass
class Retry:
    """One backoff before a retried call."""

    #: The attempt about to be retried, from 1.
    attempt: int
    #: The HTTP status that caused it; 0 when there was none.
    status_code: int = 0
    #: The cause in words ("rate_limit", "overloaded").
    reason: str = ""
    #: The backoff, in milliseconds.
    delay_ms: int = 0


def set_usage(span: Span, usage: Usage) -> None:
    """Record ``usage`` on ``span``."""
    attrs: dict = {
        a.ATTR_USAGE_INPUT_TOKENS: int(usage.input_tokens),
        a.ATTR_USAGE_OUTPUT_TOKENS: int(usage.output_tokens),
    }
    if usage.cache_read_input_tokens > 0:
        attrs[a.ATTR_USAGE_CACHE_READ_INPUT_TOKENS] = int(usage.cache_read_input_tokens)
    if usage.cache_creation_input_tokens > 0:
        attrs[a.ATTR_USAGE_CACHE_CREATION_INPUT_TOKENS] = int(usage.cache_creation_input_tokens)
    if usage.reasoning_output_tokens > 0:
        attrs[a.ATTR_USAGE_REASONING_OUTPUT_TOKENS] = int(usage.reasoning_output_tokens)
    span.set_attributes(attrs)


def set_response(span: Span, response: Response) -> None:
    """Record ``response`` on a chat span."""
    attrs: dict = {}
    _non_empty(attrs, a.ATTR_RESPONSE_MODEL, response.model)
    _non_empty(attrs, a.ATTR_RESPONSE_ID, response.id)
    if response.finish_reasons:
        attrs[a.ATTR_RESPONSE_FINISH_REASONS] = [str(r) for r in response.finish_reasons]
    if response.cost_usd is not None:
        attrs[a.ATTR_COST_USD] = float(response.cost_usd)
    if response.retries > 0:
        attrs[a.ATTR_RETRIES] = int(response.retries)
    if attrs:
        span.set_attributes(attrs)
    set_usage(span, response.usage)


def first_token(span: Span) -> None:
    """Record EVENT_FIRST_TOKEN on a streamed chat span: the time to first
    token is the span's start to it."""
    span.add_event(a.EVENT_FIRST_TOKEN)


def retry_wait(span: Span, retry: Retry) -> None:
    """Record EVENT_RETRY_WAIT on a chat span, once per backoff. Record the
    total with ``Response.retries``."""
    attrs: dict = {
        a.ATTR_RETRY_ATTEMPT: int(retry.attempt),
        a.ATTR_RETRY_DELAY_MS: int(retry.delay_ms),
    }
    if retry.status_code:
        attrs[a.ATTR_HTTP_STATUS_CODE] = int(retry.status_code)
    _non_empty(attrs, a.ATTR_RETRY_REASON, retry.reason)
    span.add_event(a.EVENT_RETRY_WAIT, attrs)


_CANCELLED = (asyncio.CancelledError, concurrent.futures.CancelledError)
_TIMEOUT = (TimeoutError, asyncio.TimeoutError, concurrent.futures.TimeoutError)


def _classify(error: Optional[BaseException]) -> str:
    """``error``'s error.type: ERROR_TYPE_CANCELED for a cancellation,
    "timeout" for a timeout, else its class (module-qualified unless it is a
    builtin)."""
    if error is None:
        return ""
    if isinstance(error, _CANCELLED):
        return a.ERROR_TYPE_CANCELED
    if isinstance(error, _TIMEOUT):
        return "timeout"
    cls = type(error)
    if cls.__module__ == "builtins":
        return cls.__qualname__
    return f"{cls.__module__}.{cls.__qualname__}"


error_type = _classify


def end(span: Span, error: Optional[BaseException] = None, *, error_type: Optional[str] = None) -> None:
    """Close ``span`` with ``error``'s outcome: None is success; a
    cancellation records error.type=canceled and leaves the status unset,
    because a cancelled call did not fail; anything else records its
    error.type (``error_type`` when given: a provider's "rate_limit", an HTTP
    status) and an error status."""
    explicit = error_type
    try:
        if error is None:
            return
        et = explicit or _classify(error)
        span.set_attribute(a.ATTR_ERROR_TYPE, et)
        if et == a.ERROR_TYPE_CANCELED:
            return
        span.record_exception(error)
        span.set_status(Status(StatusCode.ERROR, str(error)))
    finally:
        span.end()
