package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/reliant-labs/forge/internal/bundle"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
)

// A refusal marked release.ErrRefusedUnlessRollback stops a new release and
// lets a rollback through with a warning. There is no rollback verb online
// (`forge env deploy <env> <older release>` is how an env goes back), so a
// rollback is told by the env's ledger: it already holds a promotion of the
// release. A refused release records none, so it stays refused.

// preflightRefusedSettings refuses, before a publishing build pushes anything,
// a declaration env's control plane would be refused for afterwards, when the
// images are pushed and the release is cut. It refuses only: a control plane
// that cannot be asked, or an env that cannot be projected yet, is left to the
// steps that write. version is the release the build names, if any: rebuilding
// one that already ran in env is a rollback.
func preflightRefusedSettings(ctx context.Context, projectDir, env, version string) error {
	ledger, err := bundleLedgerFor(ctx, projectDir, env)
	if err != nil || !ledger.Hosted {
		return nil
	}
	rebuildGoesOn, err := checkRefusedSettings(ctx, projectDir, env, ledger)
	if !errors.Is(err, release.ErrRefused) {
		return nil
	}
	if rebuildGoesOn && version != "" && goesOnAsRollback(ctx, os.Stdout, "[preflight]", env, version, ledger, err,
		"the build of "+version+" goes on") {
		return nil
	}
	return fmt.Errorf("env %q: %w", env, err)
}

// checkRefusedSettings asks what forge would refuse of env's declaration, and
// whether the steps that write let a rollback past it. They do not for what
// the bundle itself is checked for: that fails any build.
func checkRefusedSettings(ctx context.Context, projectDir, env string, ledger envLedger) (rebuildGoesOn bool, err error) {
	doc, err := projectEnvShapeFn(ctx, io.Discard, env)
	// A LOCAL env's bundle is written on this machine, which judges it itself.
	if err != nil || doc.Shape.Kind == release.EnvLocal {
		return true, err
	}
	reader, err := bundleReaderFor(ctx, projectDir, env, ledger)
	if err != nil {
		return true, err
	}
	// Any other answer from this does not spare asking about the declaration.
	if err := bundle.CheckReaderHonours(reader, doc.Shape, doc.manifests); errors.Is(err, release.ErrRefused) {
		return false, err
	}
	if doc.entities == nil || doc.entities.ControlPlane == nil {
		return true, nil
	}
	client, _, err := envDeclarationClient(env, doc.entities)
	if err != nil {
		return true, err
	}
	if _, err := resolveClusterBindings(ctx, client, doc.entities); err != nil {
		return true, err
	}
	ref := hostedEnvRefFor(env, doc.entities)
	ref.Warn = io.Discard // the step that writes says it
	return true, deploytarget.CheckDeclaredShape(ctx, client, ref, doc.Shape)
}

// releaseRanIn reports whether env's ledger holds a promotion of version.
func releaseRanIn(ctx context.Context, ledger envLedger, env, version string) (bool, error) {
	reader, ok := ledger.Bindings.(bindingHistoryReader)
	if !ok {
		return false, errors.New("this ledger keeps no promotion history")
	}
	q := historyQuery{Limit: maxHistoryLimit, Release: version}
	for {
		page, err := reader.HistoryPage(ctx, env, q)
		if err != nil {
			return false, err
		}
		// Compared here too: a control plane that predates the version filter
		// answers with every release.
		if slices.ContainsFunc(page.Promotions, func(p release.Promotion) bool { return p.Release == version }) {
			return true, nil
		}
		if page.Next == "" {
			return false, nil
		}
		q.Before = page.Next
	}
}

// goesOnAsRollback reports whether a deploy of version into env goes on past
// the refusal err, and prints the warning when it does. consequence is what
// the caller leaves undone by going on. An unreadable history goes on too: an
// incident's rollback is not stopped by what forge cannot read.
func goesOnAsRollback(ctx context.Context, out io.Writer, tag, env, version string, ledger envLedger, err error, consequence string) bool {
	if !errors.Is(err, release.ErrRefusedUnlessRollback) {
		return false
	}
	ran, herr := releaseRanIn(ctx, ledger, env, version)
	why := fmt.Sprintf("%s already ran in %s, so this rollback goes on", version, env)
	switch {
	case herr != nil:
		why = fmt.Sprintf("%s's promotion history could not be read (%v), so this may be a rollback and goes on", env, herr)
	case !ran:
		return false
	}
	fmt.Fprintf(out, "%s Warning: %v\n"+
		"%s   %s. The setting above is NOT enforced: %s.\n"+
		"%s   Publishing a hosted workload can still refuse it.\n",
		tag, err, tag, why, consequence, tag)
	return true
}
