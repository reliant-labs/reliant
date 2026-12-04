"""KeepSampler: AI spans are never sampled away.

They are few (one per model call) and every token total is a sum over them, so
a sampled-away call is a missing cost. The twin of Go's ``genai.KeepSampler``.
"""

from __future__ import annotations

import os
from typing import Optional, Sequence

from opentelemetry.context import Context
from opentelemetry.sdk.trace.sampling import (
    ALWAYS_ON,
    Decision,
    ParentBased,
    Sampler,
    SamplingResult,
    TraceIdRatioBased,
)
from opentelemetry.trace import Link, SpanKind, get_current_span
from opentelemetry.trace.span import TraceState
from opentelemetry.util.types import Attributes

from ._attrs import ATTR_OPERATION_NAME

#: The name ``OTEL_TRACES_SAMPLER`` selects KeepSampler by (the
#: ``opentelemetry_traces_sampler`` entry point), for an app the
#: ``opentelemetry-instrument`` agent configures.
SAMPLER_ENTRY_POINT = "forge_genai_keep"


def is_ai_span(attributes: Optional[Attributes]) -> bool:
    """Whether a span that starts with ``attributes`` is an AI span: it carries
    gen_ai.operation.name or any forge.ai.* attribute (a workflow node carries
    no operation, but a run's tree needs it)."""
    for k in attributes or {}:
        if k == ATTR_OPERATION_NAME or k.startswith("forge.ai."):
            return True
    return False


class KeepSampler(Sampler):
    """Records and samples every AI span (``is_ai_span`` over its start
    attributes) and leaves every other span to ``base``.

    A kept AI span under an unsampled parent is exported without that parent;
    it still counts in every total. The start helpers pass their attributes at
    start, which is what lets this sampler see them::

        TracerProvider(sampler=KeepSampler(ParentBased(TraceIdRatioBased(0.1))))
    """

    def __init__(self, base: Sampler) -> None:
        self._base = base

    def should_sample(
        self,
        parent_context: Optional[Context],
        trace_id: int,
        name: str,
        kind: Optional[SpanKind] = None,
        attributes: Attributes = None,
        links: Optional[Sequence[Link]] = None,
        trace_state: Optional[TraceState] = None,
    ) -> SamplingResult:
        if is_ai_span(attributes):
            parent = get_current_span(parent_context).get_span_context()
            state = parent.trace_state if parent is not None and parent.is_valid else None
            # The SDK takes the span's attributes from the result: pass them on.
            return SamplingResult(Decision.RECORD_AND_SAMPLE, attributes, state)
        return self._base.should_sample(parent_context, trace_id, name, kind, attributes, links, trace_state)

    def get_description(self) -> str:
        return "KeepGenAI{" + self._base.get_description() + "}"


def keep_sampler_from_env(arg: Optional[str] = None) -> Sampler:
    """The ``forge_genai_keep`` sampler factory: KeepSampler over
    parentbased_traceidratio at ``arg`` (OTEL_TRACES_SAMPLER_ARG) when it is a
    ratio, else over parentbased_always_on, the SDK's default."""
    if arg is None:
        arg = os.environ.get("OTEL_TRACES_SAMPLER_ARG")
    base: Sampler = ParentBased(ALWAYS_ON)
    if arg:
        try:
            base = ParentBased(TraceIdRatioBased(float(arg)))
        except ValueError:
            pass
    return KeepSampler(base)
