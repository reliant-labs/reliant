package cli

// WHO RECORDS AN ENV'S DECLARATION, AND FROM WHAT.
//
// The declaration is what the control plane holds for an env between renders:
// its shape (the gates and release_health policy it judges promotions and
// releases by, its secrets, its workloads), who applies each delivery unit
// (hub_converged / hub_converged_units) and which connected cluster each
// rendered cluster lands on. Every surface that reads the env without a
// checkout reads it, and the control plane's promotion gates read it inside
// the promotion's own transaction.
//
// IT IS THE PROMOTED RELEASE'S. `forge env deploy <env> <release>` records it
// from the release's bundle of record for the env — the sealed render the
// promotion applies — just before it writes the promotion. A release cut
// (`forge env build --release`) used to record it from the cut's checkout, at
// the start of the build; with a release train that builds N+1 while N
// promotes, that wrote N+1's gates, appliers and bindings over an env still
// rolling out N. A cut now records only the FIRST declaration of an env the
// control plane has never seen, so a never-deployed env is still "declared,
// not built yet" (recordFirstEnvDeclaration); --declare-at-build restores the
// old overwrite, deprecated.
//
// BEFORE THE WRITE, NOT AFTER. The control plane judges a promotion's
// delivery_policy and health gate against the env's declaration under the
// promotion's lock, so the declaration in force when release N+1's promotion
// is admitted must already be N+1's — exactly what the cut's write gave it
// before. The two are not one transaction (that needs the control plane to
// take the declaration on Promote); a promotion the control plane then
// refuses leaves N+1's declaration in place until the next promotion records
// its own, the same window the cut-time write left open for a whole build.
//
// FAILURE IS THE BUILD'S RULE, AT THE DEPLOY. A declaration the control plane
// REFUSED (an invalid shape, a kind change, a rejected credential), or that
// forge refuses to send it, stops the deploy before anything is promoted; a
// rollback alone goes on past some of forge's own refusals
// (refused_rollback.go). One that could not be DELIVERED (no
// credential, the control plane unreachable) warns and the deploy goes on:
// its own promotion write reaches the same control plane or fails on its own.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
)

// recordFirstEnvDeclaration is a release cut's declaration step: record the
// env's declaration from this checkout only when its control plane holds none
// yet. An env the control plane has already declared is left alone — its
// declaration is the release it runs, and the promotion of the release being
// cut records that release's own (declareForPromotion).
//
// A LOCAL env (its control plane is only its secret store) is declared as a
// plain build declares it: nothing is ever promoted to it on the control
// plane, so no promotion would record it.
//
// A control plane that predates declared_at reports every env undeclared, so
// against one a cut records as it always did.
func recordFirstEnvDeclaration(ctx context.Context, envName string, entities *KCLEntities) error {
	if entities == nil || entities.ControlPlane == nil {
		return nil
	}
	client, endpoint, err := envDeclarationClient(envName, entities)
	if err != nil {
		return err
	}
	if hostedEnvKindOf(entities) != deploytarget.HostedEnvLocal {
		env, err := deploytarget.FindHostedEnvironment(ctx, client, hostedProjectName(), envName)
		switch {
		case err == nil && env.Declared:
			fmt.Printf("[declare] env %s: declared on %s already; this cut leaves its declaration to the release it runs.\n"+
				"[declare]   `%s env deploy %s <release>` records the promoted release's declaration.\n",
				envName, endpoint, Name(), envName)
			return nil
		case err != nil && !errors.Is(err, deploytarget.ErrHostedEnvironmentNotFound):
			return fmt.Errorf("read env %q's declaration on the control plane at %s: %w", envName, endpoint, err)
		}
	}
	return recordEnvDeclarationWith(ctx, envName, entities, client, endpoint)
}

// declareForPromotion records the declaration of the release a promotion is
// about to write: the shape and provenance its bundle of record for env sealed
// (record, when the caller holds it, else the bundle this process recorded or
// reused for (env, version)), who applies each unit by that shape's split, and
// the cluster bindings of the promotion's render. The returned context carries
// it, so the deploy's own hosted ensure sends the same declaration rather than
// re-projecting the checkout (deployDeclarationFor).
//
// It records nothing for an env whose ledger is not a control plane, an
// offline ledger, or a LOCAL env, which no promotion reaches.
func declareForPromotion(ctx context.Context, env, version string, ledger envLedger, record *release.BundleRecord) (context.Context, error) {
	entities := ledger.Rendered
	if !ledger.Hosted || ledger.Offline != nil || entities == nil || entities.ControlPlane == nil ||
		hostedEnvKindOf(entities) == deploytarget.HostedEnvLocal {
		return ctx, nil
	}
	promoted := promotedRelease{env: env, version: version, ledger: ledger}
	client, endpoint, err := envDeclarationClient(env, entities)
	if err != nil {
		return ctx, promotionDeclarationFailed(ctx, promoted, err)
	}
	if record == nil {
		record, err = promotedBundle(ctx, client, env, version)
		if err != nil {
			return ctx, err
		}
	}
	var shape release.Shape
	var provenance release.Provenance
	var from string
	if record != nil && record.Shape.Kind != "" {
		shape, provenance = record.Shape, record.Provenance
		from = "release " + version + "'s bundle " + shortDigest(record.Digest)
		promoted.sealed = true
	} else {
		// No bundle was recorded, or an older server cannot serve it.
		// The promotion's own render of the release, pinned to it, is
		// the declaration it applies.
		doc, perr := projectEnvShapeFn(withReleaseOrder(withHostedPinRelease(ctx, version), ledger.Releases, version, entities, os.Stderr), os.Stderr, env)
		if perr != nil {
			if err := checkoutPrivateRefusal(ctx, client, entities); err != nil {
				return ctx, promotionDeclarationFailed(ctx, promoted, err)
			}
		}
		if errors.Is(perr, release.ErrRefused) {
			return ctx, promotionDeclarationFailed(ctx, promoted, perr)
		}
		if perr != nil {
			fmt.Printf("[declare] Warning: env %s's declaration was not recorded (%v).\n"+
				"[declare]   The deploy continues; `%s env shape %s` reproduces this.\n", env, perr, Name(), env)
			return ctx, nil
		}
		shape, provenance = doc.Shape, doc.Provenance
		from = "this checkout's render of release " + version
	}
	split, err := promotedUnitSplit(shape, entities)
	if err != nil {
		return ctx, fmt.Errorf("env %q: %w", env, err)
	}
	// Keep the chosen declaration even if this write is undeliverable:
	// the hosted publish must retry it, not project the checkout instead.
	ctx = withPromotedDeclaration(ctx, shape, provenance)
	writePolicyBlockNotice(os.Stdout, env, entities, shape.DeliveryPolicy)
	if err := declareEnvShape(ctx, client, endpoint, env, entities, shape, provenance, split); err != nil {
		return ctx, promotionDeclarationFailed(ctx, promoted, err)
	}
	if !cloud.ClaimableActive() {
		// An anonymous deploy's output is held to a budget; what it
		// declared is not a line its reader acts on.
		fmt.Printf("[declare] env %s: %s (%s, %d workload(s), %d secret(s)) recorded at %s\n",
			env, from, shape.Kind, len(shape.Workloads), len(shape.Secrets), endpoint)
	}
	return ctx, nil
}

// promotedRelease is the release a promotion is about to write into env.
type promotedRelease struct {
	env, version string
	ledger       envLedger
	// sealed: the declaration is the one the release's bundle carries, which
	// no edit of this checkout changes.
	sealed bool
}

// promotionDeclarationFailed is the failure rule above: nil (after a warning)
// for a declaration that could not be delivered, or for one forge refuses on a
// rollback (refused_rollback.go); the refusal otherwise.
func promotionDeclarationFailed(ctx context.Context, p promotedRelease, err error) error {
	env := p.env
	if goesOnAsRollback(ctx, os.Stdout, "[declare]", env, p.version, p.ledger, err,
		"env "+env+" keeps the declaration it had, so nothing else this release declares takes effect either") {
		return nil
	}
	if declarationUndeliverable(err) {
		fmt.Printf("[declare] Warning: env %s's declaration was not recorded: %v\n"+
			"[declare]   The deploy continues; the next deploy that reaches the control plane records it.\n", env, err)
		return nil
	}
	if p.sealed && errors.Is(err, release.ErrRefused) {
		err = fmt.Errorf("%w\n\nIf release %s's bundle for env %s is what declares this, editing this checkout alone does not change it: "+
			"cut a new release without it, or replace this release's bundle from the edited checkout "+
			"(`%s env deploy %s %s --rerecord-bundle`; a composed release cannot be re-recorded). "+
			"That replaces the whole bundle, manifests included: run it from the release's own commit with only that setting changed",
			err, p.version, env, Name(), env, p.version)
	}
	return fmt.Errorf("%w\n\nNOTHING WAS RECORDED: env %q's binding did not move", err, env)
}

// promotedBundle is the bundle of record this process recorded (or reused)
// for (env, version) on the way to the promotion, read back from the control
// plane: the server's record carries the shape and provenance it verified from
// the bytes. Nil only when none was recorded or an older server does not
// serve GetBundle; unexpected read failures stop the promotion.
func promotedBundle(ctx context.Context, client cloudCaller, env, version string) (*release.BundleRecord, error) {
	digest := recordedBundleDigest(env, version)
	if digest == "" {
		return nil, nil
	}
	envID, err := deploytarget.LookupHostedEnvironment(ctx, client, hostedProjectName(), env)
	if err != nil {
		return nil, fmt.Errorf("look up env %q for release %s's bundle: %w", env, version, err)
	}
	b, err := (hostedBundleClient{client: client}).GetBundleByDigest(ctx, env, envID, digest)
	if hostedErrorHasCode(err, cloud.CodeUnimplemented) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read release %s's bundle %s for env %q: %w", version, shortDigest(digest), env, err)
	}
	if b == nil {
		return nil, fmt.Errorf("release %s's recorded bundle %s for env %q was not found", version, shortDigest(digest), env)
	}
	return b, nil
}

// promotedUnitSplit is who applies each delivery unit, as the release's shape
// recorded it. A shape records its split whenever one is declared or inferred
// (unitSplit.ShapeUnits), so its units are the release's own answer; a shape
// with none — no split, or a bundle sealed before units were recorded — is
// answered by the promotion's render, which is what the deploy applies by.
func promotedUnitSplit(shape release.Shape, entities *KCLEntities) (unitSplit, error) {
	if len(shape.Units) == 0 {
		return unitSplitOf(entities)
	}
	split := unitSplit{Source: unitSplitDeclared}
	for _, u := range shape.Units {
		if u.Applier == release.UnitApplierHub {
			split.Hub = append(split.Hub, u.Name)
		} else {
			split.Forge = append(split.Forge, u.Name)
		}
	}
	return split, nil
}

type promotedDeclarationKey struct{}

// promotedDeclaration is the declaration a promotion recorded, carried to the
// deploy's own hosted ensure.
type promotedDeclaration struct {
	shape      release.Shape
	provenance release.Provenance
}

func withPromotedDeclaration(ctx context.Context, shape release.Shape, provenance release.Provenance) context.Context {
	return context.WithValue(ctx, promotedDeclarationKey{}, promotedDeclaration{shape: shape, provenance: provenance})
}

// promotedDeclarationFrom is the declaration this deploy's promotion recorded,
// if it recorded one.
func promotedDeclarationFrom(ctx context.Context) (promotedDeclaration, bool) {
	d, ok := ctx.Value(promotedDeclarationKey{}).(promotedDeclaration)
	return d, ok
}

// declareAtBuildFlag is the deprecated `forge env build --declare-at-build`,
// and declareAtBuildEnv its environment spelling. Both are kept working
// (hidden) for at least two minors and removed only in a future major.
const (
	declareAtBuildFlag = "declare-at-build"
	declareAtBuildEnv  = "FORGE_DECLARE_AT_BUILD"
)

// registerBuildDeclarationFlags adds the flags of `forge env build`'s
// declaration step: the deprecated --declare-at-build, and
// --policy-change-reason (deploy_policy_change.go). The reason is validated,
// and refused from automation, before the build's own RunE does anything;
// every declaration under it sends the reason.
func registerBuildDeclarationFlags(cmd *cobra.Command, opts *buildOptions) {
	registerDeclareAtBuildFlag(cmd.Flags(), &opts.declareAtBuild)
	registerPolicyChangeReasonFlag(cmd.Flags(), &opts.policyChangeReason)
	build := cmd.RunE
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx, err := policyChangeContext(cmd, "forge env build", opts.policyChangeReason, "")
		if err != nil {
			return err
		}
		cmd.SetContext(ctx)
		return build(cmd, args)
	}
}

// registerDeclareAtBuildFlag adds the deprecated, hidden --declare-at-build to
// `forge env build`.
func registerDeclareAtBuildFlag(flags *pflag.FlagSet, into *bool) {
	flags.BoolVar(into, declareAtBuildFlag, false, "Deprecated: with --release, record the env's declaration from this checkout even "+
		"when the control plane already holds one. forge env deploy <env> <release> records it from the release's bundle; also FORGE_DECLARE_AT_BUILD=1")
	_ = flags.MarkHidden(declareAtBuildFlag)
}

// declareAtBuildFromEnv reports FORGE_DECLARE_AT_BUILD set to a true value.
func declareAtBuildFromEnv() bool {
	v, err := strconv.ParseBool(strings.TrimSpace(os.Getenv(declareAtBuildEnv)))
	return err == nil && v
}

// warnDeclareAtBuildDeprecated is the deprecation the opt-in prints on every
// cut that uses it, naming what replaces it.
func warnDeclareAtBuildDeprecated(w io.Writer, env string) {
	fmt.Fprintf(w, "[declare] Warning: --%s (%s=1) is deprecated and will be removed in a future major.\n"+
		"[declare]   It makes this cut overwrite env %s's declaration with this checkout's, even while another\n"+
		"[declare]   release is rolling out there. `%s env deploy %s <release>` records the declaration from the\n"+
		"[declare]   release's own bundle when it promotes it; drop the flag.\n",
		declareAtBuildFlag, declareAtBuildEnv, env, Name(), env)
}

// buildDeclareMode is when a build records the env's declaration.
type buildDeclareMode int

const (
	// declareAlways records it from this checkout: a plain build, and a cut
	// under the deprecated --declare-at-build.
	declareAlways buildDeclareMode = iota
	// declareIfUndeclared records it only when the control plane holds no
	// declaration for the env: a release cut, whose declaration the
	// promotion records (promote_declaration.go).
	declareIfUndeclared
)
