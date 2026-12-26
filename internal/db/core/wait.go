package core

import (
	"encoding/json"
	"fmt"
	"time"
)

// WaitState is where a wait is in its lifecycle (waits.state). Every
// transition is a compare-and-set on it: open → resolved → delivered, or
// open (or resolved, when its chat is archived) → cancelled.
type WaitState string

const (
	// WaitOpen is waiting: its conditions are checked until they hold or the
	// deadline passes.
	WaitOpen WaitState = "open"
	// WaitResolved is decided (Outcome is set) but its result is not in the
	// chat yet.
	WaitResolved WaitState = "resolved"
	// WaitDelivered has its result message in the chat.
	WaitDelivered WaitState = "delivered"
	// WaitCancelled was cancelled; nothing is delivered.
	WaitCancelled WaitState = "cancelled"
)

// WaitOutcome is how a wait was decided (waits.outcome); empty while open.
type WaitOutcome string

const (
	WaitOutcomeMet       WaitOutcome = "met"
	WaitOutcomeTimedOut  WaitOutcome = "timed_out"
	WaitOutcomeCancelled WaitOutcome = "cancelled"
	WaitOutcomeFailed    WaitOutcome = "failed"
)

// Who cancelled a wait: the "by" of a cancelled wait's outcome_detail, and
// reliant.v1.Wait.cancelled_by.
const (
	// WaitCancelledByAgent is the chat's agent (cancel_wait).
	WaitCancelledByAgent = "agent"
	// WaitCancelledByUser is a person (WaitService.CancelWait).
	WaitCancelledByUser = "user"
	// WaitCancelledByChatArchived is the chat's archiving.
	WaitCancelledByChatArchived = "chat_archived"
)

// WaitMode combines a wait's conditions (waits.mode).
type WaitMode string

const (
	// WaitModeAny is met when any one condition holds.
	WaitModeAny WaitMode = "any"
	// WaitModeAll is met when every condition holds.
	WaitModeAll WaitMode = "all"
)

// Wait is one wait: a chat parked by its agent (wait_for) until a condition
// holds or its deadline passes. The JSON documents are stored as the waits
// service writes them; the store does not interpret them.
type Wait struct {
	ID         string
	OrgID      string
	UserID     string
	ChatID     string
	ThreadID   string
	ToolCallID string
	Title      string
	Mode       WaitMode
	// Conditions is the protojson of the normalized []reliant.v1.WaitCondition.
	Conditions json.RawMessage
	// LeafState is each condition's progress as last checked (all mode),
	// with its evidence, last error and ETag. Empty is '[]'.
	LeafState  json.RawMessage
	ResumeNote string
	Deadline   time.Time
	State      WaitState
	// Outcome is empty while the wait is open.
	Outcome WaitOutcome
	// OutcomeDetail is what decided it (the conditions met and their
	// evidence), or a cancel's {"by", "reason"}. Nil while open.
	OutcomeDetail json.RawMessage
	// NextCheckAt is when the scanner next acts: evaluates an open wait, or
	// retries delivering a resolved one (nil: at once). Nil once delivered or
	// cancelled.
	NextCheckAt   *time.Time
	CheckCount    int
	LastCheckedAt *time.Time
	LastError     string
	// Degraded says why checking is impaired ("github_reconnect_needed");
	// empty when it works.
	Degraded string
	// ActingIdentity, Automation and Unattended are the registering run's,
	// restored on the run the result resumes. The server writes them from
	// the run's context, never from model or client input.
	ActingIdentity     string
	Automation         string
	Unattended         bool
	CreatedAt          time.Time
	ResolvedAt         *time.Time
	DeliveredAt        *time.Time
	DeliveredMessageID string
	DeliverAttempts    int
}

// WaitedFor is how long the wait lasted: from its registration to its
// resolution, or to now while it is still open.
func (w *Wait) WaitedFor(now time.Time) time.Duration {
	end := now
	if w.ResolvedAt != nil {
		end = *w.ResolvedAt
	}
	if d := end.Sub(w.CreatedAt); d > 0 {
		return d
	}
	return 0
}

// FormatWaited renders how long a wait lasted the way its result reads it:
// the two largest units, "1d3h", "2h5m", "4m10s", "12s".
func FormatWaited(d time.Duration) string {
	total := int64(d.Round(time.Second) / time.Second)
	days := total / 86400
	hours := total % 86400 / 3600
	minutes := total % 3600 / 60
	seconds := total % 60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd%dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh%dm", hours, minutes)
	case minutes > 0:
		return fmt.Sprintf("%dm%ds", minutes, seconds)
	default:
		return fmt.Sprintf("%ds", seconds)
	}
}

// WaitWatch is one event routing key of a wait: events of Family on
// Resource (the provider's repository id) make it due now.
type WaitWatch struct {
	// Provider is "github".
	Provider string
	// Resource is the provider's repository id (webhook.Event.ResourceKey).
	Resource string
	// Family is "pull_request", "pull_request_review", "push" or
	// "check_suite".
	Family string
}

// WaitCheck is what one evaluation of an open wait that is still not
// decided records.
type WaitCheck struct {
	LeafState   json.RawMessage
	NextCheckAt time.Time
	// LastError and Degraded replace the stored values; empty clears them.
	LastError string
	Degraded  string
}

// WaitListFilter selects waits for ListWaits, newest first. ChatID or
// UserID must be set.
type WaitListFilter struct {
	ChatID string
	UserID string
	// States narrows to these states; empty is every state.
	States []WaitState
	// Limit is at most 200; 0 is 50.
	Limit int
	// After continues a page: only waits older than this one, in list order.
	After *WaitCursor
}

// WaitCursor is a position in ListWaits order (created_at desc, id desc).
type WaitCursor struct {
	CreatedAt time.Time
	ID        string
}

// OpenWaitCounts is the number of open waits in one chat and in its org,
// what the per-chat and per-org caps count.
type OpenWaitCounts struct {
	Chat int
	Org  int
}

// WaitCaps bounds the open waits AdmitWait stores. A cap of 0 or less is
// not checked.
type WaitCaps struct {
	// PerChat is the most open waits one chat may have.
	PerChat int
	// PerOrg is the most open waits one org's chats may have together.
	PerOrg int
}

// WaitCap names the cap an admission was refused at.
type WaitCap string

const (
	WaitCapChat WaitCap = "chat"
	WaitCapOrg  WaitCap = "org"
)

// WaitAdmission is AdmitWait's answer: the stored wait, the chat's existing
// wait for the same tool call, or a refusal: an archived chat, or a cap.
type WaitAdmission struct {
	// Wait is the stored or the existing wait; nil when refused.
	Wait *Wait
	// Created is true when Wait was stored by this admission.
	Created bool
	// Archived is true when it was refused because the chat is archived.
	Archived bool
	// Exceeded is the cap that refused it; empty when admitted.
	Exceeded WaitCap
	// Limit is Exceeded's value.
	Limit int
}
