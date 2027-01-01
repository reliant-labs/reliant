package controlplaneroutes

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
)

// DeleteProjectCreatedForAppPath is control-plane's removal of the project a
// deploy made for a hosted app, when control-plane deletes the app itself
// (its agent sandbox org's TTL sweeper): the inverse of LinkAppToProjectPath's
// "created".
const DeleteProjectCreatedForAppPath = "/internal/projects/delete-created-for-app"

// deleteActorMax bounds the actor, a system label such as
// "agent-sandbox-ttl".
const deleteActorMax = 128

// systemActorPrefix marks a deletion's by (projects.deleted_by) as a system
// actor's, never a user id.
const systemActorPrefix = "system:"

// DeleteProjectCreatedForAppStore schedules the deletion of the project a
// deploy made for an app. store.ProjectHostedAppLinkExtStore is one.
type DeleteProjectCreatedForAppStore interface {
	DeleteProjectCreatedForApp(ctx context.Context, in db.DeleteProjectCreatedForAppInput) (db.DeleteProjectCreatedForAppResult, error)
}

type deleteProjectCreatedForAppRequest struct {
	OrgID   string `json:"org_id"`
	AppName string `json:"app_name"`
	// HostedAppID is control-plane's id of the app; "" matches any link.
	HostedAppID string `json:"hosted_app_id"`
	// Actor names the system deleting the app ("agent-sandbox-ttl"),
	// recorded as the project's deleted_by "system:<actor>".
	Actor string `json:"actor"`
}

type deleteProjectCreatedForAppResponse struct {
	// Outcome is "deleted", "already_deleted", "no_link" or "kept".
	Outcome string `json:"outcome"`
	// ProjectID is the app's linked project; "" for no_link.
	ProjectID string `json:"project_id"`
	// Reason is why a project was kept, "" otherwise:
	//   - "not_created_for_app": a person's project the app was attached to;
	//   - "has_repository": a repository besides the one root repository a
	//     git-checkout deploy made for the app (more than one repo, or one
	//     that does not record the app);
	//   - "checked_out": a machine has (or had) a checkout of the project;
	//   - "holds_other_apps": another app's link names the project;
	//   - "has_chats": a chat belongs to the project, as its own project or
	//     as a further one, archived chats included;
	//   - "has_content": it holds something else a person or their agent made
	//     (an automation, a memory, a setting, ...).
	Reason string `json:"reason"`
}

// NewDeleteProjectCreatedForAppHandler is control-plane's internal-service
// route that schedules the deletion of the project a deploy made for a
// hosted app (store.DeleteProjectCreatedForApp), with no restore window of
// its own: the project holds nothing, and the app's grace is control-plane's.
// A project a person made or uses (one the app was attached to, or that
// holds another repository, a checkout on a machine, another app, a chat or
// anything else a person or their agent made) is kept, never deleted.
//
// Authenticated as NewLinkAppToProjectHandler is: only the short-lived
// internal-service JWT, never a user's credential. With no user there is no
// membership to check; the deletion is recorded as the request's actor.
func NewDeleteProjectCreatedForAppHandler(store DeleteProjectCreatedForAppStore, keys *auth.InternalServiceKeys) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if store == nil || !keys.ValidBearer(r.Context(), r.Header.Get("Authorization")) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, ensureProjectBodyMax)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var req deleteProjectCreatedForAppRequest
		if err := decoder.Decode(&req); err != nil || decoder.Decode(new(any)) != io.EOF || !validDeleteCreatedProjectRequest(req) {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		res, err := store.DeleteProjectCreatedForApp(r.Context(), db.DeleteProjectCreatedForAppInput{
			OrgID: req.OrgID, AppName: req.AppName, HostedAppID: req.HostedAppID,
			By: systemActorPrefix + req.Actor, DeleteAfter: time.Now(),
		})
		if err != nil {
			logging.WarnContext(r.Context(), "[delete-project-created-for-app] deleting the app's project failed", "org_id", req.OrgID, "app", req.AppName, "error", err)
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		logging.InfoContext(r.Context(), "[delete-project-created-for-app] answered a hosted app's project deletion", "org_id", req.OrgID, "app", req.AppName,
			"outcome", res.Outcome, "reason", res.Reason, "kept_by", res.KeptBy, "project_id", res.ProjectID, "actor", req.Actor, "triggers_paused", len(res.PausedTriggerIDs))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(deleteProjectCreatedForAppResponse{
			Outcome: res.Outcome, ProjectID: res.ProjectID, Reason: res.Reason,
		})
	})
}

// validDeleteCreatedProjectRequest bounds every field at
// ensureProjectFieldMax (the actor at deleteActorMax), requires the org (as
// sent), the app and the actor, and an actor that is a plain label.
func validDeleteCreatedProjectRequest(req deleteProjectCreatedForAppRequest) bool {
	for _, f := range []string{req.OrgID, req.AppName, req.HostedAppID} {
		if !validEnsureProjectField(f, ensureProjectFieldMax) {
			return false
		}
	}
	if req.OrgID == "" || strings.TrimSpace(req.OrgID) != req.OrgID || strings.TrimSpace(req.HostedAppID) != req.HostedAppID {
		return false
	}
	if strings.TrimSpace(req.AppName) == "" {
		return false
	}
	if req.Actor == "" || len(req.Actor) > deleteActorMax {
		return false
	}
	for _, c := range req.Actor {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && !strings.ContainsRune("._:-", c) {
			return false
		}
	}
	return true
}
