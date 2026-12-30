// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// Another run hands a run the owner's session only in a chat its owner is
// behind. What cannot be read is a no.
func TestRunMayHandSession(t *testing.T) {
	t.Parallel()
	const started, cli, unknown = string(core.TriggerEventKindAgentStartRun), string(core.TriggerEventKindCLIRun), "added.later"
	wrote := map[string]time.Time{"c": time.Now()}
	origin := func(o core.ChatOrigin) *db.Chat { return storedOrigin(chatOf("c", "", nil), o) }
	for _, tc := range []struct {
		name  string
		chat  *db.Chat
		store *attendanceStore
		want  bool
	}{
		{"a first send", chatOf("c", string(core.TriggerEventKindChatStart), nil), nil, true},
		{"Run now", chatOf("c", string(core.TriggerEventKindManualRun), nil), nil, true},
		{"the builder's Run", chatOf("c", string(core.TriggerEventKindBuilderTest), nil), nil, true},
		{"a person's, with no launch event", origin(core.ChatOriginUser), nil, true},
		{"an automation's whose launch event is gone", origin(core.ChatOriginAutomation), &attendanceStore{turns: wrote}, false},
		{"no launch event and no origin", origin(core.ChatOriginUnspecified), &attendanceStore{turns: wrote}, false},
		{"a command-line run", chatOf("c", cli, nil), &attendanceStore{}, false},
		{"a command-line run is no other run's", chatOf("c", cli, nil), &attendanceStore{
			chats: map[string]*db.Chat{"p": chatOf("p", string(core.TriggerEventKindChatStart), nil)}, parents: map[string]string{"c": "p"},
		}, false},
		{"a command-line run the owner wrote in", chatOf("c", cli, nil), &attendanceStore{turns: wrote}, true},
		{"a command-line run whose launch event is gone", origin(core.ChatOriginCLI), &attendanceStore{}, false},
		{"a command-line run whose launch event is gone, the owner wrote in it", origin(core.ChatOriginCLI), &attendanceStore{turns: wrote}, true},
		{"an unknown kind, stored as a person's", storedOrigin(chatOf("c", unknown, nil), core.ChatOriginUser), nil, true},
		{"an unknown kind, stored as an automation's", storedOrigin(chatOf("c", unknown, nil), core.ChatOriginAutomation), &attendanceStore{turns: wrote}, false},
		{"a trigger's the owner wrote in", chatOf("c", string(core.TriggerEventKindWebhook), nil), &attendanceStore{turns: wrote}, false},
		{"through the API", chatOf("c", started, nil), &attendanceStore{parents: map[string]string{"c": ""}}, false},
		{"through the API, the owner wrote in it", chatOf("c", started, nil), &attendanceStore{turns: wrote}, true},
		{"two levels below a person's", chatOf("c", started, nil), &attendanceStore{
			chats:   map[string]*db.Chat{"p": chatOf("p", started, nil), "r": chatOf("r", string(core.TriggerEventKindChatStart), nil)},
			parents: map[string]string{"c": "p", "p": "r"},
		}, true},
		{"below an agent's the owner wrote in", chatOf("x", started, nil), &attendanceStore{
			chats: map[string]*db.Chat{"c": chatOf("c", started, nil)}, parents: map[string]string{"x": "c"}, turns: wrote,
		}, true},
		{"the parent is gone", chatOf("c", started, nil), &attendanceStore{parents: map[string]string{"c": "gone"}}, false},
		{"no launch event for an agent's", chatOf("c", started, nil), &attendanceStore{}, false},
		{"a cycle", chatOf("a", started, nil), &attendanceStore{
			chats:   map[string]*db.Chat{"a": chatOf("a", started, nil), "b": chatOf("b", started, nil)},
			parents: map[string]string{"a": "b", "b": "a"},
		}, false},
		{"a failed read", chatOf("c", cli, nil), &attendanceStore{err: errors.New("db down")}, false},
		{"no store", chatOf("c", cli, nil), nil, false},
		{"no chat", nil, &attendanceStore{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var a Attendance
			if tc.store != nil {
				a = Attendance{Store: tc.store, Triggers: tc.store}
			}
			assert.Equal(t, tc.want, a.RunMayHandSession(context.Background(), tc.chat))
		})
	}
}
