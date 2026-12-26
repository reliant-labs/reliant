package streaming

import (
	"context"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/reliant-labs/reliant/internal/natsutil"
)

// TestDeltaStreamLimitReachesAnExistingStream rolls the consumer limit out the
// way a deploy does: the stream exists without a limit, with a chat open on it,
// when the first process that declares one starts, and processes from before the
// limit re-assert their own config beside it. Every step must be accepted, or
// that process fails to start, and the open chat must keep its consumer.
func TestDeltaStreamLimitReachesAnExistingStream(t *testing.T) {
	checkDeltaStreamLimitRollout(t, natsutil.Endpoint{URL: startJetStreamNATS(t)})
}

func checkDeltaStreamLimitRollout(t *testing.T, ep natsutil.Endpoint) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	newHub := func() *NATSHub {
		hub, err := NewNATSHub(t.Context(), ep)
		if err != nil {
			t.Fatalf("NewNATSHub: %v", err)
		}
		t.Cleanup(func() { _ = hub.Close() })
		return hub
	}
	before := streamConfig()
	before.MaxConsumers = 0 // what processes from before the limit declare

	hub := newHub()
	if err := hub.js.DeleteStream(ctx, natsStreamName); err != nil {
		t.Fatalf("DeleteStream: %v", err)
	}
	assertOld := func() {
		t.Helper()
		if _, err := hub.js.CreateOrUpdateStream(ctx, before); err != nil {
			t.Fatalf("a process from before the limit cannot start: %v", err)
		}
	}
	info := func() *jetstream.StreamInfo {
		t.Helper()
		stream, err := hub.js.Stream(ctx, natsStreamName)
		if err != nil {
			t.Fatalf("Stream: %v", err)
		}
		return stream.CachedInfo()
	}
	assertOld()
	if got := info().Config.MaxConsumers; got != -1 {
		t.Fatalf("precondition: MaxConsumers = %d, want -1 (no limit)", got)
	}

	const chatID = "chat-open-across-the-rollout"
	sub := hub.Subscribe(ctx, chatID)
	for info().State.Consumers == 0 {
		select {
		case <-ctx.Done():
			t.Fatal("the open chat never got its consumer")
		case <-time.After(20 * time.Millisecond):
		}
	}
	stillLive := func(step string) {
		t.Helper()
		hub.Publish(ctx, chatID, contentDelta("", 0, step))
		select {
		case d, ok := <-sub.Events():
			if !ok || d.Delta != step {
				t.Fatalf("after %q the open chat received %+v (open=%v)", step, d, ok)
			}
		case <-ctx.Done():
			t.Fatalf("after %q the open chat received nothing", step)
		}
		if got := info().State.Consumers; got != 1 {
			t.Fatalf("after %q the stream has %d consumers, want the open chat's 1", step, got)
		}
	}
	stillLive("no limit yet")

	for _, step := range []string{"the first new process", "a new process after an old one"} {
		newHub()
		if got := info().Config.MaxConsumers; got != maxDeltaConsumers {
			t.Fatalf("after %s MaxConsumers = %d, want %d", step, got, maxDeltaConsumers)
		}
		stillLive(step)
		assertOld()
		stillLive("an old process beside " + step)
	}
	if err := hub.ensureStream(ctx); err != nil {
		t.Fatalf("ensureStream: %v", err)
	}
	if got := info().Config.MaxConsumers; got != maxDeltaConsumers {
		t.Fatalf("after ensureStream MaxConsumers = %d, want %d", got, maxDeltaConsumers)
	}
	stillLive("ensureStream")
}
