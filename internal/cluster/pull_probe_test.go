package cluster

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type deniedRegistry struct{}

func (deniedRegistry) ImageExists(context.Context, string) (bool, error) {
	return false, fmt.Errorf("%w: ghcr.io answered 403", ErrImageCheckAuthDenied)
}

type fakePuller struct {
	answers map[string]PullOutcome
	sites   []PullSite
	asked   [][]string
}

func (f *fakePuller) ProbePulls(_ context.Context, site PullSite, images []string) (map[string]PullOutcome, error) {
	f.sites, f.asked = append(f.sites, site), append(f.asked, images)
	return f.answers, nil
}

const pullManifests = `apiVersion: apps/v1
kind: Deployment
metadata: {name: api}
spec:
  template:
    spec:
      serviceAccountName: api
      imagePullSecrets: [{name: ghcr}]
      nodeSelector: {pool: app}
      initContainers: [{name: init, image: ghcr.io/acme/init:v1}]
      containers: [{name: api, image: ghcr.io/acme/api:v1}, {name: gone, image: ghcr.io/acme/gone:v1}]
---
apiVersion: example.com/v1
kind: Widget
metadata: {name: w}
spec: {image: ghcr.io/acme/operand:v1}
`

func TestPreflightDeclaredPullProbe(t *testing.T) {
	puller := &fakePuller{answers: map[string]PullOutcome{
		"ghcr.io/acme/api:v1":  {State: PullSucceeded},
		"ghcr.io/acme/init:v1": {State: PullSucceeded},
		"ghcr.io/acme/gone:v1": {State: PullFailed, Why: "ErrImagePull: not found"},
	}}
	opts := PreflightOpts{
		Manifests: pullManifests, Context: "prod", Namespace: "app",
		Images: deniedRegistry{}, Owners: fakeSecretOwners{objects: map[string][]map[string]any{
			"app": ownerObjects(t, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"p"},"spec":{"containers":[{"image":"x","envFrom":[{"secretRef":{"name":"ghcr"}}]}]},"status":{"conditions":[{"type":"Ready","status":"True"}]}}`),
		}},
		PullProbe: puller,
	}
	result, err := PreflightReport(context.Background(), opts)
	if err == nil {
		t.Fatal("want the unpullable image refused")
	}
	if len(puller.sites) != 1 {
		t.Fatalf("sites = %+v", puller.sites)
	}
	site := puller.sites[0]
	if site.Context != "prod" || site.Namespace != "app" || site.ServiceAccount != "api" ||
		len(site.PullSecrets) != 1 || site.PullSecrets[0] != "ghcr" || site.NodeSelector["pool"] != "app" {
		t.Errorf("site = %+v", site)
	}
	unverifiable := strings.Join(result.UnverifiableImages, "\n")
	for _, want := range []string{"ghcr.io/acme/gone:v1", "could not pull it either", "ghcr.io/acme/operand:v1", "no rendered pod spec"} {
		if !strings.Contains(unverifiable, want) {
			t.Errorf("unverifiable lacks %q:\n%s", want, unverifiable)
		}
	}
	if len(result.UnverifiableImages) != 2 {
		t.Errorf("unverifiable = %v", result.UnverifiableImages)
	}

	// A run that writes nothing asks nothing and does not block.
	opts.PullProbe = nil
	result, err = PreflightReport(context.Background(), opts)
	if err != nil || len(result.UnverifiableImages) != 0 || len(result.ImageWarnings) < 4 {
		t.Errorf("deferred: err %v, result %+v", err, result)
	}

	// Live mode is unchanged: it never probes.
	opts.Owners, opts.PullProbe = nil, puller
	result, _ = PreflightReport(context.Background(), opts)
	if len(result.UnverifiableImages) != 4 || len(puller.sites) != 1 {
		t.Errorf("live: %v, probes %d", result.UnverifiableImages, len(puller.sites))
	}
}

// The probe creates its pod even under the write fence, never runs anything
// from an image, judges the pull, and deletes the pod.
func TestKubectlPullProber(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake kubectl")
	}
	dir := t.TempDir()
	log, stdin := filepath.Join(dir, "argv"), filepath.Join(dir, "stdin")
	script := "#!/bin/sh\necho \"$*\" >> " + log + `
case "$*" in
  *create*) cat > ` + stdin + `; echo '{"metadata":{"name":"forge-pull-probe-x"}}' ;;
  *"get pod"*) echo '{"status":{"containerStatuses":[
    {"name":"c0","state":{"terminated":{}}},
    {"name":"c1","state":{"waiting":{"reason":"ImagePullBackOff","message":"denied"}}},
    {"name":"c2","state":{"waiting":{"reason":"ContainerCreating"}}}]}}' ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	poll, timeout, settle := pullProbePoll, pullProbeTimeout, pullProbeSettle
	pullProbePoll, pullProbeTimeout, pullProbeSettle = 5*time.Millisecond, 200*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { pullProbePoll, pullProbeTimeout, pullProbeSettle = poll, timeout, settle })

	ctx := WithWritesFenced(context.Background(), "the pre-record preflight writes nothing to any cluster")
	got, err := KubectlPullProber{}.ProbePulls(ctx, PullSite{Context: "prod", Namespace: "app", PullSecrets: []string{"ghcr"}},
		[]string{"a:1", "b:1", "c:1"})
	if err != nil {
		t.Fatal(err)
	}
	if got["a:1"].State != PullSucceeded || got["b:1"].State != PullFailed || got["c:1"].State != PullUnknown {
		t.Errorf("outcomes = %+v", got)
	}
	pod, err := os.ReadFile(stdin)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(pod), pullProbeCommand); n != 3 {
		t.Errorf("%d of 3 containers override the command: %s", n, pod)
	}
	for _, want := range []string{`"imagePullPolicy":"Always"`, `"imagePullSecrets":[{"name":"ghcr"}]`, `"restartPolicy":"Never"`, `"automountServiceAccountToken":false`} {
		if !strings.Contains(string(pod), want) {
			t.Errorf("pod lacks %s: %s", want, pod)
		}
	}
	argv, _ := os.ReadFile(log)
	if !strings.Contains(string(argv), "delete pod forge-pull-probe-x -n app --wait=false") {
		t.Errorf("the probe pod was not deleted:\n%s", argv)
	}
	if strings.Contains(string(argv), "secret") {
		t.Errorf("the probe named a Secret on the command line:\n%s", argv)
	}
	// The fence still refuses everything else under the same context.
	if cmd := KubectlCommand(ctx, "create", "-f", "-"); !errors.Is(cmd.Err, ErrWritesFenced) {
		t.Errorf("the write fence was lifted for the caller: %v", cmd.Err)
	}
}
