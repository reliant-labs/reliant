package obsbackend

// Planned maintenance as the control plane's issues worker reads it:
// IssuesService.DeclareMaintenanceWindow and ListMaintenanceWindows (forge
// #2337), by procedure name with locally declared protojson shapes, like
// cloud_issues.go. Errors whose events all fall inside a declared window are
// attributed to it. It is not a status page's maintenance window
// (cloud_statuspage_maintenance.go), which is what the public reads.

import (
	"context"
	"time"
)

const (
	procDeclareMaintenanceWindow = "controlplane.v1.IssuesService/DeclareMaintenanceWindow"
	procListMaintenanceWindows   = "controlplane.v1.IssuesService/ListMaintenanceWindows"

	// MaxPlannedMaintenance is the longest window the control plane takes: a
	// planned event, not a mute.
	MaxPlannedMaintenance = 24 * time.Hour
	// MaxMaintenanceReason is the most characters a window's reason has.
	MaxMaintenanceReason = 500
)

// MaintenanceWindow is planned maintenance an org declared.
type MaintenanceWindow struct {
	ID string
	// EnvID is the environment it covers; "" is every environment of the org.
	EnvID    string
	StartsAt time.Time
	EndsAt   time.Time
	Reason   string
	// CreatedBy is a user id, or a machine credential's id.
	CreatedBy string
	CreatedAt time.Time
}

// DeclareMaintenanceWindowRequest declares a window for the backend's env.
type DeclareMaintenanceWindowRequest struct {
	// AllEnvs covers every environment of the env's org instead.
	AllEnvs  bool
	StartsAt time.Time
	EndsAt   time.Time
	Reason   string
}

// ListMaintenanceWindowsRequest lists the windows covering the backend's env.
type ListMaintenanceWindowsRequest struct {
	// Since keeps the windows that end at or after it; zero is now.
	Since time.Time
}

// ListMaintenanceWindowsResult is the windows, earliest first.
type ListMaintenanceWindowsResult struct {
	Windows []MaintenanceWindow
}

// The cloud backend is the one MaintenanceDeclarer.
var _ MaintenanceDeclarer = Cloud{}

type wireMaintenanceWindow struct {
	ID        string    `json:"id"`
	EnvID     string    `json:"envId"`
	StartsAt  time.Time `json:"startsAt"`
	EndsAt    time.Time `json:"endsAt"`
	Reason    string    `json:"reason"`
	CreatedBy string    `json:"createdBy"`
	CreatedAt time.Time `json:"createdAt"`
}

func (w wireMaintenanceWindow) window() MaintenanceWindow {
	return MaintenanceWindow{
		ID: w.ID, EnvID: w.EnvID, StartsAt: w.StartsAt.UTC(), EndsAt: w.EndsAt.UTC(),
		Reason: w.Reason, CreatedBy: w.CreatedBy, CreatedAt: unsetEpoch(w.CreatedAt),
	}
}

// DeclareMaintenanceWindow implements MaintenanceDeclarer over
// IssuesService.DeclareMaintenanceWindow. The control plane reads an absent
// env id as every environment, so an unresolved one is refused here, never
// sent as a wider window than was asked for.
func (c Cloud) DeclareMaintenanceWindow(ctx context.Context, req DeclareMaintenanceWindowRequest) (MaintenanceWindow, error) {
	envID := c.EnvID
	switch {
	case req.AllEnvs:
		envID = ""
	case envID == "":
		return MaintenanceWindow{}, Undetermined("env %s has no id on the control plane, so a window for it alone cannot be declared", c.Env)
	}
	in := struct {
		OrgID    string    `json:"orgId"`
		EnvID    string    `json:"envId,omitempty"`
		StartsAt time.Time `json:"startsAt"`
		EndsAt   time.Time `json:"endsAt"`
		Reason   string    `json:"reason"`
	}{c.OrgID, envID, req.StartsAt.UTC(), req.EndsAt.UTC(), req.Reason}
	var out struct {
		Window wireMaintenanceWindow `json:"window"`
	}
	if err := c.callEnvWide(ctx, procDeclareMaintenanceWindow, in, &out); err != nil {
		return MaintenanceWindow{}, err
	}
	return out.Window.window(), nil
}

// ListMaintenanceWindows implements MaintenanceDeclarer over
// IssuesService.ListMaintenanceWindows, which answers for the whole org: the
// other environments' windows are left out.
func (c Cloud) ListMaintenanceWindows(ctx context.Context, req ListMaintenanceWindowsRequest) (ListMaintenanceWindowsResult, error) {
	in := struct {
		OrgID string    `json:"orgId"`
		Since time.Time `json:"since,omitzero"`
	}{c.OrgID, req.Since}
	var out struct {
		Windows []wireMaintenanceWindow `json:"windows"`
	}
	if err := c.callEnvWide(ctx, procListMaintenanceWindows, in, &out); err != nil {
		return ListMaintenanceWindowsResult{}, err
	}
	var res ListMaintenanceWindowsResult
	for _, w := range out.Windows {
		if w.EnvID == "" || w.EnvID == c.EnvID {
			res.Windows = append(res.Windows, w.window())
		}
	}
	return res, nil
}
