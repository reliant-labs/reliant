"""The shared golden vectors (pkg/observe/genai/testdata/sdk_vectors.json),
replayed through the Python helpers: the same spans Go's helpers make, attribute
for attribute and type for type. The file's header says how a case reads."""

from __future__ import annotations

import asyncio

import pytest
from opentelemetry import trace
from opentelemetry.context import Context
from opentelemetry.sdk.trace.sampling import ALWAYS_OFF
from opentelemetry.trace import SpanKind, StatusCode

from reliant_forge import genai

from .conftest import load

VECTORS = load("sdk_vectors.json")["cases"]


def value_of(v: dict):
    (kind, val), = v.items()
    if kind == "double":
        return float(val)
    if kind == "string_array":
        return list(val)
    return val


def attrs_of(want: dict) -> dict:
    return {k: value_of(v) for k, v in want.items()}


def typed(value) -> dict:
    """An exported attribute value in the vectors' typed form."""
    if isinstance(value, bool):
        return {"bool": value}
    if isinstance(value, int):
        return {"int": value}
    if isinstance(value, float):
        return {"double": value}
    if isinstance(value, str):
        return {"string": value}
    if isinstance(value, (tuple, list)) and all(isinstance(x, str) for x in value):
        return {"string_array": list(value)}
    return {"unsupported": repr(value)}


def typed_attrs(attributes) -> dict:
    return {k: typed(v) for k, v in (attributes or {}).items()}


def raise_for(err: dict) -> BaseException:
    kind = err["kind"]
    if kind == "canceled":
        return asyncio.CancelledError()
    if kind == "timeout":
        return TimeoutError()
    if kind == "error":
        return RuntimeError(err["message"])
    raise AssertionError(f"unknown error kind {kind}")


START = {
    "start_workflow": genai.start_workflow,
    "start_node": genai.start_node,
    "start_agent": genai.start_agent,
    "start_chat": genai.start_chat,
    "start_tool": genai.start_tool,
}


def replay(case: dict) -> dict:
    """Run the case's steps; return each started span by its step name."""
    contexts: dict[str, Context] = {}
    spans: dict = {}
    root = Context()

    def ctx_in(step):
        return contexts[step["in"]] if "in" in step else root

    for step in case["steps"]:
        do, args = step["do"], dict(step.get("args", {}))
        if "attributes" in args:
            args["attributes"] = attrs_of(args["attributes"])
        if do == "scope":
            contexts[step["as"]] = genai.with_scope(attrs_of(step["attributes"]), ctx_in(step))
        elif do in START:
            s = START[do](**args, context=ctx_in(step))
            spans[step["as"]] = s.start()
            contexts[step["as"]] = s.context
        elif do == "start_plain":
            span = trace.get_tracer("plain").start_span(args["name"], context=ctx_in(step))
            spans[step["as"]] = span
            contexts[step["as"]] = trace.set_span_in_context(span, ctx_in(step))
        elif do == "set_usage":
            genai.set_usage(spans[step["span"]], genai.Usage(**args))
        elif do == "set_response":
            usage = genai.Usage(**args.pop("usage", {}))
            genai.set_response(spans[step["span"]], genai.Response(**args, usage=usage))
        elif do == "first_token":
            genai.first_token(spans[step["span"]])
        elif do == "retry_wait":
            genai.retry_wait(spans[step["span"]], genai.Retry(**args))
        elif do == "end":
            err = step.get("error")
            if err is None:
                genai.end(spans[step["span"]])
            else:
                genai.end(spans[step["span"]], raise_for(err), error_type=err.get("error_type") or None)
        else:
            raise AssertionError(f"unknown step {do}")
    return spans


KINDS = {SpanKind.INTERNAL: "internal", SpanKind.CLIENT: "client", SpanKind.SERVER: "server"}
CODES = {StatusCode.UNSET: "unset", StatusCode.ERROR: "error", StatusCode.OK: "ok"}


@pytest.mark.parametrize("case", VECTORS, ids=[c["name"][:60] for c in VECTORS])
def test_sdk_vectors(case, recorder):
    sampler = None
    if case.get("sampler") == "keep_never":
        sampler = genai.KeepSampler(ALWAYS_OFF)
    elif case.get("sampler"):
        raise AssertionError(f"unknown sampler {case['sampler']}")
    recorder.install(sampler)
    started = replay(case)

    ended = {s.context.span_id: s for s in recorder.ended()}
    step_of = {s.get_span_context().span_id: name for name, s in started.items()}
    for name in case["want"].get("dropped", []):
        assert started[name].get_span_context().span_id not in ended, f"{name} was exported"
    assert len(ended) == len(case["want"]["spans"])

    for name, want in case["want"]["spans"].items():
        got = ended.get(started[name].get_span_context().span_id)
        assert got is not None, f"span {name} was not exported"
        assert got.name == want["name"], name
        assert KINDS[got.kind] == want["kind"], name
        parent = step_of.get(got.parent.span_id, "<unknown>") if got.parent is not None else None
        assert parent == want["parent"], name
        assert typed_attrs(got.attributes) == want["attributes"], name
        assert [e.name for e in got.events] == [e["name"] for e in want["events"]], name
        for ev, we in zip(got.events, want["events"]):
            if "attributes" in we:
                assert typed_attrs(ev.attributes) == we["attributes"], f"{name}: {we['name']}"
        assert CODES[got.status.status_code] == want["status"]["code"], name
        if "description" in want["status"]:
            assert got.status.description == want["status"]["description"], name
