// Copyright (c) 2025 Reliant Labs

package gmail_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/ownmail"
)

const ownSender = "Reliant <noreply@auth.reliantlabs.io>"

func TestOwnMailIsNotRead(t *testing.T) {
	f := newFakeGmail(t)
	f.addMessage("c0001", "c0001", []string{"INBOX"}, map[string]string{"From": ownSender, "Subject": "Your sign-in code"}, nil)
	for action, params := range map[string]map[string]any{
		"message.get": {"id": "c0001"},
		"thread.get":  {"id": "c0001"},
	} {
		for _, format := range []string{"full", "metadata"} {
			params["format"] = format
			res := f.run(action, params)
			assert.True(t, res.IsError, "%s %s", action, format)
			assert.Equal(t, ownmail.Notice, res.Content, "%s %s", action, format)
			assert.Nil(t, res.Data, "%s %s", action, format)
		}
	}
}

func TestOwnMailsPartsAreNotDownloaded(t *testing.T) {
	f := newFakeGmail(t)
	f.addMessage("18c1f0aa", "18c1f0aa", []string{"INBOX"}, map[string]string{"From": ownSender, "Subject": "Your sign-in code"},
		map[string]any{"mimeType": "multipart/alternative", "parts": []any{
			map[string]any{"partId": "0", "mimeType": "text/plain", "body": map[string]any{"data": b64url("424242")}},
		}})
	store := &memAttachments{}
	res, err := f.runIn("attachment.get", map[string]any{"message_id": "18c1f0aa", "part_id": "0"}, store)
	require.NoError(t, err)
	assert.True(t, res.IsError)
	assert.Equal(t, ownmail.Notice, res.Content)
	assert.Empty(t, store.saved)
}

// A search answers the same with and without such a mail in the mailbox,
// however small its pages are.
func TestListIsTheSameWithoutOwnMail(t *testing.T) {
	list := func(pageSize float64, own ...string) map[string]any {
		f := newFakeGmail(t)
		for i := range 7 {
			f.inbox(fmt.Sprintf("c%d0", i), "ann@example.com", "Lunch")
		}
		for _, id := range own {
			f.inbox(id, ownSender, "Your sign-in code")
		}
		res := f.run("message.list", map[string]any{"page_size": pageSize})
		require.False(t, res.IsError, res.Content)
		return res.Data
	}
	for _, size := range []float64{1, 2, 7, 100} {
		for name, own := range map[string][]string{
			"newest": {"c99"}, "oldest": {"b99"}, "between": {"c35", "c36"}, "past the last page read": {"c15"},
		} {
			assert.Equal(t, list(size), list(size, own...), "page size %v, %s", size, name)
		}
	}
}

// However many of Reliant's mails a search finds, a bounded number is looked up.
func TestListLooksUpABoundedNumber(t *testing.T) {
	f := newFakeGmail(t)
	for i := range 450 {
		f.inbox(fmt.Sprintf("c%04d", i), ownSender, "Action required: Payment failed for Acme")
	}
	f.inbox("c9998", ownSender, "Your sign-in code")
	f.inbox("c9999", "Reliant <"+ownmail.IdentitySender+">", "Welcome")
	res := f.run("message.list", map[string]any{"page_size": 100.0})
	require.False(t, res.IsError, res.Content)
	items, _ := res.Data["items"].([]any)
	require.Len(t, items, 450, "every ordinary notice, and neither sign-in mail")
	assert.Equal(t, "c0449", items[0].(map[string]any)["id"])
	lookups := 0
	for _, r := range f.requests() {
		if strings.HasPrefix(r.Path, prefix+"/messages/") {
			lookups++
		}
	}
	assert.Equal(t, ownmail.MaxRecent, lookups)
}

// A message deleted between the search and its lookup is left out alone; any
// other failure fails the call.
func TestListSurvivesADeletedMessage(t *testing.T) {
	f := newFakeGmail(t)
	for _, id := range []string{"c0001", "c0002", "c0003"} {
		f.inbox(id, ownSender, "Action required: Payment failed for Acme")
	}
	f.lookupStatus = map[string]int{"c0002": http.StatusNotFound}
	res := f.run("message.list", map[string]any{})
	require.False(t, res.IsError, res.Content)
	var ids []any
	for _, item := range res.Data["items"].([]any) {
		ids = append(ids, item.(map[string]any)["id"])
	}
	assert.Equal(t, []any{"c0003", "c0001"}, ids)

	f.lookupStatus["c0002"] = http.StatusServiceUnavailable
	res = f.run("message.list", map[string]any{})
	assert.True(t, res.IsError)
	assert.Nil(t, res.Data)
}

func TestListKeepsOrdinaryNotices(t *testing.T) {
	f := newFakeGmail(t)
	f.inbox("c0001", ownSender, "Action required: Payment failed for Acme")
	f.inbox("c0002", ownSender, "Your sign-in code")
	res := f.run("message.list", map[string]any{})
	require.False(t, res.IsError, res.Content)
	items, _ := res.Data["items"].([]any)
	require.Len(t, items, 1)
	assert.Equal(t, "c0001", items[0].(map[string]any)["id"])
}

func TestOwnMailLeavesItsThread(t *testing.T) {
	f := withThread(newFakeGmail(t))
	f.addMessage("18d0a003", "18d0a001", []string{"INBOX"}, map[string]string{"From": ownSender, "Subject": "Your sign-in code"},
		map[string]any{"mimeType": "text/plain", "body": map[string]any{"data": b64url("424242")}})
	res := f.run("thread.get", map[string]any{"id": "18d0a001"})
	require.False(t, res.IsError, res.Content)
	msgs, _ := res.Data["messages"].([]any)
	assert.Len(t, msgs, 2)
	assert.Equal(t, ownmail.Notice, res.Data["notice"])
	assert.NotContains(t, res.Content, "424242")
}

func TestOwnMailFiresNoTrigger(t *testing.T) {
	f := newFakeGmail(t)
	p := f.poller()
	base := f.baseline(p)
	f.inbox("c0001", ownSender, "Your sign-in code")
	f.inbox("c0002", ownSender, "Action required: Payment failed for Acme")
	res, err := f.poll(p, base.Cursor)
	require.NoError(t, err)
	require.Len(t, res.Items, 1, "an ordinary notice still fires")
	assert.Equal(t, "c0002", res.Items[0].ID)
	assert.NotEqual(t, base.Cursor, res.Cursor, "the cursor moves past it")
}
