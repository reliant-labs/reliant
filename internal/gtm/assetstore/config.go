// Copyright (c) 2026 Reliant Labs

package assetstore

import (
	"context"
	"errors"
	"fmt"

	"github.com/reliant-labs/forge/pkg/blobstore"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
)

// BackendGCS is GtmAssetsConfig.backend for a Cloud Storage bucket read
// through its native API as the process's own identity.
const BackendGCS = "gcs"

// StoreFromConfig opens the bucket cfg names (ServerProcessConfig.gtm_assets,
// the leaves forge.bucket_env("GTM_ASSETS", "gtm-assets") fills; PR-12 reads
// it as g.ServerProcessConfig.GetGtmAssets(), which is what makes the API
// server and the worker reach it). With no bucket it is nil and no error:
// GTM assets are off, and New(nil) keeps them off.
//
// The S3 backend (the default) needs the endpoint and both credentials. The
// gcs backend takes the bucket alone and authenticates as the process's
// Application Default Credentials, which on GKE is Workload Identity: there is
// no key. Its presigned URLs are V4 URLs signed through IAM signBlob as that
// same account. A config the backend cannot use is an error (the config's own
// validation refuses it at load too). ctx bounds building the client only;
// the store keeps no reference to it.
func StoreFromConfig(ctx context.Context, cfg *configv1.GtmAssetsConfig) (blobstore.Store, error) {
	if cfg.GetBucket() == "" {
		return nil, nil
	}
	if cfg.GetBackend() == BackendGCS {
		if cfg.GetEndpoint() != "" || cfg.GetPublicEndpoint() != "" || cfg.GetAccessKeyId() != "" || cfg.GetSecretAccessKey() != "" {
			return nil, errors.New("assetstore: GTM_ASSETS_BACKEND=gcs takes only GTM_ASSETS_BUCKET; unset GTM_ASSETS_ENDPOINT, GTM_ASSETS_PUBLIC_ENDPOINT and the access keys")
		}
		gcs, err := blobstore.NewGCS(ctx, blobstore.GCSConfig{Bucket: cfg.GetBucket()})
		if err != nil {
			return nil, fmt.Errorf("assetstore: open the GTM assets bucket on Cloud Storage: %w", err)
		}
		return gcs, nil
	}
	if cfg.GetEndpoint() == "" || cfg.GetAccessKeyId() == "" || cfg.GetSecretAccessKey() == "" {
		return nil, errors.New("assetstore: GTM_ASSETS_BUCKET needs GTM_ASSETS_ENDPOINT, GTM_ASSETS_ACCESS_KEY_ID and GTM_ASSETS_SECRET_ACCESS_KEY")
	}
	s3, err := blobstore.NewS3(blobstore.S3Config{
		Endpoint:        cfg.GetEndpoint(),
		PublicEndpoint:  cfg.GetPublicEndpoint(),
		Region:          cfg.GetRegion(),
		Bucket:          cfg.GetBucket(),
		AccessKeyID:     cfg.GetAccessKeyId(),
		SecretAccessKey: cfg.GetSecretAccessKey(),
		PathStyle:       cfg.GetPathStyle(),
	})
	if err != nil {
		return nil, fmt.Errorf("assetstore: open the GTM assets bucket: %w", err)
	}
	return s3, nil
}
