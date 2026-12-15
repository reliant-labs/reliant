package github_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestListOpenPRsPagination(t *testing.T) {
	for _, tc := range []struct {
		name           string
		pages, matches int
		truncated      bool
	}{
		{"empty", 1, 0, false}, {"matching", 1, 1, false}, {"multiple pages", 3, 3, false}, {"truncated", 11, 10, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t)
			calls := 0
			path := "/repos/acme/app/pulls"
			f.on("GET", path, func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				if calls < tc.pages {
					w.Header().Set("Link", fmt.Sprintf("<%s%s?page=%d>; rel=\"next\"", f.srv.URL, path, calls+1))
				}
				if tc.matches == 0 {
					_, _ = w.Write([]byte(`[]`))
					return
				}
				_, _ = w.Write([]byte(`[{"number":1,"title":"patch","html_url":"https://github.com/acme/app/pull/1","body":"marker"},{"number":2,"body":null},{"number":3,"body":"unrelated"}]`))
			})
			res := f.run("pr.list_open", map[string]any{"owner": "acme", "repo": "app", "marker": "marker"})
			out := data(t, res)
			require.Len(t, out["items"], tc.matches)
			require.Equal(t, tc.truncated, res.Truncated)
			require.Equal(t, tc.truncated, out["truncated"])
		})
	}
}
