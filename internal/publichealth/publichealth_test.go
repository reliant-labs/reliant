// Copyright (c) 2025 Reliant Labs

package publichealth_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/serverkit"
	"go.temporal.io/api/enums/v1"
	taskqueuepb "go.temporal.io/api/taskqueue/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/reliant-labs/reliant/internal/publichealth"
)

const (
	okBody          = `{"status":"ok"}` + "\n"
	unavailableBody = `{"status":"unavailable"}` + "\n"
)

// secret is error text a dependency might return: it must never reach a
// response body.
const secret = "dial tcp 10.12.0.7:7233: connect: connection refused"

// fakeTemporal is the Temporal a workflows check asks: a health check and
// the pollers DescribeTaskQueue lists per task queue type.
type fakeTemporal struct {
	healthErr   error
	describeErr error
	pollers     map[enums.TaskQueueType][]*taskqueuepb.PollerInfo

	mu     sync.Mutex
	health int
	queues []string
}

func (f *fakeTemporal) CheckHealth(context.Context, *client.CheckHealthRequest) (*client.CheckHealthResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.health++
	return &client.CheckHealthResponse{}, f.healthErr
}

func (f *fakeTemporal) DescribeTaskQueue(_ context.Context, taskQueue string, t enums.TaskQueueType) (*workflowservice.DescribeTaskQueueResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queues = append(f.queues, taskQueue)
	if f.describeErr != nil {
		return nil, f.describeErr
	}
	return &workflowservice.DescribeTaskQueueResponse{Pollers: f.pollers[t]}, nil
}

func (f *fakeTemporal) healthCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.health
}

func polledAgo(d time.Duration) *taskqueuepb.PollerInfo {
	return &taskqueuepb.PollerInfo{Identity: "worker@10.12.0.9", LastAccessTime: timestamppb.New(time.Now().Add(-d))}
}

// get serves one GET of h and returns its status and body.
func get(t *testing.T, h http.Handler) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health/workflows", nil))
	body, err := io.ReadAll(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
	return rec.Code, string(body)
}

func TestWorkflows(t *testing.T) {
	t.Parallel()
	fresh, stale := polledAgo(10*time.Second), polledAgo(4*time.Minute)
	tests := []struct {
		name     string
		temporal *fakeTemporal // nil: no Temporal in this process
		want     int
	}{
		{
			name: "temporal up and a worker polling both task types",
			temporal: &fakeTemporal{pollers: map[enums.TaskQueueType][]*taskqueuepb.PollerInfo{
				enums.TASK_QUEUE_TYPE_WORKFLOW: {stale, fresh},
				enums.TASK_QUEUE_TYPE_ACTIVITY: {fresh},
			}},
			want: http.StatusOK,
		},
		{
			name:     "temporal down",
			temporal: &fakeTemporal{healthErr: errors.New(secret)},
			want:     http.StatusServiceUnavailable,
		},
		{
			name:     "task queue cannot be described",
			temporal: &fakeTemporal{describeErr: errors.New(secret)},
			want:     http.StatusServiceUnavailable,
		},
		{
			name:     "no pollers",
			temporal: &fakeTemporal{},
			want:     http.StatusServiceUnavailable,
		},
		{
			name: "only pollers Temporal still lists after the worker died",
			temporal: &fakeTemporal{pollers: map[enums.TaskQueueType][]*taskqueuepb.PollerInfo{
				enums.TASK_QUEUE_TYPE_WORKFLOW: {stale},
				enums.TASK_QUEUE_TYPE_ACTIVITY: {stale},
			}},
			want: http.StatusServiceUnavailable,
		},
		{
			name: "workflow tasks polled, activity tasks not",
			temporal: &fakeTemporal{pollers: map[enums.TaskQueueType][]*taskqueuepb.PollerInfo{
				enums.TASK_QUEUE_TYPE_WORKFLOW: {fresh},
			}},
			want: http.StatusServiceUnavailable,
		},
		{
			name: "temporal not configured in this process",
			want: http.StatusServiceUnavailable,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var c publichealth.Config
			if tt.temporal == nil {
				c = publichealth.WorkflowsConfig(nil, "reliant-workflows")
			} else {
				c = publichealth.WorkflowsConfig(tt.temporal, "reliant-workflows")
			}
			status, body := get(t, publichealth.New(c))
			if status != tt.want {
				t.Fatalf("status = %d, want %d", status, tt.want)
			}
			want := okBody
			if tt.want != http.StatusOK {
				want = unavailableBody
			}
			if body != want {
				t.Fatalf("body = %q, want %q", body, want)
			}
			for _, leak := range []string{"10.12.0", "refused", "worker@", "reliant-workflows"} {
				if strings.Contains(body, leak) {
					t.Fatalf("body %q leaks %q", body, leak)
				}
			}
			if tt.temporal != nil {
				for _, q := range tt.temporal.queues {
					if q != "reliant-workflows" {
						t.Fatalf("described task queue %q, want reliant-workflows", q)
					}
				}
			}
		})
	}
}

// clock is a settable clock.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// A verdict is served from cache until it is TTL old: requests within TTL
// never reach the dependency, healthy or not.
func TestCacheHitDoesNotRecheck(t *testing.T) {
	t.Parallel()
	for _, healthErr := range []error{nil, errors.New(secret)} {
		fake := &fakeTemporal{healthErr: healthErr, pollers: map[enums.TaskQueueType][]*taskqueuepb.PollerInfo{
			enums.TASK_QUEUE_TYPE_WORKFLOW: {polledAgo(time.Second)},
			enums.TASK_QUEUE_TYPE_ACTIVITY: {polledAgo(time.Second)},
		}}
		clk := &clock{now: time.Unix(1_800_000_000, 0)}
		c := publichealth.WorkflowsConfig(fake, "reliant-workflows")
		c.TTL, c.Now = 20*time.Second, clk.Now
		h := publichealth.New(c)

		first, _ := get(t, h)
		for range 5 {
			clk.advance(3 * time.Second)
			if status, _ := get(t, h); status != first {
				t.Fatalf("cached status = %d, want %d", status, first)
			}
		}
		if got := fake.healthCalls(); got != 1 {
			t.Fatalf("Temporal checked %d times within TTL, want 1", got)
		}
		clk.advance(6 * time.Second) // 21s after the first check
		get(t, h)
		if got := fake.healthCalls(); got != 2 {
			t.Fatalf("Temporal checked %d times after TTL, want 2", got)
		}
	}
}

// Concurrent requests that all miss the cache share one check.
func TestConcurrentMissesShareOneCheck(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	h := publichealth.New(publichealth.Config{Name: "test", Check: func(context.Context) error {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return nil
	}})

	var wg sync.WaitGroup
	statuses := make(chan int, 20)
	for range 20 {
		wg.Go(func() {
			status, _ := get(t, h)
			statuses <- status
		})
	}
	<-started
	close(release)
	wg.Wait()
	close(statuses)
	for status := range statuses {
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200", status)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("check ran %d times, want 1", got)
	}
}

// The check runs under Timeout, on a context the triggering request's
// hang-up does not cancel: the verdict it produces is every caller's.
func TestCheckIsBoundedAndDetachedFromTheCaller(t *testing.T) {
	t.Parallel()
	var sawDeadline atomic.Bool
	var callerGone = make(chan struct{})
	h := publichealth.New(publichealth.Config{Name: "test", Timeout: time.Second, Check: func(ctx context.Context) error {
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) <= time.Second {
			sawDeadline.Store(true)
		}
		<-callerGone
		return ctx.Err()
	}})

	ctx, cancel := context.WithCancel(context.Background())
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil))
	}()
	cancel()
	<-done
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("hung-up caller status = %d, want 503", rec.Code)
	}
	close(callerGone)

	// The check finishes OK despite the hang-up, and its verdict is the next
	// caller's: it joins the flight still running or reads the cached result.
	if status, _ := get(t, h); status != http.StatusOK {
		t.Fatalf("after the hang-up: status = %d, want 200", status)
	}
	if !sawDeadline.Load() {
		t.Fatal("check ran without the configured timeout")
	}
}

func TestMethods(t *testing.T) {
	t.Parallel()
	h := publichealth.New(publichealth.Config{Name: "test", Check: func(context.Context) error { return nil }})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST = %d Allow %q, want 405 Allow \"GET, HEAD\"", rec.Code, rec.Header().Get("Allow"))
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/", nil))
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("HEAD = %d with %d body bytes, want 200 and none", rec.Code, rec.Body.Len())
	}
}

func TestReadinessCheck(t *testing.T) {
	t.Parallel()
	if publichealth.ReadinessCheck(nil, nil) != nil {
		t.Fatal("ReadinessCheck(nil, nil) is a check; a process without probes cannot say it is ready")
	}

	// A negative PreStopDelay is none: Begin flips readiness and returns.
	probes := &serverkit.Probes{Drainer: serverkit.NewDrainer(serverkit.Config{PreStopDelay: -1})}
	var natsUp atomic.Bool
	probes.AddReadyCheck(serverkit.ReadyCheck{Name: "nats", Check: func(context.Context) error {
		if !natsUp.Load() {
			return errors.New(secret)
		}
		return nil
	}})
	h := publichealth.New(publichealth.Config{Name: "daemon-gateway", Check: publichealth.ReadinessCheck(probes.Drainer, probes.ReadyChecks), TTL: time.Nanosecond})

	natsUp.Store(true)
	if status, _ := get(t, h); status != http.StatusServiceUnavailable {
		t.Fatalf("before the listener is bound: status = %d, want 503", status)
	}
	probes.Drainer.MarkReady()
	if status, body := get(t, h); status != http.StatusOK || body != okBody {
		t.Fatalf("ready: %d %q, want 200 %q", status, body, okBody)
	}
	natsUp.Store(false)
	if status, body := get(t, h); status != http.StatusServiceUnavailable || body != unavailableBody {
		t.Fatalf("a ready check failing: %d %q, want 503 %q", status, body, unavailableBody)
	}
	natsUp.Store(true)
	probes.Drainer.Begin()
	if status, _ := get(t, h); status != http.StatusServiceUnavailable {
		t.Fatalf("draining: status = %d, want 503", status)
	}
}
