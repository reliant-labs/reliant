// Copyright (c) 2026 Reliant Labs
//go:build selfupdate_e2e

package cliupdate

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/selfupdate"
	"golang.org/x/sys/unix"

	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/version"
)

// The daemon e2e/selfupdate runs: a real `daemon start` whose updater reads
// the test's own release server and accepts its unsigned releases. Nothing
// here is in a build without the selfupdate_e2e tag.
//
// It never falls back to the production channel: a variable the test did not
// set ends the process.
func init() {
	daemonTestHook = func(opts *DaemonOptions) {
		if err := e2eOptions(opts); err != nil {
			fmt.Fprintln(os.Stderr, "selfupdate_e2e build:", err)
			os.Exit(2)
		}
	}
}

func e2eOptions(opts *DaemonOptions) error {
	env := func(name string) string { return os.Getenv("SELFUPDATE_E2E_" + name) } //nolint:forbidigo // the test's channel to its own build; not configuration
	// The crash variant: the build this file names exits here, after Boot
	// recorded its start and before the runtime does anything. Its `version`
	// probe never gets here.
	if v, err := os.ReadFile(env("CRASH_FILE")); err == nil && strings.TrimSpace(string(v)) == version.Version {
		fmt.Fprintln(os.Stderr, "selfupdate_e2e build: crashing, as", version.Version, "was told to")
		os.Exit(3)
	}

	opts.ManifestURL = env("MANIFEST_URL")
	if opts.ManifestURL == "" {
		return errors.New("SELFUPDATE_E2E_MANIFEST_URL is not set")
	}
	ca, err := os.ReadFile(env("CA_FILE"))
	if err != nil {
		return fmt.Errorf("SELFUPDATE_E2E_CA_FILE: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return errors.New("SELFUPDATE_E2E_CA_FILE holds no certificate")
	}
	if opts.ConfirmWithin, err = time.ParseDuration(env("CONFIRM_WITHIN")); err != nil {
		return fmt.Errorf("SELFUPDATE_E2E_CONFIRM_WITHIN: %w", err)
	}
	opts.HTTPClient = observe.NewHTTPClient(observe.HTTPClientOptions{
		Timeout: -1, // the test bounds the download, on a disk other builds may be using
		Base:    &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}},
	})
	opts.Verifier = unsignedE2ERelease{}
	// The full variant: while this file exists, nothing can be written to a
	// file from the handoff on.
	opts.Exec = func(path string, argv, environ []string) error {
		if _, err := os.Stat(env("FULL_FILE")); err == nil {
			var was unix.Rlimit
			if err := unix.Getrlimit(unix.RLIMIT_FSIZE, &was); err != nil {
				return err
			}
			if err := unix.Setrlimit(unix.RLIMIT_FSIZE, &unix.Rlimit{Cur: 1, Max: was.Max}); err != nil {
				return err
			}
			defer func() { _ = unix.Setrlimit(unix.RLIMIT_FSIZE, &was) }()
		}
		return hotswap.SwapExec(path, argv, environ)
	}
	return nil
}

// unsignedE2ERelease stands in for the Sigstore verifier: the test's releases
// are not signed.
type unsignedE2ERelease struct{}

func (unsignedE2ERelease) Verify(context.Context, selfupdate.Release, map[string]string) error {
	return nil
}
