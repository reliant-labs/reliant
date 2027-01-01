package deploytarget_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"

	"github.com/reliant-labs/forge/internal/bundle"
	"github.com/reliant-labs/forge/internal/cutjournal"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/modelpack"
	"github.com/reliant-labs/forge/internal/sbomoci"
	"github.com/reliant-labs/forge/internal/sbomoci/ocitest"
)

// The registry's storage fails one upload and the registry forgets its
// session. Every kind of artifact forge pushes in-process is pushed anyway,
// over a new session: a lapse of a moment does not fail a release build.
func TestEveryPushSurvivesALostUploadSession(t *testing.T) {
	t.Parallel()
	body := []byte("the bytes being pushed")
	pushTo := func(open func(string) (content.Pusher, error)) func(*testing.T, *ocitest.Registry) error {
		return func(_ *testing.T, reg *ocitest.Registry) error {
			repo, err := open(reg.Host() + "/org-1/acme/web")
			if err != nil {
				return err
			}
			return repo.Push(context.Background(), content.NewDescriptorFromBytes(ocispec.MediaTypeImageLayer, body), bytes.NewReader(body))
		}
	}
	for name, push := range map[string]func(*testing.T, *ocitest.Registry) error{
		"source maps": func(_ *testing.T, reg *ocitest.Registry) error {
			_, err := deploytarget.PushSourcemapsArtifact(context.Background(), reg.Host()+"/org-1/acme/web-sourcemaps", "b1",
				deploytarget.SourcemapBuild{Project: "acme", Frontend: "web", BuildID: "b1"}, body)
			return err
		},
		"static site": func(_ *testing.T, reg *ocitest.Registry) error {
			_, err := deploytarget.PushStaticSiteArtifact(context.Background(), reg.Host()+"/org-1/acme/web", body)
			return err
		},
		"file copy": func(t *testing.T, reg *ocitest.Registry) error {
			file := filepath.Join(t.TempDir(), "functions.tgz")
			if err := os.WriteFile(file, body, 0o600); err != nil {
				return err
			}
			sum := sha256.Sum256(body)
			_, err := deploytarget.PushFileCopy(context.Background(), reg.Host()+"/org-1/acme/files",
				deploytarget.FileCopySource{Path: file, Integrity: "sha256:" + hex.EncodeToString(sum[:]), Size: int64(len(body))})
			return err
		},
		"mirrored image": func(t *testing.T, reg *ocitest.Registry) error {
			upstream := ocitest.New(t, nil)
			// PutSubject's manifest names a config blob it does not store.
			repo, err := bundle.NewRepository(upstream.Host() + "/library/whoami")
			if err != nil {
				return err
			}
			if err := repo.Push(context.Background(), ocispec.DescriptorEmptyJSON, bytes.NewReader(ocispec.DescriptorEmptyJSON.Data)); err != nil {
				return err
			}
			_, err = deploytarget.MirrorImage(context.Background(), upstream.PutSubject("library/whoami", "v1"), reg.Host()+"/org-1/acme/library/whoami")
			return err
		},
		"sbom": func(_ *testing.T, reg *ocitest.Registry) error {
			_, err := sbomoci.Attach(context.Background(), reg.PutSubject("org-1/acme/api", "v1"), []byte(`{"bomFormat":"CycloneDX","specVersion":"1.6"}`), sbomoci.AttachOptions{})
			return err
		},
		"bundle":      pushTo(func(r string) (content.Pusher, error) { return bundle.NewRepository(r) }),
		"cut journal": pushTo(func(r string) (content.Pusher, error) { return cutjournal.Open(r) }),
		"model":       pushTo(func(r string) (content.Pusher, error) { return modelpack.NewRepository(r) }),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var failed atomic.Bool
			reg := ocitest.New(t, func(r *ocitest.Registry) {
				r.FailUpload = func(method string) (int, string) {
					if method == http.MethodPut && failed.CompareAndSwap(false, true) {
						return http.StatusServiceUnavailable, "UNKNOWN"
					}
					return 0, ""
				}
			})
			if err := push(t, reg); err != nil {
				t.Fatalf("one 503 failed the push: %v\nrequests:\n%s", err, strings.Join(reg.Requests(), "\n"))
			}
			if !failed.Load() {
				t.Fatal("the push uploaded nothing, so it proved nothing")
			}
		})
	}
}
