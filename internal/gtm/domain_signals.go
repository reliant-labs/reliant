// Copyright (c) 2026 Reliant Labs

package gtm

import "time"

// Signals (research/gtm/phase4/design-signal-inbox.md): people already
// asking, in public, for what the org builds, found by the org's monitors
// and kept for a person to answer by hand. Nothing here posts. The methods
// are in signals.go.

// SignalSource is where a signal came from (gtm_signals.source). Reddit is
// not read (its Developer Terms forbid a monetized product reading it
// without an agreement): a Reddit thread comes in by hand, MANUAL.
type SignalSource string

// SignalSource values.
const (
	SignalSourceHN            SignalSource = "GTM_SIGNAL_SOURCE_HN"
	SignalSourceLobsters      SignalSource = "GTM_SIGNAL_SOURCE_LOBSTERS"
	SignalSourceStackExchange SignalSource = "GTM_SIGNAL_SOURCE_STACKEXCHANGE"
	// SignalSourceEmailAlert is an alert email the org's own alert account
	// (F5Bot, Google Alerts) sent to a connected mailbox.
	SignalSourceEmailAlert SignalSource = "GTM_SIGNAL_SOURCE_EMAIL_ALERT"
	// SignalSourceManual is one a person pasted (CreateSignal).
	SignalSourceManual SignalSource = "GTM_SIGNAL_SOURCE_MANUAL"
	// SignalSourceProduct is a change in the org's own product events, as
	// aggregate counts only: it never names a person.
	SignalSourceProduct SignalSource = "GTM_SIGNAL_SOURCE_PRODUCT"
	// SignalSourceIntegration is a GitHub star, a Slack join or a webhook.
	SignalSourceIntegration SignalSource = "GTM_SIGNAL_SOURCE_INTEGRATION"
)

// SignalStatus is where a signal stands (gtm_signals.status). Every move
// past NEW is a person's: REPLIED records the reply they posted by hand,
// DISMISSED their call not to. BELOW_THRESHOLD is a match the scorer ranked
// under its monitor's minimum score, kept stripped as the seen-state.
type SignalStatus string

// SignalStatus values.
const (
	SignalNew            SignalStatus = "GTM_SIGNAL_STATUS_NEW"
	SignalReplied        SignalStatus = "GTM_SIGNAL_STATUS_REPLIED"
	SignalDismissed      SignalStatus = "GTM_SIGNAL_STATUS_DISMISSED"
	SignalBelowThreshold SignalStatus = "GTM_SIGNAL_STATUS_BELOW_THRESHOLD"
)

// SignalDraftKind is what a signal's draft is (gtm_signals.draft_kind):
// a short reply, or talking points for a person to write their own (always,
// for Hacker News, whose guidelines ask for no generated text).
type SignalDraftKind string

// SignalDraftKind values.
const (
	SignalDraftReply         SignalDraftKind = "GTM_SIGNAL_DRAFT_KIND_REPLY"
	SignalDraftTalkingPoints SignalDraftKind = "GTM_SIGNAL_DRAFT_KIND_TALKING_POINTS"
)

// SignalMonitorStatus is whether a watcher fetches a monitor's queries
// (gtm_signal_monitors.status). Only a person makes a monitor ACTIVE.
type SignalMonitorStatus string

// SignalMonitorStatus values.
const (
	SignalMonitorActive SignalMonitorStatus = "GTM_SIGNAL_MONITOR_STATUS_ACTIVE"
	SignalMonitorPaused SignalMonitorStatus = "GTM_SIGNAL_MONITOR_STATUS_PAUSED"
)

// The keys of a monitor's queries: the sources a watcher fetches.
const (
	SignalQueryHN            = "hn"
	SignalQueryLobsters      = "lobsters"
	SignalQueryStackExchange = "stackexchange"
)

const (
	// DefaultSignalPageSize and MaxSignalPageSize bound ListSignals.
	DefaultSignalPageSize = 50
	MaxSignalPageSize     = 200
	// MaxSignalMonitors bounds an org's monitors.
	MaxSignalMonitors = 50
	// MaxSaveSignals bounds a SaveSignals batch (save_gtm_signals).
	MaxSaveSignals = 50
	// MaxSignalCandidates bounds the candidate ids a SaveSignals or a
	// FilterNewSignals call names.
	MaxSignalCandidates = 500
	// MaxMarkSignals bounds a MarkSignalsDigested batch.
	MaxMarkSignals = 200
	// DefaultSignalMinScore is a monitor's minimum score when none is set,
	// and a save's with no monitor.
	DefaultSignalMinScore = 0.6

	// The retention sweep (decision S5): BELOW_THRESHOLD rows are deleted
	// after SignalBelowThresholdTTL (longer than any watcher's look-back,
	// so nothing comes back), DISMISSED rows lose their excerpt, author and
	// draft SignalDismissedTextTTL after the decision, and NEW rows older
	// than SignalNewTTL are dismissed as SignalExpiredReason.
	SignalBelowThresholdTTL = 21 * 24 * time.Hour
	SignalDismissedTextTTL  = 30 * 24 * time.Hour
	SignalNewTTL            = 30 * 24 * time.Hour
	SignalExpiredReason     = "expired"

	maxSignalMonitorName   = 200
	maxSignalBrief         = 4000
	maxSignalQueries       = 10
	maxSignalQueryLen      = 200
	maxSignalExcludeTerms  = 50
	maxSignalExcludeTerm   = 100
	maxSignalKind          = 64
	maxSignalWhere         = 200
	maxSignalAuthor        = 200
	maxSignalTitle         = 300
	maxSignalExcerpt       = 600
	maxSignalWhy           = 400
	maxSignalDraft         = 2000
	maxSignalDismissReason = 500
	maxSignalRunID         = 200
	maxSignalExternalID    = 200
)

// SignalMonitor is what an org watches for (gtm_signal_monitors).
type SignalMonitor struct {
	ID   string
	Name string
	// BriefMD is what a good match is, in the org's words: the scorer
	// reads it.
	BriefMD string
	// Queries are the searches per source (SignalQuery* keys): Hacker News
	// queries, Lobsters tags, Stack Exchange tags.
	Queries      map[string][]string
	ExcludeTerms []string
	MinScore     float64
	CampaignID   string
	Status       SignalMonitorStatus
	CreatedBy    string
	// CreatedByKind and UpdatedByKind are whether a person or an agent
	// wrote it.
	CreatedByKind WrittenBy
	UpdatedBy     string
	UpdatedByKind WrittenBy
	Revision      int32
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// Signal is one match (gtm_signals). Its third-party text (title, excerpt,
// author) is shown as plain text, never as markup.
type Signal struct {
	ID         string
	MonitorID  string
	Source     SignalSource
	ExternalID string
	URL        string
	Kind       string
	WhereLabel string
	Author     string
	Title      string
	Excerpt    string
	PostedAt   *time.Time
	// Score is the scorer's relevance, 0 to 1; nil for one a person pasted.
	Score         *float64
	Fit           bool
	Why           string
	DraftMD       string
	DraftKind     SignalDraftKind
	Status        SignalStatus
	RepliedURL    string
	DecidedBy     string
	DecidedAt     *time.Time
	DismissReason string
	ContactID     string
	ItemID        string
	RunID         string
	CreatedBy     string
	CreatedByKind WrittenBy
	DigestedAt    *time.Time
	Revision      int32
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// SignalFilter selects signals for Store.ListSignals: best score first
// (unscored last), then newest.
type SignalFilter struct {
	OrgID string
	// Statuses, when set, keeps signals in one of them.
	Statuses []SignalStatus
	// Sources, when set, keeps signals from one of them.
	Sources   []SignalSource
	MonitorID string
	// MinScore, when set, keeps signals scored at least it.
	MinScore *float64
	// Since, when set, keeps signals stored at or after it.
	Since *time.Time
	// Undigested keeps signals no digest has listed yet.
	Undigested bool
	Limit      int
	Offset     int
}

// SignalSweep is what one retention sweep did (Store.SweepSignals).
type SignalSweep struct {
	// Deleted is BELOW_THRESHOLD rows past SignalBelowThresholdTTL.
	Deleted int64
	// Stripped is DISMISSED rows whose text was cleared.
	Stripped int64
	// Expired is NEW rows dismissed as SignalExpiredReason.
	Expired int64
}

// ListSignalMonitorsInput selects monitors; no status is every one.
type ListSignalMonitorsInput struct {
	Statuses []SignalMonitorStatus
}

// UpsertSignalMonitorInput creates a monitor (no ID, ExpectedRevision 0)
// or replaces one at the revision read.
type UpsertSignalMonitorInput struct {
	ID               string
	ExpectedRevision int32
	Name             string
	BriefMD          string
	Queries          map[string][]string
	ExcludeTerms     []string
	// MinScore is DefaultSignalMinScore when nil.
	MinScore   *float64
	CampaignID string
	// Status is PAUSED for a new monitor when unset, and kept on an edit.
	// Only a person sets ACTIVE.
	Status SignalMonitorStatus
}

// ListSignalsInput selects signals. No status is every status but
// BELOW_THRESHOLD.
type ListSignalsInput struct {
	Statuses   []SignalStatus
	Sources    []SignalSource
	MonitorID  string
	MinScore   *float64
	Since      *time.Time
	Undigested bool
	PageSize   int
	PageToken  string
}

// ListSignalsResult is a page of signals, and how many are NEW in the org
// (the Overview's "Signals to review").
type ListSignalsResult struct {
	Signals       []Signal
	NextPageToken string
	NewCount      int64
}

// UpdateSignalInput is a person's decision on a signal, at the revision
// read: a status ("" keeps it), and the links.
type UpdateSignalInput struct {
	ID               string
	ExpectedRevision int32
	// Status moves the signal: REPLIED needs RepliedURL, DISMISSED takes
	// DismissReason, NEW reopens it (clearing both).
	Status        SignalStatus
	RepliedURL    string
	DismissReason string
	// ContactID and ItemID: nil keeps the link, a pointer to "" clears it,
	// an id sets it (a contact or item of the org).
	ContactID *string
	ItemID    *string
}

// CreateSignalInput is a thread a person pasted (source MANUAL): the Reddit
// path while reading Reddit is off.
type CreateSignalInput struct {
	URL        string
	Title      string
	WhereLabel string
	Author     string
	Excerpt    string
	Kind       string
	PostedAt   *time.Time
}

// CreateSignalResult is the signal a paste stored, or the one the org
// already had for that URL (Created false).
type CreateSignalResult struct {
	Signal  Signal
	Created bool
}

// FilterNewSignalsInput names a source's candidate ids.
type FilterNewSignalsInput struct {
	Source      SignalSource
	ExternalIDs []string
}

// SignalInput is one ranked match a watcher (or a chat) saves.
type SignalInput struct {
	// MonitorID is the monitor whose query found it (its min score
	// applies); "" takes the batch's.
	MonitorID  string
	Source     SignalSource
	ExternalID string
	URL        string
	Kind       string
	WhereLabel string
	Author     string
	Title      string
	Excerpt    string
	PostedAt   *time.Time
	Score      float64
	Fit        bool
	Why        string
	DraftMD    string
	// DraftKind is REPLY when unset; Hacker News is always TALKING_POINTS.
	DraftKind SignalDraftKind
}

// SaveSignalsInput is one batch of ranked matches.
type SaveSignalsInput struct {
	// MonitorID is the monitor whose queries found them, for each signal
	// that names none (its min score applies); "" for PRODUCT and
	// INTEGRATION signals.
	MonitorID string
	// RunID is the run that found them, recorded on each.
	RunID string
	// CandidateIDs, when set, are the external ids the run fetched: a
	// signal naming another is refused (the scorer invented it).
	CandidateIDs []string
	Signals      []SignalInput
}

// SaveSignalRefusal is a signal a save refused, and why.
type SaveSignalRefusal struct {
	Index      int
	ExternalID string
	Reason     string
}

// SaveSignalsResult is what a save did: the ids it stored as NEW, how many
// it stored BELOW_THRESHOLD, how many the org already had (left as they
// are), and what it refused.
type SaveSignalsResult struct {
	NewIDs         []string
	BelowThreshold int
	Duplicates     int
	Refused        []SaveSignalRefusal
}
