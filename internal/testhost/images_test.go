package testhost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ghcrEOF is the failure that turned forge main red (Actions run
// 46923913273), verbatim from k3d's report of docker's answer.
const ghcrEOF = `docker pull ghcr.io/k3d-io/k3d-tools:5.8.3: exit status 1: Error response from daemon: failed to resolve reference "ghcr.io/k3d-io/k3d-tools:5.8.3": failed to do request: Head "https://ghcr.io/v2/k3d-io/k3d-tools/manifests/5.8.3": EOF`

func TestImagePullFailedMatchesOnlyTransportFailures(t *testing.T) {
	for out, want := range map[string]bool{
		ghcrEOF: true,
		`Error response from daemon: Get "https://registry-1.docker.io/v2/": net/http: request canceled while waiting for connection (Client.Timeout exceeded while awaiting headers)`: true,
		`Error response from daemon: Get "https://ghcr.io/v2/": dial tcp: lookup ghcr.io on 127.0.0.53:53: no such host`:                                                               true,
		`Error response from daemon: Head "https://ghcr.io/v2/x/manifests/1": read tcp 10.1.0.4:5000->140.82.112.33:443: read: connection reset by peer`:                               true,
		`Error response from daemon: received unexpected HTTP status: 503 Service Unavailable`:                                                                                         true,
		`Error response from daemon: toomanyrequests: You have reached your pull rate limit.`:                                                                                          true,
		`Error response from daemon: manifest for ghcr.io/k3d-io/k3d-tools:9.9.9 not found: manifest unknown: manifest unknown`:                                                        false,
		`Error response from daemon: Head "https://ghcr.io/v2/private/x/manifests/1": unauthorized`:                                                                                    false,
		`Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?`:                                                                            false,
		`invalid reference format`: false,
	} {
		if got := ImagePullFailed([]byte(out)); got != want {
			t.Errorf("ImagePullFailed(%q) = %v, want %v", out, got, want)
		}
	}
}

func TestRegistryOf(t *testing.T) {
	for ref, want := range map[string]string{
		"ghcr.io/k3d-io/k3d-tools:5.8.3": "ghcr.io",
		"docker.io/rancher/k3s:v1":       "docker.io",
		"rancher/k3s:v1":                 "docker.io",
		"registry:2":                     "docker.io",
		"localhost:5000/app:1":           "localhost:5000",
		"localhost/app":                  "localhost",
	} {
		if got := RegistryOf(ref); got != want {
			t.Errorf("RegistryOf(%q) = %q, want %q", ref, got, want)
		}
	}
}

// fakePuller answers each pull with the next of its replies (the last one
// repeating), recording every ref it was asked for.
type fakePuller struct {
	mu      sync.Mutex
	replies []error
	calls   []string
}

func (f *fakePuller) pull(_ context.Context, ref string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, ref)
	i := min(len(f.calls), len(f.replies)) - 1
	return f.replies[i]
}

// testPolicy records the backoff waits instead of sleeping them.
func testPolicy(attempts int, waits *[]time.Duration) PullPolicy {
	return PullPolicy{
		Attempts:   attempts,
		Backoff:    2 * time.Second,
		MaxBackoff: 5 * time.Second,
		Sleep: func(_ context.Context, d time.Duration) error {
			*waits = append(*waits, d)
			return nil
		},
	}
}

func TestPullImageRetriesTransportFailuresWithBackoff(t *testing.T) {
	f := &fakePuller{replies: []error{errors.New(ghcrEOF), errors.New(ghcrEOF), nil}}
	var waits []time.Duration
	if err := PullImage(context.Background(), f.pull, "ghcr.io/k3d-io/k3d-tools:5.8.3", testPolicy(5, &waits)); err != nil {
		t.Fatalf("PullImage = %v, want the third attempt to succeed", err)
	}
	if len(f.calls) != 3 {
		t.Errorf("pulled %d times, want 3", len(f.calls))
	}
	if want := []time.Duration{2 * time.Second, 4 * time.Second}; !slices.Equal(waits, want) {
		t.Errorf("waits = %v, want %v", waits, want)
	}
}

func TestPullImageGivesUpOnAnUnreachableRegistry(t *testing.T) {
	f := &fakePuller{replies: []error{errors.New(ghcrEOF)}}
	var waits []time.Duration
	err := PullImage(context.Background(), f.pull, "ghcr.io/k3d-io/k3d-tools:5.8.3", testPolicy(4, &waits))
	var unreachable *RegistryUnreachableError
	if !errors.As(err, &unreachable) {
		t.Fatalf("PullImage = %v, want a *RegistryUnreachableError", err)
	}
	if unreachable.Registry != "ghcr.io" || unreachable.Attempts != 4 || len(f.calls) != 4 {
		t.Errorf("registry %q after %d attempts (%d pulls), want ghcr.io after 4", unreachable.Registry, unreachable.Attempts, len(f.calls))
	}
	if want := "ghcr.io unreachable pulling ghcr.io/k3d-io/k3d-tools:5.8.3 after 4 attempts"; !strings.Contains(err.Error(), want) {
		t.Errorf("error %q does not say %q", err, want)
	}
	// Capped at MaxBackoff: 2s, 4s, then 5s rather than 8s.
	if want := []time.Duration{2 * time.Second, 4 * time.Second, 5 * time.Second}; !slices.Equal(waits, want) {
		t.Errorf("waits = %v, want %v", waits, want)
	}
}

// leaseGone is the failure that turned forge main red at e8151e7220f8,
// verbatim: the daemon lost its own extraction lease mid-pull.
const leaseGone = `docker pull ghcr.io/k3d-io/k3d-proxy:5.9.0: exit status 1: failed to prepare extraction snapshot "extract-887678053-Getm sha256:88af9f575d6a9fa7b5a16120f2a18f8113bbe9c8345586c40d360ba3042572a1": NotFound: lease does not exist: not found`

func TestPullImageRetriesADaemonStoreRace(t *testing.T) {
	f := &fakePuller{replies: []error{errors.New(leaseGone), nil}}
	var waits []time.Duration
	if err := PullImage(context.Background(), f.pull, "ghcr.io/k3d-io/k3d-proxy:5.9.0", testPolicy(5, &waits)); err != nil {
		t.Fatalf("PullImage = %v, want the second attempt to succeed", err)
	}
	if len(f.calls) != 2 {
		t.Errorf("pulled %d times, want 2", len(f.calls))
	}
}

// layerGone is the failure that turned forge main red at a8651d8e19fb,
// verbatim: the daemon lost a half-extracted layer's files mid-pull.
const layerGone = `docker pull cgr.dev/chainguard/minio@sha256:3c60a2a8c4d33409a9bc7a623a7fcbfb4605adc3d89422d2f53b3f673a6e5597: exit status 1: failed to extract layer (application/vnd.oci.image.layer.v1.tar+gzip sha256:d39936687fa8d1fe01b07f1874252cef7699613205c5283bebdc77b228ad1e05) to overlayfs as "extract-78955642-lsJd sha256:eafcf8b3a9666a956398bad0d480f5366335f57ffdee59d6d98c4fa3b4e6e222": mount callback failed on /var/lib/containerd/tmpmounts/containerd-mount2552719517: failed to Lchown "/var/lib/containerd/tmpmounts/containerd-mount2552719517/usr/bin/minio" for UID 0, GID 0: lchown /var/lib/containerd/tmpmounts/containerd-mount2552719517/usr/bin/minio: no such file or directory`

func TestPullImageRetriesALostLayerExtraction(t *testing.T) {
	f := &fakePuller{replies: []error{errors.New(layerGone), nil}}
	var waits []time.Duration
	if err := PullImage(context.Background(), f.pull, "cgr.dev/chainguard/minio", testPolicy(5, &waits)); err != nil {
		t.Fatalf("PullImage = %v, want the second attempt to succeed", err)
	}
	if len(f.calls) != 2 {
		t.Errorf("pulled %d times, want 2", len(f.calls))
	}
}

// blobGone is the failure that turned forge main red at 4dd6fd9cf09c,
// verbatim: the daemon lost a blob from its own content store mid-pull.
const blobGone = `docker pull ghcr.io/k3d-io/k3d-proxy:5.9.0: exit status 1: NotFound: content digest sha256:f5c38d4fd491fd9abe220021a80c599d4407b2d130cc8e050c38137d0d7f7577: not found`

func TestPullImageRetriesALostContentStoreBlob(t *testing.T) {
	f := &fakePuller{replies: []error{errors.New(blobGone), nil}}
	var waits []time.Duration
	if err := PullImage(context.Background(), f.pull, "ghcr.io/k3d-io/k3d-proxy:5.9.0", testPolicy(5, &waits)); err != nil {
		t.Fatalf("PullImage = %v, want the second attempt to succeed", err)
	}
	if len(f.calls) != 2 {
		t.Errorf("pulled %d times, want 2", len(f.calls))
	}
}

// ingestGone is the failure that turned forge main red at 50ff5ae972c1,
// verbatim: the daemon lost a downloaded layer from its content store's ingest
// directory as it committed it.
const ingestGone = `docker pull cgr.dev/chainguard/minio@sha256:3c60a2a8c4d33409a9bc7a623a7fcbfb4605adc3d89422d2f53b3f673a6e5597: exit status 1: failed commit on ref "layer-sha256:f4265a56de30c1b9e087ad6d1fe2e30c7904cee15fe2b91ff2a46177a6cdd7de": commit failed: rename /var/lib/containerd/io.containerd.content.v1.content/ingest/a86faecc85d28d28ea92896136cbad65fc27df07d0e36f550dbf17384bf75b64/data /var/lib/containerd/io.containerd.content.v1.content/blobs/sha256/f4265a56de30c1b9e087ad6d1fe2e30c7904cee15fe2b91ff2a46177a6cdd7de: no such file or directory`

func TestPullImageRetriesALostIngestCommit(t *testing.T) {
	f := &fakePuller{replies: []error{errors.New(ingestGone), nil}}
	var waits []time.Duration
	if err := PullImage(context.Background(), f.pull, "cgr.dev/chainguard/minio@sha256:3c60a2a8c4d33409a9bc7a623a7fcbfb4605adc3d89422d2f53b3f673a6e5597", testPolicy(5, &waits)); err != nil {
		t.Fatalf("PullImage = %v, want the second attempt to succeed", err)
	}
	if len(f.calls) != 2 {
		t.Errorf("pulled %d times, want 2", len(f.calls))
	}
}

// A store race that never clears is a failure, never a network-outage skip.
func TestPullImageFailsAPersistentDaemonStoreRace(t *testing.T) {
	f := &fakePuller{replies: []error{errors.New(leaseGone)}}
	var waits []time.Duration
	err := PullImage(context.Background(), f.pull, "ghcr.io/k3d-io/k3d-proxy:5.9.0", testPolicy(3, &waits))
	var unreachable *RegistryUnreachableError
	if err == nil || errors.As(err, &unreachable) {
		t.Fatalf("PullImage = %v, want a plain failure", err)
	}
	if len(f.calls) != 3 || !strings.Contains(err.Error(), "lease does not exist") {
		t.Errorf("pulled %d times, error %q; want 3 pulls and the daemon's reason", len(f.calls), err)
	}
}

func TestPullImageFailsAnAnswerAboutTheImageAtOnce(t *testing.T) {
	f := &fakePuller{replies: []error{errors.New("manifest for ghcr.io/x:9 not found: manifest unknown")}}
	var waits []time.Duration
	err := PullImage(context.Background(), f.pull, "ghcr.io/x:9", testPolicy(5, &waits))
	var unreachable *RegistryUnreachableError
	if err == nil || errors.As(err, &unreachable) {
		t.Fatalf("PullImage = %v, want a plain failure", err)
	}
	if len(f.calls) != 1 || len(waits) != 0 {
		t.Errorf("pulled %d times and waited %v; an answer about the image is never retried", len(f.calls), waits)
	}
}

func TestPullImageCountsAnAttemptThatRunsOutOfTimeAsTransport(t *testing.T) {
	hang := func(ctx context.Context, _ string) error {
		<-ctx.Done()
		return errors.New("signal: killed")
	}
	var waits []time.Duration
	pol := testPolicy(2, &waits)
	pol.PerAttempt = time.Millisecond
	err := PullImage(context.Background(), hang, "rancher/k3s:v1", pol)
	var unreachable *RegistryUnreachableError
	if !errors.As(err, &unreachable) || unreachable.Registry != "docker.io" {
		t.Fatalf("PullImage = %v, want docker.io unreachable", err)
	}
	if !strings.Contains(err.Error(), "no answer within 1ms") {
		t.Errorf("error %q does not name the attempt's bound", err)
	}
}

func TestPullImageStopsWhenItsContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f := &fakePuller{replies: []error{errors.New(ghcrEOF)}}
	pol := PullPolicy{Attempts: 5, Backoff: time.Second, Sleep: func(context.Context, time.Duration) error {
		cancel()
		return context.Canceled
	}}
	err := PullImage(ctx, f.pull, "ghcr.io/x:1", pol)
	var unreachable *RegistryUnreachableError
	if !errors.Is(err, context.Canceled) || errors.As(err, &unreachable) {
		t.Fatalf("PullImage = %v, want context.Canceled and no outage verdict", err)
	}
	if len(f.calls) != 1 {
		t.Errorf("pulled %d times after the context ended, want 1", len(f.calls))
	}
}

// outcomeTB is a testing.TB that records Skipf and Fatalf instead of
// unwinding the goroutine.
type outcomeTB struct {
	testing.TB
	skipped, fatal string
}

func (o *outcomeTB) Helper() {}

func (o *outcomeTB) Skipf(format string, args ...any) { o.skipped = fmt.Sprintf(format, args...) }

func (o *outcomeTB) Fatalf(format string, args ...any) { o.fatal = fmt.Sprintf(format, args...) }

func TestImageSetPullsEachImageOncePerProcess(t *testing.T) {
	var pulls atomic.Int32
	s := &ImageSet{Pull: func(context.Context, string) error { pulls.Add(1); return nil }, Policy: PullPolicy{Attempts: 1}}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			o := &outcomeTB{TB: t}
			s.Require(o, "rancher/k3s:v1", "ghcr.io/k3d-io/k3d-tools:5.8.3")
			if o.skipped != "" || o.fatal != "" {
				t.Errorf("Require skipped %q / failed %q, want neither", o.skipped, o.fatal)
			}
		})
	}
	wg.Wait()
	if got := pulls.Load(); got != 2 {
		t.Errorf("8 concurrent callers of 2 images pulled %d times, want 2", got)
	}
}

func TestImageSetSkipsNamingTheUnreachableRegistry(t *testing.T) {
	f := &fakePuller{replies: []error{errors.New(ghcrEOF)}}
	var waits []time.Duration
	s := &ImageSet{Pull: f.pull, Policy: testPolicy(3, &waits)}
	for range 2 {
		o := &outcomeTB{TB: t}
		s.Require(o, "ghcr.io/k3d-io/k3d-tools:5.8.3", "ghcr.io/k3d-io/k3d-proxy:5.8.3")
		if o.fatal != "" {
			t.Fatalf("Require failed %q, want a skip", o.fatal)
		}
		for _, want := range []string{"ghcr.io unreachable pulling ghcr.io/k3d-io/k3d-tools:5.8.3 after 3 attempts", NetworkFailureNote} {
			if !strings.Contains(o.skipped, want) {
				t.Errorf("skip %q does not say %q", o.skipped, want)
			}
		}
	}
	// The second caller reused the first verdict, and the skip stopped
	// before the image after the unreachable one.
	if want := slices.Repeat([]string{"ghcr.io/k3d-io/k3d-tools:5.8.3"}, 3); !slices.Equal(f.calls, want) {
		t.Errorf("pulls = %v, want %v", f.calls, want)
	}
}

func TestImageSetFailsOnAnythingButAnOutage(t *testing.T) {
	s := &ImageSet{
		Pull:   func(context.Context, string) error { return errors.New("manifest unknown") },
		Policy: PullPolicy{Attempts: 5},
	}
	o := &outcomeTB{TB: t}
	s.Require(o, "ghcr.io/x:9")
	if o.skipped != "" || !strings.Contains(o.fatal, "an image the test needs did not pull: pull ghcr.io/x:9: manifest unknown") {
		t.Errorf("skipped %q, failed %q; want a failure naming the image", o.skipped, o.fatal)
	}
}

func TestK3dImages(t *testing.T) {
	const out = "k3d version v5.8.3\nk3s version v1.31.5-k3s1 (default)\n"
	noEnv := func(string) string { return "" }
	got, err := K3dImages(out, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"docker.io/rancher/k3s:v1.31.5-k3s1",
		"ghcr.io/k3d-io/k3d-tools:5.8.3",
		"ghcr.io/k3d-io/k3d-proxy:5.8.3",
		"docker.io/library/registry:2",
	}
	if !slices.Equal(got, want) {
		t.Errorf("K3dImages = %v, want %v", got, want)
	}

	env := map[string]string{"K3D_HELPER_IMAGE_TAG": "5.9.0", "K3D_IMAGE_LOADBALANCER": "mirror.example/proxy:7"}
	got, err = K3dImages(out, func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if got[1] != "ghcr.io/k3d-io/k3d-tools:5.9.0" || got[2] != "mirror.example/proxy:7" {
		t.Errorf("K3dImages with k3d's overrides = %v, want the tag and the load balancer image overridden", got)
	}

	if _, err := K3dImages("k3d: command not found", noEnv); err == nil {
		t.Error("K3dImages of no version output = nil error, want one naming the output")
	}
}

// TestLedgerKnowsTheNetworkFailureNote pins the coupling the skip ratchet
// depends on: the coverage ledger keeps a skip out of its ratchet only when
// the skip's message carries NetworkFailureNote, matched as a literal there.
func TestLedgerKnowsTheNetworkFailureNote(t *testing.T) {
	workflow := filepath.Join("..", "..", ".github", "workflows", "e2e-suite.yml")
	b, err := os.ReadFile(workflow)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), NetworkFailureNote) {
		t.Errorf("%s does not match host network skips by %q; a registry outage would fail its skip ratchet", workflow, NetworkFailureNote)
	}
}
