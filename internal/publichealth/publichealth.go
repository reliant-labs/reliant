// Copyright (c) 2025 Reliant Labs

// Package publichealth serves a health verdict to the public internet: the
// endpoints the status page's uptime prober (control-plane, outside the
// cluster's private network) reads every minute, and pages on-call from.
//
// Such an endpoint is unauthenticated and reachable by anyone, so it is held
// to three rules:
//
//   - It answers 200 {"status":"ok"} only when the check passes, and 503
//     {"status":"unavailable"} otherwise — never a 200 that needs its body
//     read, and never a 200 when nothing could be checked (a nil Check).
//   - It leaks nothing: no error text, host, address or count reaches the
//     body. The cause is logged here, once per transition (WARN when the check
//     starts failing, INFO when it recovers, DEBUG while it stays failing).
//   - It cannot be used to load a dependency: the verdict is cached for TTL
//     and concurrent misses share one check (singleflight), so any number of
//     requests cost at most one check per TTL. The check runs under its own
//     Timeout, detached from the request that triggered it, so a caller that
//     hangs up does not fail the verdict every other caller shares.
//
//forge:exclude-contract: an http.Handler over one caller-supplied check, with an in-memory verdict cache; no service of its own to bind
package publichealth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/reliant-labs/forge/pkg/serverkit"
	"golang.org/x/sync/singleflight"

	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/temporal"
)

const (
	// DefaultTTL is how long a verdict is served before it is checked again:
	// well under the prober's one-minute interval, so every probe reads a
	// fresh enough answer, and long enough that request volume never
	// reaches the dependency.
	DefaultTTL = 20 * time.Second
	// DefaultTimeout bounds one check.
	DefaultTimeout = 3 * time.Second
)

// Check returns nil when the component is healthy. Its error is logged,
// never served.
type Check func(ctx context.Context) error

// Config configures a Handler.
type Config struct {
	// Name names the component in log lines ("workflows").
	Name string
	// Check is the health check. nil answers 503 always: a process that
	// cannot check a component must not report it healthy.
	Check Check
	// TTL is how long a verdict is cached; zero is DefaultTTL.
	TTL time.Duration
	// Timeout bounds one check; zero is DefaultTimeout.
	Timeout time.Duration
	// Now is the clock; nil is time.Now. Tests set it.
	Now func() time.Time
}

// errNoCheck is the cause logged for a Handler with no Check.
var errNoCheck = errors.New("not configured in this process")

// Handler is the GET endpoint serving one component's cached verdict.
type Handler struct {
	cfg   Config
	group singleflight.Group

	mu        sync.Mutex
	checked   bool // a verdict exists
	healthy   bool
	checkedAt time.Time
}

// New builds a Handler.
func New(cfg Config) *Handler {
	if cfg.TTL <= 0 {
		cfg.TTL = DefaultTTL
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Handler{cfg: cfg}
}

// The only two bodies the endpoint ever serves.
const (
	okBody          = `{"status":"ok"}` + "\n"
	unavailableBody = `{"status":"unavailable"}` + "\n"
)

// ServeHTTP answers GET and HEAD with the verdict.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	status, body := http.StatusOK, okBody
	if !h.verdict(r.Context()) {
		status, body = http.StatusServiceUnavailable, unavailableBody
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if r.Method == http.MethodGet {
		_, _ = w.Write([]byte(body))
	}
}

// verdict returns the cached verdict, checking first when it is missing or
// older than TTL. A caller whose request ends while a check runs reads
// unhealthy; the check itself carries on for the callers still waiting.
func (h *Handler) verdict(ctx context.Context) bool {
	if ok, fresh := h.cached(); fresh {
		return ok
	}
	ch := h.group.DoChan("verdict", func() (any, error) {
		// A flight that finished between cached() and here already
		// refreshed the verdict.
		if ok, fresh := h.cached(); fresh {
			return ok, nil
		}
		return h.check(context.WithoutCancel(ctx)), nil
	})
	select {
	case res := <-ch:
		return res.Val.(bool)
	case <-ctx.Done():
		return false
	}
}

// cached returns the verdict and whether it is younger than TTL.
func (h *Handler) cached() (healthy, fresh bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.healthy, h.checked && h.cfg.Now().Sub(h.checkedAt) < h.cfg.TTL
}

// check runs the check, stores its verdict and logs a transition.
func (h *Handler) check(ctx context.Context) bool {
	err := errNoCheck
	if h.cfg.Check != nil {
		cctx, cancel := context.WithTimeout(ctx, h.cfg.Timeout)
		err = h.cfg.Check(cctx)
		cancel()
	}
	ok := err == nil

	h.mu.Lock()
	wasChecked, wasHealthy := h.checked, h.healthy
	h.checked, h.healthy, h.checkedAt = true, ok, h.cfg.Now()
	h.mu.Unlock()

	switch {
	case !ok && (!wasChecked || wasHealthy):
		logging.WarnContext(ctx, "public health check failing", "component", h.cfg.Name, "error", err)
	case !ok:
		logging.DebugContext(ctx, "public health check still failing", "component", h.cfg.Name, "error", err)
	case wasChecked && !wasHealthy:
		logging.InfoContext(ctx, "public health check recovered", "component", h.cfg.Name)
	}
	return ok
}

// ReadinessCheck is a process's readiness as a Check: what its /readyz
// answers (serverkit.Probes) — the gate bound and not draining, then every
// ready check its nodes registered (checks is read per call: a composition
// graph registers them after the listeners are built) — for a process whose
// probe port is not public. A nil gate is nil: the process cannot say.
//
// It takes the probe surface's parts, not the *serverkit.Probes: forge's
// composition graph reads a node handed g.Probes itself as the one serving
// the probes, and would drop the root's probe listener.
func ReadinessCheck(gate *serverkit.Drainer, checks func() []serverkit.ReadyCheck) Check {
	if gate == nil {
		return nil
	}
	return func(ctx context.Context) error {
		if !gate.Ready() {
			return errors.New("not ready: not yet serving, or draining")
		}
		if checks == nil {
			return nil
		}
		for _, c := range checks() {
			if err := c.Check(ctx); err != nil {
				return fmt.Errorf("%s: %w", c.Name, err)
			}
		}
		return nil
	}
}

// WorkflowsConfig is the workflows component: healthy when a workflow run
// started on taskQueue now would run — the Temporal frontend answers and a
// live worker polls the queue (temporal.TaskQueueServed). A nil client has no
// Check, so it answers 503.
func WorkflowsConfig(c temporal.QueueHealthChecker, taskQueue string) Config {
	cfg := Config{Name: "workflows"}
	if c != nil {
		cfg.Check = func(ctx context.Context) error {
			return temporal.TaskQueueServed(ctx, c, taskQueue, time.Now())
		}
	}
	return cfg
}
