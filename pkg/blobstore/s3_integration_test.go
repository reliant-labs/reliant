// Copyright (c) 2026 Reliant Labs

//go:build integration

package blobstore_test

// The S3 backend against a real MinIO: an upload through a presigned PUT,
// the size and type the signature binds, the public-endpoint override,
// Stat/List/Delete, ListLevel's continuation tokens, PresignDownload's
// forced headers and the Scoped tenant boundary. Gated by the `integration`
// tag and by -short (not testkit.Slow, which skips in the integration lane
// this file only builds in).
//
//	go test -tags integration -run S3 ./pkg/blobstore/

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/reliant-labs/forge/internal/testdocker"
	"github.com/reliant-labs/forge/internal/testhost"
	"github.com/reliant-labs/forge/pkg/blobstore"
)

// minioImage is the MinIO the dev compose stack runs (forge's scaffolded
// docker-compose.yml). Upstream stopped publishing images in 2025; Chainguard
// builds it from source.
const minioImage = "cgr.dev/chainguard/minio@sha256:3c60a2a8c4d33409a9bc7a623a7fcbfb4605adc3d89422d2f53b3f673a6e5597"

const (
	minioUser = "forge"
	bucket    = "uploads"
)

// minioSecret is this run's own: MinIO listens on the host's loopback.
var minioSecret = rand.Text()

// startMinIO runs MinIO with one empty bucket and returns its port.
func startMinIO(t *testing.T) int {
	t.Helper()
	if testing.Short() {
		t.Skip("-short: starts a MinIO container")
	}
	if exec.Command("docker", "version").Run() != nil {
		testdocker.Unavailable(t, "docker is not available")
	}
	testhost.RequireImages(t, minioImage)
	name := fmt.Sprintf("blobstore-minio-%d", time.Now().UnixNano())
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-fv", name).Run() })
	args := append(append([]string{"run", "-d", "--name", name}, testdocker.Labels("blobstore")...), testdocker.Publish(9000)...)
	if out, err := exec.Command("docker", append(args,
		"-e", "MINIO_ROOT_USER="+minioUser, "-e", "MINIO_ROOT_PASSWORD="+minioSecret,
		minioImage, "server", "/data")...).CombinedOutput(); err != nil {
		t.Fatalf("docker run: %v\n%s", err, out)
	}
	port := testdocker.PublishedPort(t, name, 9000)
	admin, err := minio.New(fmt.Sprintf("127.0.0.1:%d", port), &minio.Options{
		Creds:  credentials.NewStaticV4(minioUser, minioSecret, ""),
		Region: "us-east-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err = admin.MakeBucket(ctx, bucket, minio.MakeBucketOptions{})
		cancel()
		// A slow server can create the bucket after the client gave up on
		// the request; every retry then hears that it already exists.
		if err == nil || minio.ToErrorResponse(err).Code == "BucketAlreadyOwnedByYou" {
			return port
		}
		if time.Now().After(deadline) {
			out, _ := exec.Command("docker", "logs", "--tail", "20", name).CombinedOutput()
			t.Fatalf("minio never became ready: %v\n%s", err, out)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// send performs a presigned request with body, the way a browser would:
// the presigned headers, and a Content-Length taken from the body.
func send(t *testing.T, req blobstore.PresignedRequest, body []byte) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	hr, err := http.NewRequest(req.Method, req.URL, r)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range req.Headers {
		hr.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(hr)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func TestS3AgainstMinIO(t *testing.T) {
	port := startMinIO(t)
	ctx := context.Background()
	// The API dials 127.0.0.1; the "browser" uses localhost: the presigned
	// URLs must name the public host, and the signature must hold there.
	s, err := blobstore.NewS3(blobstore.S3Config{
		Endpoint:        fmt.Sprintf("http://127.0.0.1:%d", port),
		PublicEndpoint:  fmt.Sprintf("http://localhost:%d", port),
		Bucket:          bucket,
		AccessKeyID:     minioUser,
		SecretAccessKey: minioSecret,
		PathStyle:       true,
	})
	if err != nil {
		t.Fatal(err)
	}
	body := []byte("\x89PNG not really, but ten+ bytes")

	put := func(key string, ct string, n int64) blobstore.PresignedRequest {
		t.Helper()
		req, err := s.PresignPut(ctx, key, blobstore.PutOptions{ContentType: ct, ContentLength: n, MaxBytes: 1 << 20})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(req.URL, fmt.Sprintf("http://localhost:%d/", port)) {
			t.Fatalf("presigned URL %q is not on the public endpoint", req.URL)
		}
		return req
	}

	t.Run("the signature binds the size", func(t *testing.T) {
		req := put("t1/short.png", "image/png", int64(len(body)))
		if code, out := send(t, req, append(body, 'x')); code != http.StatusForbidden {
			t.Fatalf("a longer body than presigned: %d %s, want 403", code, out)
		}
		if _, err := s.Stat(ctx, "t1/short.png"); !errors.Is(err, blobstore.ErrNotFound) {
			t.Fatalf("a refused upload left an object: %v", err)
		}
	})

	t.Run("the signature binds the type", func(t *testing.T) {
		req := put("t1/typed.png", "image/png", int64(len(body)))
		req.Headers["Content-Type"] = "text/html"
		if code, out := send(t, req, body); code != http.StatusForbidden {
			t.Fatalf("a different Content-Type than presigned: %d %s, want 403", code, out)
		}
	})

	t.Run("upload, stat, download, list, delete", func(t *testing.T) {
		if code, out := send(t, put("t1/a.png", "image/png", int64(len(body))), body); code != http.StatusOK {
			t.Fatalf("upload: %d %s", code, out)
		}
		if code, out := send(t, put("t1/sub/b.png", "image/png", 3), []byte("abc")); code != http.StatusOK {
			t.Fatalf("upload: %d %s", code, out)
		}
		if code, out := send(t, put("t2/c.png", "image/png", 3), []byte("xyz")); code != http.StatusOK {
			t.Fatalf("upload: %d %s", code, out)
		}
		o, err := s.Stat(ctx, "t1/a.png")
		if err != nil || o.Size != int64(len(body)) || o.ContentType != "image/png" || o.ETag == "" {
			t.Fatalf("Stat = %+v, %v", o, err)
		}
		get, err := s.PresignGet(ctx, "t1/a.png", blobstore.GetOptions{DownloadName: "a.png"})
		if err != nil {
			t.Fatal(err)
		}
		code, got := send(t, get, nil)
		if code != http.StatusOK || !bytes.Equal(got, body) {
			t.Fatalf("download: %d %q", code, got)
		}

		page, err := s.List(ctx, "t1/", blobstore.ListOptions{Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(keys(page), ",") != "t1/a.png" || page.Next != "t1/a.png" {
			t.Fatalf("first page = %v next %q", keys(page), page.Next)
		}
		page, err = s.List(ctx, "t1/", blobstore.ListOptions{Limit: 1, After: page.Next})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(keys(page), ",") != "t1/sub/b.png" || page.Next != "" {
			t.Fatalf("second page = %v next %q", keys(page), page.Next)
		}

		scoped, err := blobstore.Scoped(s, "t2")
		if err != nil {
			t.Fatal(err)
		}
		page, err = scoped.List(ctx, "", blobstore.ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(keys(page), ",") != "c.png" {
			t.Fatalf("scoped list = %v, want only t2's object without its prefix", keys(page))
		}
		if _, err := scoped.Stat(ctx, "../t1/a.png"); !errors.Is(err, blobstore.ErrInvalidKey) {
			t.Fatalf("scoped Stat escaped its prefix: %v", err)
		}

		if err := s.Delete(ctx, "t1/a.png"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Stat(ctx, "t1/a.png"); !errors.Is(err, blobstore.ErrNotFound) {
			t.Fatalf("Stat after Delete = %v, want ErrNotFound", err)
		}
		if err := s.Delete(ctx, "t1/a.png"); err != nil {
			t.Fatalf("deleting a missing object = %v, want nil", err)
		}
	})

	t.Run("list one level, paged by continuation token", func(t *testing.T) {
		tree := []string{"lvl/a.txt", "lvl/b.txt", "lvl/b/1", "lvl/b/2", "lvl/b/c/3", "lvl/b0", "lvl/c/d/e", "lvl/z"}
		for _, k := range tree {
			if code, out := send(t, put(k, "text/plain", int64(len(k))), []byte(k)); code != http.StatusOK {
				t.Fatalf("upload %s: %d %s", k, code, out)
			}
		}
		want := map[string]string{
			"lvl/":   "lvl/a.txt,lvl/b.txt,lvl/b/,lvl/b0,lvl/c/,lvl/z",
			"lvl/b/": "lvl/b/1,lvl/b/2,lvl/b/c/",
			"lvl/b":  "lvl/b.txt,lvl/b/,lvl/b0",
		}
		for prefix, w := range want {
			for limit := 1; limit <= 7; limit++ {
				var got []string
				opts := blobstore.LevelOptions{Limit: limit}
				for pages := 0; ; pages++ {
					if pages > 10 {
						t.Fatalf("%q limit %d: paging does not terminate", prefix, limit)
					}
					page, err := blobstore.ListLevel(ctx, s, prefix, opts)
					if err != nil {
						t.Fatalf("%q limit %d: %v", prefix, limit, err)
					}
					if n := len(page.Objects) + len(page.Prefixes); n > limit {
						t.Fatalf("%q limit %d: page of %d entries", prefix, limit, n)
					}
					for _, o := range page.Objects {
						if o.Size != int64(len(o.Key)) || o.ETag == "" || o.LastModified.IsZero() {
							t.Fatalf("listed object %+v", o)
						}
						got = append(got, o.Key)
					}
					got = append(got, page.Prefixes...)
					if page.Next == "" {
						break
					}
					opts.PageToken = page.Next
				}
				sort.Strings(got)
				if strings.Join(got, ",") != w {
					t.Fatalf("%q limit %d: %v, want %s", prefix, limit, got, w)
				}
			}
		}
		page, err := blobstore.ListLevel(ctx, s, "lvl/", blobstore.LevelOptions{Limit: 1})
		if err != nil || page.Next == "" {
			t.Fatalf("first page = %+v, %v", page, err)
		}
		if _, err := blobstore.ListLevel(ctx, s, "lvl/b/", blobstore.LevelOptions{PageToken: page.Next}); !errors.Is(err, blobstore.ErrInvalidPageToken) {
			t.Fatalf("another prefix's token = %v, want ErrInvalidPageToken", err)
		}
	})

	t.Run("a forced download never renders inline", func(t *testing.T) {
		html := []byte("<script>alert(1)</script>")
		if code, out := send(t, put("t3/page.html", "text/html", int64(len(html))), html); code != http.StatusOK {
			t.Fatalf("upload: %d %s", code, out)
		}
		req, err := blobstore.PresignDownload(ctx, s, "t3/page.html", blobstore.DownloadOptions{})
		if err != nil {
			t.Fatal(err)
		}
		hr, err := http.NewRequest(req.Method, req.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(hr)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !bytes.Equal(got, html) {
			t.Fatalf("download: %d %q", resp.StatusCode, got)
		}
		if ct := resp.Header.Get("Content-Type"); ct != blobstore.DownloadContentType {
			t.Fatalf("Content-Type = %q, want %s", ct, blobstore.DownloadContentType)
		}
		if cd := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, `attachment; filename="page.html"`) {
			t.Fatalf("Content-Disposition = %q, want an attachment", cd)
		}
	})

	t.Run("server-side put and open", func(t *testing.T) {
		checkObjectIO(t, s, "io")
	})

	t.Run("open reads and hashes a browser upload", func(t *testing.T) {
		png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte("pixels"), 200)...)
		if code, out := send(t, put("t4/upload.png", "image/png", int64(len(png))), png); code != http.StatusOK {
			t.Fatalf("upload: %d %s", code, out)
		}
		head, o, err := readOpen(t, s, "t4/upload.png", blobstore.OpenOptions{Length: 512})
		if err != nil || len(head) != 512 || o.Size != int64(len(png)) || o.ContentType != "image/png" {
			t.Fatalf("sniff read = %d bytes %+v %v", len(head), o, err)
		}
		if got := http.DetectContentType(head); got != "image/png" {
			t.Fatalf("sniffed %q, want image/png", got)
		}
		all, _, err := readOpen(t, s, "t4/upload.png", blobstore.OpenOptions{})
		if err != nil || sha256Hex(all) != sha256Hex(png) {
			t.Fatalf("full read hashes to %s, %v; want %s", sha256Hex(all), err, sha256Hex(png))
		}
	})

	t.Run("a body past one part is a multipart upload, aborted when it breaks a bound", func(t *testing.T) {
		const part = 16 << 20
		big := bytes.Repeat([]byte("0123456789abcdef"), (part+part/2)/16)
		o, err := blobstore.PutObject(ctx, s, "t5/big.bin", bytes.NewReader(big), blobstore.PutObjectOptions{ContentType: "application/octet-stream"})
		if err != nil || o.Size != int64(len(big)) || o.SHA256 != sha256Hex(big) {
			t.Fatalf("PutObject(unknown size, %d bytes) = %+v, %v", len(big), o, err)
		}
		tail, _, err := readOpen(t, s, "t5/big.bin", blobstore.OpenOptions{Offset: int64(len(big)) - 16})
		if err != nil || string(tail) != "0123456789abcdef" {
			t.Fatalf("tail = %q, %v", tail, err)
		}
		if _, err := blobstore.PutObject(ctx, s, "t5/refused.bin", bytes.NewReader(big), blobstore.PutObjectOptions{ContentType: "application/octet-stream", MaxBytes: part + 1}); !errors.Is(err, blobstore.ErrTooLarge) {
			t.Fatalf("PutObject past MaxBytes = %v, want ErrTooLarge", err)
		}
		if _, err := blobstore.PutObject(ctx, s, "t5/short.bin", bytes.NewReader(big), blobstore.PutObjectOptions{ContentType: "application/octet-stream", ContentLength: int64(len(big)) + 1}); !errors.Is(err, blobstore.ErrInvalidOptions) {
			t.Fatalf("PutObject shorter than declared = %v, want ErrInvalidOptions", err)
		}
		if _, err := blobstore.PutObject(ctx, s, "t5/long.bin", bytes.NewReader(big), blobstore.PutObjectOptions{ContentType: "application/octet-stream", ContentLength: int64(len(big)) - 1}); !errors.Is(err, blobstore.ErrInvalidOptions) {
			t.Fatalf("PutObject longer than declared (multipart) = %v, want ErrInvalidOptions", err)
		}
		for _, k := range []string{"t5/refused.bin", "t5/short.bin", "t5/long.bin"} {
			if _, err := s.Stat(ctx, k); !errors.Is(err, blobstore.ErrNotFound) {
				t.Fatalf("a refused upload left %s: %v", k, err)
			}
		}
		admin, err := minio.New(fmt.Sprintf("127.0.0.1:%d", port), &minio.Options{Creds: credentials.NewStaticV4(minioUser, minioSecret, ""), Region: "us-east-1"})
		if err != nil {
			t.Fatal(err)
		}
		for u := range admin.ListIncompleteUploads(ctx, bucket, "t5/", true) {
			if u.Err != nil {
				t.Fatal(u.Err)
			}
			t.Fatalf("a refused multipart upload was left behind: %+v", u)
		}
	})

	t.Run("an inline preview forces a safe type", func(t *testing.T) {
		html := []byte("<script>alert(1)</script>")
		if code, out := send(t, put("t6/page.html", "text/html", int64(len(html))), html); code != http.StatusOK {
			t.Fatalf("upload: %d %s", code, out)
		}
		req, err := s.PresignGet(ctx, "t6/page.html", blobstore.GetOptions{Inline: true, ResponseContentType: "image/png"})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.Get(req.URL)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !bytes.Equal(got, html) {
			t.Fatalf("download: %d %q", resp.StatusCode, got)
		}
		if ct, cd := resp.Header.Get("Content-Type"), resp.Header.Get("Content-Disposition"); ct != "image/png" || cd != "inline" {
			t.Fatalf("Content-Type %q, Content-Disposition %q; want image/png, inline", ct, cd)
		}
		if _, err := s.PresignGet(ctx, "t6/page.html", blobstore.GetOptions{Inline: true, ResponseContentType: "text/html"}); !errors.Is(err, blobstore.ErrInvalidOptions) {
			t.Fatalf("inline text/html = %v, want ErrInvalidOptions", err)
		}
		// The forced type is signed: a URL edited to force text/html, or
		// to drop the override and serve the stored type, is refused.
		for _, edit := range []func(q url.Values){
			func(q url.Values) { q.Set("response-content-type", "text/html") },
			func(q url.Values) { q.Del("response-content-type") },
			func(q url.Values) { q.Set("response-content-disposition", "attachment") },
		} {
			u, err := url.Parse(req.URL)
			if err != nil {
				t.Fatal(err)
			}
			q := u.Query()
			edit(q)
			u.RawQuery = q.Encode()
			resp, err := http.Get(u.String())
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("an edited inline URL (%s): %d %q, want 403", u.RawQuery, resp.StatusCode, body)
			}
		}
	})

	t.Run("a wrong credential is a failure, not not-found", func(t *testing.T) {
		bad, err := blobstore.NewS3(blobstore.S3Config{
			Endpoint: fmt.Sprintf("http://127.0.0.1:%d", port), Bucket: bucket,
			AccessKeyID: minioUser, SecretAccessKey: "wrong", PathStyle: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := bad.Stat(ctx, "t2/c.png"); err == nil || errors.Is(err, blobstore.ErrNotFound) {
			t.Fatalf("Stat with a wrong secret = %v", err)
		}
	})
}
