package serverkit_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"
	connectv2 "connectrpc.com/connect/v2"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/reliant-labs/forge/pkg/middleware"
	"github.com/reliant-labs/forge/pkg/mountkit"
	"github.com/reliant-labs/forge/pkg/serverkit"
	"github.com/reliant-labs/forge/pkg/svcerr"
)

const releasePingProcedure = "/test.v1.PingService/Ping"

// spanOpener opens a server span around the call, standing in for the
// chain's trace interceptor, so the release handshake has a span to stamp.
type spanOpener struct{ tp *sdktrace.TracerProvider }

func (s spanOpener) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		ctx, span := s.tp.Tracer("test").Start(ctx, "server")
		defer span.End()
		return next(ctx, req)
	}
}
func (spanOpener) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}
func (spanOpener) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

// releaseFixture serves one unary ping behind ReleaseInterceptor(cfg) and
// records its spans and the release-skew counter.
type releaseFixture struct {
	client  *connect.Client[emptypb.Empty, emptypb.Empty]
	spans   *tracetest.SpanRecorder
	reader  *sdkmetric.ManualReader
	handled *int
}

func newReleaseFixture(t *testing.T, cfg serverkit.ReleaseConfig) releaseFixture {
	t.Helper()
	spans := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
		_ = mp.Shutdown(context.Background())
	})
	cfg.Meter = mp.Meter("test")
	handled := 0
	mux := http.NewServeMux()
	mux.Handle(releasePingProcedure, connect.NewUnaryHandler(releasePingProcedure,
		func(context.Context, *connect.Request[emptypb.Empty]) (*connect.Response[emptypb.Empty], error) {
			handled++
			return connect.NewResponse(&emptypb.Empty{}), nil
		},
		connect.WithInterceptors(spanOpener{tp}, serverkit.ReleaseInterceptor(cfg)),
	))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return releaseFixture{
		client:  connect.NewClient[emptypb.Empty, emptypb.Empty](srv.Client(), srv.URL+releasePingProcedure),
		spans:   spans,
		reader:  reader,
		handled: &handled,
	}
}

// call pings with the given request headers and returns the response
// headers (from the response, or from the error's metadata) and the error.
func (f releaseFixture) call(t *testing.T, headers map[string]string) (http.Header, error) {
	t.Helper()
	req := connect.NewRequest(&emptypb.Empty{})
	for k, v := range headers {
		req.Header().Set(k, v)
	}
	res, err := f.client.CallUnary(context.Background(), req)
	if err != nil {
		var ce *connect.Error
		if errors.As(err, &ce) {
			return ce.Meta(), err
		}
		t.Fatalf("call: %v", err)
	}
	return res.Header(), nil
}

func (f releaseFixture) spanAttrs(t *testing.T) map[attribute.Key]string {
	t.Helper()
	ended := f.spans.Ended()
	if len(ended) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(ended))
	}
	got := map[attribute.Key]string{}
	for _, kv := range ended[0].Attributes() {
		got[kv.Key] = kv.Value.Emit()
	}
	return got
}

func (f releaseFixture) skewCounts(t *testing.T) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := f.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "forge.rpc.release_skew" {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				v, _ := dp.Attributes.Value(serverkit.ReleaseSkewAttr)
				got[v.AsString()] += dp.Value
			}
		}
	}
	return got
}

func TestReleaseInterceptor(t *testing.T) {
	t.Parallel()
	floor := serverkit.ReleaseConfig{Release: "r30", Seq: 300, MinClientRelease: "r20", MinClientSeq: 200}
	cases := []struct {
		name        string
		cfg         serverkit.ReleaseConfig
		headers     map[string]string
		wantSkew    string
		wantClient  string // forge.client_release on the span; "" absent
		wantRefused bool
	}{
		{name: "same release", cfg: floor, headers: map[string]string{"x-forge-release": "r30", "x-forge-release-seq": "300"}, wantSkew: "same", wantClient: "r30"},
		{name: "older tab above the floor", cfg: floor, headers: map[string]string{"x-forge-release": "r25", "x-forge-release-seq": "250"}, wantSkew: "skewed", wantClient: "r25"},
		{name: "newer tab reaching an old pod", cfg: floor, headers: map[string]string{"x-forge-release": "r31", "x-forge-release-seq": "310"}, wantSkew: "skewed", wantClient: "r31"},
		{name: "tab older than the floor is refused", cfg: floor, headers: map[string]string{"x-forge-release": "r10", "x-forge-release-seq": "100"}, wantSkew: "outdated", wantClient: "r10", wantRefused: true},
		{name: "tab on the floor release itself", cfg: floor, headers: map[string]string{"x-forge-release": "r20", "x-forge-release-seq": "200"}, wantSkew: "skewed", wantClient: "r20"},
		{name: "older tab with no sequence is never refused", cfg: floor, headers: map[string]string{"x-forge-release": "r10"}, wantSkew: "skewed", wantClient: "r10"},
		{name: "malformed sequence is no sequence", cfg: floor, headers: map[string]string{"x-forge-release": "r10", "x-forge-release-seq": "ten"}, wantSkew: "skewed", wantClient: "r10"},
		{name: "a caller naming no release", cfg: floor, wantSkew: "unknown"},
		{name: "a malformed release is no release", cfg: floor, headers: map[string]string{"x-forge-release": "r10;drop table", "x-forge-release-seq": "100"}, wantSkew: "unknown"},
		{name: "floor without a resolved sequence enforces nothing", cfg: serverkit.ReleaseConfig{Release: "r30", MinClientRelease: "r20"}, headers: map[string]string{"x-forge-release": "r10", "x-forge-release-seq": "100"}, wantSkew: "skewed", wantClient: "r10"},
		{name: "a service naming no release", cfg: serverkit.ReleaseConfig{}, headers: map[string]string{"x-forge-release": "r10"}, wantSkew: "unknown", wantClient: "r10"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newReleaseFixture(t, tc.cfg)
			hdr, err := f.call(t, tc.headers)

			if tc.wantRefused {
				if connect.CodeOf(err) != connect.CodeFailedPrecondition {
					t.Fatalf("err = %v, want failed_precondition", err)
				}
				if got := hdr.Get(svcerr.ReasonHeader); got != serverkit.ReasonClientOutdated {
					t.Errorf("%s = %q, want %q", svcerr.ReasonHeader, got, serverkit.ReasonClientOutdated)
				}
				if got := hdr.Get(serverkit.MinClientReleaseHeader); got != tc.cfg.MinClientRelease {
					t.Errorf("%s = %q, want %q", serverkit.MinClientReleaseHeader, got, tc.cfg.MinClientRelease)
				}
				if *f.handled != 0 {
					t.Error("a refused call reached the handler")
				}
			} else if err != nil {
				t.Fatalf("call: %v", err)
			}

			// The service's release is on every reply, refusals included.
			if got := hdr.Get(serverkit.ReleaseHeader); got != tc.cfg.Release {
				t.Errorf("response %s = %q, want %q", serverkit.ReleaseHeader, got, tc.cfg.Release)
			}
			wantSeq := ""
			if tc.cfg.Seq > 0 {
				wantSeq = "300"
			}
			if got := hdr.Get(serverkit.ReleaseSeqHeader); got != wantSeq {
				t.Errorf("response %s = %q, want %q", serverkit.ReleaseSeqHeader, got, wantSeq)
			}

			attrs := f.spanAttrs(t)
			if got := attrs[serverkit.ReleaseSkewAttr]; got != tc.wantSkew {
				t.Errorf("span %s = %q, want %q", serverkit.ReleaseSkewAttr, got, tc.wantSkew)
			}
			if got := attrs[serverkit.ClientReleaseAttr]; got != tc.wantClient {
				t.Errorf("span %s = %q, want %q", serverkit.ClientReleaseAttr, got, tc.wantClient)
			}
			if got := attrs[serverkit.ReleaseAttr]; got != tc.cfg.Release {
				t.Errorf("span %s = %q, want %q", serverkit.ReleaseAttr, got, tc.cfg.Release)
			}
			if got := f.skewCounts(t); len(got) != 1 || got[tc.wantSkew] != 1 {
				t.Errorf("forge.rpc.release_skew = %v, want one %q", got, tc.wantSkew)
			}
		})
	}
}

// TestReleaseInterceptorV2 holds the v2 interceptor to the same wire: a v1
// client (what a deployed browser's wire looks like) sees the release on the
// reply and the client_outdated refusal.
func TestReleaseInterceptorV2(t *testing.T) {
	t.Parallel()
	cfg := serverkit.ReleaseConfig{Release: "r30", Seq: 300, MinClientRelease: "r20", MinClientSeq: 200}
	mux := http.NewServeMux()
	m := mountkit.NewMuxV2(mux, []connectv2.ServerInterceptor{serverkit.ReleaseInterceptorV2(cfg)})
	m.Register(func(server *connectv2.Server) {
		server.Register(connectv2.Method{
			Spec: connectv2.Spec{Procedure: releasePingProcedure, StreamType: connectv2.StreamTypeUnary},
			Handler: func(_ context.Context, _ connectv2.Spec, stream connectv2.ServerStream) error {
				if err := stream.Receive(&emptypb.Empty{}); err != nil {
					return err
				}
				return stream.Send(&emptypb.Empty{})
			},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	client := connect.NewClient[emptypb.Empty, emptypb.Empty](srv.Client(), srv.URL+releasePingProcedure)

	ok := connect.NewRequest(&emptypb.Empty{})
	ok.Header().Set(serverkit.ReleaseHeader, "r25")
	ok.Header().Set(serverkit.ReleaseSeqHeader, "250")
	res, err := client.CallUnary(context.Background(), ok)
	if err != nil {
		t.Fatalf("call above the floor: %v", err)
	}
	if got := res.Header().Get(serverkit.ReleaseHeader); got != "r30" {
		t.Errorf("response %s = %q, want r30", serverkit.ReleaseHeader, got)
	}

	old := connect.NewRequest(&emptypb.Empty{})
	old.Header().Set(serverkit.ReleaseHeader, "r10")
	old.Header().Set(serverkit.ReleaseSeqHeader, "100")
	_, err = client.CallUnary(context.Background(), old)
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeFailedPrecondition {
		t.Fatalf("call below the floor = %v, want failed_precondition", err)
	}
	if got := ce.Meta().Get(svcerr.ReasonHeader); got != serverkit.ReasonClientOutdated {
		t.Errorf("%s = %q, want %q", svcerr.ReasonHeader, got, serverkit.ReasonClientOutdated)
	}
}

// TestNewChain_ReleaseSlot pins the Release slot: on by default from the
// FORGE_RELEASE* environment the workload render injects, dropped by
// NoRelease, and refused when given another slot's Omit.
func TestNewChain_ReleaseSlot(t *testing.T) {
	t.Setenv(serverkit.EnvRelease, "r30")
	t.Setenv(serverkit.EnvReleaseSeq, "300")
	t.Setenv(serverkit.EnvMinClientRelease, "")
	t.Setenv(serverkit.EnvMinClientReleaseSeq, "")

	serve := func(t *testing.T, deps serverkit.ChainDeps) http.Header {
		t.Helper()
		deps.Auth = serverkit.AuthFor(serverkit.AudienceUser, tokenAuth{token: "t"})
		chain, err := serverkit.NewChain(deps)
		if err != nil {
			t.Fatalf("NewChain: %v", err)
		}
		mux := http.NewServeMux()
		mux.Handle(releasePingProcedure, connect.NewUnaryHandler(releasePingProcedure,
			func(context.Context, *connect.Request[emptypb.Empty]) (*connect.Response[emptypb.Empty], error) {
				return connect.NewResponse(&emptypb.Empty{}), nil
			}, chain.HandlerOptions()...))
		srv := httptest.NewServer(mux)
		defer srv.Close()
		req := connect.NewRequest(&emptypb.Empty{})
		req.Header().Set("Authorization", "Bearer t")
		res, err := connect.NewClient[emptypb.Empty, emptypb.Empty](srv.Client(), srv.URL+releasePingProcedure).CallUnary(context.Background(), req)
		if err != nil {
			t.Fatalf("call: %v", err)
		}
		return res.Header()
	}

	if got := serve(t, serverkit.ChainDeps{}).Get(serverkit.ReleaseHeader); got != "r30" {
		t.Errorf("default chain: response %s = %q, want r30 from %s", serverkit.ReleaseHeader, got, serverkit.EnvRelease)
	}
	if got := serve(t, serverkit.ChainDeps{Release: serverkit.NoRelease}).Get(serverkit.ReleaseHeader); got != "" {
		t.Errorf("NoRelease chain: response %s = %q, want none", serverkit.ReleaseHeader, got)
	}
	if _, err := serverkit.NewChain(serverkit.ChainDeps{
		Auth:    serverkit.AuthFor(serverkit.AudienceUser, tokenAuth{token: "t"}),
		Release: serverkit.NoAudit,
	}); err == nil {
		t.Error("NewChain accepted NoAudit in the Release slot")
	}
	if _, err := serverkit.NewChainV2(serverkit.ChainDepsV2{
		Auth:       serverkit.AuthForV2(serverkit.AudienceUser, func(next connectv2.ServerFunc) connectv2.ServerFunc { return next }),
		NoAudit:    true,
		NoActivity: true,
		Release:    serverkit.ReleaseInterceptorV2(serverkit.ReleaseConfig{}),
		NoRelease:  true,
	}); err == nil {
		t.Error("NewChainV2 accepted Release together with NoRelease")
	}
}

// The browser sends the release header on every RPC and reads the service's
// back; cross-origin, the CORS defaults must admit and expose both, or the
// preflight refuses every call that carries them.
func TestDefaultCORSAdmitsTheReleaseHandshake(t *testing.T) {
	t.Parallel()
	has := func(list []string, h string) bool {
		for _, v := range list {
			if http.CanonicalHeaderKey(v) == http.CanonicalHeaderKey(h) {
				return true
			}
		}
		return false
	}
	for _, h := range []string{serverkit.ReleaseHeader, serverkit.ReleaseSeqHeader} {
		if !has(middleware.DefaultCORSAllowHeaders, h) {
			t.Errorf("DefaultCORSAllowHeaders lacks %s", h)
		}
		if !has(middleware.DefaultCORSExposeHeaders, h) {
			t.Errorf("DefaultCORSExposeHeaders lacks %s", h)
		}
	}
}
