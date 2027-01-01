// Package observe provides observability primitives for forge-generated
// services: Connect interceptors for logging, tracing, metrics, recovery,
// and request-id correlation at the RPC edge, and the in-process
// ComponentChain that forge's generated decorators route every internal
// Service method through.
//
// # Where spans come from
//
// A request should read as a tree: the RPC, the business methods it calls,
// and the SQL and outbound calls those make. Each layer is instrumented where
// forge owns the boundary, so none of it depends on someone remembering to
// add a span:
//
//   - the RPC edge: the Connect interceptor chain below (Chain /
//     DefaultMiddlewares), one server span per call;
//   - business methods: every contract.go package whose constructor returns
//     its Service interface gets a generated decorator (middleware_gen.go)
//     that opens one span per method, records call metrics and logs failures,
//     through DefaultComponentChain or the package's own observe_chain.go
//     seam. It is the default; `// forge:no-observe` on the package (or one
//     method) opts out, and lifecycle methods (Run, Drain, Close, Ready)
//     delegate directly unless marked `// forge:observe`. compose.go
//     constructs the package wrapped. Each
//     method carries a generated *Op (component_op.go), so its span also
//     names its code (forge.op, code.function.name, code.file.path), is
//     marked forge.slow when the call runs far above the op's own normal,
//     and records one redacted forge.forensics event on a server-fault error
//     or a slow call (component_forensics.go);
//   - outbound calls: NewClientStack for Connect clients.
//
// The per-call helpers (TraceCall, LogCall, RecordCall) remain for code
// that is not a contract package. They are the exception: an earlier
// version of this package recommended them over generated decorators, and
// in practice they were not written — most traces were a single span.
//
// # The interceptor chain
//
// Most projects want a canonical chain. DefaultMiddlewares returns it:
//
//	interceptors := observe.DefaultMiddlewares(observe.DefaultMiddlewareDeps{
//	    Logger:  logger,
//	    Tracer:  tracer,
//	    Meter:   meter,
//	})
//
// Order matters; see the DefaultMiddlewares docstring for the rationale.
// Both DefaultMiddlewares and Chain end with svcerr.Interceptor, so a
// handler's svcerr error reaches the client with its Connect code.
//
// Projects that want a custom chain compose interceptors directly, and add
// svcerr.Interceptor() last themselves:
//
//	interceptors := []connect.Interceptor{
//	    observe.RecoveryInterceptor(logger),
//	    observe.RequestIDInterceptor(),
//	    observe.LoggingInterceptor(logger),
//	    auth.Interceptor(...),
//	}
//
// # connect-go v2
//
// A project on connect-go v2 (connectrpc.com/connect/v2) uses the V2 form of
// every Connect-typed symbol here — ChainV2 / DepsV2, DefaultMiddlewaresV2,
// LoggingInterceptorV2 and the other XInterceptorV2s, Deadline.InterceptorV2,
// TrustRemoteByV2, NewClientStackV2 — and passes the chain to
// connectv2.NewServer. Behaviour is the v1 form's: the same log records,
// spans, metrics and headers (interceptors_v2.go). The trust classifiers take
// connect-free inputs (TraceTrustClassifier, HeaderReader), since v2 has no
// Peer type.
//
// # The environment contract
//
// The interface between a forge app and whatever collector exists is the
// standard OpenTelemetry environment. The app never learns the backend: the
// platform renders these variables and Setup obeys them.
//
//	OTEL_EXPORTER_OTLP_ENDPOINT   base URL of the collector, e.g. http://127.0.0.1:4318
//	OTEL_EXPORTER_OTLP_PROTOCOL   http/protobuf (default, port 4318) or grpc (port 4317)
//	OTEL_EXPORTER_OTLP_HEADERS    k=v,k2=v2 — e.g. authorization=<key>
//	OTEL_EXPORTER_OTLP_{TRACES,METRICS,LOGS}_{ENDPOINT,PROTOCOL,HEADERS}
//	                              per-signal overrides of the three above
//	OTEL_SERVICE_NAME             wins over Config.ServiceName (the compile-time default)
//	OTEL_RESOURCE_ATTRIBUTES      merged into the resource; carries
//	                              deployment.environment.name=<forge env name>;
//	                              Config.ResourceAttributes win over it
//	OTEL_SDK_DISABLED=true        every export off
//	OTEL_{TRACES,METRICS}_EXPORTER=none   that signal off
//	OTEL_LOGS_EXPORTER=otlp       the explicit switch that turns OTLP logs ON
//
// Timeout, compression, TLS and the rest of the OTLP exporter variables are
// read by the exporters themselves. Config.OTLPEndpoint, when set, overrides the
// endpoint variables (it is a base URL; /v1/<signal> is appended for
// http/protobuf); headers and protocol always come from the environment.
// otelenv.go is the only file in this package that calls os.Getenv.
//
// With no endpoint from any source nothing is exported — only the Prometheus
// /metrics reader is wired — but the W3C TraceContext+Baggage propagator is
// installed regardless, so an incoming traceparent is still honoured and
// forwarded by every observe client.
//
// With export on, Setup also records Go runtime metrics
// (go.opentelemetry.io/contrib/instrumentation/runtime).
//
// # Resource metrics
//
// With export on or off, Setup registers the process and host resource
// metrics of pkg/resmetrics on its meter provider, so they are on /metrics
// and, with export on, in OTLP: the process's CPU, RSS, fds against their
// limit, threads, context switches, page faults, disk IO and uptime, and the
// machine's CPU, load, memory, swap, filesystems and fd/pid pressure, or —
// inside a Kubernetes pod — the container's cgroup v2 memory, OOM kills,
// pressure, throttling and pids instead of the node's. One switch turns them
// down, and wins over Config.ResourceMetrics:
//
//	FORGE_OBSERVE_RESOURCE_METRICS   auto (default) | all | process | host | off
//	FORGE_OBSERVE_RESOURCE_INTERVAL  max age of a sample, a Go duration (15s; at least 1s)
//
// off starts no sampler. OTEL_SDK_DISABLED and OTEL_METRICS_EXPORTER=none
// govern export only and leave /metrics as it is. A deployed workload gets
// FORGE_OBSERVE_RESOURCE_METRICS from its KCL `resource_metrics`, or from the
// env's ObservabilitySignals.resource_metrics (skill observability/resources).
//
// The readers cover linux, darwin and windows; each platform reports what it
// can measure and leaves the rest out (windows reports open handles in place
// of fds; the resmetrics package doc lists the gaps). Resources returns the
// sampler Setup started, so a binary that projects the same numbers into its
// own protocol — a heartbeat, a status page — reads Resources().Latest() or
// Subscribe instead of starting a second one; it is nil when the switch is
// off.
//
// The readers cover linux, darwin and windows; each platform reports what it
// can measure and leaves the rest out (windows reports open handles in place
// of fds; the resmetrics package doc lists the gaps). Resources returns the
// sampler Setup started, so a binary that projects the same numbers into its
// own protocol — a heartbeat, a status page — reads Resources().Latest() or
// Subscribe instead of starting a second one; it is nil when the switch is
// off.
//
// # Relayed spans
//
// A process outside the trust boundary (a daemon in a user's workspace, a
// mobile relay) can record spans without holding a collector credential.
// NewRelayTracerProvider gives it a provider that only continues traces an
// upstream sampled and hands each batch, an OTLP ExportTraceServiceRequest, to
// a RelaySink; the edge ships the bytes over a channel it already has to a
// trusted server. That server calls TraceForwarder.Forward, which bounds the
// payload, keeps only the traces its RelayPolicy allows, overwrites the
// resource attributes that name the edge, and sends the spans to its own
// collector with the configuration of Setup's trace exporter (relay.go,
// relay_forward.go).
//
// # Logs
//
// serverkit's logger writes JSON lines to stdout. NewLogHandler adds trace_id
// and span_id to every record logged with a context that holds a valid span
// (use the *Context methods: logger.InfoContext(ctx, ...)). Log shipping is
// ONE path per environment: the collector reads the stdout/file stream. The
// OTLP logs exporter (OTEL_LOGS_EXPORTER=otlp or Config.OTLPLogs) is off by
// default and is MUTUALLY EXCLUSIVE with that collection: it does not replace
// stdout, so enabling both ships every line twice.
//
// A line read from stdout has no SDK resource, so each JSON line carries the
// process resource under LogKeyResource ("resource"): the LogResourceKeys
// (service.name, service.version, service.namespace,
// deployment.environment.name, service.instance.id) of the resource Setup
// builds for traces and metrics, encoded once per logger. Collectors lift
// them into the record's resource (forge's node agent and local forwarder do;
// see pkg/deploy). A panic or any line without the field carries no version.
//
// # Error records
//
// A log record at ERROR or above is a server error event, and NewLogHandler
// gives it what an issue is grouped by, on both shipping paths (the stdout
// line and the OTLP bridge), and nothing at lower levels:
//
//   - code.function.name, code.file.path, code.line.number: the call site,
//     read from the record's PC, so a logger that builds its own record and
//     calls Handler().Handle directly (Temporal's slog adapter) names its
//     caller rather than a handler frame.
//
//   - exception.type and exception.message: the innermost error of the
//     record's first error-valued attribute (svcerr's withheld cause first,
//     then Unwrap to the end, the first branch of a multi-error). Type is
//     %T; the message is bounded to MaxExceptionMessage (1 KiB). Attributes
//     the call site already set are kept.
//
//   - exception.stacktrace, from LogPanic and from svcerr. LogPanic is what
//     every recover path in forge calls; its record's PC is the panicking
//     frame, so panics group by where they happened, not by where they were
//     recovered. svcerr captures a bounded stack (32 frames, 8 KiB,
//     module-relative paths) where a server fault — Internal, Unknown,
//     DataLoss or Unavailable — is first built or wrapped, and the record
//     carries it, with its innermost application frame as the call site above
//     (so an "rpc failed" issue groups by the handler's failing code, not by
//     the interceptor that logged it). Client-class errors capture none, and a
//     stack never crosses the wire to the client. The same stack rides the
//     span's exception event and the log.error event.
//
//     Error text is recorded with the credential formats pkg/redact knows
//     removed, then cut to MaxExceptionMessage: exception.message, an
//     error-valued attribute and a span's status description. The log message
//     and stacks are redacted but not shortened. Only what is recorded changes,
//     never the error. It is a backstop, not a guarantee: a credential in an
//     unknown format, an encoded one, or one in any other attribute is
//     recorded as it is (error_text.go).
//
//   - error.group, from ErrorGroup(ctx, name) only: an explicit issue name
//     for the failure whose derived grouping is wrong.
//
// A record at any level becomes an issue event of a named source when it
// carries issue.source (IssueSource(ctx, name)). Such issues are listed apart
// from errors (`forge obs issues --source <name>`), and never count as errors
// unless the record is also at ERROR.
package observe
