// Copyright (c) 2025 Reliant Labs
package codex

import (
	"testing"
)

// response.function_call_arguments.done names only its item, not the tool
// (openai-go v3.111 dropped the field). A call the terminal response does not
// list still reports its tool name, taken from output_item.added, so the card
// call_llm closes for it says which tool it was.
func TestStreamResponse_ArgumentsDoneCallKeepsItsToolName(t *testing.T) {
	events := streamEvents(t, sseResponsesServer(t,
		sseEvent("response.output_item.added", `{"type":"response.output_item.added","sequence_number":0,"output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"bash","arguments":"","status":"in_progress"}}`),
		sseEvent("response.function_call_arguments.delta", `{"type":"response.function_call_arguments.delta","sequence_number":1,"item_id":"fc_1","output_index":0,"delta":"{\"command\":\"ls\"}"}`),
		sseEvent("response.function_call_arguments.done", `{"type":"response.function_call_arguments.done","sequence_number":2,"item_id":"fc_1","output_index":0,"arguments":"{\"command\":\"ls\"}"}`),
		sseEvent("response.incomplete", `{"type":"response.incomplete","sequence_number":3,"response":{"id":"resp_1","status":"incomplete","incomplete_details":{"reason":"interrupted"},"output":[]}}`),
	))
	got := completeOf(t, events)
	if len(got.DroppedToolCalls) != 1 {
		t.Fatalf("DroppedToolCalls = %+v, want the one streamed call", got.DroppedToolCalls)
	}
	if dropped := got.DroppedToolCalls[0]; dropped.ID != "fc_1" || dropped.Name != "bash" {
		t.Errorf("dropped call = %+v, want fc_1 named bash", dropped)
	}
}
