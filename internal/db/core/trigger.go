// Copyright (c) 2025 Reliant Labs
package core

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// A Trigger is a standing instruction to start a run without a human typing:
// "every weekday at 9am, run workflow W in project P with prompt M". A
// TriggerEvent is one firing of a trigger — or of an ad hoc source such as an
// interactive chat start, which has no stored Trigger behind it.
//
// See research/TRIGGERS.md for the model.

// TriggerKind is the source a stored trigger listens to.
type TriggerKind string

const (
	// TriggerKindSchedule fires on a cron / interval schedule (Temporal Schedule).
	TriggerKindSchedule TriggerKind = "schedule"
	// TriggerKindWebhook fires on a POST to the trigger's own URL
	// (/hooks/{id}/{token}). Config is WebhookConfig.
	TriggerKindWebhook TriggerKind = "webhook"
	// TriggerKindIntegration fires on a provider event received through the
	// owner's connection: an app-level webhook or a poll. Config is
	// IntegrationConfig; ConnectionID is set.
	TriggerKindIntegration TriggerKind = "integration"
	// TriggerKindWorkflowEvent fires when a run of one of the owner's
	// workflows finishes, fails or blocks. Config is WorkflowEventConfig.
	TriggerKindWorkflowEvent TriggerKind = "workflow_event"
	// TriggerKindRecordDue fires when a record of a registered table falls
	// due (RecordDueTables): the server's due scan fires one event per due
	// record. Config is RecordDueConfig. Declared in a workflow only.
	TriggerKindRecordDue TriggerKind = "record_due"
)

// IsEventDriven reports whether a kind fires on an arriving event (and so is
// recorded as a pending event before its launch) rather than on a schedule.
func (k TriggerKind) IsEventDriven() bool {
	return k == TriggerKindWebhook || k == TriggerKindIntegration || k == TriggerKindWorkflowEvent || k == TriggerKindRecordDue
}

// EventKind is the trigger_events kind a firing of this trigger kind records.
// The kinds share their spelling, so this is a cast with a name.
func (k TriggerKind) EventKind() TriggerEventKind { return TriggerEventKind(k) }

// TriggerEventKind is the kind of a single firing. It is wider than
// TriggerKind: ad hoc sources (an interactive chat start) produce events
// without a stored trigger.
type TriggerEventKind string

const (
	// TriggerEventKindChatStart is the first send of a chat. Its dedupe key is
	// the chat id, which is what makes "a chat starts exactly once" a database
	// guarantee rather than a client convention.
	TriggerEventKindChatStart TriggerEventKind = "chat.start"
	// TriggerEventKindSchedule is a scheduled fire. Its dedupe key is the
	// Temporal fire-workflow id, unique per scheduled time.
	TriggerEventKindSchedule TriggerEventKind = "schedule"
	// TriggerEventKindAgentStartRun is a top-level run started by an agent's
	// start_run tool. Its dedupe key is "<calling chat id>:<tool call id>",
	// and its payload carries parent_chat_id — the lineage the fork-bomb
	// guard walks.
	TriggerEventKindAgentStartRun TriggerEventKind = "agent.start_run"
	// TriggerEventKindBuilderTest is a test run started from the workflow
	// builder's Run tab. It is attended (a human pressed Run), has no stored
	// trigger, and is kept out of the sidebar and the default Runs list. Its
	// dedupe key is the chat id, like chat.start.
	TriggerEventKindBuilderTest TriggerEventKind = "builder.test"
	// TriggerEventKindWebhook is a delivery to a webhook trigger. Its dedupe
	// key is "<trigger id>:<sender idempotency key>", or a body hash within a
	// one-minute bucket when the sender gives none.
	TriggerEventKindWebhook TriggerEventKind = "webhook"
	// TriggerEventKindIntegration is a provider event. Its dedupe key is
	// "<trigger id>:<provider delivery id>": one delivery fans out to every
	// matching trigger, exactly once each.
	TriggerEventKindIntegration TriggerEventKind = "integration"
	// TriggerEventKindWorkflowEvent is another run reaching an outcome.
	TriggerEventKindWorkflowEvent TriggerEventKind = "workflow_event"
	// TriggerEventKindManualRun is a run a person started with "Run now" on a
	// workflow: attended, owned by the caller, and the only way to run an
	// automation-only workflow by hand. Its dedupe key is the chat id. A replay
	// of a past event records the event it replayed in its payload.
	TriggerEventKindManualRun TriggerEventKind = "manual.run"
	// TriggerEventKindCLIRun is a run started from the command line
	// (`reliant workflow run`) — by a script, or by an agent shelling out. It
	// is attended (a person owns it and may answer it) but nobody is in it as
	// a conversation, so like agent.start_run it lists under Runs, not in the
	// sidebar, until adopted. Its dedupe key is the chat id, like chat.start.
	TriggerEventKindCLIRun TriggerEventKind = "cli.run"
	// TriggerEventKindRecordDue is a record falling due. Its dedupe key is
	// "<trigger id>:<record id>@<due at>": one event per record and due time.
	TriggerEventKindRecordDue TriggerEventKind = "record_due"
)

// IsInbound reports whether events of this kind are recorded by a receiver as
// pending and launched later by the fire workflow.
func (k TriggerEventKind) IsInbound() bool {
	return k == TriggerEventKindWebhook || k == TriggerEventKindIntegration || k == TriggerEventKindWorkflowEvent ||
		k == TriggerEventKindRecordDue
}

// Unattended reports whether a run launched by an event of this kind has no
// human behind it, so its trigger stands in for its owner. Two things follow:
//
//   - Only such a run may wake its machine with the delegated daemon:resume
//     token its trigger holds (see internal/automationcred): nobody is signed
//     in to wake it any other way. An attended run acts as the signed-in user
//     or not at all.
//   - Only such a run's finish is governed by its trigger's notification
//     policy (NotifyOnComplete, one notification per failure streak): nobody
//     is waiting on it. An attended run notifies whoever is.
//
// Both also need the run's own trigger — its token, its row — which is the
// launch event's trigger id, not something a kind can promise.
//
// A kind missing from eventKindUnattended reads as attended, so a new kind
// that was never classified can never borrow the token or go quiet — and a
// test fails until it is classified.
func (k TriggerEventKind) Unattended() bool { return eventKindUnattended[k] }

// StartedByPerson reports whether a person starts a run of this kind in the
// app: a chat's first send, the builder's Run, Run now. A command-line run is
// attended but not one: a script, or an agent's shell, starts it too. False
// for a kind it does not name.
func (k TriggerEventKind) StartedByPerson() bool {
	return k == TriggerEventKindChatStart || k == TriggerEventKindBuilderTest || k == TriggerEventKindManualRun
}

// UnattendedEventKinds lists, sorted, the kinds Unattended reports true for:
// the same rule, for a query that has to apply it in SQL.
func UnattendedEventKinds() []string {
	kinds := make([]string, 0, len(eventKindUnattended))
	for kind, unattended := range eventKindUnattended {
		if unattended {
			kinds = append(kinds, string(kind))
		}
	}
	sort.Strings(kinds)
	return kinds
}

// eventKindUnattended takes a position on every TriggerEventKind.
var eventKindUnattended = map[TriggerEventKind]bool{
	// A stored trigger fired: nobody pressed anything.
	TriggerEventKindSchedule:      true,
	TriggerEventKindWebhook:       true,
	TriggerEventKindIntegration:   true,
	TriggerEventKindWorkflowEvent: true,
	// A human started it, directly or through an agent working for them.
	TriggerEventKindChatStart:     false,
	TriggerEventKindAgentStartRun: false,
	TriggerEventKindBuilderTest:   false,
	TriggerEventKindManualRun:     false,
	TriggerEventKindCLIRun:        false,
	// A due scan fired it: nobody pressed anything.
	TriggerEventKindRecordDue: true,
}

// eventKindOrigin takes a position on every TriggerEventKind: who started a
// chat its launch event launches. The migration that added chats.origin
// (20261030033817_chat_origin) backfills with the same mapping.
var eventKindOrigin = map[TriggerEventKind]ChatOrigin{
	TriggerEventKindChatStart:     ChatOriginUser,
	TriggerEventKindSchedule:      ChatOriginAutomation,
	TriggerEventKindWebhook:       ChatOriginAutomation,
	TriggerEventKindIntegration:   ChatOriginAutomation,
	TriggerEventKindWorkflowEvent: ChatOriginAutomation,
	TriggerEventKindAgentStartRun: ChatOriginAgent,
	TriggerEventKindManualRun:     ChatOriginManualRun,
	TriggerEventKindBuilderTest:   ChatOriginBuilderTest,
	TriggerEventKindCLIRun:        ChatOriginCLI,
	TriggerEventKindRecordDue:     ChatOriginAutomation,
}

// ChatOriginOf is the origin of a chat launched by an event of this kind. A
// kind missing from eventKindOrigin reads as AUTOMATION, so a new launch path
// that was never classified keeps its runs out of the chat list rather than
// flooding it — and a test fails until it is classified.
func ChatOriginOf(kind TriggerEventKind) ChatOrigin {
	if origin, ok := eventKindOrigin[kind]; ok {
		return origin
	}
	return ChatOriginAutomation
}

// LaunchOrigin is who started the chat: what its launch event's kind says, or
// the origin stored with the chat when there is no such event, or one of a
// kind this build does not know (a later release's, during a rollout).
// Unspecified only for a chat that was not read from the database.
func (c *Chat) LaunchOrigin() ChatOrigin {
	if origin, known := eventKindOrigin[TriggerEventKind(c.LaunchKind)]; known {
		return origin
	}
	return c.Origin
}

// TriggerEventOutcome records what a firing did.
type TriggerEventOutcome string

const (
	TriggerEventLaunched TriggerEventOutcome = "launched"
	TriggerEventSkipped  TriggerEventOutcome = "skipped"
	TriggerEventFailed   TriggerEventOutcome = "failed"
	// TriggerEventPending is an inbound event that was recorded and passed
	// its filter but has not been launched yet. The fire activity settles it.
	TriggerEventPending TriggerEventOutcome = "pending"
)

// ErrTriggerNotFound is returned when a trigger id does not resolve.
var ErrTriggerNotFound = svcerr.NotFound("trigger")

// ErrTriggerNameTaken is returned when a create or update would give a trigger
// the name another trigger of the same user already has in the project.
var ErrTriggerNameTaken = svcerr.AlreadyExists("a trigger with this name already exists in this project; choose another name or update the existing trigger")

// ErrTriggerEventNotFound is returned when a trigger event lookup misses.
var ErrTriggerEventNotFound = svcerr.NotFound("trigger event")

// ActingIdentity names who an automation's integration writes speak as.
type ActingIdentity string

const (
	// ActingIdentityOwner: the activation's owner, through their own
	// credential. What every activation did before identities existed, and the
	// only identity a self-hosted deployment has.
	ActingIdentityOwner ActingIdentity = "owner"
	// ActingIdentityApp: the GitHub App's bot (`reliant-labs[bot]`), through a
	// per-repository installation token.
	ActingIdentityApp ActingIdentity = "app"
)

// Valid reports whether i is a stored identity.
func (i ActingIdentity) Valid() bool { return i == ActingIdentityOwner || i == ActingIdentityApp }

// OrOwner is i, or the owner identity when i is empty: the zero value means
// "never chose", which is the owner.
func (i ActingIdentity) OrOwner() ActingIdentity {
	if i == "" {
		return ActingIdentityOwner
	}
	return i
}

// TriggerPausedCreatorLeftOrg is Trigger.PausedReason of a trigger the system
// paused because a launch was refused: its creator, whose identity every run
// it launches executes as, is no longer a live member of the trigger's org.
// It stays paused until the creator, a member again, resumes it.
const TriggerPausedCreatorLeftOrg = "creator_left_org"

// TriggerPausedOrgPolicy is Trigger.PausedReason of a trigger the system
// paused because one of its org's admin policies refused its unattended run
// (a model the org does not allow, a spend cap reached): every later fire
// would meet the same verdict. It stays paused until its owner resumes it
// (control-plane docs/design/org-policies.md §5.1).
const TriggerPausedOrgPolicy = "org_policy"

// TriggerPausedNoOrgAccount is Trigger.PausedReason of a trigger stamped
// org_only that the system paused because two firings in a row found none
// of its org's own AI accounts able to run its model (control-plane
// docs/design/org-provider-accounts.md §11.4, I5). It stays paused until its
// owner resumes it. A release that predates the reason reads it as any
// paused trigger: enabled is false.
const TriggerPausedNoOrgAccount = "no_org_account"

// UnattendedFunding is which AI accounts the runs a trigger fires may spend
// (control-plane docs/design/org-provider-accounts.md §11.3, I4).
type UnattendedFunding string

const (
	// UnattendedFundingOrgOnly: only the org's own sources (its keys granted
	// to the owner, its Reliant credits), never the owner's personal
	// accounts or seat. The stamp of a trigger created in an org with two or
	// more live members.
	UnattendedFundingOrgOnly UnattendedFunding = "org_only"
	// UnattendedFundingAny: every source the owner's own runs may use. The
	// stamp in a solo org, and when the member count is unknown.
	UnattendedFundingAny UnattendedFunding = "any"
)

// OrgOnly reports whether f restricts the trigger's runs to the org's own
// sources. The zero value is a trigger that predates the stamp (NULL), which
// reads as any: how every trigger ran before it.
func (f UnattendedFunding) OrgOnly() bool { return f == UnattendedFundingOrgOnly }

// TriggerConcurrency is an activation's own caps over its workflow's
// `concurrency:` block (reliant.v1.TriggerConcurrency). 0 is unset: the
// workflow's value. The workflow's key, waiting, priority and cancel_running
// are never overridden.
type TriggerConcurrency struct {
	MaxRunning       uint32
	MaxRunningPerKey uint32
	PerMember        uint32
}

// IsZero reports whether the activation overrides nothing: it shares its
// workflow's capacity pool and caps.
func (c TriggerConcurrency) IsZero() bool { return c == TriggerConcurrency{} }

// Trigger is a stored trigger definition. UserID is the owner, and the
// identity every run it launches executes as.
type Trigger struct {
	ID        string
	UserID    string
	ProjectID string
	// OrgID is the organization the trigger belongs to, fixed at creation
	// (its project's when the project has one). Every chat it launches
	// belongs to it, so its runs bill it. nil: written before orgs.
	OrgID *string
	// UnattendedFunding is which AI accounts its runs may spend; "" (NULL)
	// for a trigger that predates the stamp or has no org, read as any.
	UnattendedFunding UnattendedFunding
	WorktreeID        *string // nil → the project's main worktree
	Name              string
	Kind              TriggerKind
	Enabled           bool
	Workflow          string
	Presets           map[string]string
	Params            map[string]any
	Message           string // seed prompt for each launched run
	// DaemonID is the daemon every tool call in each launched run executes
	// on, validated at write time (there is no FK because the daemons table is
	// a cache of the control plane's). Empty exactly when NoMachine is set.
	DaemonID string
	// NoMachine is the owner's explicit choice that launched runs have no
	// machine: they are offered only tools that run on the server, and a
	// workflow that needs a machine is refused when the trigger is written.
	// See research/DAEMONLESS_RUNS.md.
	NoMachine bool
	// MachinePoolID is the machine pool whose members each launched run is
	// placed on (dev-docs/design/machine-pools.md). Exactly one of DaemonID,
	// NoMachine and MachinePoolID is set.
	MachinePoolID string
	// MachinePoolName is MachinePoolID's name, joined in by reads.
	MachinePoolName string
	// PlacementPriority orders this activation's runs against every other
	// run waiting for the same machine pool (higher first), over the
	// workflow's placement.priority. Nil: the workflow's (0 when it declares
	// none).
	PlacementPriority *int32
	// Concurrency is this activation's own caps over its workflow's
	// `concurrency:` block. Any of them set gives the activation its own
	// capacity pool (store.ActivationCapacityPool); the zero value shares
	// the workflow's pool and caps.
	Concurrency TriggerConcurrency
	// CatalogDaemonID is not stored. For a pool-bound trigger the fire paths
	// set it to a member on the pool's agreed catalog, so the declaration,
	// filter, inputs and concurrency are read from the catalog its runs are
	// placed on (CatalogMachine), not the union of every machine's.
	CatalogDaemonID string
	// NotifyOnComplete opts the owner in to being told when a run of this
	// trigger completes successfully: unread + OS notification, and the run
	// is kept unarchived. Never an Inbox item: a successful run is not
	// waiting on anyone. Unattended completions are otherwise silent.
	NotifyOnComplete bool
	// Config is the kind-specific source configuration, e.g. ScheduleConfig
	// for TriggerKindSchedule. Stored as jsonb.
	Config json.RawMessage
	// Filter is a CEL bool over the `trigger` root that an arriving event
	// must satisfy. Empty matches everything. Event-driven kinds only.
	Filter string
	// ConnectionID is the connection an integration trigger listens
	// through; nil for other kinds, or when the connection was deleted.
	ConnectionID *string
	// WorkflowTrigger names the declared trigger (WorkflowTrigger.name in
	// Workflow's `triggers:`) this row activates; nil for an ad hoc trigger
	// whose source is written inline. For an activation, Kind, Config and
	// Filter are a projection of the declaration, kept for routing and the
	// schedule syncer; the declaration is re-read and authoritative at fire
	// time.
	WorkflowTrigger *string
	// OwnSchedule is an activation's own schedule over its declared one, nil
	// when it follows the declaration. Only a schedule activation has one.
	// It is kept beside Config, never in it: Config is rewritten from the
	// declaration. Read the schedule a trigger runs on with ScheduleConfig.
	OwnSchedule *OwnSchedule `json:",omitempty"`
	// ActingIdentity is who the integration writes of every run this trigger
	// launches speak as: ActingIdentityOwner (the owner, through their GitHub
	// App user token) or ActingIdentityApp (the GitHub App's bot, through a
	// per-repository installation token control-plane mints only when the
	// owner can push). Never empty on a stored row.
	ActingIdentity ActingIdentity
	// PausedReason is why the system paused the trigger
	// (TriggerPausedCreatorLeftOrg); empty when it is enabled or a person
	// paused it. Meaningful only while Enabled is false: enabling clears it.
	PausedReason string
	// PausedAt is when the system last paused it (with PausedReason), nil
	// when it is enabled, a person paused it, or a release before the column
	// paused it. Read-only: only PauseTrigger writes it.
	PausedAt *time.Time
	// PauseNoticeFor is the PausedAt whose email to the org's owners and
	// admins was started (TriggerPausedNoOrgAccount pauses only). Read-only.
	PauseNoticeFor *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time

	// ProjectName and DaemonName are read-only display names joined in by
	// GetTrigger and ListTriggers. Empty when the project or daemon row is
	// gone or has no name; never written.
	ProjectName  string
	DaemonName   string
	MachineState string
}

// WebhookConfig is Trigger.Config for TriggerKindWebhook. The token hash and
// the HMAC secret are NOT here: config is rendered back to clients, and those
// live in their own columns (see TriggerWebhookCredentials).
type WebhookConfig struct {
	// HMAC, when set, accepts deliveries signed with the trigger's secret.
	HMAC *WebhookHMACConfig `json:"hmac,omitempty"`
	// Source names the sender Reliant wires itself (WebhookSourceAlerting),
	// or "" for one the user configures.
	Source string `json:"source,omitempty"`
	// Severities are the alert severities a WebhookSourceAlerting webhook
	// receives: lowercase, sorted, unique. Empty is the default, critical
	// and error; ["*"] is every severity.
	Severities []string `json:"severities,omitempty"`
}

// WebhookSourceAlerting is a webhook the control plane's alerting delivers
// to: Reliant provisions the sender, and its token is never shown.
const WebhookSourceAlerting = "alerting"

// WebhookHMACConfig describes how a sender signs a body.
type WebhookHMACConfig struct {
	Header    string `json:"header,omitempty"`    // empty: X-Signature-256
	Algorithm string `json:"algorithm,omitempty"` // sha256 (default) | sha1 | sha512
	Prefix    string `json:"prefix,omitempty"`    // e.g. "sha256="
	Encoding  string `json:"encoding,omitempty"`  // hex (default) | base64
}

// IntegrationConfig is Trigger.Config for TriggerKindIntegration.
type IntegrationConfig struct {
	// Integration is the provider id ("github"); routing indexes it.
	Integration string `json:"integration"`
	// Events are the event types to fire on; a trailing ".*" matches every
	// action of a type.
	Events []string `json:"events"`
	// Match are attributes the event must carry with exactly these values.
	Match map[string]string `json:"match,omitempty"`
	// MatchInput is the declared scope: attribute -> the workflow input whose
	// values the attribute must be one of. It is the declaration's, kept so a
	// row can tell "scoped, projection missing" (matches nothing) from "not
	// scoped".
	MatchInput map[string]string `json:"match_input,omitempty"`
	// MatchAny is MatchInput resolved against the activation's params:
	// attribute -> the values it may take. An attribute present with no values
	// matches nothing. It is a projection, rewritten whenever the activation's
	// params or its declaration change.
	MatchAny map[string][]string `json:"match_any,omitempty"`
	// PollInterval is a Go duration for polled integrations; empty means the
	// integration's default.
	PollInterval string `json:"poll_interval,omitempty"`
	// Installation, when set, is the GitHub App installation (its id, in
	// decimal) of the trigger's org that the trigger listens through
	// (org-sharing.md §7.1): only an event from that installation reaches it,
	// and still only while its owner can see the event's repository. Empty
	// listens on every installation the owner's own access covers.
	Installation string `json:"installation,omitempty"`
}

// ActivationInstallationKey is the one activation-owned key of an integration
// trigger's config (IntegrationConfig.Installation): the org GitHub App
// installation the activation is bound to. A declaration never states it, so
// re-projecting a declared activation keeps the row's value
// (CarryActivationConfig here, store.SetTriggerProjection in SQL).
const ActivationInstallationKey = "installation"

// CarryActivationConfig returns next, a config rebuilt from a workflow's
// declaration, with what the ACTIVATION owns in prev carried over: today the
// org GitHub App installation it was bound to (IntegrationConfig.Installation),
// which no declaration states. Re-projecting an activation must never drop
// it: that would silently widen the trigger to every installation its owner
// can see. next is returned unchanged when prev binds nothing or either does
// not parse as an integration config.
func CarryActivationConfig(prev, next json.RawMessage) json.RawMessage {
	var was map[string]any
	if json.Unmarshal(prev, &was) != nil {
		return next
	}
	installation, _ := was[ActivationInstallationKey].(string)
	if installation == "" {
		return next
	}
	var cfg map[string]any
	if json.Unmarshal(next, &cfg) != nil || cfg == nil {
		return next
	}
	cfg[ActivationInstallationKey] = installation
	raw, err := json.Marshal(cfg)
	if err != nil {
		return next
	}
	return raw
}

// WorkflowEventConfig is Trigger.Config for TriggerKindWorkflowEvent.
type WorkflowEventConfig struct {
	// Workflows are the source workflow refs; empty matches any.
	Workflows []string `json:"workflows,omitempty"`
	// Outcomes are finished | failed | blocked; empty matches all three.
	Outcomes []string `json:"outcomes,omitempty"`
}

// RecordDueConfig is Trigger.Config for TriggerKindRecordDue.
type RecordDueConfig struct {
	// Table is the registered table whose due records fire it.
	Table string `json:"table"`
}

// RecordDueTablePRPipeline is pr_pipeline: a PR's place in the PR pipeline,
// due when next_action_at has passed.
const RecordDueTablePRPipeline = "pr_pipeline"

// RecordDueTables are the tables a record_due trigger may name: those the
// due scan knows how to scan.
var RecordDueTables = []string{RecordDueTablePRPipeline}

// Workflow-event outcomes.
const (
	WorkflowEventFinished = "finished"
	WorkflowEventFailed   = "failed"
	WorkflowEventBlocked  = "blocked"
)

// TriggerWebhookCredentials are a webhook trigger's secrets, read only by the
// receiver. TokenHash is SHA-256 of the token; SecretSealed is the vault-
// sealed HMAC secret (nil when HMAC is not configured). PendingTokenHash is
// the hash of a token handed to its sender and not yet promoted to TokenHash
// (nil when none is in flight); the receiver accepts either.
// PendingTokenSealed is that token, vault-sealed, for the retry that hands
// the same one over again. PreviousTokenHash is the token TokenHash replaced,
// nil when it ended with that; its sender may still hold it until
// PreviousTokenUntil.
type TriggerWebhookCredentials struct {
	TokenHash          []byte
	PendingTokenHash   []byte
	PendingTokenSealed []byte
	PreviousTokenHash  []byte
	PreviousTokenUntil *time.Time
	SecretSealed       []byte
}

// IntegrationTriggerRoute is an enabled integration trigger together with its
// connection's routing identity, as the app-level router reads it.
type IntegrationTriggerRoute struct {
	Trigger *Trigger
	// ConnectionAccount is the connection's external account id (the
	// installation, team or account the provider routes by). Empty when the
	// connection has not recorded one.
	ConnectionAccount string
	// ConnectionStatus is the connection's status: only an active one may
	// deliver.
	ConnectionStatus string
}

// TriggerRegistration is a trigger's state at its provider: the poll cursor,
// or the id of a per-trigger webhook registration, or, for a webhook the
// control plane's alerting delivers to, whether it could be connected
// (TriggerProviderAlerts).
type TriggerRegistration struct {
	TriggerID string
	Provider  string
	// RegistrationID is, for a polled trigger, the connection Cursor was
	// taken through (triggers.PerConnectionCursor). Empty on a registration
	// written before it was recorded.
	RegistrationID string
	Cursor         string
	// LastPolledAt is the last poll, or for TriggerProviderAlerts when the
	// attempt to connect that Status is of began.
	LastPolledAt *time.Time
	Status       string // active | error | needs_reauth
	StatusDetail string
	// StatusSince is when the source entered Status. Read-only: the store
	// moves it only when Status changes, however often the source is polled.
	StatusSince time.Time
	// LastGapAt and LastGapDetail record the last time the source lost its
	// place (a cursor the provider no longer honoured) and re-baselined,
	// firing nothing for what arrived in between. Nil when it never has.
	LastGapAt     *time.Time
	LastGapDetail string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// Trigger registration statuses.
const (
	TriggerRegistrationActive = "active"
	TriggerRegistrationError  = "error"
	// TriggerRegistrationNeedsReauth: the trigger's connection can no longer
	// authenticate (its refresh grant was refused, or it was marked for
	// reconnect). Polls do nothing until the owner reconnects it, then resume
	// on their own.
	TriggerRegistrationNeedsReauth = "needs_reauth"
)

// TriggerProviderAlerts is the provider of a WebhookSourceAlerting webhook's
// registration: TriggerRegistrationError while the last attempt to connect it
// to its organization's alerts failed. StatusDetail is then a fixed sentence
// for the owner, never an error's own text.
const TriggerProviderAlerts = "reliant_alerts"

// AlertConnectionWrite is what recording one attempt to connect an alerting
// webhook did. Before is nil when nothing was recorded; After is nil when the
// attempt was not recorded: a newer one was, or the trigger is gone, off or no
// longer an alerting webhook.
type AlertConnectionWrite struct {
	Before, After *AlertConnectionState
}

// AlertConnectionState is a recorded connection as of At, its last write.
type AlertConnectionState struct {
	Status string
	Since  time.Time
	At     time.Time
}

// ErrTriggerRegistrationNotFound is returned when a trigger has no
// registration yet — for a poll, that is "no baseline taken".
var ErrTriggerRegistrationNotFound = svcerr.NotFound("trigger registration")

// ScheduleConfig is Trigger.Config for TriggerKindSchedule.
type ScheduleConfig struct {
	// Cron is a union of 5-field cron expressions.
	Cron []string `json:"cron,omitempty"`
	// Interval is a Go duration ("15m", "1h"); combined with Cron as a union.
	Interval string `json:"interval,omitempty"`
	// Timezone is an IANA zone name; empty means UTC.
	Timezone string `json:"timezone,omitempty"`
	// Overlap is "skip" (default: do not fire while this trigger's previous
	// run is still active or paused) or "allow".
	Overlap string `json:"overlap,omitempty"`
	// CatchupWindow is a Go duration bounding how late a missed fire may still
	// run after an outage; empty means 10m.
	CatchupWindow string `json:"catchup_window,omitempty"`
}

// MarshalJSON keeps the persisted zone readable by older workers. Owner-following
// intent is additive metadata; older releases run the UTC projection.
func (c ScheduleConfig) MarshalJSON() ([]byte, error) {
	type plain ScheduleConfig
	owner := c.Timezone == "owner"
	if owner {
		c.Timezone = "UTC"
	}
	return json.Marshal(struct {
		plain
		OwnerTimezone bool `json:"owner_timezone,omitempty"`
	}{plain(c), owner})
}

// UnmarshalJSON restores owner-following intent for workers that support it.
func (c *ScheduleConfig) UnmarshalJSON(data []byte) error {
	type plain ScheduleConfig
	var stored struct {
		plain
		OwnerTimezone bool `json:"owner_timezone,omitempty"`
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		return err
	}
	*c = ScheduleConfig(stored.plain)
	if stored.OwnerTimezone {
		c.Timezone = "owner"
	}
	return nil
}

// OwnSchedule is an activation's own cron, interval and time zone, which
// replace the declared ones. Its Timezone is never empty, and "owner" is
// stored as written: only a release that knows OwnSchedule reads it.
type OwnSchedule struct {
	Cron     []string `json:"cron,omitempty"`
	Interval string   `json:"interval,omitempty"`
	Timezone string   `json:"timezone"`
}

// Over is declared as it runs with s in place of its times and zone. Overlap
// and the catch-up window stay the declaration's.
func (s OwnSchedule) Over(declared ScheduleConfig) ScheduleConfig {
	declared.Cron, declared.Interval, declared.Timezone = s.Cron, s.Interval, s.Timezone
	return declared
}

// ScheduleConfig is the schedule a schedule trigger runs on: its Config (for
// an activation, the declaration's) with its own schedule over it. Every
// reader of a trigger's schedule goes through it.
func (t *Trigger) ScheduleConfig() (ScheduleConfig, error) {
	var cfg ScheduleConfig
	if len(t.Config) > 0 {
		if err := json.Unmarshal(t.Config, &cfg); err != nil {
			return cfg, err
		}
	}
	if t.OwnSchedule != nil {
		cfg = t.OwnSchedule.Over(cfg)
	}
	return cfg, nil
}

// Schedule overlap policies.
const (
	ScheduleOverlapSkip  = "skip"
	ScheduleOverlapAllow = "allow"
)

// TriggerPayloadSeedMessageID is the Payload key under which a launch records
// the id of the user message it seeded the chat with, "" when it seeded none.
// The launcher always writes it, after the source's own payload, so no source
// can supply it; an event without the key was recorded before launches wrote
// it. See store.PromptedFromOutside.
const TriggerPayloadSeedMessageID = "seed_message_id"

// TriggerEvent is one firing.
type TriggerEvent struct {
	ID            string
	TriggerID     *string // nil for ad hoc kinds (chat.start)
	UserID        string
	Kind          TriggerEventKind
	DedupeKey     string // unique within Kind
	OccurredAt    time.Time
	Payload       map[string]any
	Outcome       TriggerEventOutcome
	OutcomeDetail string
	ChatID        *string // the chat this firing launched, when it launched one
	CreatedAt     time.Time
	// CapacityOrder is non-nil only for intentionally queued workflow triggers.
	// Such events have no delivery-age expiry. Scope survives activation deletion.
	CapacityOrder       *int64
	CapacityProjectID   *string
	CapacityWorkflowRef *string
	// CapacityKey is the rendered concurrency key under `waiting: latest`:
	// enrolling an event with one supersedes the older waiting events of the
	// same key. Nil is FIFO (or a key that could not be rendered): the event
	// supersedes nothing and nothing supersedes it.
	CapacityKey *string
	// CapacityRunningKey is the rendered concurrency key under
	// max_running_per_key: the group whose running runs are capped. Nil when
	// the workflow caps no key, or the key could not be rendered (the event
	// then counts only against the workflow-wide cap).
	CapacityRunningKey *string
	// CapacityPriority is the evaluated concurrency.priority, fixed when the
	// event enrolls: waiting events are admitted highest first, then by
	// CapacityOrder. Nil is 0. Waiting raises it in the order, never here,
	// under concurrency.max_aged_priority.
	CapacityPriority *int64
	// PlacementPriority is the placement priority this firing was resolved
	// to, once: a FireTrigger request's own at creation, else the
	// trigger's, else the workflow's placement.priority. Nil until the
	// firing first needed it.
	PlacementPriority *int32
	// PlacementDisk is the disk this firing's workflow asks of a pool member
	// (placement.min_free_disk, disk_per_run), as its last fire resolved it.
	// Nil when the workflow asks for none.
	PlacementDisk *PlacementDisk
	// RunStatus is how the run this firing launched ended — one of the
	// TriggerRun* values — recorded when that run, the one the trigger itself
	// fired, reaches a terminal status. Empty while it is still going, and for
	// a firing that launched no unattended run. A person can keep a launched
	// chat going with turns of their own; the trigger's health, streak and
	// overlap rules are about its own run, so they read this, not the chat.
	RunStatus string
	// RunOutcome is that run's Workflow.RunOutcome (a RunOutcome* value),
	// recorded with RunStatus. It is what tells a run that completed cleanly
	// from one that completed only because its failure path ran. Empty
	// wherever RunStatus is, for a cancelled run, and on a firing recorded
	// before it existed.
	RunOutcome string
	// Sender is who or what the event came from, as the source authenticated
	// it: set once at intake and never from the payload. Nil for a start a
	// person made themselves (a chat, a builder test).
	Sender *TriggerSender
	// Origin says whether Reliant caused this event, and which run did: set once
	// at intake from the write ledger (see TriggerOrigin). Nil for an event no
	// enricher looked at; readers treat nil as "not caused by Reliant".
	Origin *TriggerOrigin
	// Definition is which workflow definition the firing resolved: the file,
	// its version and where it was synced from, read when the firing was
	// decided. Nil for a firing recorded without one (an ad hoc start, or a
	// firing recorded before definitions were).
	Definition *TriggerEventDefinition
}

// TriggerEventDefinition is the workflow definition one firing resolved, so
// "which version of which file did this run, from which machine and commit?"
// has an answer after the file has changed again.
type TriggerEventDefinition struct {
	// Workflow is the ref the trigger names.
	Workflow string `json:"workflow"`
	// Source is where it resolved: "builtin", "user" (the owner's account
	// workflow) or "project" (a synced .reliant/workflows file); "" when it
	// did not resolve at all.
	Source string `json:"source,omitempty"`
	// Path is the project file, relative to the project root, for a project
	// workflow; empty otherwise.
	Path string `json:"path,omitempty"`
	// DaemonID and Machine are the machine whose synced copy of Path was
	// read (Machine is its display name); empty when no one machine's copy
	// can be named.
	DaemonID string `json:"daemon_id,omitempty"`
	Machine  string `json:"machine,omitempty"`
	// Repo, Branch, Commit and Dirty are the git state of the checkout the
	// file was synced from (config.SyncedRepoState); empty when the machine
	// reported none.
	Repo   string `json:"repo,omitempty"`
	Branch string `json:"branch,omitempty"`
	Commit string `json:"commit,omitempty"`
	Dirty  bool   `json:"dirty,omitempty"`
	// ContentHash is the hex SHA-256 of the definition's bytes: the version,
	// comparable with `sha256sum` of the file.
	ContentHash string `json:"content_hash,omitempty"`
	// Error is why this definition cannot run (it does not parse, or does not
	// validate, or does not resolve); empty when it can.
	Error string `json:"error,omitempty"`
	// CatalogPin is the catalog snapshot (catalogpin.Service.PinProjectCatalog) the
	// firing read this definition in and launched its run on: the run loads
	// exactly this version, whatever was synced after. Empty when the firing
	// read the live catalog.
	CatalogPin string `json:"catalog_pin,omitempty"`
}

// Broken reports a definition that resolved to one version of one file which
// cannot run as written. A firing against it is refused, never run from some
// other version.
func (d *TriggerEventDefinition) Broken() bool {
	return d != nil && d.Error != "" && d.Path != "" && d.ContentHash != ""
}

// Describe is the definition for display: "machine cicd at
// .reliant/workflows/nightly.yaml @ main 1a2b3c4, clean (sha256 9f86d081884c)".
func (d *TriggerEventDefinition) Describe() string {
	if d == nil {
		return ""
	}
	var b strings.Builder
	switch {
	case d.Path != "":
		if d.Machine != "" {
			b.WriteString("machine " + d.Machine + " at ")
		}
		b.WriteString(d.Path)
	case d.Source == "builtin":
		b.WriteString("builtin workflow " + d.Workflow)
	case d.Source == "user":
		b.WriteString("your account workflow " + strconv.Quote(d.Workflow))
	default:
		b.WriteString("workflow " + strconv.Quote(d.Workflow))
	}
	if d.Commit != "" || d.Branch != "" {
		branch := d.Branch
		if branch == "" {
			branch = "detached HEAD"
		}
		b.WriteString(" @ " + branch)
		if d.Commit != "" {
			b.WriteString(" " + shortHash(d.Commit, 7))
		}
		if d.Dirty {
			b.WriteString(", uncommitted changes")
		} else {
			b.WriteString(", clean")
		}
	}
	if d.ContentHash != "" {
		b.WriteString(" (sha256 " + shortHash(d.ContentHash, 12) + ")")
	}
	return b.String()
}

func shortHash(h string, n int) string {
	if len(h) > n {
		return h[:n]
	}
	return h
}

// TriggerSenderKind is what kind of party sent the event that fired a
// trigger. It is trigger.sender.kind.
type TriggerSenderKind string

// The sender kinds. A test in frontends/web/ mirrors this list.
const (
	TriggerSenderKindSlack  TriggerSenderKind = "slack"
	TriggerSenderKindGitHub TriggerSenderKind = "github"
	// TriggerSenderKindLinear is a Linear actor: id is their Linear user id
	// (per workspace), verified only for a person, not an app.
	TriggerSenderKindLinear   TriggerSenderKind = "linear"
	TriggerSenderKindEmail    TriggerSenderKind = "email"
	TriggerSenderKindSMS      TriggerSenderKind = "sms"
	TriggerSenderKindWebhook  TriggerSenderKind = "webhook"
	TriggerSenderKindWorkflow TriggerSenderKind = "workflow"
	TriggerSenderKindSchedule TriggerSenderKind = "schedule"
	// TriggerSenderKindUser is a Reliant user acting directly: "Run now".
	TriggerSenderKindUser TriggerSenderKind = "user"
)

// TriggerSender is the normalized sender of a trigger event: trigger.sender.
//
// Each source sets it at intake from what IT authenticated, never from a field
// the sender controls when a verified one exists. Verified says the source
// attests ID: a signed Slack or GitHub delivery, a Gmail message whose DMARC
// passed, a webhook caller holding the token. An unverified sender (an SMS
// From, a spoofable email From) is still recorded, so a filter can read it,
// but an allowlist must require verified to mean anything.
type TriggerSender struct {
	Kind TriggerSenderKind `json:"kind"`
	// ID is the provider's own stable identifier for the sender: a Slack
	// user id, a GitHub user id (the number, as a string — never the login,
	// which can be renamed and reclaimed), an email address, an E.164 number,
	// a trigger id.
	ID string `json:"id"`
	// DisplayName is for people; never authorize on it.
	DisplayName string `json:"display_name,omitempty"`
	Verified    bool   `json:"verified"`
}

// How a trigger's own run ended (TriggerEvent.RunStatus).
const (
	TriggerRunCompleted = "completed"
	TriggerRunFailed    = "failed"
	TriggerRunCancelled = "cancelled"
)

// TriggerEventRun is the run a launched firing started, as the firing's
// reader sees it now. DisplayState is derived in SQL by the same table as
// RunListItem.DisplayState.
type TriggerEventRun struct {
	ChatID       string
	Title        string
	DisplayState RunDisplayState
	RootStatus   WorkflowStatus
}

// TriggerEventWithRun is a firing with its run. Run is nil unless the firing
// launched a chat that still exists.
type TriggerEventWithRun struct {
	Event *TriggerEvent
	Run   *TriggerEventRun
}

// TriggerEventCursor is a keyset position in a trigger's firing list, which is
// ordered by (OccurredAt, ID) descending.
type TriggerEventCursor struct {
	OccurredAt time.Time
	ID         string
}

// TriggerEventFilters narrows ListTriggerEvents. UserID and TriggerID are both
// mandatory; UserID is the only scoping and is never taken from a request.
// Empty Outcomes means every outcome.
type TriggerEventFilters struct {
	UserID    string
	TriggerID string
	Outcomes  []TriggerEventOutcome
	After     *TriggerEventCursor
	Limit     int
	// Replayable leaves out the firings whose run's chat was deleted: what
	// they held of it is gone, so there is nothing to run again.
	Replayable bool
}

// TriggerProjection is what an activation caches of its declaration, for
// routing and the schedule syncer.
type TriggerProjection struct {
	Config json.RawMessage
	Filter string
}

// TriggerUpgrade moves an activation from a deprecated declared trigger onto
// the one that replaces it (WorkflowTrigger.replaced_by), in place: the row
// keeps its id, owner, project, machine, history and enabled state, and
// takes the replacement's name, kind, projection, connection and the params
// it needs. See triggers.Upgrader.
type TriggerUpgrade struct {
	// ExpectedUpdatedAt is the activation snapshot used to plan this move.
	ExpectedUpdatedAt time.Time
	WorkflowTrigger   string
	Kind              TriggerKind
	Projection        TriggerProjection
	// ConnectionID is the connection an integration replacement listens
	// through; "" for another kind (the row's is cleared).
	ConnectionID string
	Params       map[string]any
}

// TriggerFilters narrows ListTriggers. UserID is required: the unscoped
// listing is ListAllTriggers.
type TriggerFilters struct {
	UserID    string
	ProjectID *string
	// Org narrows the list to one organization; nil lists every trigger
	// UserID owns (every client before orgs).
	Org *OrgScope
}

// OriginConfidence is how sure Reliant is that it caused an event.
type OriginConfidence string

const (
	// OriginExact: the event's own object id is one a ledger entry recorded as
	// created or touched by a run.
	OriginExact OriginConfidence = "exact"
	// OriginIntent: no id matched, but the event matches a recent ledger entry
	// on target, action and content (a body digest, a label, a head sha).
	OriginIntent OriginConfidence = "intent"
	// OriginApp: the event came from Reliant's own GitHub App (its bot, or an
	// object created through it), but no ledger entry says which run.
	OriginApp OriginConfidence = "app"
	// OriginClaimed: the event carries a Reliant-Run trailer. Anyone can write
	// one, so a claim may only ever SUPPRESS an event, never authorize one.
	OriginClaimed OriginConfidence = "claimed"
	// OriginNone: nothing says Reliant caused it.
	OriginNone OriginConfidence = "none"
)

// The people an event can be attributed to (trigger.origin.actor).
const (
	// OriginActorApp is Reliant's own app identity.
	OriginActorApp = "app"
	// OriginActorOwner is the person who owns the run that wrote.
	OriginActorOwner = "owner"
	// OriginActorUnknown is anyone else, or nobody.
	OriginActorUnknown = "unknown"
)

// TriggerOrigin is trigger.origin: whether Reliant caused an event and which
// run did, resolved at intake against the write ledger.
//
// The run that wrote is shown only to the trigger of the SAME owner: one event
// fans out to many users' triggers, and a stranger's trigger learns that
// Reliant caused it (CausedByReliant, Foreign) and nothing about whose run.
type TriggerOrigin struct {
	CausedByReliant bool             `json:"caused_by_reliant"`
	Confidence      OriginConfidence `json:"confidence"`
	// RunID is the chat of the run that wrote; Workflow its root workflow;
	// TriggerName the declared trigger that launched it.
	RunID       string `json:"run_id,omitempty"`
	Workflow    string `json:"workflow,omitempty"`
	TriggerName string `json:"trigger_name,omitempty"`
	// SameWorkflow: the run that wrote is a run of the very workflow this
	// trigger belongs to, for the same owner.
	SameWorkflow bool `json:"same_workflow"`
	// Actor is who the write was made as: OriginActorApp, OriginActorOwner or
	// OriginActorUnknown.
	Actor string `json:"actor,omitempty"`
	// Foreign: Reliant caused it, but the run belongs to someone else, so its
	// details are withheld.
	Foreign bool `json:"foreign,omitempty"`
	// Lineage is the chain of integration-event hops that led to the run that
	// wrote, root first; LineageDepth is its length.
	Lineage []OriginLink `json:"lineage,omitempty"`
	// Depth is the number of hops that led to the run that wrote, kept even when
	// Lineage is withheld (Foreign), so the loop cap still counts them.
	Depth int `json:"depth,omitempty"`
	// WriteID is the ledger entry that matched.
	WriteID string `json:"write_id,omitempty"`
}

// OriginLink is one hop of a lineage: Trigger fired because SourceRun wrote.
type OriginLink struct {
	TriggerID   string `json:"trigger_id"`
	SourceRunID string `json:"source_run_id,omitempty"`
}

// LineageDepth is how many hops led to the run that wrote.
func (o *TriggerOrigin) LineageDepth() int {
	if o == nil {
		return 0
	}
	if o.Depth > len(o.Lineage) {
		return o.Depth
	}
	return len(o.Lineage)
}
