// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// Errors. Each is, or wraps, a forge svcerr sentinel, so svcerr.Wrap maps it
// to its Connect code in the handler without a table of its own.
var (
	// ErrNotFound is a row the org does not have, and every gate refusal:
	// a caller outside GTM, or whose gate check failed, sees only this.
	ErrNotFound = svcerr.ErrNotFound

	// ErrInvalidArgument is bad input; *ValidationError names the field.
	ErrInvalidArgument = svcerr.ErrInvalidArgument

	// ErrRevisionConflict is a write naming a revision the row has moved
	// past (Aborted). *RevisionConflictError carries the current one.
	ErrRevisionConflict = svcerr.Aborted("revision conflict")

	// ErrPersonOnly is an agent doing what only a person may
	// (PermissionDenied). *PersonOnlyError names the action.
	ErrPersonOnly = svcerr.PermissionDenied("only a person can do this")

	// ErrLinkNotFound is a link to a strategy, campaign, channel, idea or
	// item the org does not have (NotFound, as the GtmService contract
	// says). *LinkError names the field. It is only ever returned to an
	// entitled caller: a refused one never gets past the gate.
	ErrLinkNotFound = svcerr.NotFound("linked row")

	// ErrNotApproved is a send, or a send record, for an item that is not an
	// APPROVED email (FailedPrecondition).
	ErrNotApproved = svcerr.FailedPrecondition("the item is not an approved email")

	// ErrAlreadySent is a send, or a send record, for an item already SENT
	// (FailedPrecondition). A send is recorded once.
	ErrAlreadySent = svcerr.FailedPrecondition("the item was already sent")

	// ErrSendInDoubt is an item held by a send that was started and never
	// recorded (FailedPrecondition): the email may have gone out. The item
	// is frozen — no send, no edit, no status change — until a person checks
	// the sent mail in Gmail and calls ResolveInDoubtSend. Not retryable.
	// *SendInDoubtError names the item.
	ErrSendInDoubt = svcerr.FailedPrecondition("a send of this item was started and not recorded; check the sent mail in Gmail, then resolve the send")

	// ErrSendMayBeInFlight is a release of a hold whose send may still be
	// running (FailedPrecondition): under twice EmailSendTimeout old.
	// *SendInFlightError says when it may be released.
	ErrSendMayBeInFlight = svcerr.FailedPrecondition("a send of this item may still be in progress; wait a few minutes, then check the sent mail in Gmail")

	// ErrNotHeld is ResolveInDoubtSend on an item with no send in doubt
	// (FailedPrecondition).
	ErrNotHeld = svcerr.FailedPrecondition("the item has no send in doubt")

	// ErrApprovalMismatch is an approval hash that is not the item's
	// (FailedPrecondition): SendItemEmail's against ApprovalHash of the
	// stored item, ResolveInDoubtSend's against the hold. The item changed
	// since the card was shown, or the card is another item's.
	ErrApprovalMismatch = svcerr.FailedPrecondition("the approval does not match the item as it is now; approve it again")

	// ErrSentUnrecorded is an email that was sent whose SENT record failed
	// to save (DataLoss). The item stays held (ErrSendInDoubt). Never retry
	// it: *SentUnrecordedError names the Gmail message.
	ErrSentUnrecorded = svcerr.DataLoss("the email was sent but its send record was not saved")

	// ErrEmailNotSent is what an Email wraps when it is certain the message
	// did not leave; SendItemEmail then releases the item's hold and
	// returns it, with this fixed message.
	ErrEmailNotSent = svcerr.FailedPrecondition("the email was not sent")

	// ErrEmailNotNormalized is a send of an email whose stored subject or
	// body sending would change: it has leading or trailing white space,
	// which the Gmail executor trims (NormalizeEmailText), so what went out
	// would differ from what the approval hash binds (FailedPrecondition).
	// Nothing is sent and the item is left as it is. Saving the item again
	// trims it, which is a content change, so it needs a new approval.
	ErrEmailNotNormalized = svcerr.FailedPrecondition("the email's subject or body has leading or trailing white space that sending would drop, so it would not go out exactly as approved; save the item again (which trims it) and approve it again")

	// ErrAutoNotApplied is a send or approval no auto rule covers
	// (FailedPrecondition). *AutoRefusalError names why; the send falls back
	// to the owner's approval card.
	ErrAutoNotApplied = svcerr.FailedPrecondition("no auto-approve rule covers this")

	// ErrFromNotSendable is a send whose channel's send-as alias the Gmail
	// account cannot send as: pending verification, or not one of its
	// addresses (FailedPrecondition). Gmail's own check refused it before
	// anything was sent.
	ErrFromNotSendable = svcerr.FailedPrecondition("the channel's send-as alias is not an address this Gmail account can send as (it is pending verification, or not one of its aliases), so nothing was sent; a person must finish verifying it in Gmail (Settings, Accounts, Send mail as) or change the channel's alias")

	// ErrSendAsAliasesOff is setting a send-as alias on a channel or an
	// auto-send rule while an operator has turned aliases off on this
	// server (FailedPrecondition).
	ErrSendAsAliasesOff = svcerr.FailedPrecondition("sending from a Gmail send-as alias is not turned on for this server, so a channel or rule cannot name one; leave it on the mailbox's own address (an operator turns aliases on with GTM_SEND_AS_ALIAS_ENABLED)")

	// ErrSendAsUnavailable is ListGmailSendAs on a server that cannot read
	// Gmail settings (Unavailable).
	ErrSendAsUnavailable = svcerr.Unavailable("listing Gmail send-as addresses is not available on this server")

	// ErrNotSentEmail is a reply-state change (DismissItemResponse) on an
	// item that is not a SENT email (FailedPrecondition).
	ErrNotSentEmail = svcerr.FailedPrecondition("the item is not a sent email, so it has no replies")

	// ErrThreadsUnavailable is RecordReply on a server that cannot read
	// Gmail threads (Unavailable).
	ErrThreadsUnavailable = svcerr.Unavailable("reading Gmail threads is not available on this server")

	// ErrReplyReadFailed is RecordReply whose Gmail read failed
	// (Unavailable): nothing was stored, and the sender's "Check for
	// replies" reads it later. The cause is logged.
	ErrReplyReadFailed = svcerr.Unavailable("could not read the email's thread from Gmail; nothing was recorded. Check the Gmail connection, then use Check for replies on the item")

	// ErrRecipientSuppressed is a send to an email-type item one of whose
	// recipients is on the org's suppression list (FailedPrecondition):
	// card or auto, nothing is sent until a person removes the entry.
	ErrRecipientSuppressed = svcerr.FailedPrecondition("a recipient is on the org's suppression list, so nothing was sent; a person must remove the entry in GTM Settings > Approvals before this email can go to them")

	// ErrAnalyticsFailed is a product-analytics query the client could not
	// answer (Unavailable). The client's error is logged, never returned.
	ErrAnalyticsFailed = svcerr.Unavailable("the product analytics query failed")

	// ErrInvalidTransition is an item status change the lifecycle does not
	// allow (FailedPrecondition). *TransitionError names it.
	ErrInvalidTransition = svcerr.FailedPrecondition("this status change is not allowed")

	// ErrSentIsFinal is a change to a SENT item, which is a record
	// (FailedPrecondition).
	ErrSentIsFinal = svcerr.FailedPrecondition("a sent item cannot be changed")

	// ErrPublicationLive is a publication recorded for an item and channel
	// that already have one published or in progress (FailedPrecondition):
	// the same post goes out on a network once.
	ErrPublicationLive = svcerr.FailedPrecondition("this item is already published, or being published, on this channel")

	// ErrChannelMoved is a publication recorded for a channel that is not
	// the item's own any more (FailedPrecondition): reopen the item.
	ErrChannelMoved = svcerr.FailedPrecondition("the item is on another channel now; reopen it and try again")

	// ErrPersonWritten is an agent's positioning or first-party sources
	// write that would change a field a person last wrote, without the person's yes
	// (FailedPrecondition). *PersonWrittenError names the fields.
	ErrPersonWritten = svcerr.FailedPrecondition("a person wrote this; an agent changes it only once they say yes")

	// ErrNoFirstPartySources is a SOURCED claim in an org that has not set
	// its first-party domains and repos (FailedPrecondition): no evidence
	// can be first-party yet. An UNVERIFIED claim still can be.
	ErrNoFirstPartySources = svcerr.FailedPrecondition("set your first-party domains and repos in Positioning & facts first")

	// ErrEvidenceNotFound is an agent's verification whose evidence the
	// server could not confirm: the excerpt is not at the source, or the
	// source could not be read (FailedPrecondition). *EvidenceError says
	// why.
	ErrEvidenceNotFound = svcerr.FailedPrecondition("the server could not confirm the evidence")

	// ErrEvidenceUnavailable is an agent's verification in a process that
	// cannot check evidence (FailedPrecondition). A person still verifies.
	ErrEvidenceUnavailable = svcerr.FailedPrecondition("checking an agent's evidence is not available here; a person verifies the fact")

	// ErrClaimExists is a claim text the org already holds (AlreadyExists).
	ErrClaimExists = svcerr.AlreadyExists("a claim with this text already exists")

	// ErrMetricSnapshotExists is a second live value for a metric and period
	// (AlreadyExists): change the one there is, or retire it first.
	ErrMetricSnapshotExists = svcerr.AlreadyExists("this metric already has a value for this period; change that one or retire it first")

	// ErrAnalyticsUnavailable is ReadProductAnalytics in a process with no
	// analytics client (Unavailable).
	ErrAnalyticsUnavailable = svcerr.Unavailable("product analytics is not configured")

	// ErrEmailUnavailable is SendItemEmail in a process with no email client
	// (Unavailable).
	ErrEmailUnavailable = svcerr.Unavailable("email is not configured")

	// ErrNoGmailAccount means the sender's Gmail account cannot be named safely.
	ErrNoGmailAccount = svcerr.FailedPrecondition("this email has no Gmail mailbox it can go out from, and it never goes out from someone else's: connect or reconnect Gmail in Settings, or assign the email to someone whose Gmail is connected, then try again. Nothing was sent")

	// ErrNotReviewer is approving or sending an email that is not the
	// actor's to review (FailedPrecondition). *ReviewerError says whose it is.
	ErrNotReviewer = svcerr.FailedPrecondition("only an email's reviewer approves and sends it")

	// ErrMembersUnavailable is an item's reviewer whose membership of the org
	// could not be checked (Unavailable).
	ErrMembersUnavailable = svcerr.Unavailable("could not check who is in this organization; try again in a moment")

	// ErrChannelExists is a channel key the org already holds
	// (AlreadyExists).
	ErrChannelExists = svcerr.AlreadyExists("a channel with this key already exists")

	// ErrEventExists is an event the org already holds (AlreadyExists): one
	// of the same name on the same first day, or the same record of the
	// same source.
	ErrEventExists = svcerr.AlreadyExists("an event with this name on this day, or from this source record, already exists")

	// ErrEventSourceExists is an event source URL the org already reads
	// (AlreadyExists).
	ErrEventSourceExists = svcerr.AlreadyExists("an event source with this URL already exists")

	// ErrTooManyChannels is a channel past MaxChannels for the org
	// (ResourceExhausted).
	ErrTooManyChannels = svcerr.ResourceExhausted("the org has the most channels allowed")

	// ErrChannelNotSendable is a send of an item whose channel is not an
	// ACTIVE, INTEGRATED gmail channel (FailedPrecondition).
	ErrChannelNotSendable = svcerr.FailedPrecondition("the item's channel cannot send email: it must be an active, integrated gmail channel")

	// ErrAssetsUnavailable is a byte-touching asset call in a process with
	// no asset store (Unavailable): assets fail closed.
	ErrAssetsUnavailable = svcerr.Unavailable("asset storage is not configured")

	// ErrAttachmentsUnavailable is AttachFromAttachment in a process with no
	// attachment reader (Unavailable).
	ErrAttachmentsUnavailable = svcerr.Unavailable("chat attachments are not available here")

	// ErrAssetTooLarge is an asset over its size limit (ResourceExhausted).
	ErrAssetTooLarge = svcerr.ResourceExhausted("the file is too large")

	// ErrAssetQuota is an upload past the org's asset quota
	// (ResourceExhausted).
	ErrAssetQuota = svcerr.ResourceExhausted("the org's asset storage is full")

	// ErrAssetRejected is uploaded bytes that failed a check: size, type or
	// read (InvalidArgument). *AssetRejectedError says which; the object and
	// the row are gone.
	ErrAssetRejected = svcerr.InvalidArgument("the file was rejected")

	// ErrAssetNotPending is a confirm of an asset that is not PENDING
	// (FailedPrecondition).
	ErrAssetNotPending = svcerr.FailedPrecondition("the asset is not waiting for its upload")

	// ErrAssetNotUploaded is a confirm before the bytes were PUT
	// (FailedPrecondition); the asset stays PENDING.
	ErrAssetNotUploaded = svcerr.FailedPrecondition("the file has not been uploaded yet")

	// ErrAssetUploadExpired is a confirm of a PENDING asset past its upload
	// window (FailedPrecondition); the asset is deleted, and the upload
	// starts again with CreateAssetUpload.
	ErrAssetUploadExpired = svcerr.FailedPrecondition("the upload expired; start it again")

	// ErrAssetNotReady is a download of an asset that is not READY
	// (FailedPrecondition).
	ErrAssetNotReady = svcerr.FailedPrecondition("the asset is not ready")

	// ErrAssetStorageFailed is an asset store failure (Unavailable); the
	// store's error is logged, never returned.
	ErrAssetStorageFailed = svcerr.Unavailable("asset storage failed")

	// ErrObjectNotFound is what an AssetStore's Open returns for a missing
	// object.
	ErrObjectNotFound = svcerr.NotFound("object")

	// ErrShareLinksUnavailable is making or activating a share link on a
	// server with no share origin (GTM_SHARE_ORIGIN) (Unavailable).
	ErrShareLinksUnavailable = svcerr.Unavailable("share links are not turned on for this server")

	// ErrShareLinkNotDraft is activating a link that is not a DRAFT
	// (FailedPrecondition).
	ErrShareLinkNotDraft = svcerr.FailedPrecondition("the link is not a draft; it was activated or revoked already")

	// ErrShareLinkRevoked is changing a revoked link (FailedPrecondition): a
	// revoked link stays revoked.
	ErrShareLinkRevoked = svcerr.FailedPrecondition("the link was revoked; make a new one")

	// ErrShareLinkNotActive is re-snapshotting a link that does not serve
	// an item now (FailedPrecondition).
	ErrShareLinkNotActive = svcerr.FailedPrecondition("only an active link to an item can take the item's current text")

	// ErrShareLinkNotSendable is an email whose body names a share link that
	// is revoked, expired or not one of the org's (FailedPrecondition):
	// nothing was sent.
	ErrShareLinkNotSendable = svcerr.FailedPrecondition("the email links to a share link that is revoked, expired or not this org's, so nothing was sent; replace the link, then approve the email again")

	// ErrShareLinkExpired is activating a link whose expiry has passed
	// (FailedPrecondition).
	ErrShareLinkExpired = svcerr.FailedPrecondition("the link's expiry has passed; set a later one, or clear it, first")
)

// RevisionConflictError is a write that named a revision the row has moved
// past. The caller re-reads and tries again. It is ErrRevisionConflict.
type RevisionConflictError struct {
	// ID is the row's id (the org id for the positioning).
	ID       string
	Expected int32
	Current  int32
}

// Error implements error.
func (e *RevisionConflictError) Error() string {
	return fmt.Sprintf("revision conflict: %s is at revision %d, not %d", e.ID, e.Current, e.Expected)
}

// Unwrap returns ErrRevisionConflict.
func (e *RevisionConflictError) Unwrap() error { return ErrRevisionConflict }

// SendInDoubtError is an item held by an unrecorded send. It is
// ErrSendInDoubt.
type SendInDoubtError struct {
	ItemID string
	// MayBeInFlight is true while the hold is young enough (under twice
	// EmailSendTimeout) that its send may still be running.
	MayBeInFlight bool
}

// Error implements error.
func (e *SendInDoubtError) Error() string {
	if e.MayBeInFlight {
		return fmt.Sprintf("a send of item %s may still be in progress; wait a few minutes, then check the sent mail in Gmail and resolve the send", e.ItemID)
	}
	return fmt.Sprintf("a send of item %s was started and not recorded; check the sent mail in Gmail, then resolve the send", e.ItemID)
}

// Unwrap returns ErrSendInDoubt.
func (e *SendInDoubtError) Unwrap() error { return ErrSendInDoubt }

// SendInFlightError is a release (ResolveInDoubtSend with no Gmail id) of a
// hold whose send may still be running. It is ErrSendMayBeInFlight.
type SendInFlightError struct {
	ItemID string
	// HeldSince is when the send took the hold; ReleasableAt is when the
	// hold may be released.
	HeldSince    time.Time
	ReleasableAt time.Time
}

// Error implements error.
func (e *SendInFlightError) Error() string {
	return fmt.Sprintf("a send of item %s may still be in progress; wait until %s, then check the sent mail in Gmail before releasing it",
		e.ItemID, e.ReleasableAt.UTC().Format(time.RFC3339))
}

// Unwrap returns ErrSendMayBeInFlight.
func (e *SendInFlightError) Unwrap() error { return ErrSendMayBeInFlight }

// SentUnrecordedError is an email Gmail accepted whose SENT record did not
// save. It is ErrSentUnrecorded and nothing else: the record's failure is
// logged, never attached.
type SentUnrecordedError struct {
	ItemID         string
	GmailMessageID string
}

// Error implements error.
func (e *SentUnrecordedError) Error() string {
	return fmt.Sprintf("item %s was sent as Gmail message %s but its send record was not saved; do not resend", e.ItemID, e.GmailMessageID)
}

// Unwrap returns ErrSentUnrecorded.
func (e *SentUnrecordedError) Unwrap() error { return ErrSentUnrecorded }

// TransitionError is an item status change the lifecycle refuses. It is
// ErrInvalidTransition.
type TransitionError struct {
	From   ItemStatus
	To     ItemStatus
	Reason string
}

// Error implements error.
func (e *TransitionError) Error() string {
	msg := fmt.Sprintf("an item cannot move from %s to %s", statusWord(e.From), statusWord(e.To))
	if e.Reason != "" {
		msg += ": " + e.Reason
	}
	return msg
}

// Unwrap returns ErrInvalidTransition.
func (e *TransitionError) Unwrap() error { return ErrInvalidTransition }

// PersonWrittenError is an agent's positioning or first-party sources write
// refused because it changes fields a person last wrote. It is
// ErrPersonWritten.
type PersonWrittenError struct {
	Fields []PositioningField
}

// Error implements error.
func (e *PersonWrittenError) Error() string {
	names := make([]string, 0, len(e.Fields))
	for _, f := range e.Fields {
		names = append(names, string(f))
	}
	return fmt.Sprintf("a person last wrote %s; an agent changes it only with confirmed_by_person, once the person has said yes to the change", strings.Join(names, ", "))
}

// Unwrap returns ErrPersonWritten.
func (e *PersonWrittenError) Unwrap() error { return ErrPersonWritten }

// AssetRejectedError is uploaded bytes that failed a check. It is
// ErrAssetRejected.
type AssetRejectedError struct {
	// Reason says which check, in words a person can act on.
	Reason string
}

// Error implements error.
func (e *AssetRejectedError) Error() string { return "the file was rejected: " + e.Reason }

// Unwrap returns ErrAssetRejected.
func (e *AssetRejectedError) Unwrap() error { return ErrAssetRejected }

// PersonOnlyError is an agent doing what only a person may. It is
// ErrPersonOnly.
type PersonOnlyError struct {
	// Action is what was refused, e.g. "approve an item".
	Action string
}

// Error implements error.
func (e *PersonOnlyError) Error() string { return "only a person can " + e.Action }

// Unwrap returns ErrPersonOnly.
func (e *PersonOnlyError) Unwrap() error { return ErrPersonOnly }

// LinkError is a link to a row the org does not have: missing, or another
// org's, which read alike. It is ErrLinkNotFound.
type LinkError struct {
	// Field is the link: "campaign_id" or "idea_id".
	Field string
	// ID is the id linked to, when known.
	ID string
}

// Error implements error.
func (e *LinkError) Error() string {
	if e.ID == "" {
		return e.Field + ": no such row in this org"
	}
	return fmt.Sprintf("%s: no %q in this org", e.Field, e.ID)
}

// Unwrap returns ErrLinkNotFound.
func (e *LinkError) Unwrap() error { return ErrLinkNotFound }

// ValidationError is a field that failed validation. It is ErrInvalidArgument.
type ValidationError struct {
	Field  string
	Reason string
}

// Error implements error.
func (e *ValidationError) Error() string { return e.Field + ": " + e.Reason }

// Unwrap returns ErrInvalidArgument.
func (e *ValidationError) Unwrap() error { return ErrInvalidArgument }

// CallerDetailError is an error, wrapping one of this package's sentinels,
// that carries a detail safe to show the caller after the sentinel's own
// message. A detail must be fixed text written for the caller: it may
// contain only input already validated (an environment name, say), never a
// dependency's error text or any other internal detail.
type CallerDetailError interface {
	error
	CallerDetail() string
}

func invalid(field, reason string) error { return &ValidationError{Field: field, Reason: reason} }

func personOnly(action string) error { return &PersonOnlyError{Action: action} }

func conflict(id string, expected, current int32) error {
	return &RevisionConflictError{ID: id, Expected: expected, Current: current}
}

// EvidenceError is an agent's verification whose evidence the server could
// not confirm. Reason says why, in fixed words the agent can act on: never
// the source's text. It is ErrEvidenceNotFound.
type EvidenceError struct {
	Reason string
}

// Error implements error.
func (e *EvidenceError) Error() string {
	return "the server could not confirm the evidence: " + e.Reason
}

// Unwrap returns ErrEvidenceNotFound.
func (e *EvidenceError) Unwrap() error { return ErrEvidenceNotFound }

// CallerDetail implements CallerDetailError.
func (e *EvidenceError) CallerDetail() string { return e.Reason }

// AutoRefusalError is a send an auto rule does not cover. Reason says why,
// in words fit for the agent and the owner (no recipient, subject or body).
// InFlight is true when a rule covered it at evaluation and no longer does
// at the moment of the send (the kill switch, the rule switched off,
// changed or deleted). It is ErrAutoNotApplied.
type AutoRefusalError struct {
	Reason   string
	InFlight bool
}

// Error implements error.
func (e *AutoRefusalError) Error() string {
	if e.InFlight {
		return "the auto-send rule no longer applies (" + e.Reason + "); nothing was sent. Sending it now needs the owner's approval card"
	}
	return "no auto-send rule covers this email: " + e.Reason
}

// Unwrap returns ErrAutoNotApplied.
func (e *AutoRefusalError) Unwrap() error { return ErrAutoNotApplied }

// CallerDetail implements CallerDetailError: the reason, and what happens
// next. Fixed text: it never names a recipient, subject or body.
func (e *AutoRefusalError) CallerDetail() string {
	if e.InFlight {
		return "the auto-send rule that covered it no longer applies (" + e.Reason + "); nothing was sent. Call send_gtm_email again: it will ask the owner with an approval card"
	}
	return e.Reason
}

func autoRefused(reason string) error { return &AutoRefusalError{Reason: reason} }

func autoInFlight(reason string) error { return &AutoRefusalError{Reason: reason, InFlight: true} }
