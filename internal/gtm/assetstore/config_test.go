// Copyright (c) 2026 Reliant Labs

package assetstore_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/blobstore"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/gtm/assetstore"
)

// bucketEnv is what forge.bucket_env("GTM_ASSETS", "gtm-assets") renders
// for the dev MinIO.
var bucketEnv = map[string]string{
	"GTM_ASSETS_ENDPOINT":          "http://localhost:21090",
	"GTM_ASSETS_PUBLIC_ENDPOINT":   "http://localhost:21090",
	"GTM_ASSETS_REGION":            "us-east-1",
	"GTM_ASSETS_BUCKET":            "gtm-assets",
	"GTM_ASSETS_ACCESS_KEY_ID":     "minioadmin",
	"GTM_ASSETS_SECRET_ACCESS_KEY": "minioadmin",
	"GTM_ASSETS_PATH_STYLE":        "true",
}

// load loads the server roles' config, where the bucket is, from env alone.
func load(t *testing.T, env map[string]string) (*config.ServerProcessConfig, error) {
	t.Helper()
	for k := range bucketEnv {
		t.Setenv(k, "")
	}
	t.Setenv("GTM_ASSETS_BACKEND", "")
	t.Setenv("NATS_URL", "nats://127.0.0.1:4222") // required by every server role
	for k, v := range env {
		t.Setenv(k, v)
	}
	cmd := &cobra.Command{Use: "test"}
	config.RegisterServerProcessConfigFlags(cmd)
	return config.LoadServerProcessConfig(cmd)
}

func TestConfigDefaultIsOff(t *testing.T) {
	cfg, err := load(t, nil)
	require.NoError(t, err)

	store, err := assetstore.StoreFromConfig(context.Background(), cfg.GetGtmAssets())
	require.NoError(t, err)
	assert.Nil(t, store, "no bucket: assets are off")
	assert.Nil(t, assetstore.New(store))
}

func TestConfigFromBucketEnv(t *testing.T) {
	cfg, err := load(t, bucketEnv)
	require.NoError(t, err)
	a := cfg.GetGtmAssets()
	assert.Equal(t, "gtm-assets", a.GetBucket())
	assert.True(t, a.GetPathStyle())

	store, err := assetstore.StoreFromConfig(context.Background(), a)
	require.NoError(t, err)
	require.IsType(t, &blobstore.S3{}, store)
	assert.NotNil(t, assetstore.New(store))
}

func TestConfigRefusesAnIncompleteBucket(t *testing.T) {
	for _, missing := range []string{"GTM_ASSETS_ENDPOINT", "GTM_ASSETS_ACCESS_KEY_ID", "GTM_ASSETS_SECRET_ACCESS_KEY"} {
		t.Run(missing, func(t *testing.T) {
			env := map[string]string{}
			for k, v := range bucketEnv {
				if k != missing {
					env[k] = v
				}
			}
			_, err := load(t, env)
			require.Error(t, err, "refused at load")
			assert.Contains(t, err.Error(), "GTM_ASSETS_BUCKET requires")
		})
	}
}

// isolateADC keeps Application Default Credentials off every real source: no
// credential file, no gcloud config, and a metadata server that answers
// nothing, so building a GCS client contacts no Google host.
func isolateADC(t *testing.T) {
	t.Helper()
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLOUDSDK_CONFIG", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected metadata request %s while building the client", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GCE_METADATA_HOST", strings.TrimPrefix(srv.URL, "http://"))
}

// TestConfigGCSBackendIsKeyless pins the prod shape: GTM_ASSETS_BACKEND=gcs
// and a bucket, nothing else, opens Cloud Storage's native client as the
// process's own identity (Workload Identity on GKE), with no key anywhere.
func TestConfigGCSBackendIsKeyless(t *testing.T) {
	isolateADC(t)
	cfg, err := load(t, map[string]string{
		"GTM_ASSETS_BACKEND": "gcs",
		"GTM_ASSETS_BUCKET":  "reliant-prod-gtm-assets",
	})
	require.NoError(t, err, "a gcs bucket needs no endpoint and no keys")
	a := cfg.GetGtmAssets()
	assert.Equal(t, assetstore.BackendGCS, a.GetBackend())

	store, err := assetstore.StoreFromConfig(context.Background(), a)
	require.NoError(t, err)
	require.IsType(t, &blobstore.GCS{}, store)
	assert.NotNil(t, assetstore.New(store))
}

// TestConfigDefaultBackendIsS3 pins that an unset backend is the S3 API, so a
// deployment written before backend existed reads its bucket as it did.
func TestConfigDefaultBackendIsS3(t *testing.T) {
	cfg, err := load(t, bucketEnv)
	require.NoError(t, err)
	assert.Equal(t, "s3", cfg.GetGtmAssets().GetBackend())
}

// TestConfigGCSBackendRefusesKeysAndEndpoints: a gcs bucket is reached only
// as the process's own identity, so a key or endpoint beside it is a
// mistake, refused at load rather than silently ignored.
func TestConfigGCSBackendRefusesKeysAndEndpoints(t *testing.T) {
	for _, extra := range []string{"GTM_ASSETS_ENDPOINT", "GTM_ASSETS_PUBLIC_ENDPOINT", "GTM_ASSETS_ACCESS_KEY_ID", "GTM_ASSETS_SECRET_ACCESS_KEY"} {
		t.Run(extra, func(t *testing.T) {
			_, err := load(t, map[string]string{
				"GTM_ASSETS_BACKEND": "gcs",
				"GTM_ASSETS_BUCKET":  "reliant-prod-gtm-assets",
				extra:                bucketEnv[extra],
			})
			require.Error(t, err, "refused at load")
			assert.Contains(t, err.Error(), "GTM_ASSETS_BACKEND=gcs takes only GTM_ASSETS_BUCKET")
		})
	}
}

// TestStoreFromConfigGCSRefusesKeys holds StoreFromConfig to the same rule
// for a config that did not come through the loader.
func TestStoreFromConfigGCSRefusesKeys(t *testing.T) {
	_, err := assetstore.StoreFromConfig(context.Background(), &configv1.GtmAssetsConfig{
		Backend: assetstore.BackendGCS, Bucket: "b", AccessKeyId: "k", SecretAccessKey: "s",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "takes only GTM_ASSETS_BUCKET")
}

func TestConfigRefusesAnUnknownBackend(t *testing.T) {
	_, err := load(t, map[string]string{"GTM_ASSETS_BACKEND": "azure"})
	require.Error(t, err)
}
