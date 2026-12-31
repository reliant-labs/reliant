package core

import "testing"

func TestChat_MainThreadID(t *testing.T) {
	workflowID := "wf-123"
	empty := ""

	tests := []struct {
		name string
		chat Chat
		want string
	}{
		{
			name: "workflow id set",
			chat: Chat{WorkflowID: &workflowID},
			want: "wf-123",
		},
		{
			name: "nil pointer",
			chat: Chat{WorkflowID: nil},
			want: "",
		},
		{
			name: "empty string pointer",
			chat: Chat{WorkflowID: &empty},
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.chat.MainThreadID(); got != tt.want {
				t.Fatalf("MainThreadID() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestChat_IsMainThread(t *testing.T) {
	root, elsewhere, empty := "root", "source-root", ""
	started := &Chat{ID: "chat", WorkflowID: &root}
	legacy := &Chat{ID: "chat"}

	tests := []struct {
		name   string
		chat   *Chat
		thread *Thread
		want   bool
	}{
		{"a started chat's root is recorded as a node thread", started, &Thread{ID: root, ChatID: "chat", Origin: ThreadOriginNode}, true},
		{"a branched chat's root is recorded as a fork", started, &Thread{ID: root, ChatID: "chat", Origin: ThreadOriginFork, ParentThreadID: &elsewhere}, true},
		{"a sub-agent", started, &Thread{ID: "sub", ChatID: "chat", Origin: ThreadOriginSpawn, ParentThreadID: &root}, false},
		{"a fork inside the chat", started, &Thread{ID: "fork", ChatID: "chat", Origin: ThreadOriginFork, ParentThreadID: &root}, false},
		{"a workflow node's thread", started, &Thread{ID: "node", ChatID: "chat", Origin: ThreadOriginNode}, false},
		{"another thread that says it is main", started, &Thread{ID: "other", ChatID: "chat", Origin: ThreadOriginMain}, false},
		{"another chat's thread", started, &Thread{ID: root, ChatID: "chat-2", Origin: ThreadOriginMain}, false},
		{"no root workflow: origin main", legacy, &Thread{ID: "t", ChatID: "chat", Origin: ThreadOriginMain}, true},
		{"no root workflow: no origin and no parent", legacy, &Thread{ID: "t", ChatID: "chat"}, true},
		{"empty root workflow: no origin and no parent", &Chat{ID: "chat", WorkflowID: &empty}, &Thread{ID: "t", ChatID: "chat"}, true},
		{"no root workflow: no origin but a parent", legacy, &Thread{ID: "t", ChatID: "chat", ParentThreadID: &root}, false},
		{"no root workflow: a node thread", legacy, &Thread{ID: "t", ChatID: "chat", Origin: ThreadOriginNode}, false},
		{"no root workflow: a fork", legacy, &Thread{ID: "t", ChatID: "chat", Origin: ThreadOriginFork, ParentThreadID: &root}, false},
		{"no thread", started, nil, false},
		{"no chat", nil, &Thread{ID: root, ChatID: "chat"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.chat.IsMainThread(tt.thread); got != tt.want {
				t.Fatalf("IsMainThread() = %v, want %v", got, tt.want)
			}
		})
	}
}
