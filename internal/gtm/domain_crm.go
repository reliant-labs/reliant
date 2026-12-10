// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"encoding/json"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// The CRM sync's domain (crm.go): the outbox, the connectors that say how
// the org's CRM is called, and the org's GTM settings.

// CRMOutboxKind is what an outbox row mirrors (the proto enum's names).
type CRMOutboxKind string

const (
	CRMContactUpsert CRMOutboxKind = "GTM_CRM_OUTBOX_KIND_CONTACT_UPSERT"
	CRMAccountUpsert CRMOutboxKind = "GTM_CRM_OUTBOX_KIND_ACCOUNT_UPSERT"
	CRMEmailSent     CRMOutboxKind = "GTM_CRM_OUTBOX_KIND_ACTIVITY_EMAIL_SENT"
	CRMReply         CRMOutboxKind = "GTM_CRM_OUTBOX_KIND_ACTIVITY_REPLY"
	CRMStageChange   CRMOutboxKind = "GTM_CRM_OUTBOX_KIND_STAGE_CHANGE"
)

// CRMOutboxKinds are the kinds, in proto order.
var CRMOutboxKinds = []CRMOutboxKind{CRMContactUpsert, CRMAccountUpsert, CRMEmailSent, CRMReply, CRMStageChange}

// CRMOutboxStatus is where a row is in the sync.
type CRMOutboxStatus string

const (
	CRMPending CRMOutboxStatus = "GTM_CRM_OUTBOX_STATUS_PENDING"
	CRMDone    CRMOutboxStatus = "GTM_CRM_OUTBOX_STATUS_DONE"
	CRMFailed  CRMOutboxStatus = "GTM_CRM_OUTBOX_STATUS_FAILED"
	CRMSkipped CRMOutboxStatus = "GTM_CRM_OUTBOX_STATUS_SKIPPED"
)

// CRMConnectorKind is how the CRM is reached.
type CRMConnectorKind string

const (
	CRMConnectorMCP         CRMConnectorKind = "GTM_CRM_CONNECTOR_KIND_MCP"
	CRMConnectorIntegration CRMConnectorKind = "GTM_CRM_CONNECTOR_KIND_INTEGRATION"
)

// CRMConnectorSource is where a connector came from.
type CRMConnectorSource string

const (
	CRMConnectorSeed   CRMConnectorSource = "GTM_CRM_CONNECTOR_SOURCE_SEED"
	CRMConnectorPerson CRMConnectorSource = "GTM_CRM_CONNECTOR_SOURCE_PERSON"
)

// The sync's limits.
const (
	// DefaultCRMOutboxPage and MaxCRMOutboxPage bound a ListCrmOutbox page.
	DefaultCRMOutboxPage = 50
	MaxCRMOutboxPage     = 100
	// MaxCRMAttempts is how many failed attempts leave a row PENDING; the
	// last one settles it FAILED.
	MaxCRMAttempts = 5
	// maxCRMOutboxScan bounds how many PENDING rows one ReadyOnly read
	// passes over; maxCRMDependents how many rows an upsert's settlement
	// settles or puts back with it.
	maxCRMOutboxScan = 2000
	maxCRMDependents = 1000
	// MaxCRMConnectors bounds an org's connectors.
	MaxCRMConnectors = 20
	// MaxCRMInstructionsLen bounds a connector's instructions.
	MaxCRMInstructionsLen = 20000
	maxCRMErrorLen        = 2000
	maxCRMRefLen          = 200
	maxCRMConnectorName   = 100
)

var (
	// ErrCRMAlreadySettled is an acknowledgement of a row already settled
	// otherwise (FailedPrecondition).
	ErrCRMAlreadySettled = svcerr.FailedPrecondition("this outbox row is already settled with another status or CRM record; a person can put a FAILED or SKIPPED row back with RetryCrmSync")
	// ErrCRMNotRetryable is a retry of a row that is PENDING or DONE
	// (FailedPrecondition).
	ErrCRMNotRetryable = svcerr.FailedPrecondition("only a FAILED or SKIPPED outbox row can be retried")
	// ErrCRMConnectorExists is a connector name the org holds
	// (AlreadyExists).
	ErrCRMConnectorExists = svcerr.AlreadyExists("a CRM connector with this name already exists")
	// ErrTooManyCRMConnectors is a connector past MaxCRMConnectors
	// (ResourceExhausted).
	ErrTooManyCRMConnectors = svcerr.ResourceExhausted("the org has as many CRM connectors as it may")
	// ErrCRMNoSetup is a setup of a connector whose mapping has no setup
	// block, or no enabled connector to set up (FailedPrecondition).
	ErrCRMNoSetup = svcerr.FailedPrecondition("the enabled CRM connector has no setup block (mapping_json.setup), or no connector is enabled; a person enables an HTTP connector with one in GTM settings")
	// ErrCRMOwnerUnset is a setup with no owner_email: the CRM sync
	// workflow's input (InvalidArgument).
	ErrCRMOwnerUnset = svcerr.InvalidArgument("the deals' owner is not set: a person sets the gtm-crm-sync workflow's owner_email input to the CRM member who owns the deals GTM creates")
	// ErrCRMConnectionUnset is a setup of a workflow whose crm_connection
	// input is empty (FailedPrecondition).
	ErrCRMConnectionUnset = svcerr.FailedPrecondition("no CRM connection chosen: a person sets the gtm-crm-sync workflow's crm_connection input to the id of the org's Attio connection shown in Settings → Connections")
	// ErrCRMConnectionNotFound is a setup whose crm_connection is no HTTP
	// connection the workflow's owner may use: missing, another org's or
	// user's, or of another integration (FailedPrecondition). The resolver
	// answers all of those alike, so this does too.
	ErrCRMConnectionNotFound = svcerr.FailedPrecondition("connection not found: the gtm-crm-sync workflow's crm_connection input names no HTTP connection this workflow's owner may use; a person copies the id from Settings → Connections")
	// ErrCRMConnectionNotGranted is a setup whose connection exists but is
	// not granted to the workflow yet (FailedPrecondition).
	ErrCRMConnectionNotGranted = svcerr.FailedPrecondition("not granted yet: ask an org admin to approve the request in Settings → Connections")
	// ErrCRMIntegrationNotAllowed is a setup in an org whose policy does not
	// allow the HTTP integration (FailedPrecondition).
	ErrCRMIntegrationNotAllowed = svcerr.FailedPrecondition("your organization's policy does not allow the HTTP integration: an org admin changes it in the organization's settings")
	// ErrCRMConnectionUnusable is a setup whose connection exists but cannot
	// be used now, for example because it was revoked (FailedPrecondition).
	ErrCRMConnectionUnusable = svcerr.FailedPrecondition("the CRM connection cannot be used now: a person checks it in Settings → Connections")
	// ErrCRMOwnerNotFound is a setup whose owner_email is no active member
	// of the CRM workspace (FailedPrecondition).
	ErrCRMOwnerNotFound = svcerr.FailedPrecondition("the CRM workspace has no active member with the workflow's owner_email; a person invites them in the CRM, or changes the gtm-crm-sync workflow's owner_email input")
	// ErrCRMSetupIncomplete is a setup recorded while a stage it needs is
	// still missing or archived in the CRM (FailedPrecondition).
	ErrCRMSetupIncomplete = svcerr.FailedPrecondition("the CRM still lacks a deal stage the connector's stage map names (missing, or archived: a person restores an archived one in the CRM)")
	// ErrCRMNotHTTPStage is a stage resolution of a row that is no deal
	// stage, or with a connector that maps none over HTTP
	// (FailedPrecondition).
	ErrCRMNotHTTPStage = svcerr.FailedPrecondition("only a PENDING deal stage row of an HTTP connector (deal_stage.http) is resolved")
)

// CRMCall is one call rendered from a connector's mapping: a tool call
// (Tool, Arguments: an MCP connector's), or a request to the CRM's API
// (Method, a Path relative to its origin, Body, and IDPath, where the
// response holds the record's id: an HTTP connector's).
type CRMCall struct {
	Tool      string
	Arguments json.RawMessage
	Method    string
	Path      string
	Body      json.RawMessage
	IDPath    string
}

// CRMRendered is what the sync does with a row: exactly one of Call (after
// ReadCall for a deal stage), InstructionsMD, SkipReason or WaitingOn.
type CRMRendered struct {
	Verb           string
	Call           *CRMCall
	ReadCall       *CRMCall
	CRMStage       string
	InstructionsMD string
	SkipReason     string
	WaitingOn      string
	// CRMStageFrom is the stage the from-status maps to, the stage GTM set
	// last ("" none); CRMOwner the deals' owner's CRM id the setup found.
	// Deal stage rows only.
	CRMStageFrom string
	CRMOwner     string
}

// CRMOutboxRow is one event to mirror in the CRM.
type CRMOutboxRow struct {
	ID, OrgID                                string
	Kind                                     CRMOutboxKind
	Status                                   CRMOutboxStatus
	ContactID, AccountID, ItemID, CampaignID string
	Payload                                  json.RawMessage
	Attempts                                 int32
	LastError, CRMSystem, CRMRef             string
	CreatedAt                                time.Time
	DoneAt                                   *time.Time
	// Rendered is set for a PENDING row read with a connector enabled.
	Rendered *CRMRendered
}

// CRMConnector is how the org's CRM is called.
type CRMConnector struct {
	ID, OrgID, Name      string
	Kind                 CRMConnectorKind
	ServerOrIntegration  string
	CRMSystem            string
	MappingJSON          string
	InstructionsMD       string
	Enabled              bool
	Source               CRMConnectorSource
	Revision             int32
	UpdatedBy            string
	CreatedAt, UpdatedAt time.Time
	// SetupStateJSON is what the connector's setup found and made in the
	// CRM (CRMSetupState as JSON); "{}" before it ran.
	SetupStateJSON string
}

// CRMSetupState is what a connector's setup found and made in the CRM
// (gtm_crm_connectors.setup_state): the deals' owner and the stages' ids.
type CRMSetupState struct {
	OwnerEmail    string `json:"owner_email,omitempty"`
	OwnerMemberID string `json:"owner_member_id,omitempty"`
	// Stages are the CRM's status ids by stage title, for the stage map's
	// values the CRM has (and has not archived).
	Stages  map[string]string `json:"stages,omitempty"`
	SetupAt *time.Time        `json:"setup_at,omitempty"`
}

// PlanCrmSetupInput is the input to Service.PlanCrmSetup: the deals'
// owner's email (the workflow's owner_email input), and the CRM's answers
// to the setup's reads (none: only say whether a setup is needed).
type PlanCrmSetupInput struct {
	OwnerEmail string
	// CRMConnection is the workflow's crm_connection input. nil means the
	// workflow does not pass one (a copy tailored before the CRM sync sent
	// through a connection): it is not checked. "" is no connection chosen.
	CRMConnection *string
	// RunID is the run the call is made in (its chat or thread). The
	// connection is checked for that run, by the rule its requests will meet:
	// the run's owner and org, not the chat's.
	RunID             string
	Statuses, Members json.RawMessage
}

// CRMSetupPlan is PlanCrmSetup's answer. Without the reads: Needed, and
// the reads to make (StatusesPath, MembersPath, relative to the CRM's API
// origin). With them: the stages to create (Create), the owner found, the
// stages the CRM has archived (never recreated), and Recorded when nothing
// was left to create, so the setup's state was written.
type CRMSetupPlan struct {
	ConnectorID               string
	Needed                    bool
	StatusesPath, MembersPath string
	Create                    []CRMCall
	Present, Archived         []string
	OwnerMemberID             string
	Recorded                  bool
}

// ResolveCrmStageInput is the input to Service.ResolveCrmStage: a deal
// stage row and the CRM's answer to its read (or the read's error).
type ResolveCrmStageInput struct {
	ID       string
	Response json.RawMessage
	Error    string
}

// CRMStageResolution is what GTM decided for a deal stage row: Call, the
// write to make, then acknowledge with its response; or the row settled
// (Settled: DONE when the deal is at the stage already, SKIPPED when a
// person set its stage or there is nothing to close, with Reason).
type CRMStageResolution struct {
	Row     CRMOutboxRow
	Call    *CRMCall
	Settled bool
	Reason  string
}

// Settings are the org's GTM settings. Revision 0 is the defaults.
type Settings struct {
	OrgID string
	// CRMIncludeBodies puts the org's outbound emails' bodies in the CRM
	// outbox payload (cut to 8000 bytes). Replies' bodies never go.
	CRMIncludeBodies bool
	Revision         int32
	UpdatedBy        string
	UpdatedAt        time.Time
}

// ListCrmOutboxInput is the input to Service.ListCrmOutbox. Status ""
// is PENDING.
type ListCrmOutboxInput struct {
	Status    CRMOutboxStatus
	PageSize  int
	PageToken string
	// ReadyOnly (PENDING, no page token; what the sync reads) lists only
	// rows the sync can act on now: the oldest PageSize rows that do not
	// wait on a CRM record id, passing over (and counting, Waiting) those
	// that do. A record's upserts, like a contact's deal stage rows, come
	// one per read, the oldest, so the rows of a read can be made side by
	// side. More is set when more ready rows follow; no page token.
	ReadyOnly bool
}

// ListCrmOutboxResult is a page of rows, oldest first, and the connector
// they were rendered with (nil: none enabled). Waiting and More are
// ReadyOnly's.
type ListCrmOutboxResult struct {
	Rows          []CRMOutboxRow
	NextPageToken string
	Connector     *CRMConnector
	Waiting       int
	More          bool
}

// AckCrmSyncInput is the input to Service.AckCrmSync.
type AckCrmSyncInput struct {
	ID     string
	Status CRMOutboxStatus
	// CRMSystem "" is the enabled connector's.
	CRMSystem, CRMRef, Error string
	// Response is the CRM's answer to an HTTP connector's call (DONE with
	// no CRMRef): the record's id is read at the call's id_path.
	Response json.RawMessage
}

// AckCrmSyncResult is the row as settled; AlreadySettled when the
// acknowledgement repeated one and nothing was written.
type AckCrmSyncResult struct {
	Row            CRMOutboxRow
	AlreadySettled bool
	// Note is for the agent to pass on: e.g. a CRM id the record holds
	// already, kept instead of the acknowledged one.
	Note string
}

// RetryCrmSyncInput is the input to Service.RetryCrmSync.
type RetryCrmSyncInput struct{ ID string }

// UpsertCrmConnectorInput is the input to Service.UpsertCrmConnector: ID ""
// creates one (ExpectedRevision 0).
type UpsertCrmConnectorInput struct {
	ID                  string
	ExpectedRevision    int32
	Name                string
	Kind                CRMConnectorKind
	ServerOrIntegration string
	CRMSystem           string
	MappingJSON         string
	InstructionsMD      string
	Enabled             bool
}

// TestCrmConnectorInput is the input to Service.TestCrmConnector.
type TestCrmConnectorInput struct {
	MappingJSON, InstructionsMD string
}

// CRMTestResult is one sample row rendered.
type CRMTestResult struct {
	Kind     CRMOutboxKind
	Payload  json.RawMessage
	Rendered CRMRendered
}

// TestCrmConnectorResult is every kind's sample rendered, or why the
// mapping is invalid.
type TestCrmConnectorResult struct {
	Results      []CRMTestResult
	MappingError string
}

// UpdateGtmSettingsInput is the input to Service.UpdateGtmSettings.
type UpdateGtmSettingsInput struct {
	ExpectedRevision int32
	CRMIncludeBodies bool
}

// CRMPayload is an outbox row's event: structured and minimal. Item.Body
// is set only for an outbound email when the org opted in
// (Settings.CRMIncludeBodies); a reply's never.
type CRMPayload struct {
	Event    string              `json:"event"`
	At       time.Time           `json:"at"`
	Contact  *CRMContactPayload  `json:"contact,omitempty"`
	Account  *CRMAccountPayload  `json:"account,omitempty"`
	Campaign *CRMCampaignPayload `json:"campaign,omitempty"`
	Item     *CRMItemPayload     `json:"item,omitempty"`
	Stage    *CRMStagePayload    `json:"stage,omitempty"`
}

// CRMContactPayload is a contact as synced.
type CRMContactPayload struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Email       string `json:"email,omitempty"`
	Title       string `json:"title,omitempty"`
	LinkedInURL string `json:"linkedin_url,omitempty"`
	Segment     string `json:"segment,omitempty"`
	AccountID   string `json:"account_id,omitempty"`
}

// CRMAccountPayload is an account as synced.
type CRMAccountPayload struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	Domain  string `json:"domain,omitempty"`
	Website string `json:"website,omitempty"`
}

// CRMCampaignPayload names the campaign an event happened in.
type CRMCampaignPayload struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// CRMItemPayload is an email sent or a reply to it.
type CRMItemPayload struct {
	ID        string    `json:"id"`
	Subject   string    `json:"subject,omitempty"`
	To        []string  `json:"to,omitempty"`
	From      string    `json:"from,omitempty"`
	At        time.Time `json:"at"`
	Direction string    `json:"direction"`
	Body      string    `json:"body,omitempty"`
}

// CRMStagePayload is a contact's move in a campaign.
type CRMStagePayload struct {
	Status string `json:"status"`
	From   string `json:"from,omitempty"`
}
