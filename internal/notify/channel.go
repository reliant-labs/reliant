// Copyright (c) 2026 Reliant Labs

package notify

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ChannelName is a way of reaching a person outside the app. It is stored in
// notification_channels.channel, so a name never changes.
type ChannelName string

const (
	// ChannelSlack is a direct message from the Reliant bot.
	ChannelSlack ChannelName = "slack"
	// ChannelPush is a push message to the person's browsers and phones.
	ChannelPush ChannelName = "push"
)

// Channel sends one message to one person. The dispatcher has already
// decided that it should go out now: the person turned the channel on, the
// items are still open and still theirs to read, and quiet hours, grouping and
// de-duplication are done. A channel only formats and sends.
//
// Send is called at most once per Message.ID and never retries by itself. Its
// error says what happened, because the dispatcher's next step depends on it:
//
//   - nil: accepted. For a channel with several devices, by at least one.
//   - NotSent: certainly nothing was sent. The items go out later.
//   - any other error: it may have been sent. The items are mentioned once
//     more, worded as a reminder, and only if they are still open.
//
// So a timeout, a dropped connection or a 5xx is a plain error, never NotSent.
// An error's text is logged: it carries no address, token or message text.
type Channel interface {
	Name() ChannelName
	Send(ctx context.Context, to Recipient, m Message) error
}

// Recipient is who a message is for: the one person whose Inbox the items are
// in, never a list of an org's members.
type Recipient struct {
	UserID string
	// ConnectionID and Address are what the person's settings hold for the
	// channel. Slack: the saved connection to send with and their member id in
	// its workspace. Push leaves both empty and finds the devices by UserID.
	ConnectionID string
	Address      string
}

// Message is everything a channel gets, and so everything that may leave
// Reliant: fixed phrases, the names of automations, projects and (when the
// person allows it) chats, and links. It never holds a question's or an
// approval's text, a notice's title or body, or an item's payload.
//
// Every string is plain text on one line, with control characters removed. A
// channel escapes it for its own markup.
type Message struct {
	// ID identifies the message: a push tag, a log line.
	ID string
	// Reason is why it is sent.
	Reason Reason
	// OrgID is the org every item in the message is about; "" in a deployment
	// without orgs. One message never mixes orgs.
	OrgID string
	// Title is one short sentence (at most MaxTitle characters), enough on its
	// own: "An agent is waiting for your answer".
	Title string
	// Lines are the items, at most MaxLines of them, and More is how many
	// others there are.
	Lines []Line
	More  int
	// Path is what a click on the message opens, as a path of the app that
	// names its org (see Line.Path): the item's when there is one, else the
	// org's Inbox. URL is the same as an absolute link.
	Path string
	URL  string
}

// Line is one item of a message.
type Line struct {
	// Text is at most MaxLine characters: "Approval needed: Fix the login page".
	Text string
	// Path is "/o/<org id>/<page>", for example "/o/<org id>/c/<chat id>" or
	// "/o/<org id>/inbox". The app accepts an org's id there, switches to that
	// org and shows its slug. Without an org it is the page alone ("/inbox").
	Path string
	URL  string
}

// Limits of a Message, in characters.
const (
	MaxTitle = 80
	MaxLine  = 120
	MaxLines = 5
)

// Reason is why a message is sent.
type Reason string

const (
	// ReasonNow is about items the person wants to hear of at once.
	ReasonNow Reason = "now"
	// ReasonReminder repeats items whose first message may not have arrived.
	ReasonReminder Reason = "reminder"
	// ReasonDigest is the daily summary.
	ReasonDigest Reason = "digest"
	// ReasonTest is a test the person asked for in settings. It has no Lines.
	ReasonTest Reason = "test"
)

// Problem is why a channel could not send. It is stored and shown in settings,
// so a value never changes.
type Problem string

const (
	// ProblemNotConnected: nothing to send with (no Slack connection, no
	// subscribed device), or it is no longer the person's to use.
	ProblemNotConnected Problem = "not_connected"
	// ProblemNeedsReconnect: the connection exists, and must be signed in to
	// again or given a permission.
	ProblemNeedsReconnect Problem = "needs_reconnect"
	// ProblemNoAddress: the service does not know the person.
	ProblemNoAddress Problem = "no_address"
	// ProblemNotAllowed: the org's policy does not allow the integration.
	ProblemNotAllowed Problem = "not_allowed"
	// ProblemRateLimited: the service asked to wait.
	ProblemRateLimited Problem = "rate_limited"
	// ProblemUnavailable: it could not be reached, and nothing was sent.
	ProblemUnavailable Problem = "unavailable"
	// ProblemRejected: the service refused the message for another reason.
	ProblemRejected Problem = "rejected"
)

// NotSent is Send's error when certainly nothing was sent.
type NotSent struct {
	Problem Problem
	// RetryAfter is how long the service asked to wait; 0 when it did not say.
	RetryAfter time.Duration
	// Err is the cause, for the log.
	Err error
}

func (e *NotSent) Error() string {
	if e.Err == nil {
		return "notify: not sent: " + string(e.Problem)
	}
	return fmt.Sprintf("notify: not sent: %s: %v", e.Problem, e.Err)
}

func (e *NotSent) Unwrap() error { return e.Err }

// AsNotSent is err as a *NotSent; ok is false when the message may have gone.
func AsNotSent(err error) (*NotSent, bool) {
	var e *NotSent
	ok := errors.As(err, &e)
	return e, ok
}
