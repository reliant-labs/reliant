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
)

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
