// Copyright (c) 2025 Reliant Labs

package gmail_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A two-message thread: our outbound email, then an out-of-office answer
// that is HTML only.
func withThread(f *fakeGmail) *fakeGmail {
	f.addMessage("18d0a001", "18d0a001", []string{"SENT"}, map[string]string{
		"From": "me@example.com", "To": "ann@example.com", "Subject": "=?UTF-8?q?Caf=C3=A9_plans?=",
		"Date": "Mon, 5 Oct 2026 09:00:00 +0000", "Message-ID": "<out-1@mail.gmail.com>",
	}, map[string]any{"mimeType": "multipart/alternative", "parts": []any{
		map[string]any{"mimeType": "text/plain", "body": map[string]any{"data": b64url("Shall we meet? " + strings.Repeat("x", 50))}},
		map[string]any{"mimeType": "text/html", "body": map[string]any{"data": b64url("<p>Shall we meet?</p>")}},
	}})
	f.addMessage("18d0a002", "18d0a001", []string{"INBOX", "UNREAD"}, map[string]string{
		"From": "Ann <ann@example.com>", "To": "me@example.com", "Subject": "Re: Café plans",
		"Date": "Mon, 5 Oct 2026 09:05:00 +0000", "Message-ID": "<ooo-2@example.com>",
		"In-Reply-To": "<out-1@mail.gmail.com>", "References": "<out-1@mail.gmail.com>",
		"Auto-Submitted": "auto-replied", "Precedence": "auto_reply",
	}, map[string]any{"mimeType": "text/html", "body": map[string]any{"data": b64url("<p>I am away until Monday.</p>")}})
	return f
}

func TestThreadGetFull(t *testing.T) {
	f := withThread(newFakeGmail(t))
	res := f.run("thread.get", map[string]any{"id": "18d0a001"})
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, "18d0a001", res.Data["id"])
	msgs, _ := res.Data["messages"].([]any)
	require.Len(t, msgs, 2)

	out := msgs[0].(map[string]any)
	assert.Equal(t, "18d0a001", out["id"])
	assert.Equal(t, "18d0a001", out["thread_id"])
	assert.Equal(t, []any{"SENT"}, out["label_ids"])
	assert.Equal(t, "Café plans", out["subject"], "RFC 2047 headers are decoded")
	assert.Equal(t, "<out-1@mail.gmail.com>", out["message_id"])
	assert.Equal(t, "ann@example.com", out["to"])
	assert.Equal(t, "Shall we meet? "+strings.Repeat("x", 50), out["body_text"])
	assert.NotContains(t, out, "body_html", "a message with a text part returns only the text")
	assert.Equal(t, false, out["truncated"])
	assert.Equal(t, "", out["auto_submitted"])

	reply := msgs[1].(map[string]any)
	assert.Equal(t, "18d0a002", reply["id"])
	assert.Equal(t, "Ann <ann@example.com>", reply["from"])
	assert.Equal(t, "<ooo-2@example.com>", reply["message_id"])
	assert.Equal(t, "<out-1@mail.gmail.com>", reply["in_reply_to"])
	assert.Equal(t, "<out-1@mail.gmail.com>", reply["references"])
	assert.Equal(t, "auto-replied", reply["auto_submitted"])
	assert.Equal(t, "auto_reply", reply["precedence"])
	assert.Equal(t, "snippet of 18d0a002", reply["snippet"])
	assert.Equal(t, "", reply["body_text"])
	assert.Equal(t, "<p>I am away until Monday.</p>", reply["body_html"], "HTML stands in for a missing text part")

	r := f.requests()
	require.Len(t, r, 1)
	assert.Equal(t, "GET", r[0].Method)
	assert.Equal(t, "/gmail/v1/users/me/threads/18d0a001", r[0].Path)
	assert.Equal(t, "full", r[0].Query.Get("format"))
	assert.Empty(t, r[0].Query["metadataHeaders"])
	assert.Equal(t, "Bearer "+token, r[0].Header.Get("Authorization"))
}

func TestThreadGetCapsEachBody(t *testing.T) {
	f := withThread(newFakeGmail(t))
	res := f.run("thread.get", map[string]any{"id": "18d0a001", "max_body_chars": 10.0})
	require.False(t, res.IsError, res.Content)
	msgs := res.Data["messages"].([]any)
	first, second := msgs[0].(map[string]any), msgs[1].(map[string]any)
	assert.Equal(t, "Shall we m", first["body_text"])
	assert.Equal(t, true, first["truncated"])
	assert.Equal(t, "<p>I am aw", second["body_html"])
	assert.Equal(t, true, second["truncated"])
}

func TestThreadGetMetadataSkipsBodies(t *testing.T) {
	f := withThread(newFakeGmail(t))
	res := f.run("thread.get", map[string]any{"id": "18d0a001", "format": "metadata"})
	require.False(t, res.IsError, res.Content)
	msgs := res.Data["messages"].([]any)
	require.Len(t, msgs, 2)
	for _, m := range msgs {
		assert.NotContains(t, m, "body_text")
		assert.NotContains(t, m, "body_html")
		assert.NotContains(t, m, "truncated")
	}
	reply := msgs[1].(map[string]any)
	assert.Equal(t, "<out-1@mail.gmail.com>", reply["in_reply_to"])
	assert.Equal(t, "auto-replied", reply["auto_submitted"])
	assert.Equal(t, "auto_reply", reply["precedence"])
	assert.Equal(t, "Re: Café plans", reply["subject"])

	q := f.requests()[0].Query
	assert.Equal(t, "metadata", q.Get("format"))
	for _, h := range []string{"From", "To", "Subject", "Message-ID", "In-Reply-To", "References", "Auto-Submitted", "Precedence"} {
		assert.Contains(t, q["metadataHeaders"], h)
	}
}

func TestThreadGetMissingThreadIsNotFound(t *testing.T) {
	f := withThread(newFakeGmail(t))
	res := f.run("thread.get", map[string]any{"id": "18d0ffff"})
	require.True(t, res.IsError)
	assert.Equal(t, 404, res.StatusCode)
	assert.False(t, res.Retryable)
	assert.Contains(t, res.Content, "Gmail returned not found: Requested entity was not found.")
	assert.Equal(t, "/gmail/v1/users/me/threads/18d0ffff", f.requests()[0].Path)
}

func TestThreadGetRefusesABadID(t *testing.T) {
	f := newFakeGmail(t)
	_, err := f.try("thread.get", map[string]any{"id": "../messages"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid params")
	assert.Empty(t, f.requests())
}
