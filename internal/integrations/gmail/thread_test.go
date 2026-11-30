// Copyright (c) 2025 Reliant Labs

package gmail_test

import (
	"fmt"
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
	assert.Equal(t, "Shall we meet? "+strings.Repeat("x", 50), out["text"])
	assert.NotContains(t, out, "html", "a message with a text part returns only the text")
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
	assert.NotContains(t, reply, "text")
	assert.Equal(t, "<p>I am away until Monday.</p>", reply["html"], "HTML stands in for a missing text part")
	assert.EqualValues(t, 0, res.Data["messages_omitted"])
	assert.EqualValues(t, 0, res.Data["drafts_omitted"])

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
	assert.Equal(t, "Shall we m", first["text"])
	assert.Equal(t, true, first["truncated"])
	assert.Equal(t, "<p>I am aw", second["html"])
	assert.Equal(t, true, second["truncated"])
}

func TestThreadGetMetadataSkipsBodies(t *testing.T) {
	f := withThread(newFakeGmail(t))
	res := f.run("thread.get", map[string]any{"id": "18d0a001", "format": "metadata"})
	require.False(t, res.IsError, res.Content)
	msgs := res.Data["messages"].([]any)
	require.Len(t, msgs, 2)
	for _, m := range msgs {
		assert.NotContains(t, m, "text")
		assert.NotContains(t, m, "html")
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

// One budget bounds every body together, filled newest first: the reply is
// read whole and the oldest message is what gets cut.
func TestThreadGetBoundsTheWholeThread(t *testing.T) {
	f := withThread(newFakeGmail(t))
	// The reply's HTML is 30 characters; 40 leaves 10 for the older message.
	res := f.run("thread.get", map[string]any{"id": "18d0a001", "max_total_chars": 40.0})
	require.False(t, res.IsError, res.Content)
	msgs := res.Data["messages"].([]any)
	first, second := msgs[0].(map[string]any), msgs[1].(map[string]any)
	assert.Equal(t, "<p>I am away until Monday.</p>", second["html"])
	assert.Equal(t, false, second["truncated"])
	assert.Equal(t, "Shall we m", first["text"])
	assert.Equal(t, true, first["truncated"])

	// A spent budget leaves the older bodies empty, and says so.
	res = f.run("thread.get", map[string]any{"id": "18d0a001", "max_total_chars": 30.0})
	require.False(t, res.IsError, res.Content)
	msgs = res.Data["messages"].([]any)
	assert.Equal(t, "", msgs[0].(map[string]any)["text"])
	assert.Equal(t, true, msgs[0].(map[string]any)["truncated"])
	assert.Equal(t, false, msgs[1].(map[string]any)["truncated"])

	// The schema caps the budget.
	_, err := f.try("thread.get", map[string]any{"id": "18d0a001", "max_total_chars": 500000.0})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid params")
}

// The default budget holds even when every message is at max_body_chars.
func TestThreadGetDefaultBudget(t *testing.T) {
	f := newFakeGmail(t)
	for i := 0; i < 8; i++ {
		f.addMessage(fmt.Sprintf("18d1%04x", i), "18d1aaaa", []string{"INBOX"}, map[string]string{"Subject": "s"},
			map[string]any{"mimeType": "text/plain", "body": map[string]any{"data": b64url(strings.Repeat("y", 20000))}})
	}
	res := f.run("thread.get", map[string]any{"id": "18d1aaaa"})
	require.False(t, res.IsError, res.Content)
	total := 0
	for _, m := range res.Data["messages"].([]any) {
		total += len(m.(map[string]any)["text"].(string))
	}
	assert.Equal(t, 100000, total, "five whole bodies of 20000, then nothing")
	msgs := res.Data["messages"].([]any)
	assert.Equal(t, "", msgs[2].(map[string]any)["text"], "the oldest are cut first")
	assert.Equal(t, strings.Repeat("y", 20000), msgs[7].(map[string]any)["text"])
}

// A thread longer than 50 messages returns the newest 50.
func TestThreadGetKeepsTheNewestMessages(t *testing.T) {
	f := newFakeGmail(t)
	for i := 0; i < 55; i++ {
		f.addMessage(fmt.Sprintf("18d2%04x", i), "18d2aaaa", []string{"INBOX"}, map[string]string{"Subject": "s"}, nil)
	}
	res := f.run("thread.get", map[string]any{"id": "18d2aaaa", "format": "metadata"})
	require.False(t, res.IsError, res.Content)
	msgs := res.Data["messages"].([]any)
	require.Len(t, msgs, 50)
	assert.EqualValues(t, 5, res.Data["messages_omitted"])
	assert.Equal(t, "18d20005", msgs[0].(map[string]any)["id"])
	assert.Equal(t, "18d20036", msgs[49].(map[string]any)["id"])
}

// max_body_chars may come from Go as an int, not only from JSON as a float.
func TestBodyCapsAcceptAnInt(t *testing.T) {
	f := withThread(newFakeGmail(t))
	res := f.run("thread.get", map[string]any{"id": "18d0a001", "max_body_chars": 10})
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, "Shall we m", res.Data["messages"].([]any)[0].(map[string]any)["text"])

	res = f.run("message.get", map[string]any{"id": "18d0a001", "max_body_chars": 10})
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, "Shall we m", res.Data["text"])
	assert.Equal(t, true, res.Data["truncated"])
}

// Gmail's order is not trusted: messages are sorted by internalDate, so the
// 50-message cut and the body budget really keep the newest.
func TestThreadGetSortsByReceivedTime(t *testing.T) {
	f := newFakeGmail(t)
	// The fake answers in id order; the dates run the other way.
	for i, id := range []string{"18d3a001", "18d3a002", "18d3a003"} {
		f.addMessage(id, "18d3aaaa", []string{"INBOX"}, map[string]string{"Subject": id},
			map[string]any{"mimeType": "text/plain", "body": map[string]any{"data": b64url("body " + id)}})
		f.mu.Lock()
		f.messages[id]["internalDate"] = fmt.Sprintf("%d", 1791000300000-int64(i)*100000)
		f.mu.Unlock()
	}
	res := f.run("thread.get", map[string]any{"id": "18d3aaaa", "max_total_chars": 13.0})
	require.False(t, res.IsError, res.Content)
	msgs := res.Data["messages"].([]any)
	require.Len(t, msgs, 3)
	assert.Equal(t, "18d3a003", msgs[0].(map[string]any)["id"])
	assert.Equal(t, "18d3a002", msgs[1].(map[string]any)["id"])
	assert.Equal(t, "18d3a001", msgs[2].(map[string]any)["id"])
	assert.Equal(t, "body 18d3a001", msgs[2].(map[string]any)["text"], "the newest gets the budget")
	assert.Equal(t, "", msgs[0].(map[string]any)["text"])

	// The cut keeps the newest by date, not the last in Gmail's answer.
	g := newFakeGmail(t)
	for i := 0; i < 55; i++ {
		id := fmt.Sprintf("18d4%04x", i)
		g.addMessage(id, "18d4aaaa", []string{"INBOX"}, map[string]string{"Subject": "s"}, nil)
		g.mu.Lock()
		g.messages[id]["internalDate"] = fmt.Sprintf("%d", 1791000000000+int64(55-i)*1000)
		g.mu.Unlock()
	}
	res = g.run("thread.get", map[string]any{"id": "18d4aaaa", "format": "metadata"})
	require.False(t, res.IsError, res.Content)
	msgs = res.Data["messages"].([]any)
	require.Len(t, msgs, 50)
	assert.EqualValues(t, 5, res.Data["messages_omitted"])
	assert.Equal(t, "18d40031", msgs[0].(map[string]any)["id"], "the oldest kept is the 50th newest")
	assert.Equal(t, "18d40000", msgs[49].(map[string]any)["id"], "the newest is last")
}

// An unsent draft in the thread is not a message anyone received.
func TestThreadGetSkipsDrafts(t *testing.T) {
	f := withThread(newFakeGmail(t))
	f.addMessage("18d0a003", "18d0a001", []string{"DRAFT"}, map[string]string{"Subject": "Re: Café plans"},
		map[string]any{"mimeType": "text/plain", "body": map[string]any{"data": b64url("half-written reply")}})
	res := f.run("thread.get", map[string]any{"id": "18d0a001"})
	require.False(t, res.IsError, res.Content)
	msgs := res.Data["messages"].([]any)
	require.Len(t, msgs, 2)
	for _, m := range msgs {
		assert.NotEqual(t, "18d0a003", m.(map[string]any)["id"])
	}
	assert.EqualValues(t, 1, res.Data["drafts_omitted"])
	assert.EqualValues(t, 0, res.Data["messages_omitted"])
}
