package obsbackend

// The written half of an env's status page: the control plane's
// StatusService (control-plane proto/services/status/v1/status.proto), by
// procedure name with locally declared protojson shapes, like
// cloud_issues.go. Forge only DRAFTS here: publishing a status update needs a
// person in a browser session of the Reliant console (the control plane
// refuses any CLI credential, reason "console_session_required"), so the
// publish, override and hide procedures are not called.
//
// Every procedure refuses an env whose current release declares no
// forge.StatusPage (NotFound, reason "status_page_not_declared"): a status
// page is opt-in.

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
)

const (
	procListStatusIncidents  = "controlplane.v1.StatusService/ListStatusIncidents"
	procCreateStatusIncident = "controlplane.v1.StatusService/CreateStatusIncident"
	procDraftStatusUpdate    = "controlplane.v1.StatusService/DraftStatusUpdate"

	// MaxStatusPageSize is the most incidents one ListStatusIncidents page
	// returns.
	MaxStatusPageSize = 200

	// ReasonStatusPageNotDeclared is the refusal of an env whose current
	// release declares no forge.StatusPage.
	ReasonStatusPageNotDeclared = "status_page_not_declared"
	// ReasonStatusRevisionConflict is the refusal of a write whose incident
	// changed since the revision the write named was read.
	ReasonStatusRevisionConflict = "status_revision_conflict"
)

// The incident impacts and statuses, as forge spells them: the proto enum
// names lower-cased without their prefix.
var (
	StatusImpacts = []string{"minor", "major", "critical"}
	// StatusSteps are the statuses an update announces, in lifecycle order.
	StatusSteps = []string{"investigating", "identified", "monitoring", "resolved"}
)

const (
	impactEnumPrefix = "STATUS_INCIDENT_IMPACT_"
	statusEnumPrefix = "STATUS_INCIDENT_STATUS_"
	stateEnumPrefix  = "STATUS_UPDATE_STATE_"
	compEnumPrefix   = "STATUS_COMPONENT_STATE_"
)

// StatusIncident is one status incident of an env, with every update.
type StatusIncident struct {
	ID    string
	EnvID string
	Title string
	// Impact is minor, major or critical.
	Impact string
	// Status is the newest published update's step (investigating,
	// identified, monitoring, resolved); "" while nothing is published: the
	// incident is a draft.
	Status     string
	Components []StatusIncidentComponent
	StartedAt  time.Time
	// ResolvedAt is set exactly when Status is resolved.
	ResolvedAt time.Time
	// PublishedAt is when its first update was published; zero while a draft.
	PublishedAt time.Time
	// Public reports whether the public page shows it.
	Public bool
	// Updates are every update, oldest first, drafts included.
	Updates  []StatusUpdate
	Revision int64
	// CreatedByKind is "person" or "agent".
	CreatedByKind    string
	CreatedAt        time.Time
	UpdatedAt        time.Time
	AlertFingerprint string
}

// StatusIncidentComponent is a component an incident affects, by id (the
// declared component's name slugged).
type StatusIncidentComponent struct {
	ID string
	// Override is a person's override of its state on this incident
	// (operational, degraded, outage); "" when none.
	Override string
}

// StatusUpdate is one update of a status incident.
type StatusUpdate struct {
	ID     string
	Status string
	Body   string
	// State is draft, published or discarded.
	State string
	// AuthorKind is "person" or "agent".
	AuthorKind  string
	AuthorEmail string
	CreatedAt   time.Time
	PublishedAt time.Time
	HiddenAt    time.Time
}

// PendingDrafts counts the incident's updates that are drafted and not yet
// published or discarded.
func (i StatusIncident) PendingDrafts() int {
	n := 0
	for _, u := range i.Updates {
		if u.State == "draft" {
			n++
		}
	}
	return n
}

// ListStatusIncidentsRequest pages through an env's status incidents.
type ListStatusIncidentsRequest struct {
	// IncludeResolved also lists resolved incidents.
	IncludeResolved bool
	// PageSize is 1..MaxStatusPageSize; 0 is the control plane's default (50).
	PageSize  int
	PageToken string
}

// ListStatusIncidentsResult is one page, newest started first.
type ListStatusIncidentsResult struct {
	Incidents     []StatusIncident
	NextPageToken string
}

// CreateStatusIncidentRequest drafts an incident and its first update.
type CreateStatusIncidentRequest struct {
	Title string
	// Impact is minor, major or critical.
	Impact string
	// Components are the affected components' ids, at least one.
	Components []string
	// StartedAt is when the problem began; zero is now.
	StartedAt time.Time
	// Status is the first update's step; "" is investigating. Never resolved.
	Status string
	Body   string
}

// DraftStatusUpdateRequest drafts a new update of an incident.
type DraftStatusUpdateRequest struct {
	IncidentID string
	// ExpectedRevision is the incident's revision the caller read.
	ExpectedRevision int64
	Status           string
	Body             string
}

// StatusDraftResult is an incident after a draft was written, and the
// drafted update's id.
type StatusDraftResult struct {
	Incident StatusIncident
	UpdateID string
}

// ListStatusIncidents implements StatusService.ListStatusIncidents.
func (c Cloud) ListStatusIncidents(ctx context.Context, req ListStatusIncidentsRequest) (ListStatusIncidentsResult, error) {
	in := struct {
		EnvironmentID   string `json:"environmentId"`
		IncludeResolved bool   `json:"includeResolved,omitempty"`
		PageSize        int    `json:"pageSize,omitempty"`
		PageToken       string `json:"pageToken,omitempty"`
	}{c.EnvID, req.IncludeResolved, req.PageSize, req.PageToken}
	var out struct {
		Incidents     []wireStatusIncident `json:"incidents"`
		NextPageToken string               `json:"nextPageToken"`
	}
	if err := c.callStatus(ctx, procListStatusIncidents, in, &out); err != nil {
		return ListStatusIncidentsResult{}, err
	}
	res := ListStatusIncidentsResult{NextPageToken: out.NextPageToken}
	for _, w := range out.Incidents {
		res.Incidents = append(res.Incidents, w.incident())
	}
	return res, nil
}

// CreateStatusIncident implements StatusService.CreateStatusIncident: a
// draft incident with its first update drafted. Nothing is public.
func (c Cloud) CreateStatusIncident(ctx context.Context, req CreateStatusIncidentRequest) (StatusDraftResult, error) {
	in := struct {
		EnvironmentID string     `json:"environmentId"`
		Title         string     `json:"title"`
		Impact        string     `json:"impact"`
		ComponentIDs  []string   `json:"componentIds"`
		StartedAt     *time.Time `json:"startedAt,omitempty"`
		Status        string     `json:"status,omitempty"`
		Body          string     `json:"body"`
	}{
		EnvironmentID: c.EnvID, Title: req.Title, Impact: statusEnumName(impactEnumPrefix, req.Impact),
		ComponentIDs: req.Components, Status: statusEnumName(statusEnumPrefix, req.Status), Body: req.Body,
	}
	if !req.StartedAt.IsZero() {
		t := req.StartedAt.UTC()
		in.StartedAt = &t
	}
	var out struct {
		Incident wireStatusIncident `json:"incident"`
		UpdateID string             `json:"updateId"`
	}
	if err := c.callStatus(ctx, procCreateStatusIncident, in, &out); err != nil {
		return StatusDraftResult{}, err
	}
	return StatusDraftResult{Incident: out.Incident.incident(), UpdateID: out.UpdateID}, nil
}

// DraftStatusUpdate implements StatusService.DraftStatusUpdate for a new
// draft. A stale ExpectedRevision fails with an error
// IsStatusRevisionConflict reports.
func (c Cloud) DraftStatusUpdate(ctx context.Context, req DraftStatusUpdateRequest) (StatusDraftResult, error) {
	in := struct {
		IncidentID       string `json:"incidentId"`
		ExpectedRevision string `json:"expectedRevision"`
		Status           string `json:"status"`
		Body             string `json:"body"`
	}{req.IncidentID, strconv.FormatInt(req.ExpectedRevision, 10), statusEnumName(statusEnumPrefix, req.Status), req.Body}
	var out struct {
		Incident wireStatusIncident `json:"incident"`
		UpdateID string             `json:"updateId"`
	}
	if err := c.callStatus(ctx, procDraftStatusUpdate, in, &out); err != nil {
		return StatusDraftResult{}, err
	}
	return StatusDraftResult{Incident: out.Incident.incident(), UpdateID: out.UpdateID}, nil
}

// IsStatusRevisionConflict reports whether err is the control plane's
// refusal of a write naming a stale incident revision.
func IsStatusRevisionConflict(err error) bool {
	var ce *cloud.Error
	return errors.As(err, &ce) && ce.HasReason(ReasonStatusRevisionConflict)
}

// callStatus calls one StatusService procedure about an incident and names
// the refusals a status page has of its own.
func (c Cloud) callStatus(ctx context.Context, procedure string, req, out any) error {
	return c.callStatusOf(ctx, "incident", procedure, req, out)
}

// callStatusOf is callStatus for a call about subject ("incident",
// "maintenance window"), which the refusals name.
func (c Cloud) callStatusOf(ctx context.Context, subject, procedure string, req, out any) error {
	err := c.callEnvWide(ctx, procedure, req, out)
	if err == nil {
		return nil
	}
	name := procedure[strings.LastIndex(procedure, "/")+1:]
	var ce *cloud.Error
	if !errors.As(err, &ce) {
		return err
	}
	switch {
	case ce.Code == cloud.CodeUnimplemented || ce.HTTPStatus == http.StatusNotImplemented ||
		(ce.HTTPStatus == http.StatusNotFound && ce.Code == ""):
		// An older control plane: no StatusService, or no route for it at
		// all (a 404 that is no Connect answer).
		return Undetermined("this control plane does not serve status %ss yet (StatusService/%s is unimplemented there)", subject, name).Cause(ce)
	case ce.HasReason(ReasonStatusPageNotDeclared):
		return Wrong("env %s has no status page: the release deployed to it declares no forge.StatusPage, and a status page is opt-in", c.Env).
			Cause(ce).With(Cmd("forge", "skill", "load", "observability/status-page"))
	case ce.HasReason(ReasonStatusRevisionConflict):
		return Wrong("the %s changed since it was read", subject).Cause(ce)
	}
	return err
}

// ── wire shapes ─────────────────────────────────────────────────────────

type wireStatusIncident struct {
	ID            string `json:"id"`
	EnvironmentID string `json:"environmentId"`
	Title         string `json:"title"`
	Impact        string `json:"impact"`
	Status        string `json:"status"`
	Components    []struct {
		ComponentID   string `json:"componentId"`
		OverrideState string `json:"overrideState"`
	} `json:"components"`
	StartedAt        time.Time          `json:"startedAt"`
	ResolvedAt       time.Time          `json:"resolvedAt"`
	PublishedAt      time.Time          `json:"publishedAt"`
	Public           bool               `json:"public"`
	Updates          []wireStatusUpdate `json:"updates"`
	Revision         jsonInt            `json:"revision"`
	CreatedAt        time.Time          `json:"createdAt"`
	UpdatedAt        time.Time          `json:"updatedAt"`
	CreatedByKind    string             `json:"createdByKind"`
	AlertFingerprint string             `json:"alertFingerprint"`
}

type wireStatusUpdate struct {
	ID          string    `json:"id"`
	Status      string    `json:"status"`
	Body        string    `json:"body"`
	State       string    `json:"state"`
	AuthorKind  string    `json:"authorKind"`
	AuthorEmail string    `json:"authorEmail"`
	CreatedAt   time.Time `json:"createdAt"`
	PublishedAt time.Time `json:"publishedAt"`
	HiddenAt    time.Time `json:"hiddenAt"`
	// MaintenanceStatus is the step a window's update announces; Status is
	// unset on one.
	MaintenanceStatus string `json:"maintenanceStatus"`
}

// update is u, announcing step status.
func (u wireStatusUpdate) update(status string) StatusUpdate {
	return StatusUpdate{
		ID: u.ID, Status: status, Body: u.Body,
		State: statusEnumWord(stateEnumPrefix, u.State, []string{"draft", "published", "discarded"}), AuthorKind: u.AuthorKind, AuthorEmail: u.AuthorEmail,
		CreatedAt: unsetEpoch(u.CreatedAt), PublishedAt: unsetEpoch(u.PublishedAt), HiddenAt: unsetEpoch(u.HiddenAt),
	}
}

func (w wireStatusIncident) incident() StatusIncident {
	i := StatusIncident{
		ID: w.ID, EnvID: w.EnvironmentID, Title: w.Title,
		Impact: statusEnumWord(impactEnumPrefix, w.Impact, StatusImpacts), Status: statusEnumWord(statusEnumPrefix, w.Status, StatusSteps),
		StartedAt: unsetEpoch(w.StartedAt), ResolvedAt: unsetEpoch(w.ResolvedAt), PublishedAt: unsetEpoch(w.PublishedAt),
		Public: w.Public, Revision: int64(w.Revision), CreatedAt: unsetEpoch(w.CreatedAt), UpdatedAt: unsetEpoch(w.UpdatedAt),
		CreatedByKind: w.CreatedByKind, AlertFingerprint: w.AlertFingerprint,
	}
	for _, c := range w.Components {
		i.Components = append(i.Components, StatusIncidentComponent{
			ID: c.ComponentID, Override: statusEnumWord(compEnumPrefix, c.OverrideState, []string{"operational", "degraded", "outage", "maintenance", "no_data"}),
		})
	}
	for _, u := range w.Updates {
		i.Updates = append(i.Updates, u.update(statusEnumWord(statusEnumPrefix, u.Status, StatusSteps)))
	}
	return i
}

// statusEnumName is the proto enum name of a forge word ("major" ->
// STATUS_INCIDENT_IMPACT_MAJOR); "" stays "" (unset).
func statusEnumName(prefix, word string) string {
	if word == "" {
		return ""
	}
	return prefix + strings.ToUpper(word)
}

// statusEnumWord is the forge word of a protojson enum value: its name without the
// prefix, lower-cased, or its number (protojson may send either) indexed into
// words from 1. UNSPECIFIED, 0 and an unknown number are "".
func statusEnumWord(prefix, v string, words []string) string {
	if n, err := strconv.Atoi(v); err == nil {
		if n >= 1 && n <= len(words) {
			return words[n-1]
		}
		return ""
	}
	w := strings.ToLower(strings.TrimPrefix(strings.ToUpper(v), prefix))
	if w == "unspecified" {
		return ""
	}
	return w
}
