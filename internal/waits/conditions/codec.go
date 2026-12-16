// Copyright (c) 2026 Reliant Labs

package conditions

import (
	"bytes"
	"encoding/json"
	"fmt"

	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// MarshalConditions is the stored form of a wait's conditions
// (waits.conditions): a JSON array of each reliant.v1.WaitCondition's
// protojson.
func MarshalConditions(leaves []*reliantv1.WaitCondition) (json.RawMessage, error) {
	var b bytes.Buffer
	b.WriteByte('[')
	for i, l := range leaves {
		if i > 0 {
			b.WriteByte(',')
		}
		j, err := protojson.Marshal(l)
		if err != nil {
			return nil, fmt.Errorf("marshal condition %d: %w", i, err)
		}
		b.Write(j)
	}
	b.WriteByte(']')
	return b.Bytes(), nil
}

// UnmarshalConditions reads MarshalConditions' form back. Unknown fields
// are dropped rather than refused, so a row a newer release wrote still
// reads (a condition of an unknown kind evaluates as ErrInvalid).
func UnmarshalConditions(raw json.RawMessage) ([]*reliantv1.WaitCondition, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("unmarshal conditions: %w", err)
	}
	out := make([]*reliantv1.WaitCondition, len(items))
	opts := protojson.UnmarshalOptions{DiscardUnknown: true}
	for i, item := range items {
		out[i] = &reliantv1.WaitCondition{}
		if err := opts.Unmarshal(item, out[i]); err != nil {
			return nil, fmt.Errorf("unmarshal condition %d: %w", i, err)
		}
	}
	return out, nil
}

// MarshalStates is the stored form of a wait's condition states
// (waits.leaf_state).
func MarshalStates(states []LeafState) (json.RawMessage, error) {
	if states == nil {
		states = []LeafState{}
	}
	return json.Marshal(states)
}

// UnmarshalStates reads MarshalStates' form back, as n states in condition
// order: a missing or out-of-range entry is that condition's zero state.
func UnmarshalStates(raw json.RawMessage, n int) ([]LeafState, error) {
	var stored []LeafState
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &stored); err != nil {
			return nil, fmt.Errorf("unmarshal condition states: %w", err)
		}
	}
	out := make([]LeafState, n)
	for i := range out {
		out[i].Index = i
	}
	for _, st := range stored {
		if st.Index >= 0 && st.Index < n {
			out[st.Index] = st
		}
	}
	return out, nil
}
