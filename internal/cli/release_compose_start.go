package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/reliant-labs/forge/pkg/release"
)

func prepareComposition(ctx context.Context, opts *buildOptions, base string, bootstrap bool, selectors []string) error { //nolint:funlen // the composition preamble in order: load, select, resolve sources, seal. The sequence is the contract, as in runDeploy.
	if opts.release == "" {
		return fmt.Errorf("snapshot composition requires --release")
	}
	if bootstrap && base != "" {
		return fmt.Errorf("--snapshot-bootstrap and --base-promotion are mutually exclusive")
	}
	if !bootstrap && base == "" {
		return fmt.Errorf("snapshot composition requires --base-promotion or --snapshot-bootstrap")
	}
	// Local declaration evaluation can outlast the remote lookup budget on a
	// busy machine. It inherits caller cancellation, not the network deadline.
	e, err := RenderKCL(ctx, projectDirForKCL(), opts.env)
	if err != nil {
		return err
	}
	// Selection/authentication and archived checkout reads are local work too.
	// Preserve caller cancellation without charging them to the RPC budget.
	ledger, err := selectLedgerRendered(ctx, projectDirForKCL(), opts.env, e)
	if err != nil {
		return err
	}
	held, provenance, err := prepareCompositionCheckout(ctx, projectDirForKCL(), opts.env)
	if err != nil {
		return err
	}
	lookup, cancel := boundCompositionLookup(ctx)
	defer cancel()
	// The file ledger lacks transactional immutable seals and frozen snapshot
	// promotion today. Refuse rather than silently falling back to legacy rows,
	// except for the one invocation that records nothing: a --plan of a
	// bootstrap (planOnMachineLedger).
	store, hosted := ledger.Releases.(*hostedStore)
	project := hostedProjectName()
	var current *release.Promotion
	switch {
	case hosted:
		project = store.project
		if err := checkCompositionCheckoutImported(lookup, held, projectDirForKCL(), opts.env, ledger); err != nil {
			return err
		}
		if err := requireSnapshotCapabilities(lookup, store.client); err != nil {
			return err
		}
		// Required mixed evidence cannot be dropped by generic feature limiting.
		// Negotiate before any build, release cut, artifact push or seal.
		if err := requirePlacementReader(lookup, projectDirForKCL(), opts.env, e, ledger); err != nil {
			return err
		}
		if current, err = captureCompositionBase(lookup, ledger, opts.env, base, bootstrap); err != nil {
			return err
		}
	case planOnMachineLedger(*opts, ledger, bootstrap):
		fmt.Fprintf(os.Stderr, "[composition] plan on this machine's ledger: no ledger is read; the bootstrap's base is empty and no expected-current promotion is captured\n")
	default:
		return fmt.Errorf("snapshot composition requires a ledger with immutable seals and frozen promotion support; file-ledger adapter is not yet available")
	}
	consumers, err := compositionConsumers(e)
	if err != nil {
		return err
	}
	selected, err := compositionSelection(consumers, selectors)
	if err != nil {
		return err
	}
	if bootstrap && len(selected) != len(consumers) {
		return fmt.Errorf("snapshot bootstrap must select every consumer")
	}
	run := &compositionRun{Base: current, Ledger: ledger, Selected: selected, Entities: e}
	if !bootstrap {
		if current.Snapshot.Project != project {
			return fmt.Errorf("captured base belongs to another project")
		}
		recorder, err := bundleRecorderFor(lookup, projectDirForKCL(), opts.env, ledger)
		if err != nil {
			return err
		}
		record, err := recorder.Bundle(lookup, current.BundleID)
		if err != nil {
			return err
		}
		if record == nil || record.Digest != current.BundleDigest || record.Reference == "" {
			return fmt.Errorf("captured base bundle is missing")
		}
		repository, err := snapshotBundleRepository(lookup, projectDirForKCL(), opts.env, record.Reference)
		if err != nil {
			return err
		}
		fetched, err := verifyCompositionBase(lookup, repository, *current)
		if err != nil {
			return err
		}
		run.BaseSnapshot = fetched.Doc.Snapshot
	}
	// Conservative policy identity is a versioned fixed policy, not a claimed
	// compatibility proof. All partial dependency validation remains hard-fail.
	run.Declaration = release.Snapshot{Schema: release.SnapshotSchema, Project: project, Environment: opts.env, Source: release.Source{Repo: provenance.Repo, Commit: provenance.Commit}, PolicyDigest: compositionPolicyDigest(), Consumers: consumers, Artifacts: map[release.ArtifactID]release.SnapshotArtifact{}}
	if bootstrap && current != nil {
		run.Declaration.BootstrapFromPromotionID = current.ID
	}
	if run.BaseSnapshot != nil {
		run.Declaration.Base = &release.SnapshotBase{PromotionID: current.ID, SnapshotDigest: current.SnapshotDigest, BundleDigest: current.BundleDigest}
	}
	if len(selected) != len(consumers) {
		set := map[release.ConsumerKey]bool{}
		for _, k := range selected {
			set[k] = true
		}
		for _, c := range consumers {
			for _, d := range c.DependsOn {
				if set[c.Key] != set[d.Consumer] {
					return fmt.Errorf("compatibility cohort requires explicitly selecting both %s and %s (%s); no trusted pair evidence supplied", c.Key.Workload, d.Consumer.Workload, d.Contract)
				}
			}
		}
		for _, c := range consumers {
			if !c.DependenciesDeclared {
				return fmt.Errorf("consumer %q has unknown release dependencies; declare its complete cohort or select all", c.Key.Workload)
			}
		}
	}
	if _, err := compositionBuildUnits(e); err != nil {
		return err
	}
	if len(selectors) > 0 && len(selected) == 0 {
		return fmt.Errorf("empty composition selection")
	}
	opts.composition = run
	opts.targets = nil
	for _, k := range selected {
		opts.targets = append(opts.targets, k.Workload)
	}
	opts.buildTarget = "all"
	return nil
}

// planOnMachineLedger reports whether a snapshot composition runs on a ledger
// that is not a control plane's (FORGE_LEDGER=machine, or an env that
// declares none) because it is a --plan of a bootstrap. Such a plan records
// nothing and composes from no base, so it needs no seal support and reads no
// ledger: it is how a check with no credential runs a release cut's exact
// arguments (`forge env build <env> --release <v> --snapshot-bootstrap
// --target all --plan`) through the composition's binding and seal checks.
func planOnMachineLedger(opts buildOptions, ledger envLedger, bootstrap bool) bool {
	return opts.plan && bootstrap && !ledger.Hosted
}
