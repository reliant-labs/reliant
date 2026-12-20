"""Shared fixtures: the contract files forge's Go package owns, and a tracer
provider that records every ended span."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Iterator

import pytest
from opentelemetry import trace
from opentelemetry.sdk.trace import TracerProvider
from opentelemetry.sdk.trace.export import SimpleSpanProcessor
from opentelemetry.sdk.trace.export.in_memory_span_exporter import InMemorySpanExporter

#: pkg/observe/genai/testdata in this checkout: the Go package owns the
#: contract, and the Python helpers are held to it.
TESTDATA = Path(__file__).resolve().parents[3] / "pkg" / "observe" / "genai" / "testdata"


def load(name: str):
    return json.loads((TESTDATA / name).read_text(encoding="utf-8"))


class Recorder:
    """A tracer provider, swapped in for the global one, that keeps every
    ended span."""

    def __init__(self) -> None:
        self.exporter = InMemorySpanExporter()
        self.provider: TracerProvider | None = None

    def install(self, sampler=None) -> "Recorder":
        kwargs = {"sampler": sampler} if sampler is not None else {}
        self.provider = TracerProvider(**kwargs)
        self.provider.add_span_processor(SimpleSpanProcessor(self.exporter))
        # The global provider can be set only once per process; the helpers
        # read it through trace.get_tracer, so patch the getter's source.
        trace._TRACER_PROVIDER = self.provider  # type: ignore[attr-defined]
        return self

    def ended(self):
        return self.exporter.get_finished_spans()


@pytest.fixture
def recorder() -> Iterator[Recorder]:
    prev = trace._TRACER_PROVIDER  # type: ignore[attr-defined]
    r = Recorder()
    try:
        yield r
    finally:
        trace._TRACER_PROVIDER = prev  # type: ignore[attr-defined]
        if r.provider is not None:
            r.provider.shutdown()
