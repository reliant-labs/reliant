// Copyright (c) 2026 Reliant Labs

package daemonpolicy_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
)

// The scope reads back the same on a worker, where the context map stays in
// process, and on a daemon, where it has crossed JSON.
func TestFileScope_ThroughTheContextMap(t *testing.T) {
	scope := &daemonpolicy.FileScope{ChatID: "chat-1", WritableCheckouts: []string{"/c/wt"}, NoNetwork: true,
		OwnFiles: true, ThreadID: "agent-1", Readable: []string{"/data"}}
	cm := map[string]interface{}{daemonpolicy.FileScopeKey: scope.ContextValue()}
	assert.Equal(t, scope, daemonpolicy.FileScopeFrom(cm))

	raw, err := json.Marshal(cm)
	require.NoError(t, err)
	var wire map[string]interface{}
	require.NoError(t, json.Unmarshal(raw, &wire))
	assert.Equal(t, scope, daemonpolicy.FileScopeFrom(wire))

	assert.Nil(t, (*daemonpolicy.FileScope)(nil).ContextValue())
	assert.Nil(t, daemonpolicy.FileScopeFrom(map[string]interface{}{}))
	assert.Equal(t, &daemonpolicy.FileScope{OwnFiles: true}, daemonpolicy.FileScopeFrom(map[string]interface{}{daemonpolicy.FileScopeKey: "?"}), "one that does not decode is the narrowest")
}

func TestPayloadFileScope(t *testing.T) {
	scope, err := daemonpolicy.PayloadFileScope([]byte(`{"path":"/a"}`))
	require.NoError(t, err)
	assert.Nil(t, scope)

	content, err := json.Marshal(map[string]string{"path": "/a", "content": `{"file_scope":{"dir":"/"}}`})
	require.NoError(t, err)
	scope, err = daemonpolicy.PayloadFileScope(content)
	require.NoError(t, err)
	assert.Nil(t, scope, "text in the file's content is not a scope")

	body, err := daemonpolicy.WithJSONKey([]byte(`{"path":"/a"}`), daemonpolicy.FileScopeKey, &daemonpolicy.FileScope{Dir: "/w", ChatID: "c", Machine: "m"})
	require.NoError(t, err)
	scope, err = daemonpolicy.PayloadFileScope(body)
	require.NoError(t, err)
	assert.Equal(t, &daemonpolicy.FileScope{Dir: "/w", ChatID: "c"}, scope)

	_, err = daemonpolicy.PayloadFileScope([]byte(`{"file_scope":"none"}`))
	assert.Error(t, err)
}

func TestWithJSONKey(t *testing.T) {
	for in, want := range map[string]string{
		`{}`:        `{"k":true}`,
		` { } `:     `{"k":true}`,
		`{"a":[1]}`: `{"k":true,"a":[1]}`,
	} {
		out, err := daemonpolicy.WithJSONKey([]byte(in), "k", true)
		require.NoError(t, err)
		assert.JSONEq(t, want, string(out))
	}
	for _, in := range []string{``, `null`, `[1]`} {
		_, err := daemonpolicy.WithJSONKey([]byte(in), "k", true)
		assert.Error(t, err, in)
	}
}
