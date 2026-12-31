package controlplaneroutes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/gtm/assetrelay"
	"github.com/reliant-labs/reliant/internal/store"
)

// GtmAssetObjects is the API server's GTM assets bucket, the part of
// gtm.AssetStore the relay writes through.
type GtmAssetObjects interface {
	Put(ctx context.Context, key string, r io.Reader, opts gtm.PutOptions) error
	Delete(ctx context.Context, key string) error
	Stat(ctx context.Context, key string) (int64, error)
}

// GtmAssetRows reads one gtm_assets row, scoped to its org (gtm.Store's
// GetAsset): a row of another org is gtm.ErrNotFound.
type GtmAssetRows interface {
	GetAsset(ctx context.Context, orgID, id string) (*store.GtmAsset, error)
}

// GtmAssetRelayDeps are what the relay's API-server half reads.
type GtmAssetRelayDeps struct {
	// Assets is this process's bucket; nil answers 503 (assets off).
	Assets GtmAssetObjects
	// Rows reads the asset rows each call is checked against.
	Rows GtmAssetRows
	// Mutate locks the row against finalization and deletion across processes,
	// reads it again, and holds that lock until fn returns.
	Mutate func(context.Context, string, string, func(context.Context, *store.GtmAsset) error) error
	// Gate decides whether a Put's uploader may still use GTM in its org.
	Gate gtm.Gate
	// Keys verifies the internal-service bearer. Nil accepts nothing.
	Keys *auth.InternalServiceKeys
	// Logger receives refused and failed calls; nil is slog.Default().
	Logger *slog.Logger
}

// gtmAssetStagingSuffix ends an asset's staging key (gtm's stagingKey).
const gtmAssetStagingSuffix = ".upload"

// NewGtmAssetRelayHandler is the API server's half of the worker's GTM asset
// relay (internal/gtm/assetrelay), mounted at assetrelay.PathPrefix: the
// worker, which holds no bucket identity, writes and deletes GTM asset
// objects through this process's bucket.
//
// It accepts only the short-lived internal-service bearer
// (auth.InternalServiceKeys), never a user's credential, and every call
// is org-scoped against the asset's row, read here:
//
//   - the key must be one of org_id's asset keys, gtm/<org_id>/<asset_id>
//     (Put: the asset's own key; Delete: it or its staging key);
//   - Put writes only an asset whose row in org_id is PENDING and declares
//     exactly this key, content type and size, whose uploader is still a
//     GTM-entitled member of org_id (featuregate.GTM), with a body of exactly
//     that size: a READY asset's bytes are never overwritten, and nothing is
//     written that no row accounts for;
//   - Delete refuses every existing row, including PENDING (a discarded
//     asset's row is deleted before its objects). Asset IDs are never reused.
func NewGtmAssetRelayHandler(d GtmAssetRelayDeps) http.Handler {
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	h := &gtmAssetRelay{d: d}
	mux := http.NewServeMux()
	mux.HandleFunc(assetrelay.PutPath, h.put)
	mux.HandleFunc(assetrelay.DeletePath, h.delete)
	return mux
}

type gtmAssetRelay struct{ d GtmAssetRelayDeps }

// admit answers the checks every call shares: POST, the internal-service
// bearer, and a configured bucket. false means it already answered.
func (h *gtmAssetRelay) admit(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return false
	}
	if h.d.Rows == nil || h.d.Gate == nil || !h.d.Keys.ValidBearer(r.Context(), r.Header.Get("Authorization")) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	if h.d.Assets == nil {
		http.Error(w, "asset storage is not configured", http.StatusServiceUnavailable)
		return false
	}
	return true
}

// parseGtmAssetKey splits key into its asset id and whether it is the
// staging key, when key is one of orgID's asset keys.
func parseGtmAssetKey(orgID, key string) (id string, staging, ok bool) {
	if orgID == "" || strings.Contains(orgID, "/") {
		return "", false, false
	}
	rest, found := strings.CutPrefix(key, "gtm/"+orgID+"/")
	if !found || rest == "" || strings.Contains(rest, "/") {
		return "", false, false
	}
	if base, isStaging := strings.CutSuffix(rest, gtmAssetStagingSuffix); isStaging {
		return base, true, base != ""
	}
	return rest, false, true
}

func (h *gtmAssetRelay) put(w http.ResponseWriter, r *http.Request) {
	if !h.admit(w, r) {
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	orgID, key, contentType := q.Get("org_id"), q.Get("key"), q.Get("content_type")
	size, err := strconv.ParseInt(q.Get("size"), 10, 64)
	id, staging, ok := parseGtmAssetKey(orgID, key)
	if !ok || staging || err != nil || size <= 0 || size > gtm.MaxCopiedAssetBytes || contentType == "" {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	row, err := h.d.Rows.GetAsset(ctx, orgID, id)
	switch {
	case errors.Is(err, gtm.ErrNotFound):
		h.refuse(ctx, w, "put", orgID, key, "no such asset in the org")
		return
	case err != nil:
		h.d.Logger.WarnContext(ctx, "gtm asset relay: reading the asset row failed", "org_id", orgID, "key", key, "error", err)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	if row.OrgID != orgID || row.ObjectKey != key || row.Status != string(gtm.AssetPending) ||
		row.ContentType != contentType || row.SizeBytes == nil || *row.SizeBytes != size {
		h.refuse(ctx, w, "put", orgID, key, "the asset is not a PENDING one of this key, type and size")
		return
	}
	if allowed, err := h.d.Gate.Allowed(ctx, featuregate.GTM, row.UploadedBy, orgID); err != nil || !allowed {
		h.refuse(ctx, w, "put", orgID, key, "the uploader may not use GTM in the org")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, size+1))
	if err != nil || int64(len(data)) != size {
		http.Error(w, "the body is not the declared size", http.StatusBadRequest)
		return
	}
	if h.d.Mutate == nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	var refused bool
	err = h.d.Mutate(ctx, orgID, id, func(ctx context.Context, row *store.GtmAsset) error {
		if row.OrgID != orgID || row.ObjectKey != key || row.Status != string(gtm.AssetPending) ||
			row.ContentType != contentType || row.SizeBytes == nil || *row.SizeBytes != size {
			refused = true
			return nil
		}
		// The row lock serializes duplicate puts, and protects this check and
		// write against READY and deletion. Never replace an existing object:
		// even while PENDING, another finalizer may already have inspected it.
		if _, err := h.d.Assets.Stat(ctx, key); err == nil {
			refused = true
			return nil
		} else if !errors.Is(err, gtm.ErrObjectNotFound) {
			return err
		}
		return h.d.Assets.Put(ctx, key, bytes.NewReader(data), gtm.PutOptions{ContentType: contentType, Size: size})
	})
	if refused || errors.Is(err, gtm.ErrNotFound) {
		h.refuse(ctx, w, "put", orgID, key, "the row changed or the object already exists")
		return
	}
	if err != nil {
		h.d.Logger.ErrorContext(ctx, "gtm asset relay: writing the object failed", "org_id", orgID, "key", key, "error", err)
		http.Error(w, "storage failed", http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *gtmAssetRelay) delete(w http.ResponseWriter, r *http.Request) {
	if !h.admit(w, r) {
		return
	}
	ctx := r.Context()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	var req assetrelay.DeleteRequest
	if err := dec.Decode(&req); err != nil || dec.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	id, _, ok := parseGtmAssetKey(req.OrgID, req.Key)
	if !ok {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	_, err := h.d.Rows.GetAsset(ctx, req.OrgID, id)
	switch {
	case errors.Is(err, gtm.ErrNotFound):
		// The domain deletes a discarded asset's row first, then its
		// objects: no row is the usual case, and nothing serves the key.
	case err != nil:
		h.d.Logger.WarnContext(ctx, "gtm asset relay: reading the asset row failed", "org_id", req.OrgID, "key", req.Key, "error", err)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	default:
		h.refuse(ctx, w, "delete", req.OrgID, req.Key, "an asset row still owns the key")
		return
	}
	if err := h.d.Assets.Delete(ctx, req.Key); err != nil {
		h.d.Logger.ErrorContext(ctx, "gtm asset relay: deleting the object failed", "org_id", req.OrgID, "key", req.Key, "error", err)
		http.Error(w, "storage failed", http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *gtmAssetRelay) refuse(ctx context.Context, w http.ResponseWriter, op, orgID, key, why string) {
	h.d.Logger.WarnContext(ctx, "gtm asset relay: refused", "op", op, "org_id", orgID, "key", key, "reason", why)
	http.Error(w, "forbidden", http.StatusForbidden)
}
