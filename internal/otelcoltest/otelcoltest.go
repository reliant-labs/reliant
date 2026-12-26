// Package otelcoltest runs the OpenTelemetry Collector forge pins, for the
// slow tests that prove a rendered collector config loads in it: the
// translator's (pkg/telemetry/collector) and the node agent's (pkg/deploy).
// One harness, so every config forge renders is checked against the same
// collector the same way.
package otelcoltest

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/testdocker"
	"github.com/reliant-labs/forge/internal/testhost"
)

// Image is the collector forge pins (kcl/base.k OTEL_COLLECTOR_IMAGE).
const Image = "ghcr.io/open-telemetry/opentelemetry-collector-releases/opentelemetry-collector-contrib:0.167.0@sha256:f563e1c93442c64c14b6922c9ec92ef611b74af509987e17014e685d64f2b8d0"

// ValidateTimeout bounds one `validate` of a rendered config. A config the
// collector refuses ends by itself, long before: the limit is for a
// `docker run` on a loaded host, which has taken more than 3 minutes.
const ValidateTimeout = 10 * time.Minute

// Collector runs the pinned collector: otelcol-contrib on PATH (it must be
// 0.167.0), else Image in docker.
type Collector struct {
	// Binary is the otelcol-contrib on PATH; empty runs Image in docker.
	Binary string
	// HostNetwork runs the image in the host's network namespace, for a
	// collector that must reach a server the test listens with on loopback.
	HostNetwork bool
}

// Find returns the collector to run, and skips t (naming both reasons) when
// there is neither a binary on PATH nor a usable docker.
func Find(t *testing.T) Collector {
	t.Helper()
	bin, lookErr := exec.LookPath("otelcol-contrib")
	if lookErr == nil {
		return Collector{Binary: bin}
	}
	if dockerErr := dockerUsable(); dockerErr != nil {
		t.Skipf("no collector to run: put an otelcol-contrib 0.167.0 binary on PATH (%v), or make docker usable (%v)", lookErr, dockerErr)
	}
	// Pulled up front with retries: a `docker run` left to pull Image itself
	// makes one attempt, which loses to this harness's other packages pulling
	// it at once (`failed to extract layer … failed to Lchown`).
	testhost.RequireImages(t, Image)
	return Collector{}
}

// dockerUsable reports why docker cannot run Image, or nil.
func dockerUsable() error {
	if out, err := exec.Command("docker", "info").CombinedOutput(); err != nil {
		return fmt.Errorf("docker info: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Command is the collector invocation with args, and env (KEY=VALUE) added
// to its environment for a config that reads ${env:KEY}. Under docker
// (c.Binary empty) the container is named name, runs as the calling user,
// and has dir mounted at its own path, so a config in dir may name files in
// dir by their real paths.
func Command(ctx context.Context, c Collector, dir, name string, env []string, args ...string) *exec.Cmd {
	if c.Binary != "" {
		cmd := exec.CommandContext(ctx, c.Binary, args...)
		if len(env) > 0 {
			cmd.Env = append(os.Environ(), env...)
		}
		return cmd
	}
	// Labelled so a collector left running by a killed test is reaped by its
	// owner process (testdocker.OwnerPIDLabel): killing `docker run` does not
	// stop its container.
	full := append([]string{"run", "--rm", "--name", name, "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "-v", dir + ":" + dir},
		testdocker.Labels("otelcol")...)
	if c.HostNetwork {
		full = append(full, "--network", "host")
	}
	for _, e := range env {
		full = append(full, "-e", e)
	}
	full = append(append(full, Image), args...)
	return exec.CommandContext(ctx, "docker", full...)
}
