// Copyright (c) 2025 Reliant Labs
package responseswire

import (
	"testing"

	"github.com/openai/openai-go/v3/responses"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func addedItem(t *testing.T, raw string) responses.ResponseOutputItemUnion {
	t.Helper()
	var ev responses.ResponseOutputItemAddedEvent
	require.NoError(t, ev.UnmarshalJSON([]byte(raw)))
	return ev.Item
}

func argumentsDone(t *testing.T, raw string) responses.ResponseFunctionCallArgumentsDoneEvent {
	t.Helper()
	var ev responses.ResponseFunctionCallArgumentsDoneEvent
	require.NoError(t, ev.UnmarshalJSON([]byte(raw)))
	return ev
}

// The arguments-done event names only its item; the tool name is the one
// output_item.added announced for that item.
func TestFunctionCallNames_NameFromOutputItemAdded(t *testing.T) {
	t.Parallel()
	names := make(FunctionCallNames)
	names.Observe(addedItem(t, `{"type":"response.output_item.added","output_index":0,"sequence_number":1,`+
		`"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"read_file","arguments":"","status":"in_progress"}}`))
	names.Observe(addedItem(t, `{"type":"response.output_item.added","output_index":1,"sequence_number":2,`+
		`"item":{"type":"reasoning","id":"rs_1","summary":[]}}`))

	done := argumentsDone(t, `{"type":"response.function_call_arguments.done","item_id":"fc_1","output_index":0,"sequence_number":3,"arguments":"{}"}`)
	assert.Equal(t, "read_file", names.ArgumentsDoneName(done))

	unknown := argumentsDone(t, `{"type":"response.function_call_arguments.done","item_id":"fc_9","output_index":2,"sequence_number":4,"arguments":"{}"}`)
	assert.Empty(t, names.ArgumentsDoneName(unknown), "an item never announced has no name")
	assert.Len(t, names, 1, "only function calls are recorded")
}

// A server that still sends `name` on the done event is read, as the drivers
// did before openai-go dropped the field.
func TestFunctionCallNames_NameOnTheDoneEvent(t *testing.T) {
	t.Parallel()
	done := argumentsDone(t, `{"type":"response.function_call_arguments.done","item_id":"fc_1","output_index":0,"sequence_number":3,"arguments":"{}","name":"write_file"}`)
	assert.Equal(t, "write_file", make(FunctionCallNames).ArgumentsDoneName(done))
}
