package streaming

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTranscriptDeltas(t *testing.T) {
	t.Parallel()
	kept := []DeltaType{
		DeltaTypeMessageStart, DeltaTypeContentBlockStart, DeltaTypeContentBlockDelta,
		DeltaTypeToolUseStart, DeltaTypeToolUseStop, DeltaTypeToolCancelled, DeltaTypeStreamCancelled,
	}
	for _, kind := range kept {
		require.Len(t, TranscriptDeltas([]StreamingDelta{{DeltaType: kind, Transcript: true}}), 1, kind)
		require.Empty(t, TranscriptDeltas([]StreamingDelta{{DeltaType: kind}}), "%s unmarked", kind)
	}
	for _, d := range []StreamingDelta{
		{DeltaType: "thinking_block_start"},
		{DeltaType: "thinking_block_delta", Delta: "x"},
		{DeltaType: DeltaTypeContentBlockStart, BlockType: "thinking"},
		{DeltaType: DeltaTypeContentBlockDelta, ThinkingSignature: "s"},
		{DeltaType: "mcp_warning"},
		{DeltaType: "a_later_kind"},
		{},
	} {
		d.Transcript = true
		require.Empty(t, TranscriptDeltas([]StreamingDelta{d}), "%+v", d)
	}
}

func TestCoalesceDeltas_KeepsMarkedAndUnmarkedApart(t *testing.T) {
	t.Parallel()
	text := func(s string, transcript bool) StreamingDelta {
		return StreamingDelta{DeltaType: DeltaTypeContentBlockDelta, MessageID: "m", Delta: s, Transcript: transcript}
	}
	require.Equal(t,
		[]StreamingDelta{text("ab", true), text("cd", false)},
		CoalesceDeltas([]StreamingDelta{text("a", true), text("b", true), text("c", false), text("d", false)}))
}
