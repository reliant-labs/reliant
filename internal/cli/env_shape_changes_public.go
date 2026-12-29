package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
)

// Private changes and a control plane that would publish them
// (release.BundleReader.CheckPrivateChanges). The bundle build and the
// environment declaration refuse on their own; preflightPrivateChanges and
// checkImportedPrivateChanges cover the writes that come before either, or go
// around both.

// checkPrivateChanges refuses publication before a reader can record private
// changes it would serve to browsers.
func checkPrivateChanges(shape release.Shape, reader *release.BundleReader) error {
	return reader.CheckPrivateChanges(shape)
}

// preflightPrivateChanges refuses a publishing build or cut of env before
// anything is built, pushed or recorded. The control plane is asked only when
// the env declares a private change. It only moves the refusal earlier, so
// what it cannot find out it leaves to the step that writes: an unreadable
// declaration (no shape is sent), and, for a build that cuts no release, a
// control plane that cannot be reached (its bundle is skipped with a warning).
func preflightPrivateChanges(ctx context.Context, projectDir, env string, e *KCLEntities, cuts bool) error {
	// A LOCAL env's bundle is recorded on this machine (openBundleLedger).
	if hostedEnvKindOf(e) == deploytarget.HostedEnvLocal {
		return nil
	}
	changes, _, err := envShapeChanges(ctx, io.Discard, projectDir, e)
	if err != nil {
		return nil
	}
	shape := release.Shape{Changes: changes}
	if checkPrivateChanges(shape, &release.BundleReader{}) == nil {
		return nil
	}
	var reader *release.BundleReader
	ledger, err := bundleLedgerFor(ctx, projectDir, env)
	if err == nil {
		reader, err = bundleReaderFor(ctx, projectDir, env, ledger)
	}
	if err != nil {
		if !cuts && declarationUndeliverable(err) {
			return nil
		}
		return err
	}
	if err := checkPrivateChanges(shape, reader); err != nil {
		return fmt.Errorf("env %q: %w", env, err)
	}
	return nil
}

// answeredPrivateRefusal is the refusal of shape's private changes by the
// control plane behind c. It is asked ahead of whatever a rollback goes on
// past, or a failed projection leaves unsent, so neither carries a private
// change through. A control plane that cannot be asked is left to the write
// that follows.
func answeredPrivateRefusal(ctx context.Context, c deploytarget.HostedCaller, shape release.Shape) error {
	if checkPrivateChanges(shape, &release.BundleReader{}) == nil {
		return nil
	}
	reader, err := deploytarget.HostedBundleReader(ctx, c)
	if err != nil {
		return nil
	}
	return checkPrivateChanges(shape, reader)
}

// checkoutPrivateRefusal is answeredPrivateRefusal of what the checkout
// declares, for an env that could not be projected and so has no shape.
func checkoutPrivateRefusal(ctx context.Context, c deploytarget.HostedCaller, e *KCLEntities) error {
	// A LOCAL env's bundle is recorded on this machine, as in preflightPrivateChanges.
	if hostedEnvKindOf(e) == deploytarget.HostedEnvLocal {
		return nil
	}
	changes, _, err := envShapeChanges(ctx, io.Discard, projectDirForKCL(), e)
	if err != nil {
		return nil
	}
	return answeredPrivateRefusal(ctx, c, release.Shape{Changes: changes})
}

// checkImportedPrivateChanges is the same refusal for a ledger import, which
// sends recorded shapes as they are.
func checkImportedPrivateChanges(ctx context.Context, c deploytarget.HostedCaller, bundles []importBundle) error {
	var reader *release.BundleReader
	for _, b := range bundles {
		if checkPrivateChanges(b.Bundle.Shape, &release.BundleReader{}) == nil {
			continue
		}
		if reader == nil {
			var err error
			if reader, err = deploytarget.HostedBundleReader(ctx, c); err != nil {
				return err
			}
		}
		if err := checkPrivateChanges(b.Bundle.Shape, reader); err != nil {
			return fmt.Errorf("import bundle %s of env %q: %w", b.Bundle.Digest, b.Bundle.Env, err)
		}
	}
	return nil
}
