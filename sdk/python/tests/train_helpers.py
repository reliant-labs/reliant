"""In-memory OpenTelemetry providers for reliant_forge.train's tests."""

from __future__ import annotations

from typing import Any, Dict, List

from opentelemetry.sdk._logs import LoggerProvider
from opentelemetry.sdk._logs.export import SimpleLogRecordProcessor
from opentelemetry.sdk.metrics import MeterProvider
from opentelemetry.sdk.metrics.export import InMemoryMetricReader
from opentelemetry.sdk.trace import TracerProvider
from opentelemetry.sdk.trace.export import SimpleSpanProcessor
from opentelemetry.sdk.trace.export.in_memory_span_exporter import InMemorySpanExporter

try:
    from opentelemetry.sdk._logs.export import InMemoryLogRecordExporter as InMemoryLogExporter
except ImportError:  # pragma: no cover - older SDKs
    from opentelemetry.sdk._logs.export import InMemoryLogExporter  # type: ignore

from reliant_forge import train


class Telemetry:
    def __init__(self) -> None:
        self.spans = InMemorySpanExporter()
        self.reader = InMemoryMetricReader()
        self.logs = InMemoryLogExporter()
        self.tp = TracerProvider()
        self.tp.add_span_processor(SimpleSpanProcessor(self.spans))
        self.mp = MeterProvider(metric_readers=[self.reader])
        self.lp = LoggerProvider()
        self.lp.add_log_record_processor(SimpleLogRecordProcessor(self.logs))

    def init(self, **kw: Any) -> train.Run:
        kw.setdefault("run_id", "run-uid")
        kw.setdefault("configure", False)
        return train.init(tracer_provider=self.tp, meter_provider=self.mp, logger_provider=self.lp, **kw)

    def metrics(self) -> Dict[str, Any]:
        """name -> metric (with .unit and .data.data_points)."""
        out: Dict[str, Any] = {}
        data = self.reader.get_metrics_data()
        for rm in data.resource_metrics if data else []:
            for sm in rm.scope_metrics:
                for m in sm.metrics:
                    out[m.name] = m
        return out

    def points(self, name: str) -> List[Any]:
        m = self.metrics().get(name)
        return list(m.data.data_points) if m else []

    def log_records(self) -> List[Any]:
        out = []
        for d in self.logs.get_finished_logs():
            out.append(getattr(d, "log_record", d))
        return out

    def ended(self, name: str):
        return [s for s in self.spans.get_finished_spans() if s.name == name]
