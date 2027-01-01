// Copyright (c) 2025 Reliant Labs
package version_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestGolangciLintSumsFollowTheForgePin holds scripts/tool-versions.env's
// golangci-lint sha256s to the release the pinned forge names
// (templates.GolangciLintVersion), which scripts/install-tools.sh installs for
// the merge gate: a forge pin that moves the release fails here, rather than
// in every gate's golangci phase, until `scripts/install-tools.sh --sums
// <version>` has refreshed the lines. Where the pinned forge's own
// install-release-tool action pins that release's linux-amd64 tarball, the two
// digests must agree: two independent records of one download.
//
// It reads every file itself, so Go's test cache sees an edit to any of them;
// the one child, `go env GOMODCACHE`, reads no file of this repository.
func TestGolangciLintSumsFollowTheForgePin(t *testing.T) {
	sums := map[string]string{}
	for _, line := range strings.Split(readScript(t, "tool-versions.env"), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && !strings.HasPrefix(k, "#") {
			sums[k] = v
		}
	}
	for _, p := range []string{"LINUX_AMD64", "LINUX_ARM64", "DARWIN_AMD64", "DARWIN_ARM64"} {
		for _, k := range []string{"GOLANGCI_LINT_SHA256_" + p, "GOLANGCI_LINT_BIN_SHA256_" + p} {
			if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(sums[k]) {
				t.Errorf("scripts/tool-versions.env: %s=%q is not a sha256", k, sums[k])
			}
		}
	}

	dir := pinnedForgeDir(t)
	src, err := os.ReadFile(filepath.Join(dir, "internal", "templates", "toolversions.go"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^const GolangciLintVersion = "(v[0-9][0-9.]*)"$`).FindSubmatch(src)
	if m == nil {
		t.Fatalf("no GolangciLintVersion in %s/internal/templates/toolversions.go (the pinned forge moved it?): scripts/install-tools.sh reads it there", dir)
	}
	pin := string(m[1])
	if got := sums["GOLANGCI_LINT_SUMS_VERSION"]; got != pin {
		t.Fatalf("scripts/tool-versions.env pins golangci-lint %s's sha256s, but the pinned forge's release is %s: replace its golangci-lint lines with `scripts/install-tools.sh --sums %s`", got, pin, pin)
	}

	action, err := os.ReadFile(filepath.Join(dir, ".github", "actions", "install-release-tool", "action.yml"))
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	line := regexp.MustCompile(`golangci-lint\) set -- golangci/golangci-lint (v[0-9.]+) golangci-lint-[0-9.]+-linux-amd64\.tar\.gz ([0-9a-f]{64})`).FindSubmatch(action)
	if line == nil || string(line[1]) != pin {
		return
	}
	if want := string(line[2]); sums["GOLANGCI_LINT_SHA256_LINUX_AMD64"] != want {
		t.Errorf("scripts/tool-versions.env: GOLANGCI_LINT_SHA256_LINUX_AMD64=%s, but the pinned forge's install-release-tool action pins %s for the same %s tarball", sums["GOLANGCI_LINT_SHA256_LINUX_AMD64"], want, pin)
	}
}

// TestGateImageBuildsThePinnedGolangciLint holds the merge queue's gate image
// to the golangci-lint release the gate installs everywhere else: another
// release reports other findings (2.14.0 against 2.16.0 did).
func TestGateImageBuildsThePinnedGolangciLint(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "deploy", "gate", "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`golangci-lint/v2/cmd/golangci-lint@(v[0-9][0-9.]*)`).FindSubmatch(src)
	if m == nil {
		t.Fatal("deploy/gate/Dockerfile builds no golangci-lint at a release")
	}
	want := regexp.MustCompile(`(?m)^GOLANGCI_LINT_SUMS_VERSION=(v[0-9.]+)$`).FindStringSubmatch(readScript(t, "tool-versions.env"))
	if want == nil || string(m[1]) != want[1] {
		t.Errorf("deploy/gate/Dockerfile builds golangci-lint %s, scripts/tool-versions.env pins %v", m[1], want)
	}
}
