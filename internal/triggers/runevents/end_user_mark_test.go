// Copyright (c) 2026 Reliant Labs
package runevents

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/db/core"
)

func TestReadEndUserMark(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		payload map[string]any
		want    EndUserMark
	}{
		"nothing":                   {payload: map[string]any{}},
		"the mark and one end user": {payload: map[string]any{EndUserRunKey: true, EndUserRunOfKey: "eu-a"}, want: EndUserMark{Marked: true, EndUserID: "eu-a"}},
		"the mark alone":            {payload: map[string]any{EndUserRunKey: true}, want: EndUserMark{Marked: true}},
		"an end user with no mark":  {payload: map[string]any{EndUserRunOfKey: "eu-a"}},
		"an end user, mark off":     {payload: map[string]any{EndUserRunKey: false, EndUserRunOfKey: "eu-a"}},
		"an end user of no kind":    {payload: map[string]any{EndUserRunKey: true, EndUserRunOfKey: 7}, want: EndUserMark{Marked: true}},
	} {
		assert.Equal(t, tc.want, ReadEndUserMark(tc.payload), name)
	}
}

// Writing replaces whatever named an end user before.
func TestWriteEndUserMark(t *testing.T) {
	t.Parallel()
	for name, mark := range map[string]EndUserMark{
		"unmarked":                  {},
		"unmarked, an end user set": {EndUserID: "eu-b"},
		"marked, no end user":       {Marked: true},
	} {
		payload := map[string]any{EndUserRunOfKey: "eu-a"}
		WriteEndUserMark(payload, mark)
		assert.NotContains(t, payload, EndUserRunOfKey, name)
		assert.Equal(t, mark.Marked, payload[EndUserRunKey], name)
	}
	payload := map[string]any{}
	WriteEndUserMark(payload, MarkOfEndUser("eu-a"))
	assert.Equal(t, "eu-a", payload[EndUserRunOfKey])
}

func TestEndUserMarkWith(t *testing.T) {
	t.Parallel()
	a, b := MarkOfEndUser("eu-a"), MarkOfEndUser("eu-b")
	unnamed := EndUserMark{Marked: true}
	for name, tc := range map[string]struct{ m, other, want EndUserMark }{
		"neither":             {},
		"one side":            {other: a, want: a},
		"the other side":      {m: a, want: a},
		"the same twice":      {m: a, other: a, want: a},
		"two end users":       {m: a, other: b, want: unnamed},
		"one of them unnamed": {m: a, other: unnamed, want: unnamed},
		"unnamed first":       {m: unnamed, other: a, want: unnamed},
	} {
		assert.Equal(t, tc.want, tc.m.With(tc.other), name)
	}
}

// A run's events name its own end user.
func TestRunEventPayloadNamesTheChatsEndUser(t *testing.T) {
	t.Parallel()
	endUser := "eu-a"
	payload := basePayload(&core.Chat{ID: "c", EndUserID: &endUser}, "w", "support", core.RunEventFinished)
	assert.Equal(t, MarkOfEndUser("eu-a"), ReadEndUserMark(payload))
	own := basePayload(&core.Chat{ID: "c"}, "w", "support", core.RunEventFinished)
	assert.Equal(t, EndUserMark{}, ReadEndUserMark(own))
}
