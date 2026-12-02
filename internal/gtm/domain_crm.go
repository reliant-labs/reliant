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
	// ErrCRMSetupUnavailable is a connector setup on a server that cannot
	// call a CRM (no CRMActions: only the agent's worker can) (Unavailable).
	ErrCRMSetupUnavailable = svcerr.Unavailable("setting up a CRM connector is unavailable here")
	// ErrCRMNoSetup is a setup of a connector whose mapping has no setup
	// block (FailedPrecondition).
	ErrCRMNoSetup = svcerr.FailedPrecondition("this CRM connector has no setup block (mapping_json.setup); a person adds one in GTM settings")
	// ErrCRMNotConnected is a setup whose run's owner has no usable saved
	// connection for the setup's integration (FailedPrecondition).
	ErrCRMNotConnected = svcerr.FailedPrecondition("you have no usable connection for the CRM's integration: save its API key in Settings > Connections first")
	// ErrCRMNotRunOwner is a setup whose run is not the acting user's, in
	// the acting org (PermissionDenied). Nothing was called.
	ErrCRMNotRunOwner = svcerr.PermissionDenied("the run this CRM setup would run in is not yours in this organization; nothing was called")
	// ErrCRMRefused is a setup call the CRM refused (FailedPrecondition);
	// a *CRMRefusalError says how.
	ErrCRMRefused = svcerr.FailedPrecondition("the CRM refused the connector's setup")
)

// CRMRefusalError is a setup call the CRM refused, worded by the
// integration manifest's error rules (internal/integrations/catalog: the
// wording an agent sees for any integration action's refusal, the
// credential scrubbed out). It wraps ErrCRMRefused.
type CRMRefusalError struct{ Detail string }

func (e *CRMRefusalError) Error() string        { return ErrCRMRefused.Error() + ": " + e.Detail }
func (e *CRMRefusalError) Unwrap() error        { return ErrCRMRefused }
func (e *CRMRefusalError) CallerDetail() string { return e.Detail }

// CRMCall is one tool call rendered from a connector's mapping.
type CRMCall struct {
	Tool      string
	Arguments json.RawMessage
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

// SetupCrmConnectorInput is the input to Service.SetupCrmConnector:
// ConnectorID "" is the enabled connector when it has a setup block, else
// the org's one connector with one.
type SetupCrmConnectorInput struct {
	ConnectorID string
}

// CRMSetupResult is what a setup did: the stages it created, those the CRM
// had, those it has archived (never recreated: a person restores one in
// the CRM), and the owner it found.
type CRMSetupResult struct {
	Connector                  CRMConnector
	Created, Present, Archived []string
	OwnerEmail, OwnerMemberID  string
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
	// that do. More is set when more ready rows follow; no page token.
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
