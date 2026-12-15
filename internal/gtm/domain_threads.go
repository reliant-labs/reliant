// Copyright (c) 2026 Reliant Labs

package gtm

import "time"

// SendResult is what Email.Send reports of a message Gmail accepted: its
// message id and the thread it went out in ("" when Gmail did not say).
type SendResult struct {
	MessageID string
	ThreadID  string
}

// EmailDirection is whether a thread's message is ours or a reply. The
// values are the proto enum's names, as stored.
type EmailDirection string

const (
	EmailOutbound EmailDirection = "GTM_EMAIL_DIRECTION_OUTBOUND"
	EmailInbound  EmailDirection = "GTM_EMAIL_DIRECTION_INBOUND"
)

// EmailIngestedVia is how a thread's message came to be stored.
type EmailIngestedVia string

const (
	// IngestedViaSend is the send's own message, as approved.
	IngestedViaSend EmailIngestedVia = "GTM_EMAIL_INGESTED_VIA_SEND"
	// IngestedViaTrigger is a reply watcher's (N7).
	IngestedViaTrigger EmailIngestedVia = "GTM_EMAIL_INGESTED_VIA_TRIGGER"
	// IngestedViaFetch is the sender's refresh from Gmail.
	IngestedViaFetch EmailIngestedVia = "GTM_EMAIL_INGESTED_VIA_FETCH"
)

// MaxThreadBodyChars bounds a stored message body, in characters (the
// column's CHECK).
const MaxThreadBodyChars = 20000

// ThreadMessage is one stored message of a sent email's thread. Every text
// field but the ids is outside text: a correspondent or the mailbox wrote
// it.
type ThreadMessage struct {
	ID             string
	ItemID         string
	GmailMessageID string
	GmailThreadID  string
	Direction      EmailDirection
	// From is the From header as Gmail returned it, or the bare address
	// the send went out from.
	From    string
	To      []string
	Cc      []string
	Subject string
	Snippet string
	// BodyText is "" when purged (BodyPurged) or Gmail returned none.
	BodyText      string
	BodyTruncated bool
	BodyPurged    bool
	// AutoReply is an auto-reply or out-of-office answer, which never sets
	// needs_response.
	AutoReply       bool
	SentAt          time.Time
	IngestedVia     EmailIngestedVia
	RFC822MessageID string
}

// ThreadState is a sent email's reply state.
type ThreadState struct {
	ItemID        string
	GmailThreadID string
	NeedsResponse bool
	// LastInboundAt is when the newest reply (not an auto-reply) arrived.
	LastInboundAt       *time.Time
	ResponseDismissedAt *time.Time
	ResponseDismissedBy string
	// SentBy is who sent it: the only person whose refresh reads Gmail.
	SentBy string
}

// GetItemThreadInput is the input to Service.GetItemThread.
type GetItemThreadInput struct {
	ItemID string
	// Refresh reads the thread from Gmail first (the sender's only).
	Refresh bool
}

// ItemThread is Service.GetItemThread's answer.
type ItemThread struct {
	State ThreadState
	// Messages are the stored ones, oldest first.
	Messages []ThreadMessage
	// CanRefresh: the caller sent it, so a refresh reads their Gmail.
	CanRefresh bool
	// Refreshed: this call read Gmail and stored what was new.
	Refreshed bool
	// RefreshNote says why a refresh was not done or did not complete.
	RefreshNote string
}

// DismissItemResponseInput is the input to Service.DismissItemResponse.
type DismissItemResponseInput struct {
	ItemID string
}

// GmailThread is a Gmail thread as Threads read it.
type GmailThread struct {
	ID       string
	Messages []GmailThreadMessage
}

// GmailThreadMessage is one message of a GmailThread. Everything but the
// ids is what Gmail returned, decoded.
type GmailThreadMessage struct {
	ID       string
	ThreadID string
	LabelIDs []string
	// From is the From header; To and Cc the addresses of those headers.
	From    string
	To      []string
	Cc      []string
	Subject string
	Snippet string
	// Body is the plain text (an HTML-only message's text), cut to
	// MaxThreadBodyChars; BodyTruncated says it was cut.
	Body            string
	BodyTruncated   bool
	RFC822MessageID string
	// ReceivedAt is when Gmail received it (its internalDate).
	ReceivedAt time.Time
	// AutoSubmitted and Precedence are the headers that mark an
	// auto-reply.
	AutoSubmitted string
	Precedence    string
}

// RecordReplyInput is the input to Service.RecordReply: a new message as the
// Gmail trigger names it.
type RecordReplyInput struct {
	MessageID string
	ThreadID  string
}

// RecordReplyResult is what RecordReply did. Every field but the ids is
// about the reply's state, never its content.
type RecordReplyResult struct {
	// Matched: the message is in the thread of an email the actor sent.
	Matched bool
	// ItemID, CampaignID and ContactID are the sent item it was recorded
	// on, its campaign and its contact ("" for none).
	ItemID     string
	CampaignID string
	ContactID  string
	// MessagesStored counts the thread's messages stored by this call (0 on
	// a repeat).
	MessagesStored int
	// AutoReply: the message is an auto-reply or out-of-office answer.
	AutoReply bool
	// NeedsResponse is the item's reply state after the call.
	NeedsResponse bool
	// ContactReplied: the item's contact is REPLIED (or further) in its
	// campaign after the call.
	ContactReplied bool
}
