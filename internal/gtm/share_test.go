// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

const testShareOrigin = "https://share.example.com"

type shareFixture struct {
	svc   Service
	st    Store
	blobs *fakeBlobs
	now   time.Time
	// allowed is the gate's answer for (user, org); nil allows orgA.
	allowed func(userID, orgID string) bool
	notices []ShareLink
}

type recordNotices struct{ f *shareFixture }

func (r recordNotices) FirstView(_ context.Context, l ShareLink) error {
	r.f.notices = append(r.f.notices, l)
	return nil
}

func newShareFixture(t *testing.T, origin string) *shareFixture {
	t.Helper()
	f := &shareFixture{st: NewStore(storetest.New(t).ORM), blobs: newFakeBlobs(), now: time.Now().UTC().Truncate(time.Microsecond)}
	f.blobs.now = func() time.Time { return f.now }
	gate := &featuregate.MockGate{AllowedFunc: func(_ context.Context, feat featuregate.Feature, userID, orgID string) (bool, error) {
		if feat != featuregate.GTM || userID == "" {
			return false, nil
		}
		if f.allowed != nil {
			return f.allowed(userID, orgID), nil
		}
		return orgID == orgA, nil
	}}
	f.svc = New(Deps{
		Store:        f.st,
		Gate:         gate,
		Clock:        &MockClock{NowFunc: func() time.Time { return f.now }},
		Assets:       f.blobs,
		Cfg:          &configv1.GtmConfig{ShareOrigin: origin, AllowedOrgIds: []string{orgA}},
		ShareNotices: recordNotices{f},
	})
	return f
}

func (f *shareFixture) item(t *testing.T, body string) Item {
	t.Helper()
	it, err := f.svc.CreateItem(context.Background(), person, CreateItemInput{Format: FormatLongPost, Title: "November update", BodyMD: body})
	require.NoError(t, err)
	return it
}

func (f *shareFixture) asset(t *testing.T, filename, contentType string, data []byte) string {
	t.Helper()
	ctx := context.Background()
	id := ulid.Make().String()
	it := f.item(t, "files")
	row := &store.GtmAsset{
		ID: id, OrgID: orgA, ItemID: &it.ID, ObjectKey: assetKey(orgA, id), Filename: filename, ContentType: contentType,
		Status: string(AssetPending), UploadedBy: person.UserID, Source: string(AssetSourcePerson), CreatedAt: f.now,
	}
	require.NoError(t, f.st.CreateAsset(ctx, row))
	require.NoError(t, f.st.MarkAssetReady(ctx, orgA, id, contentType, int64(len(data)), strings.Repeat("a", 64), f.now.Add(-time.Hour)))
	f.blobs.objects[row.ObjectKey] = data
	return id
}

func tokenOf(t *testing.T, url string) string {
	t.Helper()
	require.True(t, strings.HasPrefix(url, testShareOrigin+"/s/"), url)
	return strings.TrimPrefix(url, testShareOrigin+"/s/")
}

func (f *shareFixture) open(token string, kind ShareViewKind, client ShareClient) (SharedContent, error) {
	return f.svc.OpenShare(context.Background(), OpenShareInput{Token: token, Kind: kind, Client: client, Record: true})
}

func TestShareOrigin(t *testing.T) {
	for in, want := range map[string]string{
		"":                             "",
		"https://share.reliantlabs.io": "https://share.reliantlabs.io",
		"https://Share.Example.com/":   "https://share.example.com",
		"http://localhost:8080":        "http://localhost:8080",
	} {
		got, err := ShareOrigin(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, bad := range []string{"share.example.com", "http://share.example.com", "https://share.example.com/s", "https://u@share.example.com", "ftp://x"} {
		_, err := ShareOrigin(bad)
		assert.Error(t, err, bad)
	}
}

func TestShareTokens(t *testing.T) {
	token, hash, err := newShareToken()
	require.NoError(t, err)
	assert.Len(t, token, 22, "128 bits, base64url")
	assert.True(t, ValidShareToken(token))
	assert.Equal(t, ShareTokenHash(token), hash)
	assert.Regexp(t, `^[0-9a-f]{64}$`, hash)
	other, _, err := newShareToken()
	require.NoError(t, err)
	assert.NotEqual(t, token, other)
	for _, bad := range []string{"", "short", token + "A", strings.Repeat("!", 22), token[:21] + "="} {
		assert.False(t, ValidShareToken(bad), bad)
	}
}

func TestShareLinks(t *testing.T) {
	ctx := context.Background()

	t.Run("off without a share origin", func(t *testing.T) {
		f := newShareFixture(t, "")
		it := f.item(t, "Hello")
		_, err := f.svc.CreateShareLink(ctx, person, CreateShareLinkInput{ItemID: it.ID, Activate: true})
		require.ErrorIs(t, err, ErrShareLinksUnavailable)
		_, err = f.open(strings.Repeat("A", 22), ShareViewPage, ShareClientBrowser)
		require.ErrorIs(t, err, ErrNotFound)
	})

	t.Run("an agent makes a DRAFT, which serves nothing until a person activates it", func(t *testing.T) {
		f := newShareFixture(t, testShareOrigin)
		it := f.item(t, "Revenue grew.\n\n<script>alert(1)</script>")
		_, err := f.svc.CreateShareLink(ctx, agent, CreateShareLinkInput{ItemID: it.ID, Activate: true})
		require.ErrorIs(t, err, ErrPersonOnly)

		draft, err := f.svc.CreateShareLink(ctx, agent, CreateShareLinkInput{ItemID: it.ID, Label: "partners"})
		require.NoError(t, err)
		assert.Equal(t, ShareLinkDraft, draft.Status)
		assert.Equal(t, WrittenByAgent, draft.CreatedByKind)
		assert.False(t, draft.Live)
		token := tokenOf(t, draft.URL)

		stored, err := f.st.GetShareLink(ctx, orgA, draft.ID)
		require.NoError(t, err)
		assert.Equal(t, ShareTokenHash(token), stored.TokenHash)
		assert.NotContains(t, stored.TokenHash, token, "only the hash is stored")
		assert.Equal(t, "chat-1", stored.CreatedChatID)

		_, err = f.open(token, ShareViewPage, ShareClientBrowser)
		require.ErrorIs(t, err, ErrNotFound, "a DRAFT serves nothing")

		_, err = f.svc.ActivateShareLink(ctx, agent, ShareLinkRef{ID: draft.ID, ExpectedRevision: 1})
		require.ErrorIs(t, err, ErrPersonOnly)
		_, err = f.svc.ActivateShareLink(ctx, person, ShareLinkRef{ID: draft.ID, ExpectedRevision: 2})
		var rc *RevisionConflictError
		require.ErrorAs(t, err, &rc)

		active, err := f.svc.ActivateShareLink(ctx, person, ShareLinkRef{ID: draft.ID, ExpectedRevision: 1})
		require.NoError(t, err)
		assert.Equal(t, ShareLinkActive, active.Status)
		assert.True(t, active.Live)
		assert.Equal(t, person.UserID, active.ActivatedBy)
		assert.Equal(t, "November update", active.SnapshotTitle)
		assert.Empty(t, active.URL, "the url is returned once")
		_, err = f.svc.ActivateShareLink(ctx, person, ShareLinkRef{ID: draft.ID, ExpectedRevision: active.Revision})
		require.ErrorIs(t, err, ErrShareLinkNotDraft)

		got, err := f.open(token, ShareViewPage, ShareClientBrowser)
		require.NoError(t, err)
		assert.Equal(t, ShareTargetItem, got.Kind)
		assert.Equal(t, "November update", got.Title)
		assert.Equal(t, it.BodyMD, got.BodyMD)
		assert.False(t, got.PerRecipient)
		assert.True(t, got.DeploymentOrg)
		_, err = f.open(token, ShareViewDownload, ShareClientBrowser)
		require.ErrorIs(t, err, ErrNotFound, "an item has no file")
	})

	t.Run("an org the deployment does not name is not its own", func(t *testing.T) {
		f := newShareFixture(t, testShareOrigin)
		f.allowed = func(string, string) bool { return true }
		other := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson}
		it, err := f.svc.CreateItem(ctx, other, CreateItemInput{Format: FormatOther, Title: "Report", BodyMD: "**Prepared by:** Reliant Labs"})
		require.NoError(t, err)
		link, err := f.svc.CreateShareLink(ctx, other, CreateShareLinkInput{ItemID: it.ID, Activate: true})
		require.NoError(t, err)
		got, err := f.open(tokenOf(t, link.URL), ShareViewPage, ShareClientBrowser)
		require.NoError(t, err)
		assert.False(t, got.DeploymentOrg)
	})

	t.Run("a link serves its snapshot until a person re-snapshots it", func(t *testing.T) {
		f := newShareFixture(t, testShareOrigin)
		it := f.item(t, "v1")
		link, err := f.svc.CreateShareLink(ctx, person, CreateShareLinkInput{ItemID: it.ID, Activate: true})
		require.NoError(t, err)
		token := tokenOf(t, link.URL)
		_, err = f.svc.UpdateItem(ctx, person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, BodyMD: ptr("v2")})
		require.NoError(t, err)
		got, err := f.open(token, ShareViewPage, ShareClientBrowser)
		require.NoError(t, err)
		assert.Equal(t, "v1", got.BodyMD)

		_, err = f.svc.UpdateShareLink(ctx, agent, UpdateShareLinkInput{ID: link.ID, ExpectedRevision: link.Revision, Resnapshot: true})
		require.ErrorIs(t, err, ErrPersonOnly)
		re, err := f.svc.UpdateShareLink(ctx, person, UpdateShareLinkInput{ID: link.ID, ExpectedRevision: link.Revision, Resnapshot: true, Label: ptr("new")})
		require.NoError(t, err)
		assert.Equal(t, int32(2), re.SnapshotRevision)
		assert.Equal(t, "new", re.Label)
		got, err = f.open(token, ShareViewPage, ShareClientBrowser)
		require.NoError(t, err)
		assert.Equal(t, "v2", got.BodyMD)
	})

	t.Run("revoked and expired links are the bare not found", func(t *testing.T) {
		f := newShareFixture(t, testShareOrigin)
		it := f.item(t, "Hello")
		in := time.Hour
		at := f.now.Add(in)
		link, err := f.svc.CreateShareLink(ctx, person, CreateShareLinkInput{ItemID: it.ID, Activate: true, ExpiresAt: &at})
		require.NoError(t, err)
		token := tokenOf(t, link.URL)
		_, err = f.open(token, ShareViewPage, ShareClientBrowser)
		require.NoError(t, err)
		f.now = f.now.Add(2 * in)
		_, err = f.open(token, ShareViewPage, ShareClientBrowser)
		require.ErrorIs(t, err, ErrNotFound)

		later := f.now.Add(in)
		upd, err := f.svc.UpdateShareLink(ctx, person, UpdateShareLinkInput{ID: link.ID, ExpectedRevision: link.Revision, ExpiresAt: &later})
		require.NoError(t, err)
		_, err = f.open(token, ShareViewPage, ShareClientBrowser)
		require.NoError(t, err)

		rev, err := f.svc.RevokeShareLink(ctx, person, ShareLinkRef{ID: link.ID, ExpectedRevision: upd.Revision})
		require.NoError(t, err)
		assert.Equal(t, ShareLinkRevoked, rev.Status)
		_, err = f.open(token, ShareViewPage, ShareClientBrowser)
		require.ErrorIs(t, err, ErrNotFound)
		_, err = f.svc.UpdateShareLink(ctx, person, UpdateShareLinkInput{ID: link.ID, ExpectedRevision: rev.Revision, ClearExpiresAt: true})
		require.ErrorIs(t, err, ErrShareLinkRevoked)

		past := f.now.Add(-time.Minute)
		_, err = f.svc.CreateShareLink(ctx, person, CreateShareLinkInput{ItemID: it.ID, ExpiresAt: &past})
		var v *ValidationError
		require.ErrorAs(t, err, &v)
		assert.Equal(t, "expires_at", v.Field)
	})

	t.Run("a link stops when its org loses GTM or its activator leaves", func(t *testing.T) {
		f := newShareFixture(t, testShareOrigin)
		link, err := f.svc.CreateShareLink(ctx, person, CreateShareLinkInput{ItemID: f.item(t, "Hi").ID, Activate: true})
		require.NoError(t, err)
		f.allowed = func(userID, _ string) bool { return userID != person.UserID }
		_, err = f.open(tokenOf(t, link.URL), ShareViewPage, ShareClientBrowser)
		require.ErrorIs(t, err, ErrNotFound)
	})

	t.Run("views: a browser's first open counts and notifies once; scanners are recorded only", func(t *testing.T) {
		f := newShareFixture(t, testShareOrigin)
		it := f.item(t, "Hi")
		link, err := f.svc.CreateShareLink(ctx, person, CreateShareLinkInput{ItemID: it.ID, Activate: true})
		require.NoError(t, err)
		token := tokenOf(t, link.URL)
		_, err = f.open(token, ShareViewPage, ShareClientMailScanner)
		require.NoError(t, err)
		assert.Empty(t, f.notices, "a scanner's open is not the recipient's")
		_, err = f.svc.OpenShare(ctx, OpenShareInput{Token: token, Kind: ShareViewPage, Client: ShareClientBrowser})
		require.NoError(t, err)
		assert.Empty(t, f.notices, "a HEAD records nothing")
		for range 2 {
			_, err = f.open(token, ShareViewPage, ShareClientBrowser)
			require.NoError(t, err)
		}
		require.Len(t, f.notices, 1)
		assert.Equal(t, int32(1), f.notices[0].ViewCount)
		require.NotNil(t, f.notices[0].FirstViewedAt)

		links, err := f.svc.ListShareLinks(ctx, person, ListShareLinksInput{ItemID: it.ID})
		require.NoError(t, err)
		require.Len(t, links.Links, 1)
		assert.Equal(t, int32(2), links.Links[0].ViewCount)
		assert.Empty(t, links.Links[0].URL)

		views, err := f.svc.ListShareViews(ctx, agent, ListShareViewsInput{LinkID: link.ID})
		require.NoError(t, err)
		require.Len(t, views.Views, 3)
		clients := map[ShareClient]int{}
		for _, v := range views.Views {
			clients[v.Client]++
		}
		assert.Equal(t, map[ShareClient]int{ShareClientBrowser: 2, ShareClientMailScanner: 1}, clients)

		_, err = f.svc.ListShareViews(ctx, Actor{UserID: "u", OrgID: orgB, Kind: ActorPerson}, ListShareViewsInput{LinkID: link.ID})
		require.ErrorIs(t, err, ErrNotFound, "another org's link")
	})

	t.Run("a per-recipient link names its contact, and says so", func(t *testing.T) {
		f := newShareFixture(t, testShareOrigin)
		now := f.now
		acct := &store.GtmAccount{ID: "acct-1", OrgID: orgA, Name: "Acme Ventures", Source: string(SourceWeb), Revision: 1, CreatedBy: "u", UpdatedBy: "u", CreatedAt: now, UpdatedAt: now}
		require.NoError(t, f.st.CreateAccount(ctx, acct))
		require.NoError(t, f.st.CreateContact(ctx, &store.GtmContact{ID: "c-1", OrgID: orgA, AccountID: &acct.ID, Name: "Jane Doe", Source: string(SourcePerson),
			Revision: 1, CreatedBy: "u", UpdatedBy: "u", CreatedAt: now, UpdatedAt: now}))
		it := f.item(t, "Hi")
		_, err := f.svc.CreateShareLink(ctx, agent, CreateShareLinkInput{ItemID: it.ID, RecipientContactID: "missing"})
		var link *LinkError
		require.ErrorAs(t, err, &link)
		l, err := f.svc.CreateShareLink(ctx, person, CreateShareLinkInput{ItemID: it.ID, RecipientContactID: "c-1", Activate: true})
		require.NoError(t, err)
		assert.Equal(t, "Jane Doe (Acme Ventures)", l.RecipientLabel)
		got, err := f.open(tokenOf(t, l.URL), ShareViewPage, ShareClientBrowser)
		require.NoError(t, err)
		assert.True(t, got.PerRecipient)
		assert.NotContains(t, got.BodyMD+got.Title, "Jane", "the page carries nothing but the item")
	})

	t.Run("asset links: inline-only needs an inline type; a download mints a fresh URL", func(t *testing.T) {
		f := newShareFixture(t, testShareOrigin)
		pdf := f.asset(t, "deck.pdf", "application/pdf", pdfBytes)
		png := f.asset(t, "chart.png", "image/png", pngBytes)
		_, err := f.svc.CreateShareLink(ctx, person, CreateShareLinkInput{AssetID: pdf, AllowDownload: ptr(false)})
		var v *ValidationError
		require.ErrorAs(t, err, &v)
		assert.Equal(t, "allow_download", v.Field)

		l, err := f.svc.CreateShareLink(ctx, person, CreateShareLinkInput{AssetID: pdf, Activate: true})
		require.NoError(t, err)
		token := tokenOf(t, l.URL)
		page, err := f.open(token, ShareViewPage, ShareClientBrowser)
		require.NoError(t, err)
		assert.Equal(t, "deck.pdf", page.Filename)
		assert.Equal(t, int64(len(pdfBytes)), page.SizeBytes)
		assert.Empty(t, page.DownloadURL)
		dl, err := f.open(token, ShareViewDownload, ShareClientBrowser)
		require.NoError(t, err)
		assert.Contains(t, dl.DownloadURL, "https://bucket.example/")
		require.NotEmpty(t, f.blobs.gets)
		assert.False(t, f.blobs.gets[len(f.blobs.gets)-1].Inline, "a pdf downloads")

		img, err := f.svc.CreateShareLink(ctx, person, CreateShareLinkInput{AssetID: png, AllowDownload: ptr(false), Activate: true})
		require.NoError(t, err)
		_, err = f.open(tokenOf(t, img.URL), ShareViewDownload, ShareClientBrowser)
		require.NoError(t, err)
		assert.True(t, f.blobs.gets[len(f.blobs.gets)-1].Inline)

		delete(f.blobs.objects, assetKey(orgA, pdf))
		_, err = f.open(token, ShareViewDownload, ShareClientBrowser)
		require.ErrorIs(t, err, ErrAssetNotReady)
	})

	t.Run("asset links with no storage are unavailable, never a panic", func(t *testing.T) {
		f := newShareFixture(t, testShareOrigin)
		id := f.asset(t, "chart.png", "image/png", pngBytes)
		l, err := f.svc.CreateShareLink(ctx, person, CreateShareLinkInput{AssetID: id, Activate: true})
		require.NoError(t, err)
		f.svc.(*service).assets = nil
		_, err = f.svc.CreateShareLink(ctx, person, CreateShareLinkInput{AssetID: id})
		require.ErrorIs(t, err, ErrAssetsUnavailable)
		_, err = f.open(tokenOf(t, l.URL), ShareViewPage, ShareClientBrowser)
		require.ErrorIs(t, err, ErrAssetsUnavailable)
	})
}
