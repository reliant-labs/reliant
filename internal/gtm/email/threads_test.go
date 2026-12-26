// Copyright (c) 2026 Reliant Labs

package email_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/gtm/email"
	"github.com/reliant-labs/reliant/internal/integrations/gmail"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/netguard"
)

// ownedReads is connauth.NewMemberReads over the connections each user and
// each org owns: any other is refused before any request, as connauth
// refuses it.
func ownedReads(owned map[string][]string) email.MemberReads {
	return func(userID, orgID string) httpaction.CredentialSource {
		return ownedSource{owned: slices.Concat(owned[userID], owned[orgID])}
	}
}

type ownedSource struct{ owned []string }

func (s ownedSource) Credential(_ context.Context, req httpaction.CredentialRequest) (httpaction.Credential, error) {
	id := req.ConnectionID
	if id == "" {
		id = "conn-default"
	}
	for _, o := range s.owned {
		if o == id {
			return fakeCredential{id: id}, nil
		}
	}
	return nil, &httpaction.CredentialError{Code: httpaction.CodeNotFound, Message: "no such connection"}
}

// The thread is read through the real runner as the person's own
// connection or their org's: the one named, refused unless it is either.
func TestThreadReader_ReadsTheNamedConnectionOfTheUserOrTheirOrg(t *testing.T) {
	var calls []httpaction.ExecutorCall
	reg := httpaction.NewExecutorRegistry()
	reg.MustRegister(gmail.ThreadGetExecutor, func(_ context.Context, call httpaction.ExecutorCall) (*httpaction.Result, error) {
		calls = append(calls, call)
		return &httpaction.Result{StatusCode: 200, Data: map[string]any{"id": "th1", "messages": []any{
			map[string]any{"id": "m1", "thread_id": "th1", "label_ids": []any{"INBOX"}, "from": "Ann <ann@example.com>",
				"to": "Me <me@example.com>, b@example.com", "subject": "Re: News", "text": "Yes", "message_id": "<a@x>",
				"internal_date": "2026-12-01T12:00:00Z", "auto_submitted": "auto-replied"},
			map[string]any{"id": "m2", "thread_id": "th1", "html": "<p>Hi<br>there</p><script>x()</script>"},
		}}}, nil
	})
	r, err := email.NewThreadReader(email.ThreadDeps{
		Runner:      httpaction.NewRunner(netguard.New()).WithExecutors(reg),
		Credentials: ownedReads(map[string][]string{"user-1": {"conn-1", "conn-default"}, "org-1": {"conn-org"}}),
	})
	require.NoError(t, err)

	user1 := gtm.Actor{UserID: "user-1", OrgID: "org-1", Kind: gtm.ActorPerson}
	user2 := gtm.Actor{UserID: "user-2", OrgID: "org-1", Kind: gtm.ActorPerson}
	thread, err := r.GetThread(context.Background(), user1, "conn-1", "0123abcd")
	require.NoError(t, err)
	require.Len(t, calls, 1)
	assert.Equal(t, "conn-1", calls[0].Credential.ConnectionID(), "the send's connection")
	assert.Equal(t, "0123abcd", calls[0].Params["id"])
	require.Len(t, thread.Messages, 2)
	m := thread.Messages[0]
	assert.Equal(t, []string{"me@example.com", "b@example.com"}, m.To)
	assert.Equal(t, "Yes", m.Body)
	assert.Equal(t, "<a@x>", m.RFC822MessageID)
	assert.Equal(t, "auto-replied", m.AutoSubmitted)
	assert.Equal(t, time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), m.ReceivedAt)
	assert.Equal(t, "Hi\nthere", thread.Messages[1].Body, "an HTML-only message's text, no script")

	_, err = r.GetThread(context.Background(), user1, "", "0123abcd")
	require.NoError(t, err)
	assert.Equal(t, "conn-default", calls[1].Credential.ConnectionID(), "none named: the user's default")

	_, err = r.GetThread(context.Background(), user1, "conn-gone", "0123abcd")
	require.ErrorIs(t, err, email.ErrNoGmailAccount, "a connection the user no longer owns")
	_, err = r.GetThread(context.Background(), user2, "conn-1", "0123abcd")
	require.ErrorIs(t, err, email.ErrNoGmailAccount, "another user's connection")
	assert.Len(t, calls, 2, "a refused connection never reaches Gmail")

	_, err = r.GetThread(context.Background(), user2, "conn-org", "0123abcd")
	require.NoError(t, err, "the org's mailbox, read by a member")
	assert.Equal(t, "conn-org", calls[2].Credential.ConnectionID())
	_, err = r.GetThread(context.Background(), gtm.Actor{UserID: "user-2", OrgID: "org-2"}, "conn-org", "0123abcd")
	require.ErrorIs(t, err, email.ErrNoGmailAccount, "another org's mailbox")
	_, err = r.MessageThreadID(context.Background(), user1, "conn-gone", "0123abcd")
	require.ErrorIs(t, err, gtm.ErrNoGmailAccount)
}

// An HTML-only reply reads as HTML renders it: inline tags keep the words
// apart, &nbsp; is a space, and only block elements break the line.
func TestHTMLText(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"inline tags keep their spaces", "Please <b>do not</b> send", "Please do not send"},
		{"a tag inside a word joins it", "un<i>believ</i>able", "unbelievable"},
		{"spaces only inside the tag", "Please<b> do not </b>send", "Please do not send"},
		{"&nbsp; is a space", "a&nbsp;b &nbsp; c", "a b c"},
		{"runs of white space and newlines collapse", "one   two\n\tthree", "one two three"},
		{"block elements break the line", "<div>Hi</div><div>there <b>you</b></div>", "Hi\nthere you"},
		{"br and paragraphs", "<p>One<br>two</p><p>three</p>", "One\ntwo\nthree"},
		{"two br are a blank line", "One<br><br>two", "One\n\ntwo"},
		{"no space at a block's start or end", "<p> lead and trail </p>", "lead and trail"},
		{"lists", "<ul><li>a</li><li>b <a href=x>link</a></li></ul>", "a\nb link"},
		{"script, style and head are left out", "<head><title>t</title></head><style>p{}</style>Hi<script>x()</script> there", "Hi there"},
	} {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, email.HTMLText(c.in))
		})
	}
}
