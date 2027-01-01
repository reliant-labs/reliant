package controlplaneroutes

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/blobstore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/gtm/assetrelay"
	"github.com/reliant-labs/reliant/internal/gtm/assetstore"
	"github.com/reliant-labs/reliant/internal/store"
)

const (
	relaySecret   = "internal-service-secret"
	relayOrgA     = "org-a"
	relayOrgB     = "org-b"
	relayAssetID  = "01ASSET"
	relayKey      = "gtm/org-a/01ASSET"
	relayUploader = "user-1"
)

var relayBody = []byte("an agent's evidence, as plain text")

// relayRows is gtm_assets by (org, id).
type relayRows map[[2]string]*store.GtmAsset

func (r relayRows) GetAsset(_ context.Context, orgID, id string) (*store.GtmAsset, error) {
	if row, ok := r[[2]string{orgID, id}]; ok {
		return row, nil
	}
	return nil, gtm.ErrNotFound
}

// relayGate allows exactly the (user, org) pairs it lists, for GTM.
type relayGate map[[2]string]bool

func (g relayGate) Allowed(_ context.Context, f featuregate.Feature, userID, orgID string) (bool, error) {
	return f == featuregate.GTM && g[[2]string{userID, orgID}], nil
}

func relayPending(orgID, id string, size int64) *store.GtmAsset {
	return &store.GtmAsset{
		ID: id, OrgID: orgID, ObjectKey: "gtm/" + orgID + "/" + id, ContentType: "text/plain",
		SizeBytes: &size, Status: string(gtm.AssetPending), UploadedBy: relayUploader,
	}
}

type relayEnv struct {
	t      *testing.T
	srv    *httptest.Server
	bucket gtm.AssetStore
	rows   relayRows
	gate   relayGate
}

func newRelayEnv(t *testing.T) *relayEnv {
	t.Helper()
	e := &relayEnv{t: t, bucket: assetstore.New(blobstore.NewMemory()), rows: relayRows{}, gate: relayGate{{relayUploader, relayOrgA}: true}}
	e.srv = httptest.NewServer(NewGtmAssetRelayHandler(e.deps()))
	t.Cleanup(e.srv.Close)
	return e
}

func (e *relayEnv) deps() GtmAssetRelayDeps {
	return GtmAssetRelayDeps{
		Assets: e.bucket, Rows: e.rows, Gate: e.gate, Keys: oneKey(e.t, relaySecret),
		Mutate: func(ctx context.Context, orgID, id string, fn func(context.Context, *store.GtmAsset) error) error {
			row, err := e.rows.GetAsset(ctx, orgID, id)
			if err != nil {
				return err
			}
			return fn(ctx, row)
		},
	}
}

// client is the worker's real relay client (internal/gtm/assetrelay),
// signing with signWith.
func (e *relayEnv) client(t *testing.T, signWith string) assetrelay.Service {
	t.Helper()
	c, err := assetrelay.New(assetrelay.Deps{
		Worker: &configv1.WorkerConfig{GtmAssetsApiUrl: e.srv.URL},
		Sign:   func() (string, error) { return auth.SignInternalServiceToken(signWith) },
	})
	require.NoError(t, err)
	return c
}

func (e *relayEnv) stored(key string) bool {
	_, err := e.bucket.Stat(context.Background(), key)
	return err == nil
}

func relayPut(c assetrelay.Service, key string, data []byte) error {
	return c.Put(context.Background(), key, bytes.NewReader(data), gtm.PutOptions{ContentType: "text/plain", Size: int64(len(data))})
}

// raw calls PutPath with a valid token and the query given, so a test can
// say what the real client never would.
func (e *relayEnv) raw(t *testing.T, orgID, key string, size int, data []byte) int {
	t.Helper()
	tok, err := auth.SignInternalServiceToken(relaySecret)
	require.NoError(t, err)
	q := url.Values{"org_id": {orgID}, "key": {key}, "content_type": {"text/plain"}, "size": {strconv.Itoa(size)}}
	req, err := http.NewRequest(http.MethodPost, e.srv.URL+assetrelay.PutPath+"?"+q.Encode(), bytes.NewReader(data))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = res.Body.Close()
	return res.StatusCode
}

func TestGtmAssetRelay_PutWritesAPendingAssetOfItsOrg(t *testing.T) {
	e := newRelayEnv(t)
	e.rows[[2]string{relayOrgA, relayAssetID}] = relayPending(relayOrgA, relayAssetID, int64(len(relayBody)))

	require.NoError(t, relayPut(e.client(t, relaySecret), relayKey, relayBody))
	rc, err := e.bucket.Open(context.Background(), relayKey)
	require.NoError(t, err)
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	assert.Equal(t, relayBody, got, "the API server wrote exactly the worker's bytes to its bucket")
}

func TestGtmAssetRelay_EveryCallNeedsTheInternalServiceToken(t *testing.T) {
	e := newRelayEnv(t)
	e.rows[[2]string{relayOrgA, relayAssetID}] = relayPending(relayOrgA, relayAssetID, int64(len(relayBody)))

	require.Error(t, relayPut(e.client(t, "another-secret"), relayKey, relayBody))
	require.Error(t, e.client(t, "another-secret").Delete(context.Background(), relayKey))
	assert.False(t, e.stored(relayKey))
	for _, authz := range []string{"", "Bearer ", "Bearer not-a-jwt", "Basic " + relaySecret} {
		req, err := http.NewRequest(http.MethodPost, e.srv.URL+assetrelay.DeletePath, strings.NewReader(`{"org_id":"org-a","key":"gtm/org-a/01ASSET"}`))
		require.NoError(t, err)
		if authz != "" {
			req.Header.Set("Authorization", authz)
		}
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = res.Body.Close()
		assert.Equal(t, http.StatusUnauthorized, res.StatusCode, "Authorization %q", authz)
	}
	// No secret configured refuses even a token signed with the empty secret.
	open := httptest.NewServer(NewGtmAssetRelayHandler(GtmAssetRelayDeps{Assets: e.bucket, Rows: e.rows, Gate: e.gate}))
	t.Cleanup(open.Close)
	c, err := assetrelay.New(assetrelay.Deps{Worker: &configv1.WorkerConfig{GtmAssetsApiUrl: open.URL}, Sign: func() (string, error) { return "x", nil }})
	require.NoError(t, err)
	require.Error(t, relayPut(c, relayKey, relayBody))
}

// The org a call names scopes everything: a key outside it, or an asset row
// of another org, writes nothing.
func TestGtmAssetRelay_PutIsOrgScoped(t *testing.T) {
	e := newRelayEnv(t)
	e.rows[[2]string{relayOrgB, relayAssetID}] = relayPending(relayOrgB, relayAssetID, int64(len(relayBody)))
	e.gate[[2]string{relayUploader, relayOrgB}] = true

	assert.Equal(t, http.StatusBadRequest, e.raw(t, relayOrgA, "gtm/org-b/"+relayAssetID, len(relayBody), relayBody),
		"a key of another org is refused before any row is read")
	assert.Equal(t, http.StatusForbidden, e.raw(t, relayOrgA, "gtm/org-a/"+relayAssetID, len(relayBody), relayBody),
		"org-b's row is not org-a's: no such asset in org-a")
	for _, key := range []string{"gtm/org-a", "gtm/org-a/", "gtm/org-a/x/y", "other/org-a/" + relayAssetID, "gtm/org-a/" + relayAssetID + ".upload"} {
		assert.Equal(t, http.StatusBadRequest, e.raw(t, relayOrgA, key, len(relayBody), relayBody), "key %q", key)
	}
	assert.False(t, e.stored("gtm/org-a/"+relayAssetID))
	assert.False(t, e.stored("gtm/org-b/"+relayAssetID))
}

// A Put writes only what a PENDING row of that key declares, for an uploader
// still entitled to GTM in the org.
func TestGtmAssetRelay_PutWritesOnlyWhatAPendingRowDeclares(t *testing.T) {
	cases := map[string]func(*store.GtmAsset, relayGate){
		"READY":            func(r *store.GtmAsset, _ relayGate) { r.Status = string(gtm.AssetReady) },
		"another type":     func(r *store.GtmAsset, _ relayGate) { r.ContentType = "image/png" },
		"another size":     func(r *store.GtmAsset, _ relayGate) { n := int64(len(relayBody) + 1); r.SizeBytes = &n },
		"another key":      func(r *store.GtmAsset, _ relayGate) { r.ObjectKey = "gtm/org-a/OTHER" },
		"uploader refused": func(_ *store.GtmAsset, g relayGate) { delete(g, [2]string{relayUploader, relayOrgA}) },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			e := newRelayEnv(t)
			row := relayPending(relayOrgA, relayAssetID, int64(len(relayBody)))
			mutate(row, e.gate)
			e.rows[[2]string{relayOrgA, relayAssetID}] = row
			require.Error(t, relayPut(e.client(t, relaySecret), relayKey, relayBody))
			assert.False(t, e.stored(relayKey))
		})
	}
	t.Run("a body that is not the declared size", func(t *testing.T) {
		e := newRelayEnv(t)
		e.rows[[2]string{relayOrgA, relayAssetID}] = relayPending(relayOrgA, relayAssetID, int64(len(relayBody)))
		assert.Equal(t, http.StatusBadRequest, e.raw(t, relayOrgA, relayKey, len(relayBody), append(append([]byte{}, relayBody...), 'x')))
		assert.Equal(t, http.StatusBadRequest, e.raw(t, relayOrgA, relayKey, len(relayBody), relayBody[:3]))
		assert.False(t, e.stored(relayKey))
	})
}

func TestGtmAssetRelay_DeleteNeverRemovesAReadyAssetsObject(t *testing.T) {
	e := newRelayEnv(t)
	ctx := context.Background()
	c := e.client(t, relaySecret)
	require.NoError(t, e.bucket.Put(ctx, relayKey, bytes.NewReader(relayBody), gtm.PutOptions{ContentType: "text/plain", Size: int64(len(relayBody))}))

	ready := relayPending(relayOrgA, relayAssetID, int64(len(relayBody)))
	ready.Status = string(gtm.AssetReady)
	e.rows[[2]string{relayOrgA, relayAssetID}] = ready
	require.Error(t, c.Delete(ctx, relayKey), "a READY asset's bytes are never deleted through the relay")
	assert.True(t, e.stored(relayKey))

	// discard deletes the row first, then the objects.
	delete(e.rows, [2]string{relayOrgA, relayAssetID})
	require.NoError(t, c.Delete(ctx, relayKey+".upload"), "a missing object is not an error")
	require.NoError(t, c.Delete(ctx, relayKey))
	assert.False(t, e.stored(relayKey))
	require.Error(t, c.Delete(ctx, "gtm/org-a/x/y"))
}

// relayReadHook pauses a request at its first body read, after its initial
// authorization snapshot. The hook completes the competing operation first.
type relayReadHook struct {
	io.Reader
	onRead func()
}

func (r *relayReadHook) Read(p []byte) (int, error) {
	if r.onRead != nil {
		fn := r.onRead
		r.onRead = nil
		fn()
	}
	return r.Reader.Read(p)
}

func TestGtmAssetRelay_DelayedPutCannotReplaceTheWinningPut(t *testing.T) {
	for _, ready := range []bool{false, true} {
		t.Run(strconv.FormatBool(ready), func(t *testing.T) {
			e := newRelayEnv(t)
			row := relayPending(relayOrgA, relayAssetID, int64(len(relayBody)))
			e.rows[[2]string{relayOrgA, relayAssetID}] = row
			tok, err := auth.SignInternalServiceToken(relaySecret)
			require.NoError(t, err)
			q := url.Values{"org_id": {relayOrgA}, "key": {relayKey}, "content_type": {"text/plain"}, "size": {strconv.Itoa(len(relayBody))}}
			body := &relayReadHook{Reader: strings.NewReader(strings.Repeat("x", len(relayBody))), onRead: func() {
				// The second request commits while the first is still reading.
				require.NoError(t, relayPut(e.client(t, relaySecret), relayKey, relayBody))
				if ready {
					row.Status = string(gtm.AssetReady)
				}
			}}
			req := httptest.NewRequest(http.MethodPost, assetrelay.PutPath+"?"+q.Encode(), body)
			req.Header.Set("Authorization", "Bearer "+tok)
			res := httptest.NewRecorder()
			NewGtmAssetRelayHandler(e.deps()).ServeHTTP(res, req)
			require.Equal(t, http.StatusForbidden, res.Code)
			rc, err := e.bucket.Open(context.Background(), relayKey)
			require.NoError(t, err)
			defer func() { _ = rc.Close() }()
			got, err := io.ReadAll(rc)
			require.NoError(t, err)
			assert.Equal(t, relayBody, got)
		})
	}
}

// relaySnapshotRows returns the PENDING snapshot, but finalizes the live row
// before the caller can act on it, reproducing Delete versus MarkAssetReady.
type relaySnapshotRows struct {
	row *store.GtmAsset
}

func (r relaySnapshotRows) GetAsset(context.Context, string, string) (*store.GtmAsset, error) {
	snapshot := *r.row
	r.row.Status = string(gtm.AssetReady)
	return &snapshot, nil
}

func TestGtmAssetRelay_DeletePendingSnapshotCannotDeleteFinalizedObject(t *testing.T) {
	e := newRelayEnv(t)
	require.NoError(t, e.bucket.Put(context.Background(), relayKey, bytes.NewReader(relayBody), gtm.PutOptions{ContentType: "text/plain", Size: int64(len(relayBody))}))
	row := relayPending(relayOrgA, relayAssetID, int64(len(relayBody)))
	d := e.deps()
	d.Rows = relaySnapshotRows{row: row}
	tok, err := auth.SignInternalServiceToken(relaySecret)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, assetrelay.DeletePath, strings.NewReader(`{"org_id":"org-a","key":"gtm/org-a/01ASSET"}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	res := httptest.NewRecorder()
	NewGtmAssetRelayHandler(d).ServeHTTP(res, req)
	require.Equal(t, http.StatusForbidden, res.Code)
	assert.Equal(t, string(gtm.AssetReady), row.Status)
	assert.True(t, e.stored(relayKey))
}

func TestGtmAssetRelay_NoBucketIsAssetsUnavailable(t *testing.T) {
	srv := httptest.NewServer(NewGtmAssetRelayHandler(GtmAssetRelayDeps{Rows: relayRows{}, Gate: relayGate{}, Keys: oneKey(t, relaySecret)}))
	t.Cleanup(srv.Close)
	c, err := assetrelay.New(assetrelay.Deps{Worker: &configv1.WorkerConfig{GtmAssetsApiUrl: srv.URL}, Sign: func() (string, error) { return auth.SignInternalServiceToken(relaySecret) }})
	require.NoError(t, err)
	require.ErrorIs(t, relayPut(c, relayKey, relayBody), gtm.ErrAssetsUnavailable)
}
