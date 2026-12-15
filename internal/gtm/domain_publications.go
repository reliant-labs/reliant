// Copyright (c) 2026 Reliant Labs

package gtm

import "time"

// PublicationStatus is where an attempt to publish an item to a social
// channel is (gtm_publications.status). HELD is a publish started and not
// recorded: it may have posted, and it freezes the item until it is
// recorded or released.
type PublicationStatus string

// PublicationStatus values.
const (
	PublicationHeld         PublicationStatus = "GTM_PUBLICATION_STATUS_HELD"
	PublicationPublished    PublicationStatus = "GTM_PUBLICATION_STATUS_PUBLISHED"
	PublicationNotPublished PublicationStatus = "GTM_PUBLICATION_STATUS_NOT_PUBLISHED"
)

// PublicationSource is the door a publish came through
// (gtm_publications.source): the item dialog, an approval card an agent
// raised in a chat, or a person's settlement of an in-doubt publish with
// the URL they found.
type PublicationSource string

// PublicationSource values.
const (
	PublicationSourceDialog    PublicationSource = "GTM_PUBLICATION_SOURCE_DIALOG"
	PublicationSourceAgentCard PublicationSource = "GTM_PUBLICATION_SOURCE_AGENT_CARD"
	PublicationSourceResolved  PublicationSource = "GTM_PUBLICATION_SOURCE_RESOLVED"
	// PublicationSourceCompose is a person's record of a post they made on
	// the network's own compose page (RecordItemPublication): no connection,
	// no network post id.
	PublicationSourceCompose PublicationSource = "GTM_PUBLICATION_SOURCE_COMPOSE"
)

// Publication is one publication of an item to a channel
// (gtm_publications), as clients see it: the connection is left out.
type Publication struct {
	ID        string
	ItemID    string
	ChannelID string
	// IntegrationKind is the network it went out on ("linkedin").
	IntegrationKind string
	// ExternalAccountLabel is the network account's name; "" for COMPOSE.
	ExternalAccountLabel string
	ItemRevision         int32
	ApprovalHash         string
	Status               PublicationStatus
	// ExternalPostID is the network's post id; "" when unknown.
	ExternalPostID string
	// PostURL is where it went out; "" until PUBLISHED.
	PostURL     string
	ApprovedBy  string
	ResolvedBy  string
	Source      PublicationSource
	FailureCode string
	HeldAt      time.Time
	PublishedAt *time.Time
	CreatedAt   time.Time
	// PublishAt is when a held hosted blog post goes live; nil for every
	// other publication.
	PublishAt *time.Time
}

// RecordItemPublicationInput is the input to Service.RecordItemPublication.
type RecordItemPublicationInput struct {
	ItemID string
	// ChannelID is the channel the person published on: the item's own.
	ChannelID string
	// PostURL is the post's https URL on the channel's network.
	PostURL string
	// ExpectedRevision, when set, is the item revision the person published.
	ExpectedRevision *int32
}

// MarkItemEmailSentInput is the input to Service.MarkItemEmailSent.
type MarkItemEmailSentInput struct {
	ItemID string
	// ExpectedRevision is the approved revision the person opened in their
	// mail app and sent.
	ExpectedRevision int32
}

// PublicationRecord is what Store.RecordPublished writes on a HELD
// publication.
type PublicationRecord struct {
	// ExternalPostID is the network's post id (urn:li:share:…); "" only
	// for a person's settlement (ResolvedBy set).
	ExternalPostID string
	// PostURL is the post's public https URL.
	PostURL string
	// At is when it was published, and the row's updated_at.
	At time.Time
	// ResolvedBy, when set, is the person settling an in-doubt publish:
	// the row's source becomes RESOLVED.
	ResolvedBy string
}

// PublicationRelease is what Store.ReleasePublication writes on a HELD
// publication that did not post.
type PublicationRelease struct {
	// FailureCode is why it did not post: a fixed code, never provider text.
	FailureCode string
	// ResolvedBy is the person who settled it ("" for a release by the
	// publish itself, on an answer that nothing was posted).
	ResolvedBy string
	// At is the row's updated_at.
	At time.Time
}
