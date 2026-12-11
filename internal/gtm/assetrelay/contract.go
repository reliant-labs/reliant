// Copyright (c) 2026 Reliant Labs

// Package assetrelay is the worker's outbound boundary to the API server's GTM
// asset relay: it writes and deletes GTM asset objects through the API server,
// the one process that opens the GTM assets bucket, so the worker (which runs
// model-chosen fetch and HTTP requests) holds no bucket identity.
//
// The worker's GTM domain only attaches (AttachFromAttachment, AttachText):
// it Puts a checked asset and, on a failure, Deletes it, so those are the two
// calls here. The API server's half is internal/grpc's NewGtmAssetRelayHandler,
// on PutPath and DeletePath, which authenticates the internal-service bearer
// and checks each call against the asset's gtm_assets row in its org.
//
// Built by internal/app's worker providers (NewWorkerGtmAssetRelay) when
// RELIANT_WORKER_GTM_ASSETS_API_URL is set.
//
//forge:provided
package assetrelay

import (
	"context"
	"io"
	"net/http"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"

	"github.com/reliant-labs/reliant/internal/gtm"
)

const (
	// PutPath writes one asset object: POST, the bytes as the body, the
	// object's facts in the query (org_id, key, content_type, size).
	PutPath = "/internal/gtm/assets/put"
	// DeletePath deletes one asset object: POST DeleteRequest as JSON.
	DeletePath = "/internal/gtm/assets/delete"
	// PathPrefix is the prefix both routes share, where the API server
	// mounts its handler.
	PathPrefix = "/internal/gtm/assets/"
)

// DeleteRequest is DeletePath's body.
type DeleteRequest struct {
	OrgID string `json:"org_id"`
	Key   string `json:"key"`
}

// Service is the relay: gtm.AssetStore's two writing calls, made by the API
// server on the worker's behalf.
type Service interface {
	// Put writes key from r, which carries exactly opts.Size bytes. The API
	// server writes it only for a PENDING asset row of key's org declaring
	// that key, type and size.
	Put(ctx context.Context, key string, r io.Reader, opts gtm.PutOptions) error
	// Delete removes key; a missing object is not an error. The API server
	// never deletes an object a READY asset row serves.
	Delete(ctx context.Context, key string) error
}

// Deps configure the relay client.
type Deps struct {
	// Worker is the worker's config: gtm_assets_api_url
	// (RELIANT_WORKER_GTM_ASSETS_API_URL) is the API server's base URL as the
	// worker reaches it.
	Worker *configv1.WorkerConfig
	// Sign mints the internal-service bearer for each call
	// (auth.SignInternalServiceToken over INTERNAL_SERVICE_SECRET).
	Sign func() (string, error)
	// HTTPClient is optional; the client is copied and redirects disabled.
	//forge:optional-dep
	HTTPClient *http.Client
}
