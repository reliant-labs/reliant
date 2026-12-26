package store_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
)

// A person's sidebar.projects setting, as the web writes it.
func (w *linkWorld) sidebar(user, value string) {
	w.t.Helper()
	w.exec(`INSERT INTO settings (id, user_id, key, value, value_type, created_at, updated_at)
VALUES ('s-' || $1, $1, 'sidebar.projects', $2, 'json', $3, $3)`, user, value, linkEpoch)
}

func (w *linkWorld) sidebarValue(user string) string {
	w.t.Helper()
	var v string
	require.NoError(w.t, w.env.SQL.QueryRowContext(context.Background(),
		`SELECT value FROM settings WHERE user_id = $1 AND key = 'sidebar.projects' AND project_id IS NULL`, user).Scan(&v))
	return v
}

// hiddenIn is user's hidden list for org.
func (w *linkWorld) hiddenIn(user, org string) []string {
	w.t.Helper()
	var orgs map[string]struct {
		Hidden []string `json:"hidden"`
	}
	require.NoError(w.t, json.Unmarshal([]byte(w.sidebarValue(user)), &orgs))
	return orgs[org].Hidden
}

// Every person who hid the app-only row keeps the project made for it
// hidden; the app key stays, every other key survives, and a person who did
// not hide it (or hid it in another org) is untouched.
func TestLinkAppToProject_CreatedProjectInheritsEveryHide(t *testing.T) {
	w := newLinkWorld(t)
	w.sidebar(linkOwner, `{"org-a":{"pinned":["p-1"],"hidden":["p-9","app:shop"],"show_all":true,"future":{"x":1}},"org-b":{"hidden":["app:shop"]}}`)
	w.sidebar("u-member", `{"org-a":{"hidden":["app:shop"]}}`)
	w.sidebar("u-other", `{"org-a":{"hidden":["app:shopping"]}}`)
	w.sidebar("u-elsewhere", `{"org-b":{"hidden":["app:shop"]}}`)
	otherBefore, elsewhereBefore := w.sidebarValue("u-other"), w.sidebarValue("u-elsewhere")

	res := w.linkApp(shopApp(nil))
	require.Equal(t, store.AppLinkCreated, res.Outcome)

	assert.Equal(t, []string{"p-9", "app:shop", res.ProjectID}, w.hiddenIn(linkOwner, linkOrg))
	assert.Equal(t, []string{"app:shop"}, w.hiddenIn(linkOwner, "org-b"), "another org's entry is its own")
	assert.Equal(t, []string{"app:shop", res.ProjectID}, w.hiddenIn("u-member", linkOrg), "every person who hid it, not only the owner")
	assert.Equal(t, otherBefore, w.sidebarValue("u-other"), "a different app's key is not a match")
	assert.Equal(t, elsewhereBefore, w.sidebarValue("u-elsewhere"))

	var owner map[string]map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(w.sidebarValue(linkOwner)), &owner))
	assert.JSONEq(t, `["p-1"]`, string(owner[linkOrg]["pinned"]))
	assert.JSONEq(t, `true`, string(owner[linkOrg]["show_all"]))
	assert.JSONEq(t, `{"x":1}`, string(owner[linkOrg]["future"]), "a newer build's key survives")

	// Idempotent: confirming the link writes nothing more.
	before := w.sidebarValue(linkOwner)
	again := w.linkApp(shopApp(nil))
	require.Equal(t, store.AppLinkLinked, again.Outcome)
	assert.Equal(t, before, w.sidebarValue(linkOwner))
}

// A person who later shows the project again is not overridden by a
// re-confirmed link (the reconciler's daily "linked").
func TestLinkAppToProject_LinkedDoesNotReHide(t *testing.T) {
	w := newLinkWorld(t)
	w.sidebar(linkOwner, `{"org-a":{"hidden":["app:shop"]}}`)
	res := w.linkApp(shopApp(nil))
	require.Equal(t, store.AppLinkCreated, res.Outcome)
	w.exec(`UPDATE settings SET value = '{"org-a":{"hidden":["app:shop"]}}' WHERE user_id = $1`, linkOwner)

	require.Equal(t, store.AppLinkLinked, w.linkApp(shopApp(nil)).Outcome)
	assert.Equal(t, []string{"app:shop"}, w.hiddenIn(linkOwner, linkOrg))
}

// A dry run hides nothing.
func TestLinkAppToProject_DryRunCarriesNoHide(t *testing.T) {
	w := newLinkWorld(t)
	w.sidebar(linkOwner, `{"org-a":{"hidden":["app:shop"]}}`)
	before := w.sidebarValue(linkOwner)
	res := w.linkApp(shopApp(func(in *store.LinkAppToProjectInput) { in.DryRun = true }))
	require.Equal(t, store.AppLinkCreated, res.Outcome)
	assert.Equal(t, before, w.sidebarValue(linkOwner))
}

// An app attached to a person's own project never hides that project; one
// attached to a project an earlier app's link made carries the hide.
func TestLinkAppToProject_AttachCarriesHideOnlyToAProjectMadeForAnApp(t *testing.T) {
	w := newLinkWorld(t)
	w.project("p-mine", linkOwner, linkOrg)
	w.repo("r-mine", "p-mine", "", "https://github.com/acme/shop")
	w.sidebar(linkOwner, `{"org-a":{"hidden":["app:shop","app:cart"]}}`)

	res := w.linkApp(shopApp(withRemote))
	require.Equal(t, store.LinkAppToProjectResult{Outcome: store.AppLinkAttached, ProjectID: "p-mine", LinkedBy: store.AppLinkedByRemote}, res)
	assert.Equal(t, []string{"app:shop", "app:cart"}, w.hiddenIn(linkOwner, linkOrg), "the person's own project stays shown")

	// blog gets a project of its own; cart, from the same remote, attaches to it.
	blog := w.linkApp(store.LinkAppToProjectInput{OrgID: linkOrg, AppID: "app-blog", AppName: "blog", OwnerUserID: linkOwner,
		Remote: "github.com/acme/blog"})
	require.Equal(t, store.AppLinkCreated, blog.Outcome)
	cart := w.linkApp(store.LinkAppToProjectInput{OrgID: linkOrg, AppID: "app-cart", AppName: "cart", OwnerUserID: linkOwner,
		Remote: "github.com/acme/blog", Subpath: "cart"})
	require.Equal(t, store.AppLinkAttached, cart.Outcome)
	require.Equal(t, blog.ProjectID, cart.ProjectID)
	assert.Equal(t, []string{"app:shop", "app:cart", blog.ProjectID}, w.hiddenIn(linkOwner, linkOrg))
}

// The v1 route's created project inherits the hide too.
func TestEnsureProjectForApp_CreatedProjectInheritsHide(t *testing.T) {
	w := newLinkWorld(t)
	w.sidebar(linkOwner, `{"org-a":{"hidden":["app:blog"]}}`)
	res, err := store.EnsureProjectForApp(context.Background(), w.env.ORM, store.EnsureProjectForAppInput{
		OrgID: linkOrg, UserID: linkOwner, AppName: "blog", Remote: "github.com/acme/blog"})
	require.NoError(t, err)
	require.True(t, res.Created)
	assert.Equal(t, []string{"app:blog", res.ProjectID}, w.hiddenIn(linkOwner, linkOrg))
}

// The next v1 deploy of an app finds its link standing, and does not hide a
// project the person has shown again.
func TestEnsureProjectForApp_RepeatDoesNotReHide(t *testing.T) {
	w := newLinkWorld(t)
	w.sidebar(linkOwner, `{"org-a":{"hidden":["app:blog"]}}`)
	in := store.EnsureProjectForAppInput{OrgID: linkOrg, UserID: linkOwner, AppName: "blog", Remote: "github.com/acme/blog"}
	first, err := store.EnsureProjectForApp(context.Background(), w.env.ORM, in)
	require.NoError(t, err)
	require.Equal(t, []string{"app:blog", first.ProjectID}, w.hiddenIn(linkOwner, linkOrg))
	w.exec(`UPDATE settings SET value = '{"org-a":{"hidden":["app:blog"]}}' WHERE user_id = $1`, linkOwner)

	again, err := store.EnsureProjectForApp(context.Background(), w.env.ORM, in)
	require.NoError(t, err)
	require.Equal(t, store.EnsureProjectForAppResult{ProjectID: first.ProjectID}, again)
	assert.Equal(t, []string{"app:blog"}, w.hiddenIn(linkOwner, linkOrg))
}

// An app that is linked to one project hides no other project that a v1
// deploy from another remote finds or creates.
func TestEnsureProjectForApp_LinkedElsewhereCarriesNoHide(t *testing.T) {
	w := newLinkWorld(t)
	blog := w.linkApp(store.LinkAppToProjectInput{OrgID: linkOrg, AppID: "app-blog", AppName: "blog", OwnerUserID: linkOwner,
		Remote: "github.com/acme/blog"})
	require.Equal(t, store.AppLinkCreated, blog.Outcome)
	cart := w.linkApp(store.LinkAppToProjectInput{OrgID: linkOrg, AppID: "app-cart", AppName: "cart", OwnerUserID: linkOwner,
		Remote: "github.com/acme/cart"})
	require.Equal(t, store.AppLinkCreated, cart.Outcome)
	w.sidebar(linkOwner, `{"org-a":{"hidden":["app:cart"]}}`)

	found, err := store.EnsureProjectForApp(context.Background(), w.env.ORM, store.EnsureProjectForAppInput{
		OrgID: linkOrg, UserID: linkOwner, AppName: "cart", Remote: "github.com/acme/blog"})
	require.NoError(t, err)
	require.Equal(t, store.EnsureProjectForAppResult{ProjectID: blog.ProjectID}, found)
	created, err := store.EnsureProjectForApp(context.Background(), w.env.ORM, store.EnsureProjectForAppInput{
		OrgID: linkOrg, UserID: linkOwner, AppName: "cart", Remote: "github.com/acme/cart-next"})
	require.NoError(t, err)
	require.True(t, created.Created)

	assert.Equal(t, []string{"app:cart"}, w.hiddenIn(linkOwner, linkOrg))
	assert.Equal(t, cart.ProjectID, w.link("cart").ProjectID, "the app's link stays where it was")
}

// A setting that is not the expected shape is left as it was and never fails
// the link.
func TestLinkAppToProject_UnreadableSettingIsLeftAlone(t *testing.T) {
	w := newLinkWorld(t)
	w.sidebar(linkOwner, `not json "app:shop"`)
	w.sidebar("u-member", `{"org-a":{"hidden":"app:shop"}}`)
	res := w.linkApp(shopApp(nil))
	require.Equal(t, store.AppLinkCreated, res.Outcome)
	assert.Equal(t, `not json "app:shop"`, w.sidebarValue(linkOwner))
	assert.Equal(t, `{"org-a":{"hidden":"app:shop"}}`, w.sidebarValue("u-member"))
}
