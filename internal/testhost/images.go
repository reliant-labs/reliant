package testhost

// Container images a test needs from a registry, pulled once per test process
// with bounded retries, so a registry that drops a request is retried rather
// than failing the test, and a registry that stays unreachable is a skip
// naming it rather than a red main.
//
// WHY. `k3d cluster create` pulls its helper images (k3d-tools, k3d-proxy) and
// k3s from ghcr.io and docker.io the moment it needs them, once per cluster,
// with no retry. A single EOF from ghcr.io failed
// TestE2EDirectApplyEnvInstallsNoFlux on forge main (forge Actions run
// 46923913273, control-plane#4636): `docker failed to pull image
// 'ghcr.io/k3d-io/k3d-tools:5.8.3' … Head "https://ghcr.io/v2/…/manifests/5.8.3":
// EOF`. Pulling the images up front makes every later `k3d cluster create` find
// them in the local store, so the cluster tests no longer depend on the network
// at the moment they run.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// NetworkFailureNote ends the message of every skip this package makes. The
// e2e coverage ledger (.github/workflows/e2e-suite.yml) finds host network
// skips by it and keeps them out of its skip ratchet, still listing each one:
// the test did not run, and the reason is the network, not the code.
const NetworkFailureNote = "a host network failure, not a defect"

// imageTransportFailure matches a docker pull that failed in transport: the
// registry gave no answer (EOF, a reset, a timeout, no route, no DNS), answered
// 5xx, or refused for rate. An answer about the image itself (manifest
// unknown, unauthorized, denied) is not matched and stays a failure.
var imageTransportFailure = regexp.MustCompile(`(?i)\bEOF\b|connection reset by peer|connection refused|` +
	`i/o timeout|TLS handshake timeout|no such host|network is unreachable|` +
	`temporary failure in name resolution|Client\.Timeout exceeded|request canceled|` +
	`\b5\d\d (?:Internal Server Error|Bad Gateway|Service Unavailable|Gateway Timeout)\b|toomanyrequests|429 Too Many Requests`)

// ImagePullFailed reports whether out, the output of a docker pull that
// failed, shows a failure in transport rather than an answer about the image.
func ImagePullFailed(out []byte) bool {
	return imageTransportFailure.Match(out)
}

// imageStoreRace matches a pull the local daemon lost to its own store: the
// containerd lease holding the half-extracted layers was collected under it
// (`failed to prepare extraction snapshot … lease does not exist`), which a
// concurrent pull, prune or GC on the host causes. Forge main went red on it
// (TestE2ENightlyMLDiscoverAgainstFakeGPUs and every other k3d test, sharing one
// k3d-proxy pull). The registry answered and the image is fine, so a fresh
// pull succeeds: retry it, but never call it a network outage. Its sibling
// loses the half-extracted layer's files instead (`failed to extract layer …
// failed to Lchown "…/tmpmounts/…": no such file or directory`), which turned
// forge main red at a8651d8e19fb (TestScaffoldedMinIOReconcilesAnonymousAccess).
// A third loses a blob the pull had already written to the daemon's content
// store (`NotFound: content digest sha256:…: not found`, containerd's own
// errdefs wording, never a registry's): it turned forge main red at
// 4dd6fd9cf09c (control-plane#5301) on k3d-proxy:5.9.0's attestation
// manifest, a blob ghcr.io still serves. A fourth loses the download itself
// as it is committed into the content store (`failed commit on ref "layer-…":
// commit failed: rename …/ingest/…/data …/blobs/sha256/…: no such file or
// directory`): it turned forge main red at 50ff5ae972c1 (TestS3AgainstMinIO).
// A registry missing an image answers `manifest unknown`, which stays an
// unretried failure.
var imageStoreRace = regexp.MustCompile(`lease does not exist|failed to prepare extraction snapshot|failed to extract layer|` +
	`NotFound: content digest sha256:[0-9a-f]+: not found|` +
	`failed commit on ref "[^"]+": commit failed: rename \S+/ingest/`)

// ImagePuller makes ref present in the local image store.
type ImagePuller func(ctx context.Context, ref string) error

// PullPolicy bounds how hard PullImage tries.
type PullPolicy struct {
	// Attempts is the total number of pulls, the first included (at least 1).
	Attempts int
	// Backoff is the wait before the second attempt; it doubles after each
	// retry, up to MaxBackoff.
	Backoff    time.Duration
	MaxBackoff time.Duration
	// PerAttempt bounds one pull; an attempt that runs out of it counts as a
	// transport failure. Zero means no bound beyond the caller's context.
	PerAttempt time.Duration
	// Sleep waits d or until ctx is done; nil uses a real timer.
	Sleep func(ctx context.Context, d time.Duration) error
}

// DefaultPullPolicy waits 2s, 4s, 8s and 16s between five attempts: about 30s
// of waiting, enough to ride out a registry's dropped request or brief blip
// without holding a dead registry's tests for minutes.
var DefaultPullPolicy = PullPolicy{
	Attempts:   5,
	Backoff:    2 * time.Second,
	MaxBackoff: 30 * time.Second,
	PerAttempt: 5 * time.Minute,
}

// RegistryUnreachableError is a pull that failed in transport on every
// attempt.
type RegistryUnreachableError struct {
	Registry string
	Ref      string
	Attempts int
	Last     error
}

func (e *RegistryUnreachableError) Error() string {
	return fmt.Sprintf("%s unreachable pulling %s after %d attempts (last: %v)", e.Registry, e.Ref, e.Attempts, e.Last)
}

func (e *RegistryUnreachableError) Unwrap() error { return e.Last }

// PullImage pulls ref with pull, retrying transport failures and the
// daemon's store races (imageStoreRace) with backoff under pol. It returns nil
// once a pull succeeds, a *RegistryUnreachableError when every attempt failed
// in transport, a plain failure when the last of them lost a store race, and
// any other failure at once, unretried.
func PullImage(ctx context.Context, pull ImagePuller, ref string, pol PullPolicy) error {
	attempts := max(pol.Attempts, 1)
	sleep := pol.Sleep
	if sleep == nil {
		sleep = sleepCtx
	}
	backoff := pol.Backoff
	for attempt := 1; ; attempt++ {
		actx, cancel := ctx, context.CancelFunc(func() {})
		if pol.PerAttempt > 0 {
			actx, cancel = context.WithTimeout(ctx, pol.PerAttempt)
		}
		err := pull(actx, ref)
		timedOut := err != nil && ctx.Err() == nil && errors.Is(actx.Err(), context.DeadlineExceeded)
		cancel()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return fmt.Errorf("pull %s: %w (%w)", ref, ctx.Err(), err)
		}
		// raced: the daemon's own store failed, not the network.
		raced := !timedOut && imageStoreRace.MatchString(err.Error())
		if timedOut {
			err = fmt.Errorf("no answer within %s: %w", pol.PerAttempt, err)
		} else if !raced && !ImagePullFailed([]byte(err.Error())) {
			return fmt.Errorf("pull %s: %w", ref, err)
		}
		if attempt >= attempts {
			if raced {
				return fmt.Errorf("pull %s: %w (after %d attempts)", ref, err, attempt)
			}
			return &RegistryUnreachableError{Registry: RegistryOf(ref), Ref: ref, Attempts: attempt, Last: err}
		}
		if serr := sleep(ctx, backoff); serr != nil {
			return fmt.Errorf("pull %s: %w (%w)", ref, serr, err)
		}
		backoff = min(backoff*2, max(pol.MaxBackoff, pol.Backoff))
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// RegistryOf is the registry host an image reference pulls from: its first
// path component when that names a host, else docker.io.
func RegistryOf(ref string) string {
	first, _, ok := strings.Cut(ref, "/")
	if ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		return first
	}
	return "docker.io"
}

// ImageSet pulls each image at most once for its lifetime and remembers the
// outcome, so the tests of one process share a pull instead of each paying
// for (and each risking) their own.
type ImageSet struct {
	Pull    ImagePuller
	Policy  PullPolicy
	results sync.Map // ref → *imageResult
}

type imageResult struct {
	once sync.Once
	err  error
}

// Require makes every ref present, pulling each the first time any caller
// asks for it. A ref that only transport failures kept out skips t naming the
// registry and the image; any other failure fails t.
func (s *ImageSet) Require(t testing.TB, refs ...string) {
	t.Helper()
	for _, ref := range refs {
		v, _ := s.results.LoadOrStore(ref, &imageResult{})
		r := v.(*imageResult)
		r.once.Do(func() { r.err = PullImage(context.Background(), s.Pull, ref, s.Policy) })
		var unreachable *RegistryUnreachableError
		switch {
		case r.err == nil:
		case errors.As(r.err, &unreachable):
			t.Skipf("%v: %s", unreachable, NetworkFailureNote)
			return
		default:
			t.Fatalf("an image the test needs did not pull: %v", r.err)
			return
		}
	}
}

// dockerImages is the process's one ImageSet over the docker image store.
var dockerImages = &ImageSet{Pull: DockerPull, Policy: DefaultPullPolicy}

// RequireImages makes every ref present in the local docker image store,
// pulled at most once per test process with DefaultPullPolicy (see
// ImageSet.Require).
func RequireImages(t testing.TB, refs ...string) {
	t.Helper()
	dockerImages.Require(t, refs...)
}

// PullDockerImage makes ref present in docker's image store now, with
// DefaultPullPolicy's retries (PullImage). It is the one way a test or test
// helper pulls an image: a bare `docker pull`, or a `docker run`/`compose up`
// left to pull for itself, makes one attempt, and on a loaded host that loses
// to a concurrent pull of the same layers. Unlike RequireImages it remembers
// nothing, for a test that runs an image a prune may have removed since, and
// it returns the failure, so the caller keeps its own skip-or-fail rule.
func PullDockerImage(ctx context.Context, ref string) error {
	return PullImage(ctx, DockerPull, ref, DefaultPullPolicy)
}

// RequireK3dImages makes every image `k3d cluster create` pulls present in
// docker's store before the test creates a cluster (K3dImages, at the
// installed k3d's versions), with RequireImages' retries and skip rule.
//
// k3d itself pulls them once per cluster, with no retry, so one EOF from
// ghcr.io failed TestE2EDirectApplyEnvInstallsNoFlux on main (Actions run
// 46923913273, control-plane#4636). The caller has already checked that k3d
// and a docker daemon are there.
func RequireK3dImages(t testing.TB) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "k3d", "version").CombinedOutput()
	if err != nil {
		t.Fatalf("k3d version: %v\n%s", err, out)
	}
	refs, err := K3dImages(string(out), os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	RequireImages(t, refs...)
}

// DockerPull makes ref present in docker's image store: nothing when it is
// already there, else one `docker pull`. Tests call PullDockerImage, which
// retries it.
func DockerPull(ctx context.Context, ref string) error {
	if exec.CommandContext(ctx, "docker", "image", "inspect", "--format", "{{.Id}}", ref).Run() == nil {
		return nil
	}
	out, err := exec.CommandContext(ctx, "docker", "pull", "--quiet", ref).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker pull %s: %w: %s", ref, err, bytes.TrimSpace(out))
	}
	return nil
}

var (
	k3dVersionLine = regexp.MustCompile(`(?m)^k3d version v?(\S+)`)
	k3sVersionLine = regexp.MustCompile(`(?m)^k3s version (\S+)`)
)

// K3dImages is every image `k3d cluster create` (and `k3d registry create`)
// pulls with no image of its own given, read from versionOut, the output of
// `k3d version`: the default k3s, the k3d-tools and k3d-proxy helpers at k3d's
// own version, and the registry. getenv reads k3d's own overrides of the
// helper images (K3D_IMAGE_TOOLS, K3D_IMAGE_LOADBALANCER, K3D_HELPER_IMAGE_TAG).
func K3dImages(versionOut string, getenv func(string) string) ([]string, error) {
	k3d := k3dVersionLine.FindStringSubmatch(versionOut)
	k3s := k3sVersionLine.FindStringSubmatch(versionOut)
	if k3d == nil || k3s == nil {
		return nil, fmt.Errorf("`k3d version` printed no k3d and k3s version to derive its images from:\n%s", versionOut)
	}
	helperTag := k3d[1]
	if tag := getenv("K3D_HELPER_IMAGE_TAG"); tag != "" {
		helperTag = tag // verbatim, as k3d reads it
	}
	helper := func(env, repo string) string {
		if img := getenv(env); img != "" {
			return img
		}
		return repo + ":" + helperTag
	}
	return []string{
		"docker.io/rancher/k3s:" + k3s[1],
		helper("K3D_IMAGE_TOOLS", "ghcr.io/k3d-io/k3d-tools"),
		helper("K3D_IMAGE_LOADBALANCER", "ghcr.io/k3d-io/k3d-proxy"),
		"docker.io/library/registry:2",
	}, nil
}
