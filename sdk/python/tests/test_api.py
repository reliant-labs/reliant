"""The Python-only surface: context managers, decorators, scoped(), the
sampler entry point and configure()."""

from __future__ import annotations

import asyncio
import importlib.metadata

import pytest
from opentelemetry.sdk.trace.export.in_memory_span_exporter import InMemorySpanExporter
from opentelemetry.sdk.trace.sampling import ALWAYS_OFF
from opentelemetry.trace import StatusCode

from reliant_forge import genai


def entry_points_named(group, name):
    """The installed entry points of group called name, on every Python the
    package supports: entry_points(group=..., name=...) and .select() are
    3.10+, and 3.9's entry_points() is a dict of group -> entry points."""
    eps = importlib.metadata.entry_points()
    if hasattr(eps, "select"):
        return list(eps.select(group=group, name=name))
    return [ep for ep in eps.get(group, ()) if ep.name == name]


def by_name(recorder, name):
    for s in recorder.ended():
        if s.name == name:
            return s
    raise AssertionError(f"no span {name}: {[s.name for s in recorder.ended()]}")


def test_context_managers_nest_and_carry_the_scope(recorder):
    recorder.install()
    with genai.scoped({genai.ATTR_USER_ID: "u1"}):
        with genai.start_agent(name="triager", conversation_id="c1"):
            with genai.start_chat(provider="openai", model="gpt-5") as span:
                genai.set_response(span, genai.Response(model="gpt-5-1", usage=genai.Usage(input_tokens=3, output_tokens=4)))
    chat, agent = by_name(recorder, "chat gpt-5"), by_name(recorder, "invoke_agent triager")
    assert chat.parent.span_id == agent.context.span_id
    assert chat.attributes[genai.ATTR_AGENT_NAME] == "triager"
    assert chat.attributes[genai.ATTR_USER_ID] == "u1"
    assert chat.attributes[genai.ATTR_USAGE_OUTPUT_TOKENS] == 4
    assert chat.status.status_code == StatusCode.UNSET


def test_an_exception_fails_the_span_and_propagates(recorder):
    recorder.install()
    with pytest.raises(ValueError):
        with genai.start_tool(name="grep"):
            raise ValueError("bad pattern")
    s = by_name(recorder, "execute_tool grep")
    assert s.status.status_code == StatusCode.ERROR
    assert s.status.description == "bad pattern"
    assert s.attributes[genai.ATTR_ERROR_TYPE] == "ValueError"
    assert [e.name for e in s.events] == ["exception"]


def test_a_decorated_function_gets_a_span_per_call(recorder):
    recorder.install()

    @genai.start_tool(name="add", type="function")
    def add(a, b):
        return a + b

    assert add(1, 2) == 3
    assert add(3, 4) == 7
    spans = [s for s in recorder.ended() if s.name == "execute_tool add"]
    assert len(spans) == 2 and spans[0].context.span_id != spans[1].context.span_id


def test_async_decorator_and_cancellation(recorder):
    recorder.install()

    @genai.start_chat(provider="anthropic", model="claude-sonnet-5")
    async def call():
        raise asyncio.CancelledError()

    @genai.start_agent(name="a")
    async def turn():
        async with genai.start_tool(name="t"):
            return 42

    with pytest.raises(asyncio.CancelledError):
        asyncio.run(call())
    assert asyncio.run(turn()) == 42
    chat = by_name(recorder, "chat claude-sonnet-5")
    assert chat.attributes[genai.ATTR_ERROR_TYPE] == genai.ERROR_TYPE_CANCELED
    assert chat.status.status_code == StatusCode.UNSET
    assert by_name(recorder, "execute_tool t").parent.span_id == by_name(recorder, "invoke_agent a").context.span_id


def test_error_type():
    class Boom(Exception):
        pass

    assert genai.error_type(None) == ""
    assert genai.error_type(asyncio.CancelledError()) == "canceled"
    assert genai.error_type(TimeoutError()) == "timeout"
    assert genai.error_type(KeyError("x")) == "KeyError"
    assert genai.error_type(Boom()).endswith("test_error_type.<locals>.Boom")


def test_a_span_starts_once(recorder):
    recorder.install()
    s = genai.start_chat(model="m")
    genai.end(s.start())
    with pytest.raises(RuntimeError):
        s.start()


def test_keep_sampler_description_and_entry_point(monkeypatch):
    assert genai.KeepSampler(ALWAYS_OFF).get_description() == "KeepGenAI{AlwaysOffSampler}"
    eps = entry_points_named("opentelemetry_traces_sampler", genai.SAMPLER_ENTRY_POINT)
    assert [ep.value for ep in eps] == ["reliant_forge.genai._sampler:keep_sampler_from_env"]
    assert "TraceIdRatioBased{0.25}" in genai.keep_sampler_from_env("0.25").get_description()
    monkeypatch.delenv("OTEL_TRACES_SAMPLER_ARG", raising=False)
    assert genai.keep_sampler_from_env().get_description() == "KeepGenAI{" + genai.keep_sampler_from_env()._base.get_description() + "}"


def test_the_entry_point_lookup_reads_the_python_3_9_shape(monkeypatch):
    # Python 3.9's entry_points() takes no selection and returns a dict of
    # group -> entry points: the lookup must find the sampler through it too,
    # whatever interpreter runs this test.
    group = "opentelemetry_traces_sampler"
    real = entry_points_named(group, genai.SAMPLER_ENTRY_POINT)
    as_dict = {group: tuple(real) + (importlib.metadata.EntryPoint("other", "x:y", group),)}
    monkeypatch.setattr(importlib.metadata, "entry_points", lambda: as_dict)
    assert [ep.value for ep in entry_points_named(group, genai.SAMPLER_ENTRY_POINT)] == [
        "reliant_forge.genai._sampler:keep_sampler_from_env"
    ]
    assert entry_points_named("absent", genai.SAMPLER_ENTRY_POINT) == []


def test_configure_reads_the_otel_env(monkeypatch):
    monkeypatch.setenv("OTEL_SERVICE_NAME", "triage-api")
    monkeypatch.setenv("OTEL_RESOURCE_ATTRIBUTES", "deployment.environment.name=prod,service.namespace=acme")
    exporter = InMemorySpanExporter()
    provider = genai.configure(exporter=exporter, set_global=False)
    try:
        assert provider.sampler.get_description().startswith("KeepGenAI{")
        attrs = provider.resource.attributes
        assert attrs["service.name"] == "triage-api"
        assert attrs["deployment.environment.name"] == "prod"
        with provider.get_tracer("t").start_as_current_span("x"):
            pass
        provider.force_flush()
        assert [s.name for s in exporter.get_finished_spans()] == ["x"]
    finally:
        provider.shutdown()
