// File: profiler.go — continuous profiling, pushed as OTLP profiles.
//
// Setup starts one background goroutine per process (when an OTLP endpoint is
// set and OTEL_PROFILES_EXPORTER is not "none"). Every five minutes it
// captures a 5s CPU profile, and every two hours a live-heap snapshot
// (inuse_space / inuse_objects) and the goroutine stacks, in the same cycle;
// it converts them with profiles_convert.go and POSTs them to the collector's
// profiles endpoint. The goroutine cadence is its own (GoroutineInterval), so
// a workload can take them every cycle. Allocation counters, mutex and block
// profiles are opt-in (profiles_config.go): the opt-in ones that are enabled
// are captured every cycle, except allocation, which rides on the heap
// snapshot. Measured cost of
// converting a full heap+goroutine cycle: ~90 ms CPU and 1.5 MB allocated,
// i.e. ~0.15% of one core, plus the runtime's own ~100 Hz CPU sampling during
// the CPU window. A second goroutine captures the heap and goroutine profiles
// at once, whatever their cadence, when the process nears its memory limit
// (profiles_pressure.go).
//
// The loop is built so it can never hurt the application:
//
//   - it runs on its own goroutine and nothing in the request path waits on it;
//   - a panic inside a cycle is recovered and counted as a failed cycle;
//   - every cycle starts with a cheap TCP reachability probe, so an unreachable
//     collector costs one dial, not a CPU profile;
//   - consecutive failures back off exponentially (to 15 minutes) and the first
//     is logged once at WARN, the rest at DEBUG;
//   - if another CPU profile is already running (an operator on /debug/pprof),
//     this cycle skips the CPU profile instead of fighting for it;
//   - the first capture and every interval after it are jittered, so a
//     deployment's replicas do not all profile on the same second.

package observe

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"runtime/pprof"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/collector/pdata/pprofile"
	"go.opentelemetry.io/collector/pdata/pprofile/pprofileotlp"
	"go.opentelemetry.io/otel/sdk/resource"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

const (
	profilerMaxBackoff = 15 * time.Minute
	profilerProbeWait  = 2 * time.Second
	profilerJitter     = 0.2
)

// profilingActive is true while a profiler goroutine runs. The request-side
// label helpers read it so a process that does not profile pays nothing per
// request.
var profilingActive atomic.Bool

type profiler struct {
	res *resource.Resource

	interval time.Duration
	window   time.Duration
	settings profileSettings

	probe func(context.Context) error
	send  func(context.Context, pprofile.Profiles) error
	log   *slog.Logger

	// sleep waits d or until ctx ends. A field so tests do not wait.
	sleep func(context.Context, time.Duration) bool
	// now is the clock the heap cadence reads. A field so tests can move it.
	now func() time.Time

	failures int
	// lastHeap is when the last heap snapshot was delivered; zero until the
	// first, so a new process sends one on its first cycle.
	lastHeap time.Time
	// lastGoroutine is the same for the goroutine profile.
	lastGoroutine time.Time

	// pressure is the memory-pressure monitor; nil when it is off.
	pressure *pressureWatch
}

// startProfiler resolves the destination and starts the capture loop. The
// returned function stops it. An error means profiling is off, never that the
// service should not start.
func startProfiler(ctx context.Context, cfg Config, res *resource.Resource) (func(context.Context) error, error) {
	log := slog.Default().With("component", "profiler")
	settings, warns := resolveProfileSettings(cfg.Profiles)
	for _, w := range warns {
		log.WarnContext(ctx, "continuous profiling: ignoring an invalid setting", "error", w)
	}
	if !settings.enabled() {
		return nil, errors.New("no profile type is selected")
	}
	tgt, err := resolveProfilesTarget(cfg)
	if err != nil {
		return nil, err
	}
	send, closeSender, err := newProfilesSender(tgt)
	if err != nil {
		return nil, err
	}
	p := &profiler{
		res:      res,
		interval: settings.cpuInterval,
		window:   settings.cpuDuration,
		settings: settings,
		probe:    tcpProbe(tgt),
		send:     send,
		log:      log,
		sleep:    sleepCtx,
		now:      time.Now,
	}
	loopCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	if settings.pressureCapture() {
		if read := newMemoryReader(loopCtx); read().hasLimit() {
			p.pressure = &pressureWatch{read: read, gate: pressureGate{threshold: settings.memoryPressure}}
		}
	}
	log.DebugContext(ctx, "continuous profiling on", "types", joinProfileTypes(settings.types()), "heap_interval", settings.heapInterval, "goroutine_interval", settings.goroutineInterval, "cpu_interval", settings.cpuInterval, "cpu_duration", settings.cpuDuration, "memory_pressure", p.pressureThreshold())
	restoreRates := enableContentionSampling(settings)
	var wg sync.WaitGroup
	done := make(chan struct{})
	profilingActive.Store(true)
	wg.Go(func() { p.run(loopCtx) })
	if p.pressure != nil {
		wg.Go(func() { p.watchMemory(loopCtx) })
	}
	go func() {
		wg.Wait()
		close(done)
	}()
	return func(shutdownCtx context.Context) error {
		cancel()
		profilingActive.Store(false)
		select {
		case <-done:
		case <-shutdownCtx.Done():
		}
		restoreRates()
		return closeSender()
	}, nil
}

// pressureThreshold is the memory-pressure threshold in force, for the log:
// 0 when the monitor is off (by configuration, or no memory limit is known).
func (p *profiler) pressureThreshold() float64 {
	if p.pressure == nil {
		return 0
	}
	return p.pressure.gate.threshold
}

// enableContentionSampling turns on the runtime's mutex and block sampling for
// the profiles that need it, and returns the function that puts them back. The
// runtime records neither by default, and both cost something on every
// contended lock or blocking operation, so they are set only while a selected
// profile reads them. The mutex fraction is restored to what it was; the block
// rate has no getter and goes back to 0 (off).
func enableContentionSampling(s profileSettings) func() {
	prevMutex := -1
	if s.mutex {
		prevMutex = runtime.SetMutexProfileFraction(profilerMutexFraction)
	}
	if s.block {
		runtime.SetBlockProfileRate(profilerBlockRate)
	}
	return func() {
		if prevMutex >= 0 {
			runtime.SetMutexProfileFraction(prevMutex)
		}
		if s.block {
			runtime.SetBlockProfileRate(0)
		}
	}
}

// run is the capture loop. It returns when ctx ends.
func (p *profiler) run(ctx context.Context) {
	// First capture lands somewhere in [interval/4, interval): soon enough to
	// see the process, spread enough that replicas do not align.
	if !p.sleep(ctx, initialProfileWait(p.interval)) {
		return
	}
	for {
		err := p.safeCycle(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			p.failures++
			if p.failures == 1 {
				p.log.WarnContext(ctx, "continuous profiling cannot reach the collector; backing off", "error", err)
			} else {
				p.log.DebugContext(ctx, "continuous profiling cycle failed", "error", err, "consecutive", p.failures)
			}
		} else {
			if p.failures > 0 {
				p.log.InfoContext(ctx, "continuous profiling recovered", "after_failures", p.failures)
			}
			p.failures = 0
		}
		if !p.sleep(ctx, p.nextWait()) {
			return
		}
	}
}

// nextWait is the pause before the next cycle: the interval, doubled per
// consecutive failure up to the greater of the interval and profilerMaxBackoff,
// jittered by ±profilerJitter. A deliberately slow cadence never speeds up.
func (p *profiler) nextWait() time.Duration {
	cap := max(p.interval, profilerMaxBackoff)
	d := p.interval
	for i := 0; i < p.failures && d < cap; i++ {
		if d > cap/2 {
			d = cap
		} else {
			d *= 2
		}
	}
	// Integer jitter avoids float rounding and saturates at Duration's
	// maximum instead of wrapping near MaxInt64. Invalid internal intervals
	// fall back to the same positive default as configuration resolution.
	if d <= 0 {
		d = DefaultCPUInterval
	}
	spread := d / 5 // profilerJitter = 20%
	offset := rand.N(spread*2+1) - spread
	const maxDuration = time.Duration(1<<63 - 1)
	if offset > 0 && d > maxDuration-offset {
		return maxDuration
	}
	return d + offset
}

func initialProfileWait(interval time.Duration) time.Duration {
	if interval <= 0 {
		interval = DefaultCPUInterval
	}
	lo := interval / 4
	// Subtract after division; interval*3 would overflow for valid durations.
	return lo + rand.N(interval-lo)
}

// safeCycle runs one cycle and turns a panic into an error.
func (p *profiler) safeCycle(ctx context.Context) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("profiler panicked: %v", r)
		}
	}()
	return p.cycle(ctx)
}

func (p *profiler) cycle(ctx context.Context) error {
	pctx, cancel := context.WithTimeout(ctx, profilerProbeWait)
	err := p.probe(pctx)
	cancel()
	if err != nil {
		return err
	}

	var caps []capture
	if p.settings.cpu {
		var cpu bytes.Buffer
		if pprof.StartCPUProfile(&cpu) != nil {
			p.log.DebugContext(ctx, "another CPU profile is running; skipping this cycle's CPU profile")
		} else {
			p.sleep(ctx, p.window)
			pprof.StopCPUProfile()
			caps = append(caps, capture{name: "cpu", raw: &cpu})
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}

	heapDue := p.heapDue()
	lookups := []struct {
		on   bool
		name string
		drop []string
	}{
		{heapDue, "heap", p.settings.heapDrops()},
		{p.goroutineDue(), "goroutine", nil},
		{p.settings.mutex, "mutex", nil},
		{p.settings.block, "block", nil},
	}
	for _, l := range lookups {
		if !l.on {
			continue
		}
		c, err := lookupProfile(l.name, l.drop)
		if err != nil {
			return err
		}
		caps = append(caps, c)
	}

	var errs []error
	for _, c := range caps {
		if err := p.deliver(ctx, c); err != nil {
			errs = append(errs, err)
			continue
		}
		switch c.name {
		case "heap":
			p.lastHeap = p.now()
		case "goroutine":
			p.lastGoroutine = p.now()
		}
	}
	return errors.Join(errs...)
}

// capture is one raw pprof profile read this cycle, with the sample types that
// are not exported and the profile-level attributes it carries.
type capture struct {
	name  string
	raw   *bytes.Buffer
	drop  []string
	attrs []profileAttribute
}

// lookupProfile reads the named runtime/pprof profile now.
func lookupProfile(name string, drop []string) (capture, error) {
	var b bytes.Buffer
	if err := pprof.Lookup(name).WriteTo(&b, 0); err != nil {
		return capture{}, fmt.Errorf("%s profile: %w", name, err)
	}
	return capture{name: name, raw: &b, drop: drop}, nil
}

// deliver converts c and sends it. A profile that recorded nothing is
// delivered by sending nothing.
func (p *profiler) deliver(ctx context.Context, c capture) error {
	if c.raw.Len() == 0 {
		return nil
	}
	pd, err := pprofToOTLPWith(c.raw, p.res, !p.settings.pgoOff, c.drop...)
	if err != nil {
		return err
	}
	if pd.SampleCount() == 0 {
		return nil
	}
	if err := putProfileAttributes(pd, c.attrs); err != nil {
		return err
	}
	sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return p.send(sctx, pd)
}

// heapDue reports whether this cycle takes the heap snapshot: on the first
// cycle, then once heapInterval has passed since the last one was delivered.
// Half a cycle of slack keeps the ±20% cycle jitter from stretching a 15-minute
// cadence to 16. A failed delivery leaves lastHeap alone, so the next cycle
// tries again.
func (p *profiler) heapDue() bool {
	if !p.settings.heapSnapshot() {
		return false
	}
	return p.snapshotDue(p.lastHeap, p.settings.heapInterval)
}

// goroutineDue is heapDue for the goroutine profile, on its own interval.
// With the default (the heap interval) both fall due in the same cycle.
func (p *profiler) goroutineDue() bool {
	if !p.settings.goroutine {
		return false
	}
	return p.snapshotDue(p.lastGoroutine, p.settings.goroutineInterval)
}

// snapshotDue reports whether a snapshot last delivered at last is due again
// on interval: at once when none was, then once interval less half a cycle
// has passed. An interval of one cycle or less is due every cycle.
func (p *profiler) snapshotDue(last time.Time, interval time.Duration) bool {
	return last.IsZero() || p.now().Sub(last) >= interval-p.interval/2
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// tcpProbe returns a function that dials the profiles destination, the
// cheapest thing that tells "nobody is listening" from "worth profiling for".
func tcpProbe(t profilesTarget) func(context.Context) error {
	addr := t.URL
	if t.Protocol != ProtocolGRPC {
		if u, err := url.Parse(t.URL); err == nil {
			addr = u.Host
			if u.Port() == "" {
				port := "80"
				if u.Scheme == "https" {
					port = "443"
				}
				addr = net.JoinHostPort(u.Hostname(), port)
			}
		}
	}
	return func(ctx context.Context) error {
		var d net.Dialer
		c, err := d.DialContext(ctx, "tcp", addr)
		if err != nil {
			return err
		}
		return c.Close()
	}
}

// newProfilesSender builds the transport for t. The second result releases it.
func newProfilesSender(t profilesTarget) (func(context.Context, pprofile.Profiles) error, func() error, error) {
	if t.Protocol == ProtocolGRPC {
		creds := credentials.NewTLS(nil)
		if t.Insecure {
			creds = insecure.NewCredentials()
		}
		conn, err := grpc.NewClient(t.URL, grpc.WithTransportCredentials(creds))
		if err != nil {
			return nil, nil, fmt.Errorf("dial OTLP profiles endpoint: %w", err)
		}
		client := pprofileotlp.NewGRPCClient(conn)
		send := func(ctx context.Context, pd pprofile.Profiles) error {
			md := metadata.New(t.Headers)
			if t.FileHeaders != nil {
				t.FileHeaders.each(func(k, v string) { md.Set(k, v) })
			}
			if md.Len() > 0 {
				ctx = metadata.NewOutgoingContext(ctx, md)
			}
			_, err := client.Export(ctx, pprofileotlp.NewExportRequestFromProfiles(pd))
			return err
		}
		return send, conn.Close, nil
	}

	// The shared OTLP transport: idle connections retire before a collector
	// closes them (otlpIdleConnTimeout).
	base, err := sharedBaseTransport(signalProfiles)
	if err != nil {
		return nil, nil, err
	}
	hc := &http.Client{Transport: base, Timeout: t.Timeout}
	send := func(ctx context.Context, pd pprofile.Profiles) error {
		body, err := pprofileotlp.NewExportRequestFromProfiles(pd).MarshalProto()
		if err != nil {
			return fmt.Errorf("marshal profiles: %w", err)
		}
		hdr := http.Header{"Content-Type": {"application/x-protobuf"}}
		if t.Gzip {
			var zb bytes.Buffer
			zw := gzip.NewWriter(&zb)
			_, _ = zw.Write(body)
			_ = zw.Close()
			body = zb.Bytes()
			hdr.Set("Content-Encoding", "gzip")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.URL, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header = hdr
		if t.FileHeaders != nil {
			t.FileHeaders.each(func(k, v string) { req.Header.Set(k, v) })
		}
		for k, v := range t.Headers {
			req.Header.Set(k, v)
		}
		resp, err := hc.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			msg := fmt.Sprintf("OTLP profiles endpoint answered %s", resp.Status)
			if resp.StatusCode == http.StatusNotFound {
				msg += " (the collector must run with --feature-gates=+service.profilesSupport)"
			}
			return errors.New(msg)
		}
		return nil
	}
	return send, func() error { return nil }, nil
}
