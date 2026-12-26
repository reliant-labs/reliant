package streaming

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	natstest "github.com/nats-io/nats-server/v2/test"
	"github.com/nats-io/nats.go"
	"github.com/reliant-labs/forge/pkg/serverkit"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/reliant/internal/natsutil"
)

// startLog is the default logger's output while a test runs.
type startLog struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	onWrite func(line []byte) // set before the first write; may be nil
}

func (l *startLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.onWrite != nil {
		l.onWrite(p)
	}
	return l.buf.Write(p)
}

// failedTry starts the message each failed try logs.
const failedTry = "streaming-deltas not reachable yet"

// failedTries is the logged lines of the tries that failed.
func (l *startLog) failedTries() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var got []string
	for line := range strings.Lines(l.buf.String()) {
		if strings.Contains(line, failedTry) {
			got = append(got, line)
		}
	}
	return got
}

// captureStartLog hands onWrite, if not nil, every line as it is logged. Not
// for parallel tests: it replaces the process's default logger.
func captureStartLog(t *testing.T, onWrite func(line []byte)) *startLog {
	t.Helper()
	l := &startLog{onWrite: onWrite}
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(l, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	return l
}

// natsWithoutJetStream is a broker that answers, but serves no stream: what a
// starting process meets while the member that holds the stream restarts.
func natsWithoutJetStream(t *testing.T) *server.Server {
	t.Helper()
	opts := natstest.DefaultTestOptions
	opts.Port = -1
	srv := natstest.RunServer(&opts)
	t.Cleanup(srv.Shutdown)
	return srv
}

// TestNATSHubWaitsForItsStream is an api-server that starts while the broker
// refuses the deltas stream: it exited after one try, three times in a row.
func TestNATSHubWaitsForItsStream(t *testing.T) {
	log := captureStartLog(t, nil)
	srv := natsWithoutJetStream(t)
	type result struct {
		hub *NATSHub
		err error
	}
	done := make(chan result, 1)
	go func() {
		hub, err := NewNATSHub(t.Context(), natsutil.Endpoint{URL: srv.ClientURL()})
		done <- result{hub, err}
	}()

	testkit.Eventually(t, "a failed try in the log", func() bool { return len(log.failedTries()) > 0 })
	if line := log.failedTries()[0]; !strings.Contains(line, "level=WARN") || !strings.Contains(line, nats.ErrNoResponders.Error()) {
		t.Errorf("the failed try's line does not name its reason: %s", line)
	}
	if err := srv.EnableJetStream(&server.JetStreamConfig{StoreDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}

	r := testkit.Receive(t, "the hub", done)
	if r.err != nil {
		t.Fatalf("NewNATSHub: %v", r.err)
	}
	defer func() { _ = r.hub.Close() }()
	if _, err := r.hub.js.Stream(t.Context(), natsStreamName); err != nil {
		t.Errorf("the hub started without its stream: %v", err)
	}
}

// TestNATSHubGivesUpWithTheReason: the wait is bounded, and the error names the
// stream and carries the last try's error. Which error that is depends on how
// far a slow host gets within the wait; the next test checks the reason.
func TestNATSHubGivesUpWithTheReason(t *testing.T) {
	srv := natsWithoutJetStream(t)
	const wait = 1200 * time.Millisecond

	hub, err := newNATSHub(t.Context(), natsutil.Endpoint{URL: srv.ClientURL()}, wait)

	if err == nil {
		_ = hub.Close()
		t.Fatal("NewNATSHub succeeded without a stream")
	}
	if !strings.Contains(err.Error(), natsStreamName) {
		t.Errorf("err = %v, want the stream in it", err)
	}
	var timeout *serverkit.ConnectTimeoutError
	if !errors.As(err, &timeout) {
		t.Fatalf("err = %v, want a connect timeout", err)
	}
	if timeout.Elapsed < wait {
		t.Errorf("gave up after %s, before the %s budget", timeout.Elapsed, wait)
	}
	if timeout.Last == nil || !errors.Is(err, timeout.Last) {
		t.Errorf("err = %v, want the last try's error (%v) in it", err, timeout.Last)
	}
	testkit.Eventually(t, "the failed start's connection to close", func() bool { return srv.NumClients() == 0 })
}

// TestNATSHubStopsWaitingWithTheProcess: a signal during the wait ends it, and
// every failed try is logged with its reason. The log's second one stops it, so
// a slow host cannot change how many there are.
func TestNATSHubStopsWaitingWithTheProcess(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	tries := 0
	log := captureStartLog(t, func(line []byte) {
		if bytes.Contains(line, []byte(failedTry)) {
			if tries++; tries == 2 {
				stop()
			}
		}
	})
	srv := natsWithoutJetStream(t)

	hub, err := newNATSHub(ctx, natsutil.Endpoint{URL: srv.ClientURL()}, time.Hour)

	if err == nil {
		_ = hub.Close()
		t.Fatal("NewNATSHub succeeded without a stream")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want the stop in it", err)
	}
	got := log.failedTries()
	if len(got) != 2 {
		t.Errorf("%d failed tries logged, want 2: %q", len(got), got)
	}
	for _, line := range got {
		if !strings.Contains(line, nats.ErrNoResponders.Error()) {
			t.Errorf("the failed try's line does not name its reason: %s", line)
		}
	}
}
