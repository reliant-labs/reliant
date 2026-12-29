package serverkit

// release.go — the release handshake: a browser and the service it calls
// tell each other which release each runs (version-skew handling).
//
// # The problem
//
// A deploy replaces the backend under every open tab. A tab loaded from
// release N keeps running N's JavaScript for as long as it stays open while
// its calls reach N+1, and during a rollout a tab already on N+1 reaches pods
// still on N. `buf breaking` refuses wire breaks; what remains is semantic
// skew — an rpc or field one side does not have yet, a field now required, a
// changed enum — and nothing told either side it was happening.
//
// # The wire contract
//
// Request (sent by @reliantlabs/forge-web-runtime's releaseInterceptor):
//
//	x-forge-release      the release the tab loaded (its runtime config's
//	                     FORGE_RELEASE)
//	x-forge-release-seq  that release's sequence (FORGE_RELEASE_SEQ), when
//	                     the deploy resolved one
//
// Response, on every reply including errors:
//
//	x-forge-release      the service's own release (FORGE_RELEASE)
//	x-forge-release-seq  its sequence (FORGE_RELEASE_SEQ), when known
//
// The tab compares the service's release with its own and, on a mismatch,
// offers a reload (the runtime's `skew.reload` policy).
//
// # The floor
//
// A service that declares `skew.min_client_release` (kcl/workload.k
// WorkloadSkew) answers a caller whose release is OLDER than the floor
// FailedPrecondition with `x-forge-error-reason: client_outdated`, and the
// runtime reloads the tab onto the live release. Release ids are not
// orderable, so "older" is decided on sequences: the floor's
// (FORGE_MIN_CLIENT_RELEASE_SEQ) against the caller's x-forge-release-seq.
// A caller that names no release or no sequence (an older runtime, curl,
// another service) is never refused, and neither is one on the floor
// release itself or on the service's own release.
//
// # What is recorded
//
// The server span gets forge.release (the service's), forge.client_release
// (the caller's, when it sent a valid one) and forge.release.skew — same,
// skewed, outdated or unknown — and the built-in counter
// forge.rpc.release_skew counts calls by that class. Release ids never go on
// the metric: the span is where they are read.

import (
	"context"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"connectrpc.com/connect"
	connectv2 "connectrpc.com/connect/v2"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/reliant-labs/forge/pkg/observe/metrics"
	"github.com/reliant-labs/forge/pkg/svcerr"
)

// The release handshake's headers, in both directions (see the file header).
const (
	// ReleaseHeader carries a release id: the caller's on a request, the
	// service's on a response.
	ReleaseHeader = "x-forge-release"
	// ReleaseSeqHeader carries that release's sequence, a decimal integer
	// that orders releases (larger is newer).
	ReleaseSeqHeader = "x-forge-release-seq"
	// MinClientReleaseHeader is the error metadata a client_outdated refusal
	// names the service's floor release in.
	MinClientReleaseHeader = "x-forge-min-client-release"
)

// ReasonClientOutdated is the svcerr reason (x-forge-error-reason) of a call
// refused because the caller's release is older than the service's floor.
// The frontend runtime reloads the tab on it.
const ReasonClientOutdated = "client_outdated"

// The environment the workload render injects (kcl/render.k _release_env).
const (
	// EnvRelease is the release the workload runs.
	EnvRelease = "FORGE_RELEASE"
	// EnvReleaseSeq is that release's sequence.
	EnvReleaseSeq = "FORGE_RELEASE_SEQ"
	// EnvMinClientRelease is the declared floor, skew.min_client_release.
	EnvMinClientRelease = "FORGE_MIN_CLIENT_RELEASE"
	// EnvMinClientReleaseSeq is the floor's sequence.
	EnvMinClientReleaseSeq = "FORGE_MIN_CLIENT_RELEASE_SEQ"
)

// The span attributes ReleaseInterceptor records on the server span.
const (
	// ReleaseAttr is the service's own release.
	ReleaseAttr = "forge.release"
	// ClientReleaseAttr is the release the caller loaded.
	ClientReleaseAttr = "forge.client_release"
	// ReleaseSkewAttr is the call's class: one of the ReleaseSkew* values.
	// It is also the one attribute of the forge.rpc.release_skew counter.
	ReleaseSkewAttr = "forge.release.skew"
)

// The values of ReleaseSkewAttr.
const (
	// ReleaseSkewSame: the caller runs the service's release.
	ReleaseSkewSame = "same"
	// ReleaseSkewSkewed: the caller runs another release.
	ReleaseSkewSkewed = "skewed"
	// ReleaseSkewOutdated: the caller is older than the floor; refused.
	ReleaseSkewOutdated = "outdated"
	// ReleaseSkewUnknown: the caller or the service names no release.
	ReleaseSkewUnknown = "unknown"
)

// releaseSkewMetric is the built-in counter of calls by ReleaseSkewAttr.
const releaseSkewMetric = "forge.rpc.release_skew"

// maxReleaseLen bounds a release id read off the wire, as kcl/workload.k
// bounds a declared one.
const maxReleaseLen = 128

// ReleaseConfig is what ReleaseInterceptor knows about the service's release
// and the floor it enforces. ReleaseConfigFromEnv reads it from the
// environment the workload render injects; the zero value records the
// caller's release and enforces nothing.
type ReleaseConfig struct {
	// Release is the service's own release, stamped on every response. ""
	// (a dev process, a render no release named) stamps nothing and
	// classifies every call unknown.
	Release string
	// Seq is Release's sequence; 0 is unknown.
	Seq int64
	// MinClientRelease is the oldest release a caller may run
	// (skew.min_client_release); it names the floor in a refusal.
	MinClientRelease string
	// MinClientSeq is MinClientRelease's sequence. A caller whose sequence
	// is lower is refused client_outdated. 0 enforces nothing — a floor whose
	// sequence the deploy did not resolve is logged once and not enforced.
	MinClientSeq int64
	// Meter creates the forge.rpc.release_skew counter. nil is the global
	// OpenTelemetry meter.
	Meter metric.Meter
	// Logger reports a floor that cannot be enforced. nil is slog.Default().
	Logger *slog.Logger
}

func releaseConfigFrom(getenv func(string) string) ReleaseConfig {
	rel := strings.TrimSpace(getenv(EnvRelease))
	if rel == "" {
		rel = resourceServiceVersion(getenv("OTEL_RESOURCE_ATTRIBUTES"))
	}
	return ReleaseConfig{
		Release:          rel,
		Seq:              parseSeq(getenv(EnvReleaseSeq)),
		MinClientRelease: strings.TrimSpace(getenv(EnvMinClientRelease)),
		MinClientSeq:     parseSeq(getenv(EnvMinClientReleaseSeq)),
	}
}

// resourceServiceVersion is service.version in an OTEL_RESOURCE_ATTRIBUTES
// value (W3C baggage-style, percent-encoded), or "".
func resourceServiceVersion(attrs string) string {
	for _, kv := range strings.Split(attrs, ",") {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(k) != "service.version" {
			continue
		}
		if dec, err := url.PathUnescape(strings.TrimSpace(v)); err == nil {
			return dec
		}
		return strings.TrimSpace(v)
	}
	return ""
}

// parseSeq is a positive sequence, or 0.
func parseSeq(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// validRelease reports whether s is a release id ReleaseInterceptor records:
// non-empty, at most maxReleaseLen, and of kcl/workload.k's alphabet
// (letters, digits, `_`, `.`, `+`, `-`). Anything else from the wire is
// treated as no release, so it can never reach a span or a log as written.
func validRelease(s string) bool {
	if s == "" || len(s) > maxReleaseLen {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '_' || r == '.' || r == '+' || r == '-':
		default:
			return false
		}
	}
	return true
}

// releaseCheck is the handshake shared by the v1 and v2 interceptors.
type releaseCheck struct {
	cfg     ReleaseConfig
	counter metric.Int64Counter // nil: the meter refused the instrument
}

func newReleaseCheck(cfg ReleaseConfig) *releaseCheck {
	if !validRelease(cfg.Release) {
		cfg.Release = ""
	}
	c := &releaseCheck{cfg: cfg}
	meter := cfg.Meter
	if meter == nil {
		meter = otel.Meter(meterName)
	}
	s := metrics.BuiltinSpec(releaseSkewMetric)
	if ctr, err := meter.Int64Counter(s.Name, metric.WithUnit(s.Unit), metric.WithDescription(s.Description)); err == nil {
		c.counter = ctr
	}
	if cfg.MinClientRelease != "" && cfg.MinClientSeq == 0 {
		logger := cfg.Logger
		if logger == nil {
			logger = slog.Default()
		}
		logger.Warn("serverkit.ReleaseInterceptor: a client release floor is declared but its sequence was not resolved, so it is not enforced",
			"min_client_release", cfg.MinClientRelease,
			"hint", "forge env deploy resolves "+EnvMinClientReleaseSeq+" from the env's release ledger; a render that names no release, a ledger it could not read, or a floor the ledger does not hold leaves it unset")
	}
	return c
}

// headerSetter and headerGetter are the slices of http.Header and connect
// v2's *Header the handshake uses, so one check serves both.
type headerSetter interface{ Set(key, value string) }
type headerGetter interface{ Get(key string) string }

// stamp writes the service's release onto a response's headers.
func (c *releaseCheck) stamp(h headerSetter) {
	if h == nil || c.cfg.Release == "" {
		return
	}
	h.Set(ReleaseHeader, c.cfg.Release)
	if c.cfg.Seq > 0 {
		h.Set(ReleaseSeqHeader, strconv.FormatInt(c.cfg.Seq, 10))
	}
}

// classify records the call's skew on the span and the counter, and returns
// the refusal for a caller older than the floor (nil otherwise).
func (c *releaseCheck) classify(ctx context.Context, h headerGetter) error {
	client := strings.TrimSpace(h.Get(ReleaseHeader))
	if !validRelease(client) {
		client = ""
	}
	clientSeq := int64(0)
	if client != "" {
		clientSeq = parseSeq(h.Get(ReleaseSeqHeader))
	}

	class := ReleaseSkewUnknown
	switch {
	case c.outdated(client, clientSeq):
		class = ReleaseSkewOutdated
	case client == "" || c.cfg.Release == "":
	case client == c.cfg.Release:
		class = ReleaseSkewSame
	default:
		class = ReleaseSkewSkewed
	}

	attrs := []attribute.KeyValue{attribute.String(ReleaseSkewAttr, class)}
	if c.cfg.Release != "" {
		attrs = append(attrs, attribute.String(ReleaseAttr, c.cfg.Release))
	}
	if client != "" {
		attrs = append(attrs, attribute.String(ClientReleaseAttr, client))
	}
	trace.SpanFromContext(ctx).SetAttributes(attrs...)
	if c.counter != nil {
		c.counter.Add(ctx, 1, metric.WithAttributes(attribute.String(ReleaseSkewAttr, class)))
	}
	if class != ReleaseSkewOutdated {
		return nil
	}
	err := svcerr.FailedPrecondition("this page runs release " + client + ", older than the oldest release this service still answers (" +
		c.cfg.MinClientRelease + "); reload the page to update")
	return svcerr.WithMetadata(svcerr.WithReason(err, ReasonClientOutdated), MinClientReleaseHeader, c.cfg.MinClientRelease)
}

// outdated reports whether a caller on client (sequence clientSeq) is older
// than the floor. Only a caller that names both is ever refused, and never
// one on the floor release itself or on the service's own release.
func (c *releaseCheck) outdated(client string, clientSeq int64) bool {
	return c.cfg.MinClientSeq > 0 && client != "" && clientSeq > 0 &&
		clientSeq < c.cfg.MinClientSeq &&
		client != c.cfg.MinClientRelease && client != c.cfg.Release
}

// ReleaseInterceptor is the release handshake (see the file header) for a
// connect-go v1 server: it stamps the service's release on every response,
// records the caller's on the server span and the forge.rpc.release_skew
// counter, and refuses a caller older than cfg's floor client_outdated.
// NewChain installs it by default, from ReleaseConfigFromEnv. Put it inside
// the trace interceptor, so the span it annotates is the server's.
//
// connect-go v2 servers use ReleaseInterceptorV2.
func ReleaseInterceptor(cfg ReleaseConfig) connect.Interceptor {
	return &releaseInterceptor{check: newReleaseCheck(cfg)}
}

type releaseInterceptor struct {
	check *releaseCheck
}

// WrapUnary stamps through the handler's CallInfo, which connect merges into
// the response headers on success and on error alike.
func (i *releaseInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		if req.Spec().IsClient {
			return next(ctx, req)
		}
		if info, ok := connect.CallInfoForHandlerContext(ctx); ok {
			i.check.stamp(info.ResponseHeader())
		}
		if err := i.check.classify(ctx, req.Header()); err != nil {
			return nil, svcerr.ToConnect(err)
		}
		return next(ctx, req)
	}
}

// WrapStreamingClient leaves outbound streams alone.
func (i *releaseInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

// WrapStreamingHandler stamps the stream's response headers before the
// handler sends anything.
func (i *releaseInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		i.check.stamp(conn.ResponseHeader())
		if err := i.check.classify(ctx, conn.RequestHeader()); err != nil {
			return svcerr.ToConnect(err)
		}
		return next(ctx, conn)
	}
}

// ReleaseInterceptorV2 is ReleaseInterceptor for a connect-go v2 server.
// NewChainV2 installs it by default.
func ReleaseInterceptorV2(cfg ReleaseConfig) connectv2.ServerInterceptor {
	check := newReleaseCheck(cfg)
	var warn sync.Once
	return func(next connectv2.ServerFunc) connectv2.ServerFunc {
		return func(ctx context.Context, spec connectv2.Spec, stream connectv2.ServerStream) error {
			info, ok := connectv2.CallInfoForServerContext(ctx)
			if !ok {
				warn.Do(func() {
					slog.WarnContext(ctx, "serverkit.ReleaseInterceptorV2: no call info on the request context; the release handshake is skipped",
						"procedure", spec.Procedure)
				})
				return next(ctx, spec, stream)
			}
			check.stamp(info.ResponseHeader())
			if err := check.classify(ctx, info.RequestHeader()); err != nil {
				// RejectV2, not ToConnectV2: this interceptor sits outside
				// svcerr.InterceptorV2, so the refusal's reason metadata is
				// written here or not at all.
				return svcerr.RejectV2(ctx, err)
			}
			return next(ctx, spec, stream)
		}
	}
}
