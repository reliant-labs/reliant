"""configure(): an OpenTelemetry tracer provider from the standard OTEL_* env.

``forge obs init`` prints the variables (OTEL_EXPORTER_OTLP_ENDPOINT,
OTEL_EXPORTER_OTLP_HEADERS, OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf,
OTEL_SERVICE_NAME, OTEL_RESOURCE_ATTRIBUTES); upstream's SDK and OTLP/HTTP
exporter read every one of them, so this only adds the piece forge cares
about, KeepSampler. An app that already builds its own provider, or runs under
``opentelemetry-instrument``, does not need it: wrap its sampler in
KeepSampler, or set ``OTEL_TRACES_SAMPLER=forge_genai_keep``.
"""

from __future__ import annotations

from typing import Optional

from opentelemetry import trace
from opentelemetry.sdk.trace import TracerProvider
from opentelemetry.sdk.trace.export import BatchSpanProcessor, SpanExporter
from opentelemetry.sdk.trace.sampling import Sampler

from ._sampler import KeepSampler, keep_sampler_from_env


def configure(
    *,
    base_sampler: Optional[Sampler] = None,
    exporter: Optional[SpanExporter] = None,
    set_global: bool = True,
) -> TracerProvider:
    """Build a tracer provider whose sampler is KeepSampler over
    ``base_sampler`` (parentbased_always_on, or the ratio in
    OTEL_TRACES_SAMPLER_ARG), with its resource from OTEL_SERVICE_NAME and
    OTEL_RESOURCE_ATTRIBUTES, exporting in batches to ``exporter`` (the OTLP/HTTP
    exporter, configured from OTEL_EXPORTER_OTLP_*, when None). It becomes the
    global provider unless ``set_global`` is False."""
    sampler: Sampler = KeepSampler(base_sampler) if base_sampler is not None else keep_sampler_from_env()
    provider = TracerProvider(sampler=sampler)
    if exporter is None:
        try:
            from opentelemetry.exporter.otlp.proto.http.trace_exporter import OTLPSpanExporter
        except ImportError as e:  # pragma: no cover - depends on the extra
            raise ImportError(
                "reliant_forge.genai.configure() exports over OTLP/HTTP, which needs "
                "opentelemetry-exporter-otlp-proto-http: pip install 'reliant-forge[otlp]', "
                "or pass exporter="
            ) from e
        exporter = OTLPSpanExporter()
    provider.add_span_processor(BatchSpanProcessor(exporter))
    if set_global:
        trace.set_tracer_provider(provider)
    return provider
