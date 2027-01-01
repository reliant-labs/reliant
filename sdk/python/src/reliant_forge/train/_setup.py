"""Providers and instruments for a training process.

``init(configure=True)`` builds a tracer, meter and logger provider from the
standard OTEL_* env for every signal the app has not configured itself, with
the run's resource attributes (``ml.run.id``, ``ml.attempt``,
``ml.world_size``) merged into the env resource. A signal whose global provider
was already set keeps it: the run attributes then ride on every point, span and
log record the SDK emits instead (the resource is immutable once built).
"""

from __future__ import annotations

import warnings
from dataclasses import dataclass, field
from typing import Any, Dict, List, Optional

from opentelemetry import _logs, metrics, trace

from . import _attrs as A


def _is_proxy_tracer(p: Any) -> bool:
    return isinstance(p, trace.ProxyTracerProvider)


def _is_proxy_meter(p: Any) -> bool:
    return type(p).__name__ == "_ProxyMeterProvider"


def _is_proxy_logger(p: Any) -> bool:
    return type(p).__name__ == "ProxyLoggerProvider"


@dataclass
class Providers:
    tracer_provider: Any
    meter_provider: Any
    logger_provider: Any
    #: Signals whose provider carries the run resource; the others get the
    #: run attributes on every point, span and log record.
    with_resource: frozenset = frozenset()
    #: Providers built here, flushed and shut down by Run.close().
    owned: List[Any] = field(default_factory=list)


def _otlp_exporters():
    """OTLP/HTTP span, metric and log exporters, or None (with a warning)
    when the ``otlp`` extra is not installed."""
    try:
        from opentelemetry.exporter.otlp.proto.http._log_exporter import OTLPLogExporter
        from opentelemetry.exporter.otlp.proto.http.metric_exporter import OTLPMetricExporter
        from opentelemetry.exporter.otlp.proto.http.trace_exporter import OTLPSpanExporter
    except ImportError:
        warnings.warn(
            "reliant_forge.train: opentelemetry-exporter-otlp-proto-http is not installed, so "
            "telemetry is recorded but not exported; pip install 'reliant-forge[otlp]'",
            stacklevel=4,
        )
        return None
    return OTLPSpanExporter(), OTLPMetricExporter(), OTLPLogExporter()


def build_providers(
    resource_attrs: Dict[str, Any],
    *,
    span_exporter=None,
    metric_reader=None,
    log_exporter=None,
    tracer: bool = True,
    meter: bool = True,
    logger: bool = True,
) -> Providers:
    """SDK providers for the selected signals, with a resource from the OTEL_*
    env plus ``resource_attrs``. With no exporters given, OTLP/HTTP when
    installed, else nothing is exported."""
    from opentelemetry.sdk._logs import LoggerProvider
    from opentelemetry.sdk._logs.export import BatchLogRecordProcessor
    from opentelemetry.sdk.metrics import MeterProvider
    from opentelemetry.sdk.metrics.export import PeriodicExportingMetricReader
    from opentelemetry.sdk.resources import Resource
    from opentelemetry.sdk.trace import TracerProvider
    from opentelemetry.sdk.trace.export import BatchSpanProcessor

    resource = Resource.create(resource_attrs)
    if span_exporter is None and metric_reader is None and log_exporter is None:
        otlp = _otlp_exporters()
        if otlp is not None:
            span_exporter, m, log_exporter = otlp
            metric_reader = PeriodicExportingMetricReader(m)
    owned: List[Any] = []
    tp = mp = lp = None
    if tracer:
        tp = TracerProvider(resource=resource)
        if span_exporter is not None:
            tp.add_span_processor(BatchSpanProcessor(span_exporter))
        owned.append(tp)
    if meter:
        mp = MeterProvider(resource=resource, metric_readers=[metric_reader] if metric_reader is not None else [])
        owned.append(mp)
    if logger:
        lp = LoggerProvider(resource=resource)
        if log_exporter is not None:
            lp.add_log_record_processor(BatchLogRecordProcessor(log_exporter))
        owned.append(lp)
    with_resource = frozenset(n for n, p in (("trace", tp), ("metrics", mp), ("logs", lp)) if p is not None)
    return Providers(tp, mp, lp, with_resource, owned)


def resolve_providers(
    resource_attrs: Dict[str, Any],
    configure: bool,
    tracer_provider=None,
    meter_provider=None,
    logger_provider=None,
) -> Providers:
    """Explicit providers win; then the globals the app set; then, with
    ``configure``, providers built here and installed as the globals."""
    tp = tracer_provider or trace.get_tracer_provider()
    mp = meter_provider or metrics.get_meter_provider()
    lp = logger_provider or _logs.get_logger_provider()
    need_t = configure and tracer_provider is None and _is_proxy_tracer(tp)
    need_m = configure and meter_provider is None and _is_proxy_meter(mp)
    need_l = configure and logger_provider is None and _is_proxy_logger(lp)
    if not (need_t or need_m or need_l):
        return Providers(tp, mp, lp)
    built = build_providers(resource_attrs, tracer=need_t, meter=need_m, logger=need_l)
    if need_t:
        trace.set_tracer_provider(built.tracer_provider)
        tp = built.tracer_provider
    if need_m:
        metrics.set_meter_provider(built.meter_provider)
        mp = built.meter_provider
    if need_l:
        _logs.set_logger_provider(built.logger_provider)
        lp = built.logger_provider
    return Providers(tp, mp, lp, built.with_resource, built.owned)


class Instruments:
    """The training instruments of slice-T contract §3, created once."""

    def __init__(self, meter) -> None:
        def mk(factory, spec, desc):
            name, unit = spec
            return factory(name, unit=unit, description=desc)

        def step_histogram(spec, desc):
            name, unit = spec
            try:
                return meter.create_histogram(
                    name, unit=unit, description=desc, explicit_bucket_boundaries_advisory=A.STEP_BUCKETS
                )
            except TypeError:  # pragma: no cover - a meter without the advisory
                return meter.create_histogram(name, unit=unit, description=desc)

        self.step = mk(meter.create_gauge, A.METRIC_STEP, "The step this rank last finished.")
        self.steps_total = mk(meter.create_gauge, A.METRIC_STEPS_TOTAL, "The run's planned total steps.")
        self.step_duration = step_histogram(
            A.METRIC_STEP_DURATION, "Step time; by ml.step.phase, or the whole step without it."
        )
        self.rank_step_duration = step_histogram(
            A.METRIC_RANK_STEP_DURATION,
            "Step time per rank: the whole step without ml.step.phase, data_wait and comm_exposed with it.",
        )
        self.tokens = mk(meter.create_counter, A.METRIC_TOKENS, "Tokens processed.")
        self.samples = mk(meter.create_counter, A.METRIC_SAMPLES, "Samples processed.")
        self.ckpt_duration = mk(
            meter.create_histogram, A.METRIC_CHECKPOINT_DURATION, "Checkpoint time by ml.checkpoint.op."
        )
        self.ckpt_bytes = mk(meter.create_counter, A.METRIC_CHECKPOINT_BYTES, "Checkpoint bytes by ml.checkpoint.op.")
        self.ckpt_step = mk(meter.create_gauge, A.METRIC_CHECKPOINT_STEP, "The last published checkpoint step.")


_EVENT_NAME_SUPPORTED: Optional[bool] = None


def emit_log(
    logger, event_name: Optional[str], body: Any, attributes: Dict[str, Any], severity: Any = None
) -> None:
    """Emit one log record named ``event_name`` (None: unnamed) at
    ``severity`` (default INFO). Older OpenTelemetry APIs (before 1.35, as in
    Ray's images) have no event name field; there the name rides as attribute
    ``event.name``, on an SDK record (``_legacy_record``)."""
    global _EVENT_NAME_SUPPORTED
    from opentelemetry._logs import LogRecord, SeverityNumber

    text = None if severity is None else severity.name.rstrip("0123456789")  # ERROR, WARN, ...
    if severity is None:
        severity = SeverityNumber.INFO
    if _EVENT_NAME_SUPPORTED is None:
        import inspect

        try:
            _EVENT_NAME_SUPPORTED = "event_name" in inspect.signature(LogRecord.__init__).parameters
        except (TypeError, ValueError):  # pragma: no cover
            _EVENT_NAME_SUPPORTED = False
    if _EVENT_NAME_SUPPORTED:
        kw = {} if event_name is None else {"event_name": event_name}
        logger.emit(LogRecord(body=body, attributes=attributes, severity_number=severity, severity_text=text, **kw))
        return
    attrs = dict(attributes) if event_name is None else dict(attributes, **{"event.name": event_name})
    logger.emit(_legacy_record(logger, body=body, attributes=attrs, severity_number=severity, severity_text=text))


def _legacy_record(logger, **kw: Any) -> Any:
    """An SDK log record for OpenTelemetry before 1.35, whose Logger.emit
    passes a record through as given: it carries the trace context (left
    unset, the OTLP exporter fails on the span id) and the logger's resource
    (left unset, the record ships on an empty resource, without the run)."""
    from opentelemetry import trace as _trace
    from opentelemetry.sdk._logs import LogRecord as SDKLogRecord

    ctx = _trace.get_current_span().get_span_context()
    resource = getattr(logger, "resource", None) or getattr(logger, "_resource", None)
    return SDKLogRecord(
        trace_id=ctx.trace_id, span_id=ctx.span_id, trace_flags=ctx.trace_flags, resource=resource, **kw
    )
