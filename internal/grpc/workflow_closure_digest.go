package grpc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/workflow/closuredigest"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
	"github.com/reliant-labs/reliant/internal/workflow/workflowsource"
)

// WorkflowClosureDigestPath is where a caller learns the closure digest a run
// of one of its workflows would record now (`reliant forge env secret allow
// --pin-current`).
const WorkflowClosureDigestPath = "/api/v2/workflows/closure-digest"

// ClosureDigestStore is what the digest is computed from: the workflow source
// store (which also reads a pinned catalog), the saved workflow and project a
// request names, and the catalog pin a run starting now would take.
type ClosureDigestStore interface {
	workflowsource.Store
	GetWorkflowDraft(ctx context.Context, id string) (*db.WorkflowDraft, error)
	GetProject(ctx context.Context, id string) (*db.Project, error)
	PinProjectCatalog(ctx context.Context, scope db.CatalogPinScope) (string, error)
}

type closureDigestRequest struct {
	// Source is "account" or "project".
	Source string `json:"source"`
	// WorkflowID is the saved workflow's id (account).
	WorkflowID string `json:"workflow_id"`
	// ProjectID is the project the workflow runs in: required for a project
	// workflow, and for an account one whose children come from a project.
	ProjectID string `json:"project_id"`
	// Path is the project workflow's file, relative to the project root.
	Path string `json:"path"`
}

type closureDigestResponse struct {
	DefinitionDigest        string `json:"definition_digest"`
	DigestUnavailableReason string `json:"digest_unavailable_reason,omitempty"`
}

// NewWorkflowClosureDigestHandler answers the closure digest of a workflow the
// caller can read, computed by the rules a run's root load uses
// (closuredigest.StoreSource over the catalog a run starting now would pin).
//
// It is read-only and discloses nothing but a hash: a workflow the caller may
// not read, or that does not exist, is the same 404. It is not limited to a
// person: the CLI login that asks it is an access token, which only an org
// administrator's own allow (a control-plane decision) can turn into access,
// and a hash of a definition grants nothing by itself.
//
// A run on a particular machine resolves its project workflows against that
// machine's catalog, not the union read here: when the two differ the run's
// digest differs, the entry does not match, and the author pins again.
func NewWorkflowClosureDigestHandler(store ClosureDigestStore, authenticate func(*http.Request) (string, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if store == nil || authenticate == nil {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		userID, err := authenticate(r)
		if err != nil || userID == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		var req closureDigestRequest
		if err := dec.Decode(&req); err != nil || dec.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		out, status := closureDigestOf(r.Context(), store, userID, req)
		if status != http.StatusOK {
			http.Error(w, http.StatusText(status), status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
}

func closureDigestOf(ctx context.Context, store ClosureDigestStore, userID string, req closureDigestRequest) (closureDigestResponse, int) {
	opts := workflowsource.Options{UserID: userID, ProjectID: req.ProjectID}
	var ref string
	switch req.Source {
	case "account":
		if req.WorkflowID == "" || req.Path != "" {
			return closureDigestResponse{}, http.StatusBadRequest
		}
		draft, err := store.GetWorkflowDraft(ctx, req.WorkflowID)
		if err != nil || draft == nil || !authz.CanReadWorkflow(ctx, userID, draft) {
			return closureDigestResponse{}, http.StatusNotFound
		}
		opts.UserID, ref = draft.UserID, draft.Slug
	case "project":
		if req.ProjectID == "" || req.Path == "" || req.WorkflowID != "" {
			return closureDigestResponse{}, http.StatusBadRequest
		}
		rel, ok := cleanRepoPath(req.Path)
		if !ok {
			return closureDigestResponse{}, http.StatusBadRequest
		}
		req.Path = rel
		opts.ProjectFirst = true
	default:
		return closureDigestResponse{}, http.StatusBadRequest
	}
	if req.ProjectID != "" {
		project, err := store.GetProject(ctx, req.ProjectID)
		if err != nil || project == nil || !authz.CanReadProject(ctx, userID, project) {
			return closureDigestResponse{}, http.StatusNotFound
		}
	}
	if req.Source == "project" {
		index, err := workflowsource.ProjectIndex(ctx, store, req.ProjectID)
		if err != nil {
			return closureDigestResponse{}, readFailed(ctx, err)
		}
		repo, rest, ok := workflowref.SplitRelativePath(req.Path)
		if !ok {
			return closureDigestResponse{}, http.StatusNotFound
		}
		location := rest
		if repo != "" {
			location = req.Path
		}
		entry := index.EntryAt(location)
		if entry == nil || entry.Problem != nil || entry.Address == "" {
			return closureDigestResponse{}, http.StatusNotFound
		}
		ref = workflowref.ProjectScheme + entry.Address
	}
	if opts.ProjectID != "" {
		pin, err := store.PinProjectCatalog(ctx, db.CatalogPinScope{ProjectID: opts.ProjectID, UserID: opts.UserID})
		if err != nil {
			return closureDigestResponse{}, readFailed(ctx, err)
		}
		opts.CatalogPin = pin
	}
	root, err := workflowsource.Resolve(ctx, store, opts, ref)
	if err != nil {
		var storeErr *workflowsource.StoreError
		if errors.As(err, &storeErr) {
			return closureDigestResponse{}, readFailed(ctx, err)
		}
		return closureDigestResponse{DigestUnavailableReason: closuredigest.ReasonUnresolvable}, http.StatusOK
	}
	// The workflow named must be the one the ref resolved to: a project file
	// standing in for an account workflow (or the reverse) is another
	// definition, and an entry bound to one is not bound to the other.
	switch req.Source {
	case "account":
		if root.Source != workflowref.SourceUser {
			return closureDigestResponse{DigestUnavailableReason: "shadowed"}, http.StatusOK
		}
	case "project":
		if root.Source != workflowref.SourceProject || workflowref.ProjectRelative(root.Path) != req.Path {
			return closureDigestResponse{DigestUnavailableReason: "shadowed"}, http.StatusOK
		}
	}
	digest, reason, err := closuredigest.Compute(ctx, root, closuredigest.StoreSource(store, opts))
	if err != nil {
		return closureDigestResponse{}, readFailed(ctx, err)
	}
	return closureDigestResponse{DefinitionDigest: digest, DigestUnavailableReason: reason}, http.StatusOK
}

func readFailed(ctx context.Context, err error) int {
	logging.WarnContext(ctx, "could not compute a workflow closure digest", "error", err)
	return http.StatusServiceUnavailable
}

// cleanRepoPath is a repo-relative path as the control plane stores it: no
// leading slash, no parent step, no backslash.
func cleanRepoPath(p string) (string, bool) {
	if p == "" || strings.Contains(p, "\\") || strings.HasPrefix(p, "/") {
		return "", false
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return "", false
		}
	}
	c := strings.TrimPrefix(strings.ReplaceAll(p, "//", "/"), "./")
	return c, c != "" && c != "."
}
