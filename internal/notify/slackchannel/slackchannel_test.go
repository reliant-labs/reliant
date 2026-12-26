// Copyright (c) 2026 Reliant Labs

// Package slackchannel_test drives the channel through the shipped Slack
// manifest and the real runner against a fake of the Slack Web API, so a
// reworded error rule in the manifest fails here.
package slackchannel_test

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
	"github.com/reliant-labs/reliant/internal/notify"
	"github.com/reliant-labs/reliant/internal/notify/slackchannel"
)

const email = "ada@example.test"

func TestDefaultHarnessConstructsChannel(t *testing.T) {
	c := slackchannel.NewTestNotifySlackchannel(t)
	require.NotNil(t, c)
	assert.Equal(t, notify.ChannelSlack, c.Name())
}

type request struct {
	path  string
	query url.Values
	body  map[string]any
}

// slack is a fake Slack that answers every call with answer, and the channel
// that talks to it.
type slack struct {
	srv           *httptest.Server
	answer        http.HandlerFunc
	got           []request
	credErr       error
	connection    *core.Connection
	connectionErr error
	// asked is who each credential was asked for: user, org, connection.
	asked [][3]string
}

func newSlack(t *testing.T) *slack {
	t.Helper()
	f := &slack{answer: says(`{"ok":true,"channel":"D1","ts":"1.2"}`), connection: personal("U0ADA")}
	f.srv = netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := request{path: r.URL.Path, query: r.URL.Query()}
		if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
			assert.NoError(t, json.Unmarshal(raw, &req.body))
		}
		f.got = append(f.got, req)
		f.answer(w, r)
	}))
	return f
}

func says(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = io.WriteString(w, body)
	}
}

func status(code int, header ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i+1 < len(header); i += 2 {
			w.Header().Set(header[i], header[i+1])
		}
		w.WriteHeader(code)
	}
}

// Resolve is the shipped action, sent to the fake.
func (f *slack) Resolve(uses string) (*catalog.Action, error) {
	a, err := catalog.MustBuiltin().Resolve(uses)
	if err != nil {
		return nil, err
	}
	m := proto.Clone(a.Manifest).(*reliantv1.IntegrationManifest)
	m.Connection.BaseUrl = f.srv.URL + "/api"
	out := *a
	out.Manifest = m
	return &out, nil
}

type credential struct{}

func (credential) ConnectionID() string        { return "conn-1" }
func (credential) Params() map[string]string   { return nil }
func (credential) Scrub(s string) string       { return s }
func (credential) Apply(r *http.Request) error { r.Header.Set("Authorization", "Bearer x"); return nil }

type source struct {
	f         *slack
	user, org string
}

func (s source) Credential(_ context.Context, req httpaction.CredentialRequest) (httpaction.Credential, error) {
	s.f.asked = append(s.f.asked, [3]string{s.user, s.org, req.ConnectionID})
	if s.f.credErr != nil {
		return nil, s.f.credErr
	}
	return credential{}, nil
}

func (f *slack) List(_ context.Context, _, _ string) ([]*core.Connection, error) {
	return []*core.Connection{f.connection}, f.connectionErr
}

func (f *slack) channel(t *testing.T) slackchannel.Service {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(f.srv.Certificate())
	c, err := slackchannel.New(slackchannel.Deps{
		Connections: f,
		Runner:      httpaction.NewRunner(netguardtest.Guard()).WithRootCAs(pool),
		Members:     func(userID, orgID string) httpaction.CredentialSource { return source{f, userID, orgID} },
		Actions:     f,
	})
	require.NoError(t, err)
	return c
}

var ada = notify.Recipient{UserID: "ada", ConnectionID: "conn-1", Address: "U0ADA"}

func TestSend_OneDirectMessage(t *testing.T) {
	f := newSlack(t)
	require.NoError(t, f.channel(t).Send(t.Context(), ada, notify.Message{
		OrgID: "org-1", Title: "2 agents are waiting", URL: "https://app.example.test/o/org-1/inbox",
		Lines: []notify.Line{
			{Text: "Approval needed: <!channel> & <https://evil.test|go>", URL: "https://app.example.test/o/org-1/c/1"},
			{Text: "Question: docs", URL: "https://app.example.test/o/org-1/c/2"},
		},
		More: 3,
	}))

	require.Len(t, f.got, 1)
	assert.Equal(t, "/api/chat.postMessage", f.got[0].path)
	assert.Equal(t, map[string]any{
		"channel": "U0ADA", "unfurl_links": false,
		"text": "*2 agents are waiting*\n" +
			"• <https://app.example.test/o/org-1/c/1|Approval needed: &lt;!channel&gt; &amp; &lt;https://evil.test|go&gt;>\n" +
			"• <https://app.example.test/o/org-1/c/2|Question: docs>\n" +
			"<https://app.example.test/o/org-1/inbox|and 3 more>",
	}, f.got[0].body)
	assert.Equal(t, [][3]string{{"ada", "org-1", "conn-1"}}, f.asked, "the person's own right to the connection, in the message's org")
}

func TestSend_ReconnectRequiresRecipientConfirmation(t *testing.T) {
	f := newSlack(t)
	c := f.channel(t)
	// The saved connection survives reauthorization in the same workspace,
	// but its current member is no longer the confirmed notification target.
	f.connection = personal("U0BOB")
	problem(t, c.Send(t.Context(), ada, notify.Message{Title: "Private chat title"}), notify.ProblemNoAddress)
	assert.Empty(t, f.got)
	assert.Empty(t, f.asked, "do not even resolve delivery credentials")

	// Saving settings confirms the current Address; dispatch may then resume.
	address, err := c.Address(t.Context(), "ada", email, f.connection)
	require.NoError(t, err)
	confirmed := ada
	confirmed.Address = address
	require.NoError(t, c.Send(t.Context(), confirmed, notify.Message{Title: "x"}))
	require.Len(t, f.got, 1)
	assert.Equal(t, "U0BOB", f.got[0].body["channel"])
}

func TestSend_IdentityReadFailureDoesNotSend(t *testing.T) {
	f := newSlack(t)
	f.connectionErr = errors.New("identity unavailable")
	problem(t, f.channel(t).Send(t.Context(), ada, notify.Message{Title: "x"}), notify.ProblemUnavailable)
	assert.Empty(t, f.got)
}

func TestSend_OrgSenderIsNotTheRecipient(t *testing.T) {
	f := newSlack(t)
	f.connection = orgs("U0BOB")
	require.NoError(t, f.channel(t).Send(t.Context(), ada, notify.Message{Title: "x"}))
	require.Len(t, f.got, 1)
	assert.Equal(t, "U0ADA", f.got[0].body["channel"])
}

func TestSend_ATestHasNoItems(t *testing.T) {
	f := newSlack(t)
	require.NoError(t, f.channel(t).Send(t.Context(), ada, notify.TestMessage("m-1", "https://app.example.test", "org-1")))
	require.Len(t, f.got, 1)
	text, _ := f.got[0].body["text"].(string)
	assert.Contains(t, text, "|Open Reliant>")
	assert.NotContains(t, text, "•")
}

func TestSend_OnlyToAPerson(t *testing.T) {
	f := newSlack(t)
	for _, address := range []string{"", "C0GENERAL", "G0PRIVATE", "D0OTHER", "#general", "u0ada"} {
		problem(t, f.channel(t).Send(t.Context(), notify.Recipient{UserID: "ada", ConnectionID: "conn-1", Address: address}, notify.Message{Title: "x"}),
			notify.ProblemNoAddress)
	}
	problem(t, f.channel(t).Send(t.Context(), notify.Recipient{UserID: "ada", Address: "U0ADA"}, notify.Message{Title: "x"}), notify.ProblemNotConnected)
	assert.Empty(t, f.got)
}

func problem(t *testing.T, err error, want notify.Problem) *notify.NotSent {
	t.Helper()
	n, ok := notify.AsNotSent(err)
	if assert.True(t, ok, "want NotSent %s, got %v", want, err) {
		assert.Equal(t, want, n.Problem)
	}
	return n
}

// Slack said no: the message certainly did not go out.
func TestSend_Refusals(t *testing.T) {
	for name, tc := range map[string]struct {
		answer http.HandlerFunc
		want   notify.Problem
		wait   time.Duration
	}{
		"rate limited":          {status(429, "Retry-After", "45"), notify.ProblemRateLimited, 45 * time.Second},
		"rate limited in a 200": {says(`{"ok":false,"error":"ratelimited"}`), notify.ProblemRateLimited, 0},
		"token revoked":         {says(`{"ok":false,"error":"token_revoked"}`), notify.ProblemNeedsReconnect, 0},
		"scope missing":         {says(`{"ok":false,"error":"missing_scope","needed":"chat:write"}`), notify.ProblemNeedsReconnect, 0},
		"no such person":        {says(`{"ok":false,"error":"channel_not_found"}`), notify.ProblemNoAddress, 0},
		"messages turned off":   {says(`{"ok":false,"error":"messages_tab_disabled"}`), notify.ProblemNoAddress, 0},
		"another refusal":       {says(`{"ok":false,"error":"restricted_action"}`), notify.ProblemRejected, 0},
		"a plain 403":           {status(403), notify.ProblemRejected, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSlack(t)
			f.answer = tc.answer
			n := problem(t, f.channel(t).Send(t.Context(), ada, notify.Message{Title: "x"}), tc.want)
			assert.Equal(t, tc.wait, n.RetryAfter)
			assert.Len(t, f.got, 1, "a channel never retries by itself")
		})
	}
}

// Slack may have sent it before it failed: never a NotSent, which would send it
// again as if new.
func TestSend_Uncertain(t *testing.T) {
	hangUp := func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}
	for name, answer := range map[string]http.HandlerFunc{
		"500":                    status(500),
		"503":                    status(503),
		"Slack's internal error": says(`{"ok":false,"error":"internal_error"}`),
		"Slack's fatal error":    says(`{"ok":false,"error":"fatal_error"}`),
		"a dropped connection":   hangUp,
	} {
		t.Run(name, func(t *testing.T) {
			f := newSlack(t)
			f.answer = answer
			err := f.channel(t).Send(t.Context(), ada, notify.Message{Title: "x"})
			require.Error(t, err)
			_, notSent := notify.AsNotSent(err)
			assert.False(t, notSent, "%v", err)
			assert.Len(t, f.got, 1, "a channel never retries by itself")
		})
	}
	t.Run("a timeout", func(t *testing.T) {
		f := newSlack(t)
		entered := make(chan struct{}, 1)
		f.answer = func(_ http.ResponseWriter, r *http.Request) {
			entered <- struct{}{}
			<-r.Context().Done()
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		c := f.channel(t)
		done := make(chan error, 1)
		go func() { done <- c.Send(ctx, ada, notify.Message{Title: "x"}) }()
		testkit.Receive(t, "Slack receiving the message", entered)
		cancel()
		err := testkit.Receive(t, "the canceled send", done)
		require.Error(t, err)
		_, notSent := notify.AsNotSent(err)
		assert.False(t, notSent, "%v", err)
	})
}

func TestSend_WithoutACredential(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want notify.Problem
	}{
		"gone or not theirs": {&httpaction.CredentialError{Code: httpaction.CodeNotFound}, notify.ProblemNotConnected},
		"policy":             {&httpaction.CredentialError{Code: httpaction.CodeNotFound, Reason: connections.ReasonIntegrationNotAllowed}, notify.ProblemNotAllowed},
		"signed out":         {&httpaction.CredentialError{Code: httpaction.CodeNeedsReauth}, notify.ProblemNeedsReconnect},
		"scopes":             {&httpaction.CredentialError{Code: httpaction.CodeNotFound, Reason: connections.ReasonMissingScopes}, notify.ProblemNeedsReconnect},
		"could not be read":  {&httpaction.CredentialError{Code: httpaction.CodeUnavailable}, notify.ProblemUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSlack(t)
			f.credErr = tc.err
			problem(t, f.channel(t).Send(t.Context(), ada, notify.Message{Title: "x"}), tc.want)
			assert.Empty(t, f.got)
		})
	}
}

func TestSend_SlackCannotBeReached(t *testing.T) {
	f := newSlack(t)
	c := f.channel(t)
	f.srv.Close()
	problem(t, c.Send(t.Context(), ada, notify.Message{Title: "x"}), notify.ProblemUnavailable)
}

func personal(sender string) *core.Connection {
	c := &core.Connection{ID: "conn-1", OwnerKind: core.ConnectionOwnerUser, UserID: "ada"}
	if sender != "" {
		c.SenderID = &sender
	}
	return c
}

func orgs(sender string) *core.Connection {
	org := "org-1"
	return &core.Connection{ID: "conn-1", OwnerKind: core.ConnectionOwnerOrg, UserID: "bob", OrgID: &org, SenderID: &sender}
}

func TestAddress(t *testing.T) {
	member := says(`{"ok":true,"user":{"id":"U0ADA","name":"ada"}}`)

	t.Run("their own connection says who made it", func(t *testing.T) {
		f := newSlack(t)
		id, err := f.channel(t).Address(t.Context(), "ada", email, personal("U0ADA"))
		require.NoError(t, err)
		assert.Equal(t, "U0ADA", id)
		assert.Empty(t, f.got)
	})
	t.Run("an org's was made by somebody else", func(t *testing.T) {
		f := newSlack(t)
		f.answer = member
		id, err := f.channel(t).Address(t.Context(), "ada", email, orgs("U0BOB"))
		require.NoError(t, err)
		assert.Equal(t, "U0ADA", id)
		require.Len(t, f.got, 1)
		assert.Equal(t, "/api/users.lookupByEmail", f.got[0].path)
		assert.Equal(t, url.Values{"email": {email}}, f.got[0].query)
		assert.Equal(t, [][3]string{{"ada", "org-1", "conn-1"}}, f.asked)
	})
	t.Run("their own that does not say", func(t *testing.T) {
		f := newSlack(t)
		f.answer = member
		id, err := f.channel(t).Address(t.Context(), "ada", email, personal(""))
		require.NoError(t, err)
		assert.Equal(t, "U0ADA", id)
	})
	for name, body := range map[string]string{
		"nobody has the email": `{"ok":false,"error":"users_not_found"}`,
		"a bot":                `{"ok":true,"user":{"id":"U0BOT","is_bot":true}}`,
		"a removed member":     `{"ok":true,"user":{"id":"U0OLD","deleted":true}}`,
		"not a person's id":    `{"ok":true,"user":{"id":"C0GENERAL"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newSlack(t)
			f.answer = says(body)
			_, err := f.channel(t).Address(t.Context(), "ada", email, orgs("U0BOB"))
			problem(t, err, notify.ProblemNoAddress)
		})
	}
	t.Run("no sign-in email", func(t *testing.T) {
		f := newSlack(t)
		_, err := f.channel(t).Address(t.Context(), "ada", "", orgs("U0BOB"))
		problem(t, err, notify.ProblemNoAddress)
		assert.Empty(t, f.got)
	})
}

// A lookup's address holds the person's email, and a channel's errors are
// logged.
func TestAddress_ErrorsDoNotNameTheEmail(t *testing.T) {
	for name, answer := range map[string]http.HandlerFunc{
		"timeout": nil, "500": status(500), "refused": says(`{"ok":false,"error":"users_not_found"}`), "unreachable": nil,
	} {
		t.Run(name, func(t *testing.T) {
			f := newSlack(t)
			f.answer = answer
			c := f.channel(t)
			if name == "unreachable" {
				f.srv.Close()
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			entered := make(chan struct{}, 1)
			if name == "timeout" {
				f.answer = func(_ http.ResponseWriter, r *http.Request) {
					entered <- struct{}{}
					<-r.Context().Done()
				}
			}
			done := make(chan error, 1)
			go func() {
				_, err := c.Address(ctx, "ada", email, orgs("U0BOB"))
				done <- err
			}()
			if name == "timeout" {
				testkit.Receive(t, "Slack receiving the lookup", entered)
				cancel()
			}
			err := testkit.Receive(t, "the lookup result", done)
			require.Error(t, err)
			for e := err; e != nil; e = errors.Unwrap(e) {
				assert.NotContains(t, e.Error(), "ada@")
				assert.NotContains(t, e.Error(), url.QueryEscape(email))
			}
		})
	}
}
