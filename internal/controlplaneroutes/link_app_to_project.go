package controlplaneroutes

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/gitremote"
	"github.com/reliant-labs/reliant/internal/logging"
)

// LinkAppToProjectPath is control-plane's "every hosted app belongs to a
// project" (control-plane#5047 §3.2): the second, richer route beside
// EnsureProjectForAppPath, which refuses unknown fields and so cannot grow.
const LinkAppToProjectPath = "/internal/projects/link-app"

// LinkAppToProjectStore finds or creates an app's owning project and links
// it. store.ProjectHostedAppLinkExtStore is one.
type LinkAppToProjectStore interface {
	LinkAppToProject(ctx context.Context, in db.LinkAppToProjectInput) (db.LinkAppToProjectResult, error)
}

type linkAppToProjectRequest struct {
	OrgID       string `json:"org_id"`
	AppID       string `json:"app_id"`
	AppName     string `json:"app_name"`
	OwnerUserID string `json:"owner_user_id"`
	// OwnerReason is why control-plane chose the owner: "deployer" or
	// "org_owner". Logged; the owner is the same either way.
	OwnerReason string `json:"owner_reason"`
	Remote      string `json:"remote"`
	Subpath     string `json:"subpath"`
	ProjectHint string `json:"project_hint"`
	DryRun      bool   `json:"dry_run"`
}

type linkAppToProjectResponse struct {
	// Outcome is "linked", "attached", "created" or "held_by_deleted_project".
	Outcome string `json:"outcome"`
	// ProjectID owns the app; "" when held, or when a dry run would create.
	ProjectID string `json:"project_id"`
	// LinkedBy is "existing", "checkout", "remote", "name", "created" or "".
	LinkedBy string `json:"linked_by"`
	DryRun   bool   `json:"dry_run"`
}

// NewLinkAppToProjectHandler is control-plane's internal-service route that
// gives a hosted app its owning project (store.LinkAppToProject): the
// project its link names, else a project of the org whose own repository
// holds its code, else a new one owned by owner_user_id. With dry_run it
// decides and writes nothing.
//
// Authenticated as NewEnsureProjectForAppHandler is: only the short-lived
// internal-service JWT, never a user's credential. owner_user_id's membership
// of the org is checked here, fail closed: an outage is 503, not a member
// (or a deployment with no orgs) is 403 {"code":"not_member"}, and nothing is
// read or written outside the org.
func NewLinkAppToProjectHandler(store LinkAppToProjectStore, members OrgMembership, keys *auth.InternalServiceKeys) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if store == nil || members == nil || !keys.ValidBearer(r.Context(), r.Header.Get("Authorization")) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, ensureProjectBodyMax)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var req linkAppToProjectRequest
		if err := decoder.Decode(&req); err != nil || decoder.Decode(new(any)) != io.EOF || !validLinkAppRequest(req) {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		member, ok, err := members.IsMember(r.Context(), req.OwnerUserID, req.OrgID)
		if err != nil {
			logging.WarnContext(r.Context(), "[link-app-to-project] membership check failed", "org_id", req.OrgID, "error", err)
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		if !ok || !member {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": "not_member"})
			return
		}
		res, err := store.LinkAppToProject(r.Context(), db.LinkAppToProjectInput{
			OrgID: req.OrgID, AppID: req.AppID, AppName: req.AppName, OwnerUserID: req.OwnerUserID,
			Remote: req.Remote, Subpath: req.Subpath, ProjectHint: req.ProjectHint, DryRun: req.DryRun,
		})
		if err != nil {
			logging.WarnContext(r.Context(), "[link-app-to-project] linking the app failed", "org_id", req.OrgID, "app", req.AppName, "error", err)
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		if !req.DryRun {
			logging.InfoContext(r.Context(), "[link-app-to-project] linked a hosted app", "org_id", req.OrgID, "app", req.AppName,
				"outcome", res.Outcome, "linked_by", res.LinkedBy, "project_id", res.ProjectID, "owner_reason", req.OwnerReason)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(linkAppToProjectResponse{
			Outcome: res.Outcome, ProjectID: res.ProjectID, LinkedBy: res.LinkedBy, DryRun: res.DryRun,
		})
	})
}

// validLinkAppRequest bounds every field (subpath at appSubpathMax, the rest
// at ensureProjectFieldMax), requires the app, the org and the owner (ids
// exactly as sent) and a known owner_reason, and a remote that is "" or
// already canonical ("host/owner/repo"), as control-plane records a deploy's
// code source.
func validLinkAppRequest(req linkAppToProjectRequest) bool {
	for _, f := range []string{req.OrgID, req.AppID, req.AppName, req.OwnerUserID, req.OwnerReason, req.Remote, req.ProjectHint} {
		if !validEnsureProjectField(f, ensureProjectFieldMax) {
			return false
		}
	}
	if !validEnsureProjectField(req.Subpath, appSubpathMax) {
		return false
	}
	for _, id := range []string{req.OrgID, req.AppID, req.OwnerUserID} {
		if id == "" || strings.TrimSpace(id) != id {
			return false
		}
	}
	if strings.TrimSpace(req.ProjectHint) != req.ProjectHint {
		return false
	}
	if strings.TrimSpace(req.AppName) == "" {
		return false
	}
	if req.OwnerReason != "deployer" && req.OwnerReason != "org_owner" {
		return false
	}
	if req.Remote != "" {
		if c := gitremote.Canonical(req.Remote); c == "" || c != req.Remote {
			return false
		}
	}
	sub := gitremote.NormalizeSubpath(req.Subpath)
	return sub != ".." && !strings.HasPrefix(sub, "../") && !strings.Contains(sub, "/../")
}
