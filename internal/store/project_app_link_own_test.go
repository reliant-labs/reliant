package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
)

// A deploy's app is linked only to the deployer's own projects: a colleague
// deleting theirs must not take the app along.
func TestLinkAppToProject_NeverAttachesToAColleaguesProject(t *testing.T) {
	for _, c := range []struct {
		name    string
		deleted bool
	}{
		{"a colleague's project with the same repository", false},
		{"a colleague's deleted project, which holds nothing of yours", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newLinkWorld(t)
			w.project("p-theirs", "u-colleague", linkOrg)
			w.repo("r-theirs", "p-theirs", "", "https://github.com/acme/shop")
			w.forgeApp("r-theirs", "apps/web", "shop")
			w.exec(`UPDATE projects SET visibility = 'org', shared_at = now() WHERE id = 'p-theirs'`)
			if c.deleted {
				w.deleteProject("p-theirs")
			}

			res := w.linkApp(shopApp(withRemote))
			require.Equal(t, store.AppLinkCreated, res.Outcome)
			assert.NotEqual(t, "p-theirs", res.ProjectID)
			l := w.link("shop")
			require.NotNil(t, l)
			assert.Equal(t, res.ProjectID, l.ProjectID)
			assert.Equal(t, 1, w.count(`SELECT count(*) FROM projects WHERE id = $1 AND user_id = $2`, res.ProjectID, linkOwner))
		})
	}
}
