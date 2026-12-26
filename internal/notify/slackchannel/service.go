// Copyright (c) 2026 Reliant Labs

// Package slackchannel is the Slack notification channel (notify.ChannelSlack):
// a direct message from the Reliant bot, sent with a saved Slack connection the
// person chose, their own or their org's.
//
// It sends through the integration catalog's Slack actions, so the connection
// rules (whose it is, whether the person is still a member of its org, the org's
// integrations policy) are the ones every other use of a connection follows.
package slackchannel

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/notify"
)

const (
	// Integration is the catalog integration a connection must be of.
	Integration = "slack"

	postAction   = "slack/message.post@1"
	lookupAction = "slack/user.lookup_by_email@1"
)

// Deps holds the channel's collaborators.
type Deps struct {
	Runner      Runner
	Connections Connections
	// Members is the credential source for a person acting in an org outside any
	// run: their own connections and that org's (connauth.NewMemberSource).
	Members func(userID, orgID string) httpaction.CredentialSource
	// Actions resolves the Slack actions; nil is the builtin catalog.
	//
	// forge:optional-dep
	Actions Actions
}

//forge:contract
type service struct {
	runner       Runner
	connections  Connections
	members      func(userID, orgID string) httpaction.CredentialSource
	post, lookup *catalog.Action
}

// The dispatcher sends through the contract every channel implements.
var _ notify.Channel = (*service)(nil)

// New builds the channel.
//
// forge:constructor
func New(deps Deps) (Service, error) {
	if deps.Runner == nil || deps.Members == nil || deps.Connections == nil {
		return nil, errors.New("slackchannel: Runner, Members and Connections are required")
	}
	actions := deps.Actions
	if actions == nil {
		builtin, err := catalog.Builtin()
		if err != nil {
			return nil, err
		}
		actions = builtin
	}
	s := &service{runner: deps.Runner, members: deps.Members, connections: deps.Connections}
	var err error
	if s.post, err = actions.Resolve(postAction); err != nil {
		return nil, err
	}
	if s.lookup, err = actions.Resolve(lookupAction); err != nil {
		return nil, err
	}
	return s, nil
}

// Name is notify.ChannelSlack.
func (s *service) Name() notify.ChannelName { return notify.ChannelSlack }

// memberID is a person's id in a Slack workspace. A channel's (C…, G…) is not
// one: a message is only ever sent to a person.
var memberID = regexp.MustCompile(`^[UW][A-Z0-9]{2,}$`)

// Send posts m to the person's direct messages. m's org decides which org's
// connection may be used, and whose policy applies.
func (s *service) Send(ctx context.Context, to notify.Recipient, m notify.Message) error {
	if to.ConnectionID == "" {
		return &notify.NotSent{Problem: notify.ProblemNotConnected}
	}
	if !memberID.MatchString(to.Address) {
		return &notify.NotSent{Problem: notify.ProblemNoAddress}
	}
	// Reauthorization keeps the connection ID but can replace its Slack
	// member. Never send to the previously confirmed member in that case:
	// saving notification settings again is required to confirm the new one.
	cs, err := s.connections.List(ctx, to.UserID, Integration)
	if err != nil {
		return &notify.NotSent{Problem: notify.ProblemUnavailable, Err: err}
	}
	for _, c := range cs {
		if c.ID == to.ConnectionID && c.Owner().Kind == core.ConnectionOwnerUser && c.SenderID != nil && *c.SenderID != to.Address {
			return &notify.NotSent{Problem: notify.ProblemNoAddress}
		}
	}
	_, err = s.call(ctx, s.post, to.UserID, m.OrgID, map[string]any{
		httpaction.ConnectionParam: to.ConnectionID,
		"channel":                  to.Address,
		"text":                     text(m),
		"unfurl_links":             false,
	})
	return err
}

// Address is userID's own member id in the workspace of c, a connection they may
// use. It is never given by the client. Their own connection says who made it;
// for an org's, or when it does not say, they are looked up by email, the one
// they signed in with. A *notify.NotSent says why there is none.
func (s *service) Address(ctx context.Context, userID, email string, c *core.Connection) (string, error) {
	owner := c.Owner()
	orgID := ""
	if owner.Kind == core.ConnectionOwnerOrg {
		orgID = owner.ID
	} else if c.SenderID != nil && memberID.MatchString(*c.SenderID) {
		return *c.SenderID, nil
	}
	if email == "" {
		return "", &notify.NotSent{Problem: notify.ProblemNoAddress}
	}
	data, err := s.call(ctx, s.lookup, userID, orgID, map[string]any{httpaction.ConnectionParam: c.ID, "email": email})
	if err != nil {
		return "", err
	}
	id, _ := data["id"].(string)
	bot, _ := data["is_bot"].(bool)
	deleted, _ := data["deleted"].(bool)
	if bot || deleted || !memberID.MatchString(id) {
		return "", &notify.NotSent{Problem: notify.ProblemNoAddress}
	}
	return id, nil
}

// call runs one Slack action. Its error is notify.Channel's.
func (s *service) call(ctx context.Context, a *catalog.Action, userID, orgID string, params map[string]any) (map[string]any, error) {
	// The runner's errors are text only, so whether Slack was reached at all is
	// seen on the connection.
	var reached atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { reached.Store(true) }})
	res, err := s.runner.RunAuthenticated(ctx, a.Manifest, a.Spec, params, s.members(userID, orgID), httpaction.CallSite{})
	switch {
	case err != nil:
		err = callError(err, reached.Load())
	case res == nil:
		err = errors.New("slackchannel: the call returned no result")
	case res.IsError:
		err = resultError(res)
	default:
		return res.Data, nil
	}
	email, _ := params["email"].(string)
	return nil, withoutEmail(err, email)
}

// callError reads a call that got no answer. Without a credential, or a
// connection to Slack, nothing was sent; anything else may have been.
func callError(err error, reached bool) error {
	var ce *httpaction.CredentialError
	if errors.As(err, &ce) {
		problem := notify.ProblemNotConnected
		switch {
		case ce.Reason == connections.ReasonIntegrationNotAllowed:
			problem = notify.ProblemNotAllowed
		case ce.Reason == connections.ReasonMissingScopes, ce.Code == httpaction.CodeNeedsReauth:
			problem = notify.ProblemNeedsReconnect
		case ce.Code == httpaction.CodeUnavailable, ce.Code == httpaction.CodeInternal:
			problem = notify.ProblemUnavailable
		}
		return &notify.NotSent{Problem: problem, Err: err}
	}
	if !reached {
		return &notify.NotSent{Problem: notify.ProblemUnavailable, Err: err}
	}
	return fmt.Errorf("slackchannel: no answer from Slack: %w", err)
}

// withoutEmail is err with email taken out of its text: a lookup's error names
// the address it asked, which holds the person's email, and errors are logged.
func withoutEmail(err error, email string) error {
	if email == "" {
		return err
	}
	clean := func(err error) error {
		if err == nil {
			return nil
		}
		return errors.New(strings.NewReplacer(email, "[email]", url.QueryEscape(email), "[email]").Replace(err.Error()))
	}
	if n, ok := notify.AsNotSent(err); ok {
		return &notify.NotSent{Problem: n.Problem, RetryAfter: n.RetryAfter, Err: clean(n.Err)}
	}
	return clean(err)
}

// What the Slack manifest's error rules say of an answer. They are the only
// place Slack's own code survives, and slackchannel_test.go runs the real
// manifest, so a reworded rule fails there.
var (
	rateLimited    = regexp.MustCompile(`^Slack rate limit exceeded`)
	needsReconnect = regexp.MustCompile(`^(Slack rejected the credential|The Slack app lacks a permission)`)
	noSuchPerson   = regexp.MustCompile(`\b(users?_not_found|channel_not_found|user_disabled|messages_tab_disabled|cannot_dm_bot)\b`)
	refused        = regexp.MustCompile(`^(Slack refused the request|Slack could not find that channel|The Reliant bot is not in that channel)`)
)

// resultError reads an answer that is not a success. Only a refusal says that
// nothing was sent: a failure on Slack's side, or an answer that cannot be read,
// may have come after the message went out.
func resultError(res *httpaction.Result) error {
	cause := fmt.Errorf("slackchannel: HTTP %d: %s", res.StatusCode, res.Content)
	switch {
	case res.StatusCode == 0:
		// The write ledger's refusal: it could not record the call, and did
		// not make it.
		return &notify.NotSent{Problem: notify.ProblemUnavailable, Err: cause}
	case res.StatusCode == http.StatusTooManyRequests, rateLimited.MatchString(res.Content):
		e := &notify.NotSent{Problem: notify.ProblemRateLimited, Err: cause}
		if res.RateLimit != nil && res.RateLimit.RetryAfter != nil {
			e.RetryAfter = *res.RateLimit.RetryAfter
		}
		return e
	case needsReconnect.MatchString(res.Content):
		return &notify.NotSent{Problem: notify.ProblemNeedsReconnect, Err: cause}
	case refused.MatchString(res.Content):
		if noSuchPerson.MatchString(res.Content) {
			return &notify.NotSent{Problem: notify.ProblemNoAddress, Err: cause}
		}
		return &notify.NotSent{Problem: notify.ProblemRejected, Err: cause}
	case res.StatusCode >= 400 && res.StatusCode < 500 && res.StatusCode != http.StatusRequestTimeout:
		return &notify.NotSent{Problem: notify.ProblemRejected, Err: cause}
	}
	return cause
}

// escape makes plain text safe in Slack's markup: without it a name could hold
// a mention or a link of its own.
var escape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func link(to, label string) string {
	return "<" + to + "|" + escape.Replace(label) + ">"
}

// text is m in Slack's markup: the title, then a linked line for each item.
func text(m notify.Message) string {
	if len(m.Lines) == 0 {
		return "*" + escape.Replace(m.Title) + "*\n" + link(m.URL, "Open Reliant")
	}
	var b strings.Builder
	b.WriteString("*" + escape.Replace(m.Title) + "*")
	for _, l := range m.Lines {
		b.WriteString("\n• " + link(l.URL, l.Text))
	}
	if m.More > 0 {
		b.WriteString("\n" + link(m.URL, fmt.Sprintf("and %d more", m.More)))
	}
	return b.String()
}
