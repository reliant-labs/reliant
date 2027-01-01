package obsbackend

// An env's maintenance windows on its status page: planned downtime of some
// components, from a start to an end, over the control plane's StatusService
// (control-plane proto/services/status/v1/status.proto, "MAINTENANCE
// WINDOWS"). As with incidents, forge only DRAFTS: ScheduleMaintenance makes a
// window with a draft first update, and nothing is public until a person
// publishes that update in the console. A published window is changed or
// cancelled only by a person in a browser session (reason
// "console_session_required"); a window that has started is ended, never
// cancelled (reason "maintenance_started").

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
)

const (
	procListStatusMaintenance = "controlplane.v1.StatusService/ListStatusMaintenance"
	procScheduleMaintenance   = "controlplane.v1.StatusService/ScheduleMaintenance"
	procUpdateMaintenance     = "controlplane.v1.StatusService/UpdateMaintenance"
	procCancelMaintenance     = "controlplane.v1.StatusService/CancelMaintenance"

	// ReasonConsoleSessionRequired is the refusal of a change only a person
	// in a browser session of the console may make: publishing, and
	// changing or cancelling a published maintenance window.
	ReasonConsoleSessionRequired = "console_session_required"
	// ReasonMaintenanceStarted is the refusal to cancel a maintenance window
	// that has started (it is ended instead: UpdateMaintenance, ends_at now),
	// or to move its start.
	ReasonMaintenanceStarted = "maintenance_started"
	// ReasonMaintenanceCancelled is the refusal of any change or new update
	// of a cancelled maintenance window.
	ReasonMaintenanceCancelled = "maintenance_cancelled"
	// ReasonMaintenanceCompleted is the refusal to change an ended
	// maintenance window's title, times or components; an update about it
	// may still be drafted.
	ReasonMaintenanceCompleted = "maintenance_completed"

	// MaxMaintenanceWindow is the longest a maintenance window may be.
	MaxMaintenanceWindow = 7 * 24 * time.Hour

	maintEnumPrefix = "STATUS_MAINTENANCE_STATUS_"
	// statusMaintenanceSubject names a window in the refusals callStatusOf
	// words.
	statusMaintenanceSubject = "maintenance window"
)

var (
	// MaintenanceStatuses are a window's statuses, read from the clock (and
	// its cancellation), in the proto enum's order.
	MaintenanceStatuses = []string{"scheduled", "in_progress", "completed", "cancelled"}
	// MaintenanceSteps are the steps a window's update announces.
	MaintenanceSteps = []string{"scheduled", "in_progress", "completed"}
)

// StatusMaintenance is one maintenance window of an env, with every update.
type StatusMaintenance struct {
	ID    string
	EnvID string
	Title string
	// Components are the covered components' ids, in the order listed.
	Components []string
	StartsAt   time.Time
	EndsAt     time.Time
	// Status is scheduled, in_progress or completed, read from the clock at
	// the time of the call, or cancelled.
	Status      string
	CancelledAt time.Time
	// PublishedAt is when its first update was published; zero while a draft.
	PublishedAt time.Time
	// Public reports whether the public page shows it.
	Public bool
	// Updates are every update, oldest first, drafts included; an update's
	// Status is the window's step it announces.
	Updates  []StatusUpdate
	Revision int64
	// CreatedByKind is "person" or "agent".
	CreatedByKind string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	// SilenceAlerts reports whether publishing the window silences its
	// components' uptime alerts for it; SilenceID is the silence in force,
	// and SilenceError why the last attempt to silence failed.
	SilenceAlerts bool
	SilenceID     string
	SilenceError  string
}

// PendingDrafts counts the window's updates that are drafted and not yet
// published or discarded.
func (m StatusMaintenance) PendingDrafts() int {
	n := 0
	for _, u := range m.Updates {
		if u.State == "draft" {
			n++
		}
	}
	return n
}

// Published reports whether a person has published the window: from then
// on only a person in the console may change or cancel it.
func (m StatusMaintenance) Published() bool { return !m.PublishedAt.IsZero() }

// ListStatusMaintenanceRequest pages through an env's maintenance windows.
type ListStatusMaintenanceRequest struct {
	// IncludePast also lists completed and cancelled windows.
	IncludePast bool
	// PageSize is 1..MaxStatusPageSize; 0 is the control plane's default (50).
	PageSize  int
	PageToken string
}

// ListStatusMaintenanceResult is one page, newest start first.
type ListStatusMaintenanceResult struct {
	Maintenance   []StatusMaintenance
	NextPageToken string
}

// ScheduleMaintenanceRequest drafts a window and its first update.
type ScheduleMaintenanceRequest struct {
	Title string
	// Components are the covered components' ids, at least one.
	Components []string
	StartsAt   time.Time
	EndsAt     time.Time
	// Body is the first update's text (step scheduled).
	Body string
	// SilenceAlerts silences the components' uptime alerts for the window
	// once it is published.
	SilenceAlerts bool
}

// UpdateMaintenanceRequest changes a window; every field but the id and the
// revision is optional, and an unset one leaves the window's as it is.
type UpdateMaintenanceRequest struct {
	MaintenanceID string
	// ExpectedRevision is the window's revision the caller read.
	ExpectedRevision int64
	Title            *string
	// StartsAt is zero to keep it; only a window that has not started moves.
	StartsAt time.Time
	// EndsAt is zero to keep it; now ends the window early.
	EndsAt time.Time
	// Components replaces the covered components; empty keeps them.
	Components    []string
	SilenceAlerts *bool
}

// CancelMaintenanceRequest cancels a window that has not started.
type CancelMaintenanceRequest struct {
	MaintenanceID    string
	ExpectedRevision int64
}

// DraftMaintenanceUpdateRequest drafts a new update of a window.
type DraftMaintenanceUpdateRequest struct {
	MaintenanceID    string
	ExpectedRevision int64
	// Status is the step it announces: one of MaintenanceSteps.
	Status string
	Body   string
}

// StatusMaintenanceResult is a window after a write, and the id of the
// update the write drafted ("" when it drafted none).
type StatusMaintenanceResult struct {
	Maintenance StatusMaintenance
	UpdateID    string
}

// The cloud backend is the one StatusMaintenanceWriter.
var _ StatusMaintenanceWriter = Cloud{}

// ListStatusMaintenance implements StatusService.ListStatusMaintenance.
func (c Cloud) ListStatusMaintenance(ctx context.Context, req ListStatusMaintenanceRequest) (ListStatusMaintenanceResult, error) {
	in := struct {
		EnvironmentID string `json:"environmentId"`
		IncludePast   bool   `json:"includePast,omitempty"`
		PageSize      int    `json:"pageSize,omitempty"`
		PageToken     string `json:"pageToken,omitempty"`
	}{c.EnvID, req.IncludePast, req.PageSize, req.PageToken}
	var out struct {
		Maintenance   []wireStatusMaintenance `json:"maintenance"`
		NextPageToken string                  `json:"nextPageToken"`
	}
	if err := c.callStatusOf(ctx, statusMaintenanceSubject, procListStatusMaintenance, in, &out); err != nil {
		return ListStatusMaintenanceResult{}, err
	}
	res := ListStatusMaintenanceResult{NextPageToken: out.NextPageToken}
	for _, w := range out.Maintenance {
		res.Maintenance = append(res.Maintenance, w.maintenance())
	}
	return res, nil
}

// ScheduleMaintenance implements StatusService.ScheduleMaintenance: a draft
// window with its first update drafted. Nothing is public.
func (c Cloud) ScheduleMaintenance(ctx context.Context, req ScheduleMaintenanceRequest) (StatusMaintenanceResult, error) {
	in := struct {
		EnvironmentID string    `json:"environmentId"`
		Title         string    `json:"title"`
		ComponentIDs  []string  `json:"componentIds"`
		StartsAt      time.Time `json:"startsAt"`
		EndsAt        time.Time `json:"endsAt"`
		Body          string    `json:"body"`
		SilenceAlerts bool      `json:"silenceAlerts,omitempty"`
	}{c.EnvID, req.Title, req.Components, req.StartsAt.UTC(), req.EndsAt.UTC(), req.Body, req.SilenceAlerts}
	var out struct {
		Maintenance wireStatusMaintenance `json:"maintenance"`
		UpdateID    string                `json:"updateId"`
	}
	if err := c.callStatusOf(ctx, statusMaintenanceSubject, procScheduleMaintenance, in, &out); err != nil {
		return StatusMaintenanceResult{}, err
	}
	return StatusMaintenanceResult{Maintenance: out.Maintenance.maintenance(), UpdateID: out.UpdateID}, nil
}

// UpdateMaintenance implements StatusService.UpdateMaintenance. A stale
// ExpectedRevision fails with an error IsStatusRevisionConflict reports; a
// published window, with ReasonConsoleSessionRequired (IsStatusRefusal).
func (c Cloud) UpdateMaintenance(ctx context.Context, req UpdateMaintenanceRequest) (StatusMaintenanceResult, error) {
	in := struct {
		MaintenanceID    string     `json:"maintenanceId"`
		ExpectedRevision string     `json:"expectedRevision"`
		Title            *string    `json:"title,omitempty"`
		StartsAt         *time.Time `json:"startsAt,omitempty"`
		EndsAt           *time.Time `json:"endsAt,omitempty"`
		ComponentIDs     []string   `json:"componentIds,omitempty"`
		SilenceAlerts    *bool      `json:"silenceAlerts,omitempty"`
	}{
		MaintenanceID: req.MaintenanceID, ExpectedRevision: strconv.FormatInt(req.ExpectedRevision, 10),
		Title: req.Title, ComponentIDs: req.Components, SilenceAlerts: req.SilenceAlerts,
	}
	if !req.StartsAt.IsZero() {
		t := req.StartsAt.UTC()
		in.StartsAt = &t
	}
	if !req.EndsAt.IsZero() {
		t := req.EndsAt.UTC()
		in.EndsAt = &t
	}
	var out struct {
		Maintenance wireStatusMaintenance `json:"maintenance"`
	}
	if err := c.callStatusOf(ctx, statusMaintenanceSubject, procUpdateMaintenance, in, &out); err != nil {
		return StatusMaintenanceResult{}, err
	}
	return StatusMaintenanceResult{Maintenance: out.Maintenance.maintenance()}, nil
}

// CancelMaintenance implements StatusService.CancelMaintenance. A window
// that has started fails with ReasonMaintenanceStarted (IsStatusRefusal).
func (c Cloud) CancelMaintenance(ctx context.Context, req CancelMaintenanceRequest) (StatusMaintenanceResult, error) {
	in := struct {
		MaintenanceID    string `json:"maintenanceId"`
		ExpectedRevision string `json:"expectedRevision"`
	}{req.MaintenanceID, strconv.FormatInt(req.ExpectedRevision, 10)}
	var out struct {
		Maintenance wireStatusMaintenance `json:"maintenance"`
	}
	if err := c.callStatusOf(ctx, statusMaintenanceSubject, procCancelMaintenance, in, &out); err != nil {
		return StatusMaintenanceResult{}, err
	}
	return StatusMaintenanceResult{Maintenance: out.Maintenance.maintenance()}, nil
}

// DraftMaintenanceUpdate implements StatusService.DraftStatusUpdate for a
// new draft of a window's update.
func (c Cloud) DraftMaintenanceUpdate(ctx context.Context, req DraftMaintenanceUpdateRequest) (StatusMaintenanceResult, error) {
	in := struct {
		MaintenanceID     string `json:"maintenanceId"`
		ExpectedRevision  string `json:"expectedRevision"`
		MaintenanceStatus string `json:"maintenanceStatus"`
		Body              string `json:"body"`
	}{req.MaintenanceID, strconv.FormatInt(req.ExpectedRevision, 10), statusEnumName(maintEnumPrefix, req.Status), req.Body}
	var out struct {
		Maintenance wireStatusMaintenance `json:"maintenance"`
		UpdateID    string                `json:"updateId"`
	}
	if err := c.callStatusOf(ctx, statusMaintenanceSubject, procDraftStatusUpdate, in, &out); err != nil {
		return StatusMaintenanceResult{}, err
	}
	return StatusMaintenanceResult{Maintenance: out.Maintenance.maintenance(), UpdateID: out.UpdateID}, nil
}

// IsStatusRefusal reports whether err is the control plane's refusal with
// reason (ReasonConsoleSessionRequired, ReasonMaintenanceStarted, ...).
func IsStatusRefusal(err error, reason string) bool {
	var ce *cloud.Error
	return errors.As(err, &ce) && ce.HasReason(reason)
}

// ── wire shapes ─────────────────────────────────────────────────────────

type wireStatusMaintenance struct {
	ID            string             `json:"id"`
	EnvironmentID string             `json:"environmentId"`
	Title         string             `json:"title"`
	ComponentIDs  []string           `json:"componentIds"`
	StartsAt      time.Time          `json:"startsAt"`
	EndsAt        time.Time          `json:"endsAt"`
	Status        string             `json:"status"`
	CancelledAt   time.Time          `json:"cancelledAt"`
	PublishedAt   time.Time          `json:"publishedAt"`
	Public        bool               `json:"public"`
	Updates       []wireStatusUpdate `json:"updates"`
	Revision      jsonInt            `json:"revision"`
	CreatedAt     time.Time          `json:"createdAt"`
	UpdatedAt     time.Time          `json:"updatedAt"`
	CreatedByKind string             `json:"createdByKind"`
	SilenceAlerts bool               `json:"silenceAlerts"`
	SilenceID     string             `json:"silenceId"`
	SilenceError  string             `json:"silenceError"`
}

func (w wireStatusMaintenance) maintenance() StatusMaintenance {
	m := StatusMaintenance{
		ID: w.ID, EnvID: w.EnvironmentID, Title: w.Title, Components: w.ComponentIDs,
		StartsAt: unsetEpoch(w.StartsAt), EndsAt: unsetEpoch(w.EndsAt),
		Status:      statusEnumWord(maintEnumPrefix, w.Status, MaintenanceStatuses),
		CancelledAt: unsetEpoch(w.CancelledAt), PublishedAt: unsetEpoch(w.PublishedAt), Public: w.Public,
		Revision: int64(w.Revision), CreatedByKind: w.CreatedByKind, CreatedAt: unsetEpoch(w.CreatedAt), UpdatedAt: unsetEpoch(w.UpdatedAt),
		SilenceAlerts: w.SilenceAlerts, SilenceID: w.SilenceID, SilenceError: w.SilenceError,
	}
	for _, u := range w.Updates {
		m.Updates = append(m.Updates, u.update(statusEnumWord(maintEnumPrefix, u.MaintenanceStatus, MaintenanceStatuses)))
	}
	return m
}
