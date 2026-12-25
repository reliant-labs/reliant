package streaming

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/streaming"
)

func textDelta(thread, msg string, block int, text string) streaming.StreamingDelta {
	return streaming.StreamingDelta{DeltaType: streaming.DeltaTypeContentBlockDelta, Thread: thread, MessageID: msg, BlockIndex: block, Delta: text}
}

// A chat open finds the chat's recent deltas already waiting: they leave as
// one frame, text merged per block, structural deltas kept in order.
func TestDrainDeltas_BacklogIsOneOrderedBatch(t *testing.T) {
	ch := make(chan streaming.StreamingDelta, 16)
	ch <- textDelta("t1", "m1", 0, "lo")
	ch <- textDelta("t1", "m1", 0, " world")
	ch <- streaming.StreamingDelta{DeltaType: streaming.DeltaTypeContentBlockStop, Thread: "t1", MessageID: "m1"}
	ch <- textDelta("t2", "m2", 0, "a")
	ch <- textDelta("t2", "m2", 0, "b")

	batch, open := drainDeltas(textDelta("t1", "m1", 0, "hel"), ch, false)

	require.True(t, open)
	require.Len(t, batch, 3)
	require.Equal(t, "hello world", batch[0].Delta)
	require.Equal(t, streaming.DeltaTypeContentBlockStop, batch[1].DeltaType)
	require.Equal(t, "ab", batch[2].Delta)
	require.Empty(t, ch)
}

// A delta that arrives on an idle channel goes out alone, at once.
func TestDrainDeltas_LiveDeltaIsNotHeld(t *testing.T) {
	ch := make(chan streaming.StreamingDelta)
	batch, open := drainDeltas(textDelta("t1", "m1", 0, "x"), ch, false)
	require.True(t, open)
	require.Equal(t, []streaming.StreamingDelta{textDelta("t1", "m1", 0, "x")}, batch)
}

func TestDrainDeltas_BoundedAndReportsClose(t *testing.T) {
	ch := make(chan streaming.StreamingDelta, maxDeltaBatch+10)
	for i := 0; i < maxDeltaBatch+10; i++ {
		ch <- streaming.StreamingDelta{DeltaType: streaming.DeltaTypeToolUse, Thread: "t1"}
	}
	batch, open := drainDeltas(streaming.StreamingDelta{DeltaType: streaming.DeltaTypeToolUse}, ch, false)
	require.True(t, open)
	require.Len(t, batch, maxDeltaBatch)
	require.Len(t, ch, 11)

	closed := make(chan streaming.StreamingDelta, 1)
	closed <- textDelta("t1", "m1", 0, "y")
	close(closed)
	batch, open = drainDeltas(textDelta("t1", "m1", 0, "x"), closed, false)
	require.False(t, open)
	require.Len(t, batch, 1)
	require.Equal(t, "xy", batch[0].Delta)
}

// frameSink keeps the frames a chat stream sends.
type frameSink struct{ frames []*reliantv1.ChatStreamEvent }

func (f *frameSink) Send(ev *reliantv1.ChatStreamEvent) error {
	f.frames = append(f.frames, ev)
	return nil
}

func (f *frameSink) payloads() []string {
	var out []string
	for _, ev := range f.frames {
		for _, u := range ev.GetUpdates().GetUpdates() {
			out = append(out, u.GetDataJson())
		}
	}
	return out
}

// The owner's frames are what they are without the mark, byte for byte. A
// viewer gets the declared reply's deltas in the same bytes and no others, in
// a waiting backlog as in a delta that arrives alone.
func TestSendStreamingDeltas_OwnerAndViewer(t *testing.T) {
	declared := func(d streaming.StreamingDelta) streaming.StreamingDelta {
		d.Transcript = true
		return d
	}
	deltas := []streaming.StreamingDelta{
		declared(textDelta("t1", "shown", 0, "one ")),
		textDelta("t2", "undecided", 0, "two"),
		declared(textDelta("t1", "shown", 0, "three")),
		declared(streaming.StreamingDelta{DeltaType: "a_later_kind", Thread: "t1", MessageID: "shown", Delta: "four"}),
	}
	plain := func(d streaming.StreamingDelta) string {
		d.Transcript = false
		b, err := json.Marshal(d)
		require.NoError(t, err)
		return string(b)
	}
	svc := &Service{}
	send := func(viewer bool, first streaming.StreamingDelta, waiting ...streaming.StreamingDelta) []string {
		ch := make(chan streaming.StreamingDelta, len(waiting)+1)
		for _, d := range waiting {
			ch <- d
		}
		sink := &frameSink{}
		var out chatSender = sink
		if viewer {
			out = viewerChatSender{out: sink}
		}
		batch, open := drainDeltas(first, ch, viewer)
		require.True(t, open)
		require.NoError(t, svc.sendStreamingDeltas("chat-1", batch, 7, out))
		return sink.payloads()
	}

	require.Equal(t, []string{plain(deltas[0]), plain(deltas[1]), plain(deltas[2]), plain(deltas[3])}, send(false, deltas[0], deltas[1:]...))
	require.Equal(t, []string{plain(textDelta("t1", "shown", 0, "one three"))}, send(true, deltas[0], deltas[1:]...))

	require.Equal(t, []string{plain(deltas[1])}, send(false, deltas[1]))
	require.Empty(t, send(true, deltas[1]), "no frame at all")
}
