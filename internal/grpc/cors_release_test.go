package grpc

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/serverkit"
)

// forge's release handshake crosses origins in both directions: the web
// runtime's release interceptor (in node_modules, so the source scan of
// TestCORSAllowsEveryWebClientRequestHeader cannot see it) sends the tab's
// release, and serverkit.ReleaseInterceptor in the user chain answers with
// this server's. A dogfood frontend on another origin is refused at preflight
// when the request headers are missing from the allow-list, and never learns
// a new release is out when the response headers are not exposed.
func TestCORSAdmitsForgeReleaseHandshake(t *testing.T) {
	handler := newCORSHandler([]string{webClientTestOrigin})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(serverkit.ReleaseHeader, "r31")
		w.Header().Set(serverkit.ReleaseSeqHeader, "310")
	}))

	t.Run("preflight allows the request headers", func(t *testing.T) {
		// A browser names every non-safelisted header of the call in one
		// preflight; one unlisted name refuses the whole call.
		sent := []string{"authorization", "content-type", serverkit.ReleaseHeader, serverkit.ReleaseSeqHeader}
		req := httptest.NewRequest(http.MethodOptions, "/reliant.v1.FileSystemService/GetFileTree", nil)
		req.Header.Set("Origin", webClientTestOrigin)
		req.Header.Set("Access-Control-Request-Method", http.MethodPost)
		req.Header.Set("Access-Control-Request-Headers", strings.Join(sent, ","))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		allowed := rec.Header().Get("Access-Control-Allow-Headers")
		for _, name := range sent {
			if !headerListContains(allowed, name) {
				t.Errorf("preflight does not allow %q (Access-Control-Allow-Headers: %q)", name, allowed)
			}
		}
	})

	t.Run("response exposes the release headers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/reliant.v1.FileSystemService/GetFileTree", nil)
		req.Header.Set("Origin", webClientTestOrigin)
		req.Header.Set(serverkit.ReleaseHeader, "r30")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		exposed := rec.Header().Get("Access-Control-Expose-Headers")
		for _, name := range []string{serverkit.ReleaseHeader, serverkit.ReleaseSeqHeader, serverkit.MinClientReleaseHeader} {
			if !headerListContains(exposed, name) {
				t.Errorf("CORS does not expose %q (Access-Control-Expose-Headers: %q)", name, exposed)
			}
		}
		if got := rec.Header().Get(serverkit.ReleaseHeader); got != "r31" {
			t.Errorf("%s = %q, want the server's release r31", serverkit.ReleaseHeader, got)
		}
	})
}
