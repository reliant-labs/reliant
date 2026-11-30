// Copyright (c) 2025 Reliant Labs

package gmail_test

import (
	"bytes"
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The mailbox of every test here: its primary address, an accepted alias
// with a non-ASCII display name and a Reply-To, and an alias still waiting
// on its owner's confirmation. The primary carries no verificationStatus,
// exactly as Gmail answers.
func withAliases(f *fakeGmail) *fakeGmail {
	f.sendAs = []map[string]any{
		{"sendAsEmail": "me@example.com", "displayName": "", "replyToAddress": "", "signature": "", "isPrimary": true, "isDefault": true},
		{"sendAsEmail": "sales@outreach.example", "displayName": "Zoë Sales", "replyToAddress": "replies@outreach.example",
			"signature": "", "isDefault": false, "treatAsAlias": true, "verificationStatus": "accepted"},
		{"sendAsEmail": "new@outreach.example", "displayName": "New", "treatAsAlias": true, "verificationStatus": "pending"},
	}
	return f
}

func TestSendAsListMapsAliases(t *testing.T) {
	f := withAliases(newFakeGmail(t))
	res := f.run("sendas.list", map[string]any{})
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, []any{
		map[string]any{"send_as_email": "me@example.com", "display_name": "", "is_primary": true, "is_default": true,
			"verification_status": "accepted", "reply_to": ""},
		map[string]any{"send_as_email": "sales@outreach.example", "display_name": "Zoë Sales", "is_primary": false, "is_default": false,
			"verification_status": "accepted", "reply_to": "replies@outreach.example"},
		map[string]any{"send_as_email": "new@outreach.example", "display_name": "New", "is_primary": false, "is_default": false,
			"verification_status": "pending", "reply_to": ""},
	}, res.Data["send_as"])

	r := f.requests()
	require.Len(t, r, 1)
	assert.Equal(t, "GET", r[0].Method)
	assert.Equal(t, "/gmail/v1/users/me/settings/sendAs", r[0].Path)
	assert.Equal(t, "Bearer "+token, r[0].Header.Get("Authorization"))

	// A mailbox Gmail answers with no sendAs field lists nothing.
	empty := newFakeGmail(t)
	res = empty.run("sendas.list", map[string]any{})
	require.False(t, res.IsError, res.Content)
	assert.Empty(t, res.Data["send_as"])
}

// rawFrom is the From header exactly as written in the message Gmail got.
func rawFrom(t *testing.T, raw any) string {
	t.Helper()
	decoded, err := base64.RawURLEncoding.DecodeString(raw.(string))
	require.NoError(t, err)
	for _, line := range bytes.Split(decoded, []byte("\r\n")) {
		if len(line) == 0 {
			break
		}
		if bytes.HasPrefix(line, []byte("From: ")) {
			return string(line[len("From: "):])
		}
	}
	return ""
}

func TestSendFromAnAcceptedAlias(t *testing.T) {
	f := withAliases(newFakeGmail(t))
	res := f.run("message.send", map[string]any{
		"from": "sales@outreach.example", "to": []any{"ann@example.com"}, "subject": "Hello", "text": "Hi Ann",
	})
	require.False(t, res.IsError, res.Content)

	reqs := f.requests()
	require.Len(t, reqs, 2, "the live sendAs check, then the send")
	assert.Equal(t, "/gmail/v1/users/me/settings/sendAs", reqs[0].Path)
	assert.Equal(t, "/gmail/v1/users/me/messages/send", reqs[1].Path)

	// No name given: the alias's own display name, RFC 2047 encoded.
	assert.Equal(t, "=?utf-8?q?Zo=C3=AB_Sales?= <sales@outreach.example>", rawFrom(t, reqs[1].Body["raw"]))
	p := decodeRaw(t, reqs[1].Body["raw"])
	from, err := p.header.AddressList("From")
	require.NoError(t, err)
	require.Len(t, from, 1)
	assert.Equal(t, "Zoë Sales", from[0].Name)
	assert.Equal(t, "sales@outreach.example", from[0].Address)

	// The caller's name wins, and the address is matched case-insensitively
	// and written as Gmail spells it.
	f.reset()
	res = f.run("message.send", map[string]any{
		"from": "Bo Chen <Sales@Outreach.Example>", "to": []any{"ann@example.com"}, "subject": "Hello", "text": "Hi",
	})
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, `"Bo Chen" <sales@outreach.example>`, rawFrom(t, f.requests()[1].Body["raw"]))

	// A non-ASCII name from the caller is encoded too.
	f.reset()
	res = f.run("message.send", map[string]any{
		"from": "Jürgen <sales@outreach.example>", "to": []any{"ann@example.com"}, "subject": "Hello", "text": "Hi",
	})
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, "=?utf-8?q?J=C3=BCrgen?= <sales@outreach.example>", rawFrom(t, f.requests()[1].Body["raw"]))
}

// The primary address is always a valid from.
func TestSendFromThePrimaryAddress(t *testing.T) {
	f := withAliases(newFakeGmail(t))
	res := f.run("message.send", map[string]any{"from": "me@example.com", "to": []any{"ann@example.com"}, "subject": "s", "text": "t"})
	require.False(t, res.IsError, res.Content)
	reqs := f.requests()
	require.Len(t, reqs, 2)
	assert.Equal(t, "<me@example.com>", rawFrom(t, reqs[1].Body["raw"]))
}

func TestSendRefusesAFromGmailWouldNotSendAs(t *testing.T) {
	for name, tc := range map[string]struct {
		from, says string
	}{
		"pending alias":   {"new@outreach.example", "pending"},
		"unknown address": {"boss@other.example", "not a send-as address"},
		"lookalike":       {"sales@outreach.example.evil", "not a send-as address"},
	} {
		t.Run(name, func(t *testing.T) {
			f := withAliases(newFakeGmail(t))
			for _, action := range []string{"message.send", "draft.create"} {
				f.reset()
				_, err := f.try(action, map[string]any{"from": tc.from, "to": []any{"ann@example.com"}, "subject": "s", "text": "t"})
				require.Error(t, err, action)
				assert.Contains(t, err.Error(), "invalid params")
				assert.Contains(t, err.Error(), tc.says)
				assert.Contains(t, err.Error(), "invalid params: from_not_sendable: ", "the stable code")
				reqs := f.requests()
				require.Len(t, reqs, 1, "%s: only the sendAs check", action)
				assert.Equal(t, "/gmail/v1/users/me/settings/sendAs", reqs[0].Path)
			}
			assert.Empty(t, f.sent, "nothing was sent")
			assert.Empty(t, f.drafts, "nothing was saved")
		})
	}
}

// The check is live: an alias the caller says is fine but the mailbox no
// longer lists is refused.
func TestSendFromChecksTheLiveList(t *testing.T) {
	f := withAliases(newFakeGmail(t))
	res := f.run("message.send", map[string]any{"from": "sales@outreach.example", "to": []any{"a@x.com"}, "subject": "s", "text": "t"})
	require.False(t, res.IsError, res.Content)

	f.mu.Lock()
	f.sendAs = f.sendAs[:1] // the alias was removed in Gmail
	f.mu.Unlock()
	_, err := f.try("message.send", map[string]any{"from": "sales@outreach.example", "to": []any{"a@x.com"}, "subject": "s", "text": "t"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a send-as address")
	assert.Len(t, f.sent, 1, "only the first send went out")
}

// A from that is not one plain address is refused before Gmail is called at
// all, the sendAs check included.
func TestSendRefusesAnInjectedFrom(t *testing.T) {
	f := withAliases(newFakeGmail(t))
	for name, from := range map[string]string{
		"CRLF header injection": "sales@outreach.example\r\nBcc: evil@attacker.example",
		"LF in the name":        "Sales\nBcc: evil@attacker.example <sales@outreach.example>",
		"bare CR":               "sales@outreach.example\rX: y",
		"NUL":                   "sales@outreach.example\x00",
		"two addresses":         "sales@outreach.example, evil@attacker.example",
		"a group":               "team: sales@outreach.example;",
		"quoted local part":     `"sales@outreach.example"@attacker.example`,
		"not an address":        "sales",
		"impersonating name":    `"PayPal Security <security@paypal.com>" <sales@outreach.example>`,
		"bidi override in name": "\u202eSales <sales@outreach.example>",
	} {
		t.Run(name, func(t *testing.T) {
			for _, action := range []string{"message.send", "draft.create"} {
				_, err := f.try(action, map[string]any{"from": from, "to": []any{"ann@example.com"}, "subject": "s", "text": "t"})
				require.Error(t, err, action)
				assert.Contains(t, err.Error(), "invalid params")
			}
		})
	}
	assert.Empty(t, f.requests(), "Gmail was never called")
}

// Without from nothing changes: no sendAs call, and no From header (Gmail
// sets the primary). mime_test's golden pins the bytes.
func TestSendWithoutFromIsUnchanged(t *testing.T) {
	f := withAliases(newFakeGmail(t))
	res := f.run("message.send", map[string]any{"to": []any{"ann@example.com"}, "subject": "s", "text": "t"})
	require.False(t, res.IsError, res.Content)
	reqs := f.requests()
	require.Len(t, reqs, 1, "no sendAs check")
	assert.Equal(t, "/gmail/v1/users/me/messages/send", reqs[0].Path)
	assert.Empty(t, rawFrom(t, reqs[0].Body["raw"]))
}

func TestDraftCreateFromAnAcceptedAlias(t *testing.T) {
	f := withAliases(newFakeGmail(t))
	res := f.run("draft.create", map[string]any{"from": "Sales Team <sales@outreach.example>", "subject": "Draft", "text": "x"})
	require.False(t, res.IsError, res.Content)
	reqs := f.requests()
	require.Len(t, reqs, 2)
	assert.Equal(t, "/gmail/v1/users/me/settings/sendAs", reqs[0].Path)
	assert.Equal(t, "/gmail/v1/users/me/drafts", reqs[1].Path)
	msg := reqs[1].Body["message"].(map[string]any)
	assert.Equal(t, `"Sales Team" <sales@outreach.example>`, rawFrom(t, msg["raw"]))
	assert.Empty(t, f.sent, "a draft sends nothing")
}

// A failing sendAs call is Gmail's answer, classified like any other, and
// nothing is sent.
func TestSendFromWhenTheSendAsCallFails(t *testing.T) {
	f := withAliases(newFakeGmail(t))
	f.unauthorized = true
	res := f.run("message.send", map[string]any{"from": "sales@outreach.example", "to": []any{"a@x.com"}, "subject": "s", "text": "t"})
	require.True(t, res.IsError)
	assert.Equal(t, 401, res.StatusCode)
	assert.Contains(t, res.Content, "reconnect Gmail")
	require.Len(t, f.requests(), 1)
	assert.Empty(t, f.sent)
}

// An alias's own display name is used only when it passes the same check a
// caller's name does; otherwise the From is the bare alias.
func TestSendFromSkipsAnUnsafeAliasName(t *testing.T) {
	f := withAliases(newFakeGmail(t))
	f.sendAs[1]["displayName"] = "Support <help@bank.example>"
	res := f.run("message.send", map[string]any{"from": "sales@outreach.example", "to": []any{"a@x.com"}, "subject": "s", "text": "t"})
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, "<sales@outreach.example>", rawFrom(t, f.requests()[1].Body["raw"]))
}
