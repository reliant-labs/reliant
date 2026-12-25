// Copyright (c) 2025 Reliant Labs
package responseswire

import (
	"encoding/json"

	"github.com/openai/openai-go/v3/responses"
)

// FunctionCallNames remembers the name of each function call a Responses
// stream announced, keyed like FunctionCallKey, so that a
// `response.function_call_arguments.done` event can be resolved to its tool.
//
// openai-go v3.111 dropped `Name` from ResponseFunctionCallArgumentsDoneEvent:
// the event's documented shape is only the item id and the arguments. The
// name arrives first, on the `response.output_item.added` event that opens the
// function_call item, so a driver records it there (Observe) and looks it up
// when the arguments are done (ArgumentsDoneName).
type FunctionCallNames map[string]string

// Observe records the name of a function_call output item, as
// `response.output_item.added` delivers it. Other item types are ignored.
func (n FunctionCallNames) Observe(item responses.ResponseOutputItemUnion) {
	if fc := item.AsFunctionCall(); fc.Type == "function_call" && fc.Name != "" {
		n[FunctionCallKey(fc)] = fc.Name
	}
}

// ArgumentsDoneName is the tool name of the call a
// `response.function_call_arguments.done` event completes: the `name` the
// event carries when a server still sends it (read from its raw JSON, as the
// SDK type no longer has the field), else the name output_item.added announced
// for the same item. "" when neither is known; the terminal response's output
// items still name the call.
func (n FunctionCallNames) ArgumentsDoneName(v responses.ResponseFunctionCallArgumentsDoneEvent) string {
	if f, ok := v.JSON.ExtraFields["name"]; ok {
		var name string
		if err := json.Unmarshal([]byte(f.Raw()), &name); err == nil && name != "" {
			return name
		}
	}
	return n[v.ItemID]
}
