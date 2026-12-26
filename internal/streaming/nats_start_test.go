package streaming

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	natstest "github.com/nats-io/nats-server/v2/test"
	"github.com/nats-io/nats.go"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/reliant/internal/natsutil"
)

// startLog is the default logger's output while a test runs.
type startLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *startLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// failedTries is the logged lines of the tries that failed.
func (l *startLog) failedTries() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var got []string
	for line := range strings.Lines(l.buf.String()) {
		if strings.Contains(line, "streaming-deltas not reachable yet") {
			got = append(got, line)
		}
	}
	return got
}

// Not for parallel tests: it replaces the process's default logger.
func captureStartLog(t *testing.T) *startLog {
	t.Helper()
	l := &startLog{}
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
	log := captureStartLog(t)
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

// TestNATSHubGivesUpWithTheReason: the wait is bounded, every failed try is
// logged, and the error says what the last one met.
func TestNATSHubGivesUpWithTheReason(t *testing.T) {
	log := captureStartLog(t)
	srv := natsWithoutJetStream(t)

	hub, err := newNATSHub(t.Context(), natsutil.Endpoint{URL: srv.ClientURL()}, 1200*time.Millisecond)

	if err == nil {
		_ = hub.Close()
		t.Fatal("NewNATSHub succeeded without a stream")
	}
	if !errors.Is(err, nats.ErrNoResponders) || !strings.Contains(err.Error(), natsStreamName) {
		t.Errorf("err = %v, want the stream and the last try's error in it", err)
	}
	if n := len(log.failedTries()); n < 2 {
		t.Errorf("%d failed tries logged, want every one", n)
	}
	testkit.Eventually(t, "the failed start's connection to close", func() bool { return srv.NumClients() == 0 })
}

// TestNATSHubStopsWaitingWithTheProcess: a signal during the start ends it.
func TestNATSHubStopsWaitingWithTheProcess(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	url := fmt.Sprintf("nats://%s", ln.Addr())
	_ = ln.Close()
	ctx, stop := context.WithCancel(t.Context())
	stop()

	hub, err := NewNATSHub(ctx, natsutil.Endpoint{URL: url})

	if err == nil {
		_ = hub.Close()
		t.Fatal("NewNATSHub succeeded with nothing listening")
	}
	if !strings.Contains(err.Error(), "context canceled") {
		t.Errorf("err = %v, want the stop in it", err)
	}
}
