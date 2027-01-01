// File: internal/cli/env_shape.go
//
// `forge env shape <env>` — the env's rendered DECLARATION, as a value.
//
// This is the projection half of `forge env render`. Where render prints the
// manifests themselves — two megabytes of YAML for control-plane's prod —
// this prints what they ARE: the env's kind, what runs where, which secrets
// it needs, which domains it binds, and one hash per object. Small enough to
// store per environment, read per view, and diff as a set.
//
// WHY IT IS A COMMAND AND NOT ONLY AN INTERNAL STEP. Three callers need the
// same answer, and all three must get the same bytes:
//
//   - `forge env build` and `forge env deploy` RECORD it on the control
//     plane, which is what lets the Live view answer "what kind, which
//     secrets, which provider" with no checkout and no daemon running;
//   - the reliant daemon exposes this command as `forge.env_shape`, which is
//     what Preview's "Register" sends to EnsureEnvironment to bootstrap an
//     env the control plane has never heard of;
//   - F7's `forge env diff` compares this projection against the recorded
//     one.
//
// They share internal/bundle.ProjectShape, so a shape a user read, a shape
// the control plane stored, and a shape a bundle sealed cannot disagree about
// the same render.
//
// READ-ONLY, AND WATCHED RATHER THAN PROMISED. Like `forge env render`, this
// cannot guarantee purity — KCL evaluates `file.write` during evaluation and
// forge has no hook to suppress a project's own writes. So it does what
// render does and goes one step further: it scans the tree before and after,
// and a render that wrote anything is an ERROR naming the paths, not a
// warning. A caller registering an environment from this output is making a
// durable record, and a record derived from an impure render is a record
// nobody can reproduce.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/bundle"
	"github.com/reliant-labs/forge/internal/changesdecl"
	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/cluster"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/evaluatorsdecl"
	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/pkg/deploy"
	deployv1alpha1 "github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
	"github.com/reliant-labs/forge/pkg/mlremediate"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/telemetry"
)

// envShapeDoc is what the command prints, and what the daemon's
// `forge.env_shape` hook returns.
//
// Project and Env are carried alongside the shape rather than left implicit,
// because the consumer is addressing a control-plane environment, whose
// identity is (org, project, name) — a shape with no project is a shape
// nobody can record. Kind is duplicated out of the shape for the same
// reason a header exists: it is the one field a reader branches on.
type envShapeDoc struct {
	Project string `json:"project"`
	Env     string `json:"env"`
	Kind    string `json:"kind"`
	// Lifecycle is WHO APPLIES this env, as the env itself declares it
	// (Bundle.lifecycle): "local", "ephemeral", or absent for a real
	// environment reconciled from a bundle.
	//
	// It is NOT Kind, and the two answer different questions: Kind is
	// DERIVED from what the env hosts (persistent / preview /
	// self_managed / local), while this is DECLARED and is about the
	// apply path. An env can be Kind local and still be a real
	// environment, which is exactly why the derived field could not be
	// reused here. Omitted when unset, so the absence is the default.
	Lifecycle  string             `json:"lifecycle,omitempty"`
	Shape      release.Shape      `json:"shape"`
	Provenance release.Provenance `json:"provenance"`

	// manifests and images are the render the shape was projected FROM:
	// the annotated stream (`# cluster:` headers included) and the digests
	// it pinned. Unexported, so they are not part of the `--json` contract
	// — a reader of `forge env shape` wants the projection, not two
	// megabytes of YAML.
	//
	// THEY ARE CARRIED because `forge env build` writes a BUNDLE from the
	// same render, and bundle.Build re-projects the objects from the stream
	// it packages rather than accepting a finished shape. Without them the
	// build would have to render a second time, and a bundle whose shape
	// came from render A while its manifest layer came from render B is
	// precisely the "what was applied is not what was recorded" failure
	// the bundle exists to close. One render, both halves.
	manifests string
	// entities is the same selected-env declaration used for this shape.
	// Dashboard assembly consumes it without a second render or disk writes.
	entities *KCLEntities
	// syncedSecrets names the Secrets forge supplies from the env's secret
	// store rather than the render; names only, and they ride the bundle
	// document so a deploy knows what to sync.
	syncedSecrets []release.BundleSecretRef
	images        map[string]string
	// units are the env's declared delivery units, for the bundle's trees.
	units []release.DeliveryUnit
	// hostedPlaceholder is true when the hosted records were planned over
	// PLACEHOLDER digests because no release pins them yet. Fine for a shape
	// a human reads; a bundle must never seal it.
	hostedPlaceholder bool
	// changeOrigins names, for each declared change a pinned source's
	// changes.yaml contributed, where it came from ("<repo>@<commit>"); the
	// root's changes are not listed. Printed by the summary, never part of
	// the shape (docs/proposals/changes-from-sources.md, decision 4).
	changeOrigins map[string]string
}

// reconciled reports whether a reconciler may apply the WHOLE of this env's
// bundle: it declares no local or ephemeral lifecycle and no applier, and it
// does not split its delivery units between the hub and forge. Such a bundle is
// applied repeatedly and pruned, so it must be safe to (see
// release.CheckFluxSafety).
//
// An env that DOES split its units is not wholly reconciled, but its hub units
// are: reconciledUnits names them, and the build refuses unsafe objects in
// exactly those, so the first unit to move onto Flux is neither held up by an
// unsafe object in one that has not, nor allowed to carry its own.
func (d envShapeDoc) reconciled() bool {
	// applier = "flux" declares exactly that: its in-cluster Flux applies
	// the whole bundle and prunes it.
	applier := d.Shape.Applier == "" || d.Shape.Applier == release.ApplierFlux
	return d.Lifecycle == "" && applier && len(d.Shape.Units) == 0
}

// reconciledUnits are the delivery units the hub converges, from the shape's
// recorded split. Empty for an env that declares none.
func (d envShapeDoc) reconciledUnits() []string {
	if d.Lifecycle != "" || d.Shape.Applier != "" {
		return nil
	}
	var out []string
	for _, u := range d.Shape.Units {
		if u.Applier == release.UnitApplierHub {
			out = append(out, u.Name)
		}
	}
	return out
}

func newEnvShapeCmd() *cobra.Command {
	var asJSON, claimable bool

	cmd := &cobra.Command{
		Use:   "shape <environment>",
		Short: "Print what an environment DECLARES — kind, workloads, secrets, domains, and one hash per object",
		Args:  cobra.ExactArgs(1),
		Long: `Print the projection of deploy/kcl/<env>/'s render: what the environment is,
rather than the manifests it produces.

` + "`" + Name() + ` env render` + "`" + ` prints the objects themselves — megabytes of YAML for a
real environment. This prints the SHAPE: the environment's kind (persistent,
self-managed or local, derived from what it binds), each workload with its
runtime and cluster, each declared secret by NAME with its provider, the
domains it binds, the clusters it deploys to, and one hash per rendered
object. It is small enough to store per environment and compare as a set,
which is what makes "what changed" answerable without re-rendering anything.

This is the SAME projection ` + "`" + Name() + ` env build` + "`" + ` records on the control plane, so
what you read here is what a Live view shows and what a deploy plan is
computed against.

IT CARRIES NO SECRET VALUE, ever. Declared secrets appear as names and
providers. A rendered ` + "`" + `kind: Secret` + "`" + ` has every value replaced by the hash of
that value before the object is hashed, so a changed secret is still visible
while the value itself is not recorded.

READ-ONLY, AND CHECKED. No cluster is contacted, no image is built, nothing
is pushed. forge cannot promise the render is side-effect-free, because KCL
evaluates ` + "`" + `file.write` + "`" + ` — so this scans the project before and after, and a
render that wrote anything FAILS, naming the paths. A forge generate or
scaffold running in the project is waited for (it holds .forge/forge.lock),
so its writes are never mistaken for the render's. A declaration derived
from an impure render is one nobody can reproduce.

Examples:
  ` + Name() + ` env shape prod               # the human summary
  ` + Name() + ` env shape prod --json        # {project, env, kind, shape, provenance}
  ` + Name() + ` env shape prod --claimable   # judged as an anonymous deploy would be

HOSTED RESOURCES ARE JUDGED BY THE PLAN THE ENV DEPLOYS UNDER. An
organization's own deploy is held to the hosted shape band (4 GiB per vCPU,
exactly). An anonymous deploy (` + "`" + Name() + ` env deploy <env> --claimable` + "`" + `) is not
billed, so the band does not apply; it is held to the claimable plan's caps
instead: one service (at most the CPU and memory its control plane publishes in
GetClaimableAvailability, request and limit; ` + deploy.ClaimableLimitsFallback().WorkloadShape() + ` as of this forge,
the copy used offline) with its migration job, one database, one static site. --claimable judges the env that
way, and so does an env that declares
` + "`" + `control_plane = forge.ControlPlane {claimable = True}` + "`" + `.`,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if claimable {
				defer useClaimablePreview()()
			}
			// A claimable env (by flag or by declaration) is judged by the
			// caps its control plane publishes, asked for once it is rendered.
			defer resolveClaimableLimitsOnDemand()()
			return runEnvShape(cmd, args[0], asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Print {project, env, kind, shape, provenance} as JSON (the form the reliant daemon's forge.env_shape hook returns)")
	cmd.Flags().BoolVar(&claimable, "claimable", false, "Judge the env as an anonymous deploy (env deploy --claimable) is judged: the claimable plan's caps instead of the hosted shape band, and its eligibility checks")
	return cmd
}

// runEnvShape renders the env and prints its declaration. STDOUT CARRIES ONLY
// THE DOCUMENT in --json mode, for the same reason `forge env render` guards
// its stream: the render path prints notes with fmt.Printf in dozens of
// places, and one prose line on stdout makes the JSON unparseable. Diverting
// os.Stdout makes that structural rather than a property of every callee.
func runEnvShape(cmd *cobra.Command, envName string, asJSON bool) error {
	out := cmd.OutOrStdout()
	realStdout := os.Stdout
	os.Stdout = os.Stderr
	defer func() { os.Stdout = realStdout }()

	doc, err := projectEnvShapeFn(cmd.Context(), cmd.ErrOrStderr(), envName)
	if err != nil {
		return err
	}
	// Under the claimable plan the env must also FIT it: the plan's caps
	// beyond resources (one service, one database, ...). The resource rule
	// itself already ran in the projection's hosted plan.
	if doc.entities != nil && hostedPlanOf(doc.entities) == deploy.HostedPlanClaimable {
		limits := claimableLimitsFor(envName, doc.entities)
		fmt.Fprintln(cmd.ErrOrStderr(), limits.note())
		if reasons := claimableIneligibility(doc.entities, limits.limits); len(reasons) > 0 {
			return claimableIneligibleError(envName, limits.limits, reasons)
		}
	}
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	writeShapeSummary(out, doc)
	return nil
}

// projectEnvShapeFn is the projection every caller goes through, as a var so
// the tests that pin the WIRE — which call carries which fields, in which
// order — can supply a fixed shape instead of evaluating KCL. The projection
// itself is tested in internal/bundle, from a literal fixture.
var projectEnvShapeFn = projectEnvShape

// projectEnvShape is the shared projection: render the env read-only, refuse
// an impure render, and project it.
//
// `forge env shape`, `forge env build` and `forge env deploy` all come
// through here, which is the point — the declaration a build records and the
// declaration a user reads are produced by one function, from one render.
func projectEnvShape(ctx context.Context, errOut io.Writer, envName string) (envShapeDoc, error) {
	projectDir := projectDirForKCL()

	// Pin FORGE'S OWN derived state before scanning, so the purity verdict
	// below is about the PROJECT's render and not about forge's tooling.
	// pinFile reverts a path only if the render actually moved it, so an
	// untouched file keeps even its mtime and stays out of the report as a
	// phantom write.
	//
	// Two paths qualify. The resolve_port store is the one `forge env
	// render` already pins. kcl.mod.lock is written by the KCL CLI when
	// forge resolves a git/OCI/registry dependency with it (and by forge
	// v1.14 and earlier, which linked kpm, on the first render of any
	// project) — a write that would make this command refuse an env for
	// forge's own tooling. It is derived state by forge's own account
	// (kcl/embed.go), and a declaration's reproducibility does not turn on
	// it.
	//
	// The scan is armed AFTER the pins and BEFORE the dev-stack
	// activation, because deciding the render's purpose is itself a
	// render, and any file.write it fires belongs in the report.
	unpin := pinPaths(
		filepath.Join(projectDir, ".forge", "ports-"+envName+".json"),
		filepath.Join(projectDir, "deploy", "kcl", "kcl.mod.lock"),
	)
	scan := newRenderWriteScan(projectDir, false)
	_, _, probed := activateDevStackRendered(ctx, projectDir, envName, renderDeclaration, inspectBlocks)
	defer func() {
		unpin()
		scan.report(errOut, envName)
		reportDeclinedWrites(errOut, kclplugin.SuppressedWrites())
	}()

	doc, err := renderEnvShapeFrom(ctx, errOut, projectDir, envName, probed)
	if err != nil {
		return envShapeDoc{}, err
	}

	// The write verdict, taken after the render and before the caller can
	// act on the document. `forge env render` makes this opt-in
	// (--fail-on-write) because its job is to show you the objects even on
	// a project that writes files. A DECLARATION is different: it is
	// recorded, and a record derived from a render nobody can reproduce is
	// worse than no record.
	unpin()
	if changes := scan.changes(); len(changes) > 0 {
		return envShapeDoc{}, fmt.Errorf("refusing to project env %q: the checkout changed in %d scanned file(s) during the render (see stderr).\n"+
			"  If another process wrote the files, retry after it finishes. If KCL wrote them, use fp.write_file to materialize them during forge env up",
			envName, len(changes))
	}
	return doc, nil
}

// renderEnvShape is the render itself: resolve the env's tag and digests the
// way a deploy would, render the manifests, attribute each document to its
// cluster(s) through the deploy path's own router, and project the result.
func renderEnvShape(ctx context.Context, errOut io.Writer, projectDir, envName string) (envShapeDoc, error) {
	return renderEnvShapeFrom(ctx, errOut, projectDir, envName, nil)
}

// renderEnvShapeFrom is renderEnvShape over env's declaration as probed, when
// deciding the render's purpose already evaluated it in the render context
// every later render shares (activateDevStackRendered: every env that runs
// nowhere on this machine), else over a fresh RenderKCL. The ledger
// selections read that one declaration (ledgerForRendered) rather than
// evaluating it again.
//
// One evaluation of the env's declaration per projection, as `forge env
// render` makes (declarationFor). It used to be four — the probe, the
// render's own, and one per ledger selection (the digests and the hosted
// records) — about 25 of the 32 seconds a projection of control-plane's prod
// took, and every `forge env build --release` projects twice: its
// declaration, and its bundle.
func envShapeRenderDefaults(envName string) (kclDir, fallbackNamespace string) {
	// The project config supplies two facts, and BOTH have a fallback, so a
	// config that does not load is not fatal here. That is deliberate:
	// `forge env build` has always worked against an incomplete forge.yaml,
	// and making the declaration the thing that newly refuses it would
	// break a working command for a reason unrelated to what the user
	// asked for. The project NAME is resolved separately, through
	// hostedProjectName, which tolerates the same failure.
	kclDir, fallbackNamespace = "deploy/kcl", envName
	if store, err := loadProjectStore(); err == nil {
		if declared := store.K8s().KCLDir; declared != "" {
			kclDir = declared
		}
		fallbackNamespace = store.Meta().Name + "-" + envName
	}
	return kclDir, fallbackNamespace
}

func renderEnvShapeFrom(ctx context.Context, errOut io.Writer, projectDir, envName string, probed *KCLEntities) (envShapeDoc, error) {
	kclDir, fallbackNamespace := envShapeRenderDefaults(envName)
	shown, mainK := envEntrypoint(projectDir, kclDir, envName)
	if !envHasDeclaration(projectDir, envName, mainK) {
		envs, _ := ListEnvs(projectDir)
		return envShapeDoc{}, fmt.Errorf("environment %q not found: neither %s nor an env document (deploy/envs/%s.yaml) exists (declared environments: %s)",
			envName, shown, envName, strings.Join(envs, ", "))
	}

	entities := probed
	if entities == nil {
		rendered, kerr := RenderKCL(ctx, projectDir, envName)
		if kerr != nil {
			return envShapeDoc{}, fmt.Errorf("render deploy/kcl/%s/: %w", envName, kerr)
		}
		entities = rendered
	}
	// The shape is what a deploy records, so a hosted identity input the
	// control plane reads but that sits outside the reserved prefix is
	// warned here too, where `forge env deploy` passes.
	writeIdentityInputWarnings(errOut, entities)

	namespace := k8sClusterFieldFromEntities(entities, "namespace")
	if namespace == "" {
		namespace = fallbackNamespace
	}
	imageTag, _ := renderImageTag(ctx, projectDir, envName, "")

	// The digests a deploy would pin. Unresolvable digests are NOT fatal
	// here, for the reason `forge env render` gives: pinning is an
	// optimisation of which bytes ship, not of what the env declares, and a
	// shape on the mutable tag is more use to a reader than no shape. The
	// per-object ConfigHash is unaffected either way — it normalizes
	// release-bound digests away by construction.
	var digests map[string]string
	if compositionSnapshotFrom(ctx) == nil {
		if ledger, lerr := ledgerForRendered(ctx, projectDir, envName, entities); lerr == nil {
			if d, _, derr := resolveDeployDigests(ctx, projectDir, envName, false, ledger.Bindings, ledger.Releases); derr == nil {
				digests = d
			} else {
				fmt.Fprintf(errOut, "warning: image digests unresolved (%v) — projecting on tag %q instead\n", derr, imageTag)
			}
		}

	}
	manifests, rerr := cluster.RenderManifests(ctx, mainK, imageTag, namespace, envName, loadDeployEnvConfigKV(projectDir, envName), digests)
	if rerr != nil {
		return envShapeDoc{}, fmt.Errorf("render %s: %w", mainK, rerr)
	}
	groups, gerr := buildDeployGroupsForEnv(envName, entities, namespace, imageTag, false)
	if gerr != nil {
		return envShapeDoc{}, gerr
	}
	objects, clusters := attributeRenderedObjects(manifests, groups, entities)

	// THE HOSTED TIERS RIDE THE BUNDLE. A hosted workload renders no object
	// in the env's own manifests (the control plane renders it), so without
	// this a hosted env's bundle would be an empty tree that Flux applies as
	// "nothing" and reports Ready. They are added as the forge.dev records
	// the platform admits, under one well-known cluster path.
	hosted, placeholder, herr := hostedBundleObjectsRendered(ctx, projectDir, envName, entities, entities)
	if herr != nil {
		return envShapeDoc{}, herr
	}
	if len(hosted) > 0 {
		objects = append(objects, hosted...)
		clusters = append(clusters, release.BundleHostedCluster)
		sort.Strings(clusters)
	}

	// Helm charts are deliberately NOT templated. A declaration must be
	// derivable with no network and no `helm` on PATH — Preview's Register
	// runs on whatever machine the daemon is on — and a chart's objects are
	// the platform dependency's, not this project's declaration. `forge env
	// render --charts` is where they belong.
	stream := renderShapeStream(objects)
	syncedSecrets, serr := envSyncedSecretRefs(entities, groups, namespace, stream)
	if serr != nil {
		return envShapeDoc{}, fmt.Errorf("project env %q: %w", envName, serr)
	}
	alerts, alertRoutes, aerr := resolveShapeAlerts(ctx, errOut, projectDir, envName, entities)
	if aerr != nil {
		return envShapeDoc{}, fmt.Errorf("project env %q: %w", envName, aerr)
	}
	store, storeErr := shapeStoreSecretsOf(entities)
	if storeErr != nil {
		return envShapeDoc{}, fmt.Errorf("project env %q: %w", envName, storeErr)
	}
	split, splitErr := unitSplitOf(entities)
	if splitErr != nil {
		return envShapeDoc{}, fmt.Errorf("project env %q: %w", envName, splitErr)
	}
	// The project's changes are one declaration (changes.yaml), the same in
	// every env, so a release declares what each change can be wherever it
	// ships, plus what each frontend built from a pinned source declares in
	// its own repository (env_shape_changes_sources.go). An invalid file is
	// the declaration's error, not a missing feature: a release must never
	// ship a declaration nobody validated.
	changes, changeOrigins, cerr := envShapeChanges(ctx, errOut, projectDir, entities)
	if cerr != nil {
		return envShapeDoc{}, fmt.Errorf("project env %q: %w", envName, cerr)
	}
	// The project's online evaluators (evals.yaml), the same in every env;
	// whether one runs is the control plane's live state, never the release's.
	evaluators, everr := evaluatorsdecl.Load(projectDir)
	if everr != nil {
		return envShapeDoc{}, fmt.Errorf("project env %q: %w", envName, everr)
	}
	shapeTelemetry, telErr := shapeTelemetryOf(envName, entities, release.DefaultTelemetryLimits())
	if telErr != nil {
		return envShapeDoc{}, fmt.Errorf("project env %q: %w", envName, telErr)
	}
	// The env's admin actions: its policy, joined with the release's
	// admin-action manifest (gen/forge_admin_actions), each action with the
	// workload that serves it. An enabled action no workload serves, or an
	// override naming no action, is refused here.
	adminActions, adminErr := projectAdminActions(projectDir, entities)
	if adminErr != nil {
		return envShapeDoc{}, fmt.Errorf("project env %q: %w", envName, adminErr)
	}
	shape, err := bundle.ProjectShape(bundle.ShapeInput{
		Kind:              shapeEnvKindOf(entities),
		Workloads:         withShapeWorkloadUnits(shapeWorkloadsOf(entities), entities, split),
		Secrets:           shapeSecretsOf(entities),
		Domains:           shapeDomainsOf(entities),
		Clusters:          clusters,
		Manifests:         stream,
		Images:            digests,
		StatefulWorkloads: shapeStatefulWorkloadsOf(entities),

		ControlPlaneSecrets: shapeControlPlaneSecretsOf(entities),
		Alerts:              alerts,
		AlertRoutes:         alertRoutes,
		ObservabilityPolicy: shapeObservabilityPolicyOf(entities),
		FrontendTelemetry:   shapeFrontendTelemetryOf(entities),
		DeliveryPolicy:      shapeDeliveryPolicyOf(entities),
		DataAccess:          shapeDataAccessOf(entities),
		ReleaseHealth:       shapeReleaseHealthOf(entities),
		UptimeChecks:        shapeUptimeChecksOf(entities),
		StatusPage:          shapeStatusPageOf(entities),
		AgentEvents:         shapeAgentEventsOf(entities),
		Identity:            shapeIdentityOf(entities),
		Identities:          shapeIdentitiesOf(entities),
		Databases:           shapeDatabasesOf(entities),
		ExternalDatabases:   shapeExternalDatabasesOf(entities),
		Telemetry:           shapeTelemetry,
		TelemetryExports:    shapeTelemetryExportsOf(entities),
		Applier:             shapeApplierOf(entities),
		Units:               split.ShapeUnits(),
		HostInfra:           len(entities.Infra) > 0,
		Buckets:             shapeBucketsOf(entities),
		Preview:             entities.Preview,
		Changes:             changes,
		Evaluators:          evaluators,
		HostedFrontends:     shapeHostedFrontendsOf(entities),
		Slos:                shapeSlosOf(entities),
		AdminActions:        adminActions,
		Protection:          entities.Protection,
		Remediation:         shapeRemediationOf(entities),
		Store:               store,
	})
	if err != nil {
		return envShapeDoc{}, fmt.Errorf("project env %q: %w", envName, err)
	}
	return envShapeDoc{
		Project:           hostedProjectName(),
		Env:               envName,
		Kind:              string(shape.Kind),
		Lifecycle:         entities.Lifecycle,
		Shape:             shape,
		Provenance:        captureBuildProvenance(ctx, projectDir).ForHosted(),
		manifests:         stream,
		entities:          entities,
		syncedSecrets:     syncedSecrets,
		units:             entities.DeliveryUnits,
		images:            digests,
		hostedPlaceholder: placeholder,
		changeOrigins:     changeOrigins,
	}, nil
}

// pinPaths pins several paths at once and returns one revert for all of
// them, idempotent so the caller can take the write verdict early and still
// revert in a defer.
func pinPaths(paths ...string) func() {
	unpins := make([]func(), 0, len(paths))
	for _, path := range paths {
		unpins = append(unpins, pinFile(path))
	}
	var done bool
	return func() {
		if done {
			return
		}
		done = true
		for _, unpin := range unpins {
			unpin()
		}
	}
}

// renderShapeStream is the annotated stream internal/bundle parses: the same
// bytes `forge env render` prints, header included.
//
// Handing the PRINTED form across the package boundary rather than a parsed
// structure is what keeps the routing in one place. internal/bundle has no
// opinion about which cluster a document lands on; it reads the answer that
// internal/cluster's own router computed. A second model of those rules in
// the projection would eventually disagree with the deploy, and a shape that
// disagrees with the deploy describes a deploy that never happens.
func renderShapeStream(objects []renderedObject) string {
	var b strings.Builder
	if err := writeRenderedStream(&b, objects); err != nil {
		// writeRenderedStream only fails on its writer, and a
		// strings.Builder cannot fail.
		panic("render the shape stream: " + err.Error())
	}
	return b.String()
}

// ─── The declaration half of the projection ─────────────────────────────────

// shapeEnvKindOf is the env's kind in pkg/release vocabulary. An env that
// declares no control plane is still LOCAL to a shape: the file ledger (F3)
// records it, and a shape has to say how the env runs whoever stores it.
func shapeEnvKindOf(e *KCLEntities) release.EnvKind {
	if name := hostedControlPlaneKindName(hostedEnvKindOf(e)); name != "" {
		return release.EnvKind(name)
	}
	if runsOnOwnCluster(e) {
		return release.EnvSelfManaged
	}
	return release.EnvLocal
}

// shapeWorkloadsOf projects every workload: its name, the runtime it resolved
// to, the cluster it lands on, the release artifact its image comes from, and
// its replica count.
//
// EVERY workload, of every runtime — host and build-only included. "which
// workloads does this env declare" is the question, and a projection that
// listed only the cluster ones would describe control-plane's dev, where most
// services run on the host, as nearly empty.
func shapeWorkloadsOf(e *KCLEntities) []release.ShapeWorkload {
	if e == nil {
		return nil
	}
	out := make([]release.ShapeWorkload, 0, len(e.Workloads)+len(e.Frontends)+len(e.Databases))
	for i := range e.Workloads {
		w := &e.Workloads[i]
		item := release.ShapeWorkload{Name: w.Name, Runtime: w.Runtime.Type, Artifact: w.Image, TestLanes: w.TestLanes}
		if c := w.Runtime.Cluster; c != nil {
			item.Cluster = c.Cluster
		}
		if r := w.Spec.Replicas; r > 0 {
			replicas := int(r)
			item.Replicas = &replicas
		}
		out = append(out, item)
	}
	for _, f := range e.Frontends {
		out = append(out, release.ShapeWorkload{Name: f.Name, Runtime: f.Runtime.Type, Artifact: f.Name})
	}
	// A managed database is a runnable thing the env declares, so it is a
	// workload in the shape even though it is not a WorkloadEntity: it
	// occupies a cluster, it holds data, and a reader asking "what does
	// this env run" must be told about it.
	for _, d := range e.Databases {
		out = append(out, release.ShapeWorkload{Name: d.Name, Runtime: d.Runtime, Cluster: d.Cluster})
	}
	return out
}

// withShapeWorkloadUnits records each cluster workload's delivery unit, for an
// env that declares a unit split (split.ShapeUnits() non-empty): with
// Shape.Units it is what places a workload on the hub or on forge from the
// shape alone, the way placementsOf does from the render. An env with no split
// records none, so its shape — and every bundle digest over it — is
// unchanged. ws is shapeWorkloadsOf(e): its first len(e.Workloads) entries are
// e.Workloads, in order.
func withShapeWorkloadUnits(ws []release.ShapeWorkload, e *KCLEntities, split unitSplit) []release.ShapeWorkload {
	if e == nil || len(split.ShapeUnits()) == 0 {
		return ws
	}
	for i := range e.Workloads {
		w := &e.Workloads[i]
		if i >= len(ws) || w.Runtime.Type != RuntimeCluster {
			continue
		}
		unit := w.DeliveryUnit
		if unit == "" {
			unit = release.DefaultDeliveryUnit
		}
		ws[i].Unit = unit
	}
	return ws
}

// shapeSecretsOf projects the env's declared secrets: NAMES, their provider,
// and which workloads or protection targets read each one.
//
// This is what #353's set-secret form reads, which is why declared_by matters
// — "DATABASE_URL, needed by platform-api and the workers" is the sentence a
// user needs when the form asks them for a value, and it is a fact only the
// render knows.
//
// Keyed on the SECRET name (ev.SecretRef), not the env-var name: one Secret
// typically carries several keys, and the provider stores a Secret.
//
// A forge.ExternalSecret's provider is always "external", whatever the env's
// secret_provider: forge does not create that Secret and no provider holds
// it, it is provisioned in the cluster out of band. Stamping it with the
// env's provider told a reader (the control plane's plan, the console's
// secrets page) that a `hosted` store should hold a Kubernetes Secret name
// like cert-manager's `cloudflare-api-token` — a key that store cannot take.
func shapeSecretsOf(e *KCLEntities) []release.ShapeSecret {
	if e == nil {
		return nil
	}
	provider := shapeSecretProviderOf(e)
	readers := map[string]map[string]bool{}
	for i := range e.Workloads {
		w := &e.Workloads[i]
		for _, ref := range secretRefsForService(w) {
			if readers[ref.SecretName] == nil {
				readers[ref.SecretName] = map[string]bool{}
			}
			readers[ref.SecretName][w.Name] = true
		}
	}
	// A protection password is required even when its target is a frontend
	// with no workload secret references of its own.
	for _, protection := range e.Protection {
		name := protection.PasswordSecret
		if name == "" {
			continue
		}
		if readers[name] == nil {
			readers[name] = map[string]bool{}
		}
		readers[name][protection.Target] = true
	}
	// A declared external prerequisite is part of the env's secret surface
	// even when no workload in this render reads it: forge does not create
	// it, and "this env needs a Secret nobody has set" is exactly what a
	// declaration exists to say.
	outOfBand := map[string]bool{}
	for _, req := range e.RequiredSecrets {
		if readers[req.Name] == nil {
			readers[req.Name] = map[string]bool{}
		}
		outOfBand[req.Name] = true
	}
	names := make([]string, 0, len(readers))
	for name := range readers {
		names = append(names, name)
	}
	sort.Strings(names)

	out := make([]release.ShapeSecret, 0, len(names))
	for _, name := range names {
		declaredBy := make([]string, 0, len(readers[name]))
		for workload := range readers[name] {
			declaredBy = append(declaredBy, workload)
		}
		sort.Strings(declaredBy)
		p := provider
		if outOfBand[name] {
			p = externalSecretProvider
		}
		out = append(out, release.ShapeSecret{Name: name, Provider: p, DeclaredBy: declaredBy})
	}
	return out
}

// shapeControlPlaneSecretsOf projects the Secrets the env's control plane
// supplies and renews: a destination and a kind per Secret, and the keys the
// control plane writes. No value exists on forge's side to project.
//
// They are NOT part of shapeSecretsOf, deliberately. That list is "what a
// person must provide", and drives the set-secret form and the plan's presence
// check; a Secret the control plane delivers would show up there as one nobody
// has set. Its own list says what it is.
func shapeControlPlaneSecretsOf(e *KCLEntities) []release.ShapeControlPlaneSecret {
	if e == nil || len(e.ControlPlaneSecrets) == 0 {
		return nil
	}
	out := make([]release.ShapeControlPlaneSecret, 0, len(e.ControlPlaneSecrets))
	for _, c := range e.ControlPlaneSecrets {
		out = append(out, release.ShapeControlPlaneSecret{
			Name:             c.Name,
			Namespace:        c.Namespace,
			Cluster:          c.Cluster,
			ConnectedCluster: c.ConnectedCluster,
			Kind:             c.Kind,
			Keys:             c.Keys,
			Delivery:         c.Delivery,
			Required:         c.Required,
			Object:           c.Object,
		})
	}
	return out
}

// shapeObservabilityPolicyOf projects what the env opted OUT of. Nil when the
// env declares no observability or opts out of nothing: the shape then encodes
// as it did before the field, and absence means "everything on".
func shapeObservabilityPolicyOf(e *KCLEntities) *release.ShapeObservabilityPolicy {
	if e == nil || e.Observability == nil {
		return nil
	}
	p := e.Observability.Policy
	if p == nil {
		p = &ObservabilityPolicyEntity{Enabled: e.Observability.Enabled}
	}
	retention := shapeRetentionOf(e)
	content := shapeGenAIContentOf(e)
	analytics := shapeAnalyticsOf(e)
	if p.Enabled && len(p.Disabled) == 0 && len(p.OptIn) == 0 && retention == nil && content == nil && analytics == nil {
		return nil
	}
	return &release.ShapeObservabilityPolicy{Enabled: p.Enabled, Disabled: p.Disabled, OptIn: p.OptIn, Retention: retention, GenAIContent: content, Analytics: analytics}
}

// shapeAnalyticsOf is the product-analytics ceiling the env declared
// (ProjectAnalytics.mode), or nil for "identified" and "full", which store
// what the sources send.
func shapeAnalyticsOf(e *KCLEntities) *release.ShapeAnalytics {
	if e == nil || e.Observability == nil {
		return nil
	}
	var frontendFunnels []FunnelEntity
	for _, f := range e.Frontends {
		if f.Telemetry != nil {
			frontendFunnels = append(frontendFunnels, f.Telemetry.Funnels...)
		}
	}
	return analyticsPolicyOf(e.Observability.Analytics, frontendFunnels)
}

// analyticsPolicyOf is a ProjectAnalytics declaration as the release shape
// records it. Under "aggregate" the kept properties are the declared ones
// plus every property the env's dashboards read: each count's group_by and
// each funnel step's where key (the project's, and frontendFunnels'), so
// declaring the mode never silently empties a panel. Shared by the KCL render
// and the env document, so both record the same policy.
func analyticsPolicyOf(a *ProjectAnalyticsEntity, frontendFunnels []FunnelEntity) *release.ShapeAnalytics {
	if a == nil {
		return nil
	}
	switch a.Mode {
	case release.AnalyticsModeOff:
		return &release.ShapeAnalytics{Mode: release.AnalyticsModeOff}
	case release.AnalyticsModeAggregate:
	default:
		return nil
	}
	keep := map[string]bool{}
	for _, p := range a.Properties {
		keep[p] = true
	}
	for _, c := range a.Counts {
		for _, g := range c.GroupBy {
			keep[g] = true
		}
	}
	for _, f := range slices.Concat(a.Funnels, frontendFunnels) {
		for _, st := range f.StepFilters {
			for k := range st.Where {
				keep[k] = true
			}
		}
	}
	var props []string
	if len(keep) > 0 {
		props = slices.Sorted(maps.Keys(keep))
	}
	return &release.ShapeAnalytics{Mode: release.AnalyticsModeAggregate, Properties: props}
}

// shapeGenAIContentOf is the GenAI content capture the env declared, or nil
// when both switches are off (the default, and a render that predates the
// field): absent captures nothing.
func shapeGenAIContentOf(e *KCLEntities) *release.ShapeGenAIContent {
	if e == nil || e.Observability == nil || e.Observability.GenAIContent == nil {
		return nil
	}
	c := e.Observability.GenAIContent
	out := &release.ShapeGenAIContent{
		Messages: c.Messages == "on", ToolIO: c.ToolIO == "on",
		Sample: c.Sample, MaxAttributeBytes: c.MaxAttributeBytes, RetentionDays: c.RetentionDays,
		Redact: c.Redact,
	}
	if out.IsOff() {
		return nil
	}
	return out
}

// shapeRetentionOf is the browser-telemetry retention the env declared, or nil
// when it keeps every default (the shape then encodes as it did before the
// field).
func shapeRetentionOf(e *KCLEntities) *release.ShapeRetention {
	if e == nil || e.Observability == nil {
		return nil
	}
	r := e.Observability.Retention
	// The schema never renders 0 (each is checked >= 1), so a 0 is a render
	// that predates the field, and means the default.
	orDefault := func(days, def int) int {
		if days == 0 {
			return def
		}
		return days
	}
	ret := &release.ShapeRetention{
		ReplayDays:        orDefault(r.ReplayDays, release.DefaultReplayDays),
		ErrorsDays:        orDefault(r.ErrorsDays, release.DefaultErrorsDays),
		ProductEventsDays: orDefault(r.ProductEventsDays, release.DefaultProductEventsDays),
	}
	if ret.IsDefault() {
		return nil
	}
	return ret
}

// shapeFrontendTelemetryOf projects what each frontend declares about its
// browser telemetry. A frontend that declares nothing beyond the defaults
// contributes nothing.
func shapeFrontendTelemetryOf(e *KCLEntities) []release.ShapeFrontendTelemetry {
	if e == nil {
		return nil
	}
	var out []release.ShapeFrontendTelemetry
	for _, f := range e.Frontends {
		t := f.Telemetry
		if t == nil {
			continue
		}
		item := release.ShapeFrontendTelemetry{
			Frontend:     f.Name,
			Sourcemaps:   t.Sourcemaps,
			ErrorsIgnore: t.Errors.Ignore,
		}
		for _, fn := range t.Funnels {
			// An Events funnel (by org, or with forge.Step filters) is drawn
			// on the generated Product dashboard only: the release shape's
			// funnel has neither, and a platform that does not know `org`
			// would refuse the shape.
			if fn.By == "org" || len(fn.StepFilters) > 0 {
				continue
			}
			item.Funnels = append(item.Funnels, release.ShapeFunnel{ID: fn.ID, Title: fn.Title, Steps: fn.Steps, Window: fn.Window, By: fn.By})
		}
		if !item.IsDefault() {
			out = append(out, item)
		}
	}
	return out
}

// shapeHostedFrontendsOf projects what the env declares about its hosted
// static frontends beyond their StaticSites: each OnHosted frontend that turns
// per-release URLs off (release_urls = False). A frontend on any other runtime
// has no release URLs to turn off, so its False is not recorded. Nil when no
// hosted frontend opts out, so the shape encodes as it did before the field.
func shapeHostedFrontendsOf(e *KCLEntities) []release.ShapeHostedFrontend {
	if e == nil {
		return nil
	}
	var out []release.ShapeHostedFrontend
	for _, f := range e.Frontends {
		if f.Runtime.Type != FrontendRuntimeHosted || f.ReleaseURLs == nil || *f.ReleaseURLs {
			continue
		}
		off := false
		out = append(out, release.ShapeHostedFrontend{Frontend: f.Name, ReleaseURLs: &off})
	}
	return out
}

// shapeDeliveryPolicyOf projects the env's delivery policy. Nil when the env
// declares none or declares only defaults: the shape then encodes as it did
// before the field, and absence means "every control at its default".
func shapeDeliveryPolicyOf(e *KCLEntities) *release.ShapeDeliveryPolicy {
	if e == nil || e.DeliveryPolicy == nil || e.DeliveryPolicy.IsDefault() {
		return nil
	}
	return e.DeliveryPolicy
}

// shapeDataAccessOf projects the env's data access. Nil when it is the default
// (audited): the shape then encodes as it did before the field, and absence
// means "audited", never "open". A local or ephemeral env resolves to open in
// the render, so it records that.
func shapeDataAccessOf(e *KCLEntities) *release.ShapeDataAccess {
	if e == nil || e.DataAccess.IsDefault() {
		return nil
	}
	return e.DataAccess
}

// shapeBucketsOf projects every bucket the env declares, as the render
// resolved it (an S3 bucket's real name and endpoint; a hosted one by name
// alone): what the control plane's storage browser lists. Nil when the env
// declares none, so the shape encodes as it did before the field.
func shapeBucketsOf(e *KCLEntities) []release.ShapeBucket {
	if e == nil || len(e.DeclaredBuckets) == 0 {
		return nil
	}
	return e.DeclaredBuckets
}

// shapeDatabasesOf projects what the env declares about its managed databases:
// the live-dashboard limits of each database that enables them, and each
// database's branch declarations (branchFrom, branching). A database that
// declares none of them records nothing, and absence reads as disabled and
// ungranted, never open.
func shapeDatabasesOf(e *KCLEntities) []release.ShapeDatabase {
	if e == nil {
		return nil
	}
	var out []release.ShapeDatabase
	for _, d := range e.Databases {
		entry := release.ShapeDatabase{Name: d.Name}
		if dash := d.Spec.Dashboards; dash != nil && dash.Enabled {
			w := dash.WithDefaults()
			entry.Dashboards = &release.ShapeDatabaseDashboards{
				Enabled:        true,
				RowCap:         int(w.RowCap),
				TimeoutMs:      int(w.TimeoutMs),
				MaxConcurrency: int(w.MaxConcurrency),
			}
		}
		if b := d.Spec.BranchFrom; b != nil {
			entry.BranchFrom = shapeDatabaseBranchFrom(d.Name, *b)
		}
		if b := d.Spec.Branching; b != nil {
			entry.Branching = shapeDatabaseBranching(*b)
		}
		if entry.Dashboards == nil && entry.BranchFrom == nil && entry.Branching == nil {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// shapeDatabaseBranchFrom records a database's branchFrom with its defaults
// resolved: the source database named, the form spelled out.
func shapeDatabaseBranchFrom(name string, b deployv1alpha1.DatabaseBranchFrom) *release.ShapeDatabaseBranchFrom {
	w := b.WithDefaults()
	return &release.ShapeDatabaseBranchFrom{
		Environment: w.Environment,
		Database:    w.SourceDatabase(name),
		Form:        string(w.Form),
		PointInTime: w.PointInTime,
	}
}

// shapeDatabaseBranching records a database's branching with its defaults
// resolved, in the shape's vocabulary.
func shapeDatabaseBranching(b deployv1alpha1.DatabaseBranching) *release.ShapeDatabaseBranching {
	w := b.WithDefaults()
	out := &release.ShapeDatabaseBranching{RefreshHours: int(w.RefreshInterval().Hours())}
	for _, g := range w.Allow {
		forms := make([]string, len(g.Forms))
		for i, f := range g.Forms {
			forms[i] = string(f)
		}
		out.Allow = append(out.Allow, release.ShapeDatabaseBranchGrant{Environments: g.Environments, PreviewsOf: g.PreviewsOf, Forms: forms})
	}
	if m := w.Masking; m != nil {
		sm := &release.ShapeDatabaseMasking{Unclassified: string(m.Unclassified)}
		if len(m.Tables) > 0 {
			sm.Tables = make(map[string]release.ShapeTableMasking, len(m.Tables))
			for name, t := range m.Tables {
				st := release.ShapeTableMasking{Rows: string(t.Rows), Where: t.Where}
				if len(t.Columns) > 0 {
					st.Columns = make(map[string]string, len(t.Columns))
					for c, strategy := range t.Columns {
						st.Columns[c] = string(strategy)
					}
				}
				sm.Tables[name] = st
			}
		}
		out.Masking = sm
	}
	return out
}

// shapeExternalDatabasesOf projects the env's forge.ExternalDatabases as the
// render resolved them (the cluster and namespace come from the database's
// runtime, or the env's primary cluster target): the routes `forge db query`
// reads, recorded so the control plane can list and reach them too. Names
// only; the password stays in the Secret PasswordSecret names. Nil when the
// env declares none, so the shape encodes as it did before the field.
func shapeExternalDatabasesOf(e *KCLEntities) []release.ShapeExternalDatabase {
	if e == nil || len(e.ExternalDatabases) == 0 {
		return nil
	}
	out := make([]release.ShapeExternalDatabase, 0, len(e.ExternalDatabases))
	for _, x := range e.ExternalDatabases {
		// A database with no Service is not a route a control plane dials:
		// it is served by the forge query component.
		if x.Service == "" {
			continue
		}
		out = append(out, release.ShapeExternalDatabase{
			Name: x.Name, Cluster: x.Cluster, Namespace: x.Namespace,
			Service: x.Service, Database: x.Database, Username: x.Username,
			PasswordSecret: x.PasswordSecret, PasswordKey: x.PasswordKey, SSLMode: x.SSLMode,
			CASecret: x.CASecret, CAConfigMap: x.CAConfigMap, CAKey: x.CAKey, TLSServerName: x.TLSServerName,
			Reach: x.Reach, Port: x.Port,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// shapeTelemetryOf projects the env's declared telemetry (forge.Telemetry)
// into what the shape records: its hosted targets, which the Reliant platform
// collects because forge runs no collector there. It is also where the hosted
// rules are enforced, because the shape is what reaches the platform: every
// target passes telemetry.Validate (which carries the hosted rules: every
// scrape sets allow, no address, only declared ports), and the hosted ones
// are held to limits (release.HostedTelemetryProblems: sample_limit, pulled
// targets per env). Every problem is reported at once, each naming its target
// and field. Nil when the env declares no hosted target, so the shape encodes
// as it did before the field; such an env's telemetry is forge's own
// collectors' to check (`forge env render` validates it), not the shape's.
func shapeTelemetryOf(envName string, e *KCLEntities, limits release.TelemetryLimits) ([]release.ShapeTelemetry, error) {
	if e == nil || !slices.ContainsFunc(e.Telemetry, func(t telemetry.Target) bool { return t.Runtime == telemetry.RuntimeHosted }) {
		return nil, nil
	}
	if err := checkHostedTelemetry(envName, validateEnvTelemetry(envName, e), e.Telemetry, limits); err != nil {
		return nil, err
	}
	return release.ShapeTelemetryOf(e.Telemetry), nil
}

// shapeTelemetryExportsOf projects the env's Observability.exports into what
// the shape records when the env runs anything hosted that emits telemetry
// (hasHostedTelemetrySource): that telemetry reaches the platform's gateway,
// not a collector forge renders, so the gateway forwards it to the exports
// (release.ShapeTelemetryExport). The credential is recorded by the export's
// credential.key, the name of the value in the env's secret store that the
// gateway reads, as the local forwarder reads the same key from the local
// store; never a value. Nil when the env has no such source, or no export, so the shape
// encodes as it did before the field; such an env's exports are rendered into
// forge's own collectors only. Shape.Validate holds each one to the hosted
// rules (https, a public host, a secret-store name).
func shapeTelemetryExportsOf(e *KCLEntities) []release.ShapeTelemetryExport {
	if e == nil || e.Observability == nil || !e.Observability.Enabled || len(e.Observability.Exports) == 0 || !hasHostedTelemetrySource(e) {
		return nil
	}
	out := make([]release.ShapeTelemetryExport, 0, len(e.Observability.Exports))
	for _, x := range e.Observability.Exports {
		item := release.ShapeTelemetryExport{
			Name: x.Name, Kind: x.Kind, Signals: slices.Clone(x.Signals),
			Endpoint: x.Endpoint, Protocol: x.Protocol,
			OrgSlug: x.OrgSlug, URL: x.URL, AutoCreateProjects: x.AutoCreateProjects, Site: x.Site,
		}
		if x.Credential != nil {
			item.Credential = x.Credential.Key
		}
		out = append(out, item)
	}
	return out
}

// hasHostedTelemetrySource reports whether the env runs anything whose
// telemetry goes to the platform's gateway: a hosted workload, frontend or
// database or key-value store. A hosted bucket or mail sender emits no
// telemetry of the env's. Which of those signals the gateway
// forwards is the control plane's to say (CapabilityForwardsTelemetryExports).
func hasHostedTelemetrySource(e *KCLEntities) bool {
	for _, w := range e.Workloads {
		if w.OnRuntime(RuntimeHosted) {
			return true
		}
	}
	for _, f := range e.Frontends {
		if f.Runtime.Type == FrontendRuntimeHosted {
			return true
		}
	}
	for _, d := range e.Databases {
		if d.Hosted() {
			return true
		}
	}
	for _, s := range e.KeyValueStores {
		if s.Hosted() {
			return true
		}
	}
	return false
}

// checkHostedTelemetry joins base (telemetry.Validate's verdict, or nil) and
// the hosted caps' problems over targets into one *telemetry.ValidationError,
// so every problem is reported at once. Nil when there is none.
func checkHostedTelemetry(envName string, base error, targets []telemetry.Target, limits release.TelemetryLimits) error {
	var problems []telemetry.Problem
	if base != nil {
		var verr *telemetry.ValidationError
		if !errors.As(base, &verr) {
			return base
		}
		problems = append(problems, verr.Problems...)
	}
	problems = append(problems, release.HostedTelemetryProblems(targets, limits)...)
	if len(problems) == 0 {
		return nil
	}
	return &telemetry.ValidationError{Env: envName, Problems: problems}
}

// shapeReleaseHealthOf projects the env's release-health policy. quiet is
// always written, so the block is always there: an env that declares no
// policy, and a document that leaves quiet out, take the declared default.
func shapeReleaseHealthOf(e *KCLEntities) *release.ShapeReleaseHealth {
	if e == nil {
		return nil
	}
	h := release.DefaultReleaseHealth()
	if e.ReleaseHealth != nil {
		h = *e.ReleaseHealth
	}
	if h.Quiet == "" {
		h.Quiet = release.DeclaredQuietDefault
	}
	return &h
}

// shapeUptimeChecksOf projects the env's uptime checks, resolved by the render.
// Nil when the env has none, so the shape encodes as it did before the field.
func shapeUptimeChecksOf(e *KCLEntities) []release.ShapeUptimeCheck {
	if e == nil || len(e.UptimeChecks) == 0 {
		return nil
	}
	return e.UptimeChecks
}

// shapeStatusPageOf projects the env's status page, resolved by the render.
// Nil when the env declares none, so the shape encodes as it did before the
// field.
func shapeStatusPageOf(e *KCLEntities) *release.ShapeStatusPage {
	if e == nil {
		return nil
	}
	return e.StatusPage
}

// shapeAgentEventsOf projects the env's forge.AgentEvents declarations,
// resolved by the render. Nil when nothing declares one, so the shape encodes
// as it did before the field.
func shapeAgentEventsOf(e *KCLEntities) *release.ShapeAgentEvents {
	if e == nil {
		return nil
	}
	return e.AgentEvents
}

// shapeRemediationOf projects the env's forge.Remediation policies, as the
// render resolved them (output.ml_remediation). Nil when it declares none, so
// the shape encodes as it did before the field.
func shapeRemediationOf(e *KCLEntities) []mlremediate.Policy {
	if e == nil {
		return nil
	}
	var out []mlremediate.Policy
	for _, r := range e.MLRemediation {
		p := mlremediate.Policy{
			Schema: r.Schema, Cluster: r.Cluster, Mode: r.Mode, Namespaces: r.Namespaces, Queues: r.Queues,
			GPUConditions: r.GPUConditions, MaxActionsPerHour: r.MaxActionsPerHour, MaxCordoned: r.MaxCordoned,
			SignalMaxAge: r.SignalMaxAge, Notify: r.Notify,
		}
		for _, rule := range r.Rules {
			p.Rules = append(p.Rules, mlremediate.Rule(rule))
		}
		out = append(out, p)
	}
	return out
}

// shapeIdentityOf projects the env's managed identity. The render already
// resolved it into the shape's own vocabulary (derived applications and
// consumers, the deliveries, the reserved managed-secret names), so this is a
// pass-through that exists to keep the one place a nil means "none declared".
func shapeIdentityOf(e *KCLEntities) *release.ShapeIdentity {
	if e == nil {
		return nil
	}
	return e.Identity
}

// shapeIdentitiesOf projects the env's managed identities when it declares
// several; nil when it declares one (that is shapeIdentityOf's) or none.
func shapeIdentitiesOf(e *KCLEntities) []release.ShapeIdentity {
	if e == nil || len(e.Identities) == 0 {
		return nil
	}
	return e.Identities
}

// AllIdentities is every managed identity the env declares, whichever key the
// render carried them in (release.Shape.AllIdentities).
func (e *KCLEntities) AllIdentities() []release.ShapeIdentity {
	if e == nil {
		return nil
	}
	return release.Shape{Identity: e.Identity, Identities: e.Identities}.AllIdentities()
}

// shapeApplierOf projects the env's declared applier. Only a DECLARATION is
// recorded: an env that declares none stays empty, so "undeclared" and "forge
// applies it on purpose" remain different facts a reader can tell apart.
func shapeApplierOf(e *KCLEntities) string {
	switch {
	case e == nil:
		return ""
	case e.Applier == applierForge:
		return release.ApplierForge
	case e.Applier == applierFlux:
		return release.ApplierFlux
	}
	return ""
}

// shapeSecretProviderOf is WHERE this env's secret values come from, in
// forge's provider vocabulary. "hosted" is normalized to the control plane's
// own word for it so a reader does not have to know forge's spelling.
func shapeSecretProviderOf(e *KCLEntities) string {
	if e == nil || e.SecretProvider == nil {
		return ""
	}
	return strings.ToLower(e.SecretProvider.Type)
}

// shapeDomainsOf is every hostname the env binds: a Gateway's own host, each
// of its listeners' hostname overrides, and every route's override. Sorted
// and de-duplicated by Shape.Canonical.
func shapeDomainsOf(e *KCLEntities) []string {
	if e == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(host string) {
		if host != "" && !seen[host] {
			seen[host] = true
			out = append(out, host)
		}
	}
	for _, g := range e.Gateways {
		add(g.Host)
		for _, l := range g.Listeners {
			add(l.Hostname)
		}
	}
	for _, r := range e.HTTPRoutes {
		add(r.Host)
	}
	for _, r := range e.GRPCRoutes {
		add(r.Host)
	}
	return out
}

// shapeStatefulWorkloadsOf names the workloads whose objects hold data their
// KIND does not announce — the env's declared ManagedDatabases, each of which
// expands into a Postgres cluster plus its Services and volumes, all stamped
// with the database's name as their workload, and its durable key-value
// stores.
//
// The well-known stateful kinds (PVC, StatefulSet, Secret, Namespace, CRD)
// are recognised by pkg/release without being listed. This covers the case
// that would otherwise be invisible: a CloudNativePG `Cluster` is a custom
// resource like any other, and deleting it takes the volumes with it.
func shapeStatefulWorkloadsOf(e *KCLEntities) []string {
	if e == nil {
		return nil
	}
	out := make([]string, 0, len(e.Databases))
	for _, d := range e.Databases {
		out = append(out, d.Name)
	}
	// A durable key-value store holds data too: on a cluster its volume
	// rides a StatefulSet, and on hosting it is a ManagedKeyValueStore CR,
	// whose kind says nothing. A cache persists nothing.
	for _, s := range e.KeyValueStores {
		if s.Spec.WithDefaults().Mode == deployv1alpha1.KeyValueStoreModeDurable {
			out = append(out, s.Name)
		}
	}
	return out
}

// ─── Recording ──────────────────────────────────────────────────────────────

// recordEnvDeclaration ensures the env on its control plane WITH its rendered
// shape and the provenance of that render.
//
// THIS IS THE WRITE THE WHOLE SLICE EXISTS FOR. After it, the control plane
// knows what the project declares for this env — so the Live view answers
// "what kind, which secrets, which provider" with no checkout, no daemon and
// no render, and a never-deployed env is "declared, not built yet" rather
// than absent.
//
// WHEN IT RUNS is decided by its callers, and a release's declaration has one
// author: the PROMOTION that ships it (promote_declaration.go), which records
// the declaration sealed in the release's bundle. A build records it from the
// checkout only where no promotion will: a plain build, a local env, and the
// first cut of an env the control plane has never seen
// (recordEnvBuildDeclarationFor). A cut must not overwrite the declaration of
// the release an env runs, because the cut of release N+1 may run while N is
// still rolling out.
//
// An env that declares no control plane records nothing and returns no error.
// That is not a failure — its ledger is the file ledger (F3), and refusing
// here would make `forge env build` depend on a control plane that a purely
// local env has no reason to have.
func recordEnvDeclaration(ctx context.Context, envName string, entities *KCLEntities) error {
	if entities == nil || entities.ControlPlane == nil {
		return nil
	}
	client, endpoint, err := envDeclarationClient(envName, entities)
	if err != nil {
		return err
	}
	return recordEnvDeclarationWith(ctx, envName, entities, client, endpoint)
}

// recordEnvDeclarationWith is recordEnvDeclaration over a client already
// resolved: it projects this checkout's render and records it.
func recordEnvDeclarationWith(ctx context.Context, envName string, entities *KCLEntities, client cloudCaller, endpoint string) error {
	doc, err := projectEnvShapeFn(ctx, os.Stderr, envName)
	if err != nil {
		if perr := checkoutPrivateRefusal(ctx, client, entities); perr != nil {
			return fmt.Errorf("env %q: %w", envName, perr)
		}
	}
	// A refusal raised while projecting is not a projection failure.
	if errors.Is(err, release.ErrRefused) {
		return fmt.Errorf("env %q: %w", envName, err)
	}
	if err != nil {
		// A PROJECTION failure is loud but not fatal, and the asymmetry
		// with the recording below is the point. The caller asked to
		// BUILD; refusing that because the env could not be projected —
		// a project whose KCL writes a file during render, an env this
		// forge cannot render for an unrelated reason — would break a
		// working command over a declaration nobody requested. A
		// REFUSED shape is different: that means the server read it and
		// said no, and continuing would leave every Live surface on a
		// stale declaration behind a green build.
		fmt.Printf("[declare] Warning: env %s's declaration was not recorded (%v).\n"+
			"[declare]   The build continues; `forge env shape %s` reproduces this.\n", envName, err, envName)
		return nil
	}
	// WHO APPLIES each delivery unit, by the same split ledgerForEntities
	// uses to choose between applying from here and following the hub. The
	// control plane converges a unit's trees only when this says so; without
	// it, a mixed env (control-plane prod: bound clusters plus a Firebase
	// frontend) got hub Kustomizations over the very objects this machine
	// applies — two appliers, one of which would revert the other once it
	// gained the permissions to try.
	declared, serr := unitSplitOf(entities)
	if serr != nil {
		return fmt.Errorf("env %q: %w", envName, serr)
	}
	if err := declareEnvShape(ctx, client, endpoint, envName, entities, doc.Shape, doc.Provenance, declared); err != nil {
		return err
	}
	fmt.Printf("[declare] env %s: %s, %d workload(s), %d secret(s), %d object(s) recorded at %s\n",
		envName, doc.Kind, len(doc.Shape.Workloads), len(doc.Shape.Secrets), len(doc.Shape.Objects), endpoint)
	return nil
}

// declareEnvShape is the one EnsureEnvironment that records a declaration:
// the shape and its provenance, the cluster bindings of the render, and who
// applies each delivery unit. Both authors — a build's projection and a
// promotion's release bundle — send it through here, so the two cannot record
// different parts of a declaration.
func declareEnvShape(ctx context.Context, client cloudCaller, endpoint, envName string, entities *KCLEntities,
	shape release.Shape, provenance release.Provenance, split unitSplit) error {
	ref := hostedEnvRefFor(envName, entities)
	ref.Shape, ref.DeclaredBy = &shape, &provenance
	// Before the bindings, whose refusal a rollback goes on past.
	if err := answeredPrivateRefusal(ctx, client, shape); err != nil {
		return fmt.Errorf("record env %q's declaration on the control plane at %s: %w", envName, endpoint, err)
	}
	// The bindings ride the SAME ensure as the shape, for the same reason:
	// this is the one write that happens after a render, so it is the only
	// one that knows which clusters the bundle rendered for.
	bindings, err := resolveClusterBindings(ctx, client, entities)
	if err != nil {
		return err
	}
	ref.ClusterBindings = bindings
	ref.HubConverged, ref.HubConvergedUnits = hubConvergedWire(split)
	if err := declareHostedEnv(ctx, client, ref); err != nil {
		// F-15, stated loudly. A control plane that predates the shape
		// IGNORES the field (connect's JSON codec discards unknown
		// fields), so there is nothing to special-case for an old
		// server. An InvalidArgument, though, means the server read the
		// shape and REFUSED it — and silently continuing would leave
		// every Live surface reading a stale declaration while the
		// build reported success.
		return fmt.Errorf("record env %q's declaration on the control plane at %s: %w", envName, endpoint, err)
	}
	return nil
}

// envDeclarationClient resolves the control-plane client for an env that
// declares one, from the env's own declaration — the same resolution the
// hosted ledger and the hosted deploy perform.
//
// A var so a test can point the declaration path at a fake caller. It
// resolves its own client rather than reusing the ledger's, because the
// declaration is recorded for an env that may have no ledger yet: a
// never-built env's whole purpose here is to become known BEFORE anything
// else exists for it.
var envDeclarationClient = func(envName string, entities *KCLEntities) (cloudCaller, string, error) {
	decl := declarationFromEntities(entities)
	ep, err := projectEndpoint(envName, decl)
	if err != nil {
		return nil, "", err
	}
	cred, err := cloud.ResolveCredential("", ep)
	if err != nil {
		return nil, "", fmt.Errorf("env %q records its declaration on the control plane at %s: %w", envName, ep.URL, err)
	}
	return cloud.NewClient(ep, cred), ep.URL, nil
}

// ─── Text rendering ─────────────────────────────────────────────────────────

// writeShapeSummary is the human form: the few lines someone reads to answer
// "what is this environment" before deciding anything.
func writeShapeSummary(w io.Writer, doc envShapeDoc) {
	fmt.Fprintf(w, "env %s (project %s): %s\n", doc.Env, emptyAs(doc.Project, "(unnamed)"), doc.Kind)
	fmt.Fprintf(w, "  clusters:  %s\n", describeClusters(doc.Shape.Clusters))
	fmt.Fprintf(w, "  workloads: %d\n", len(doc.Shape.Workloads))
	for _, workload := range doc.Shape.Workloads {
		where := workload.Runtime
		if workload.Cluster != "" {
			where += " on " + workload.Cluster
		}
		fmt.Fprintf(w, "    %s (%s)\n", workload.Name, where)
	}
	if len(doc.Shape.Secrets) > 0 {
		fmt.Fprintf(w, "  secrets:   %d (names only; no value is ever recorded)\n", len(doc.Shape.Secrets))
		for _, secret := range doc.Shape.Secrets {
			line := secret.Name
			if secret.Provider != "" {
				line += " [" + secret.Provider + "]"
			}
			if len(secret.DeclaredBy) > 0 {
				line += " ← " + strings.Join(secret.DeclaredBy, ", ")
			}
			fmt.Fprintf(w, "    %s\n", line)
		}
	}
	if doc.Shape.Applier != "" {
		fmt.Fprintf(w, "  applied by: %s (declared: Bundle.applier)\n", doc.Shape.Applier)
	}
	if doc.entities != nil && doc.entities.FluxDelivery != nil {
		fd := doc.entities.FluxDelivery
		fmt.Fprintf(w, "  delivered by: the in-cluster Flux on %s (namespace %s, ResourceSet %s; bootstrap: --target %s)\n",
			fd.Cluster, fd.Namespace, fd.ResourceSet, fd.Chart)
		if line := fluxDeliverySigningNotice(doc.Env, fd); line != "" {
			fmt.Fprintf(w, "  %s\n", line)
		}
	}
	if len(doc.Shape.ControlPlaneSecrets) > 0 {
		fmt.Fprintf(w, "  delivered by the control plane: %d (names only; the control plane mints and renews them)\n", len(doc.Shape.ControlPlaneSecrets))
		for _, c := range doc.Shape.ControlPlaneSecrets {
			object := ""
			if c.Object == release.ControlPlaneSecretObjectConfigMap {
				object = " as a ConfigMap"
			}
			fmt.Fprintf(w, "    %s/%s [%s]%s on %s via %s\n", c.Namespace, c.Name, c.Kind, object, c.Cluster, c.ConnectedCluster)
		}
	}
	for _, id := range doc.Shape.AllIdentities() {
		writeIdentitySummary(w, &id)
	}
	if len(doc.Shape.ExternalDatabases) > 0 {
		fmt.Fprintf(w, "  external databases: %d (routes only; forge runs none of them)\n", len(doc.Shape.ExternalDatabases))
		for _, x := range doc.Shape.ExternalDatabases {
			fmt.Fprintf(w, "    %s: %s as %s via %s/%s on %s\n", x.Name, x.Database, x.Username, emptyAs(x.Namespace, "(no namespace)"), x.Service, emptyAs(x.Cluster, "(no cluster)"))
		}
	}
	if len(doc.Shape.Telemetry) > 0 {
		fmt.Fprintf(w, "  telemetry: %d hosted target(s) (the platform collects them)\n", len(doc.Shape.Telemetry))
		for _, t := range doc.Shape.Telemetry {
			fmt.Fprintf(w, "    %s (%s): %s\n", t.ServiceName, t.Source, strings.Join(t.Signals(), ", "))
		}
	}
	if len(doc.Shape.Alerts) > 0 {
		user := 0
		for _, a := range doc.Shape.Alerts {
			if a.Source == release.AlertSourceUser {
				user++
			}
		}
		fmt.Fprintf(w, "  alerts:    %d (%d yours, %d generated defaults), %d route(s) (rules only; receivers' secrets live in the control plane)\n", len(doc.Shape.Alerts), user, len(doc.Shape.Alerts)-user, len(doc.Shape.AlertRoutes))
	}
	if len(doc.Shape.Domains) > 0 {
		fmt.Fprintf(w, "  domains:   %s\n", strings.Join(doc.Shape.Domains, ", "))
	}
	if len(doc.Shape.Buckets) > 0 {
		fmt.Fprintf(w, "  buckets:   %d (names only; no credential is ever recorded)\n", len(doc.Shape.Buckets))
		for _, b := range doc.Shape.Buckets {
			line := b.Name + " [" + b.RuntimeKind + "]"
			if b.Bucket != "" {
				line += " → " + b.Bucket
			}
			if b.PublicRead {
				line += " (public read)"
			}
			fmt.Fprintf(w, "    %s\n", line)
		}
	}
	if len(doc.Shape.Changes) > 0 {
		keys := slices.Sorted(maps.Keys(doc.Shape.Changes))
		where := "in " + changesdecl.FileName
		if len(doc.changeOrigins) > 0 {
			where = "in " + changesdecl.FileName + " and the pinned sources"
		}
		fmt.Fprintf(w, "  changes:   %d declared %s (who gets which variant is the control plane's)\n", len(keys), where)
		for _, k := range keys {
			c := doc.Shape.Changes[k]
			from := ""
			if o := doc.changeOrigins[k]; o != "" {
				from = " (from " + o + ")"
			}
			fmt.Fprintf(w, "    %s [%s]: %d variant(s), default %s, %s%s\n", k, c.Type, len(c.Variants), c.Default, changeVisibility(c), from)
		}
	}
	fmt.Fprintf(w, "  objects:   %d\n", len(doc.Shape.Objects))
	fmt.Fprintf(w, "  rendered from: %s\n", describeShapeProvenance(doc.Provenance))
}

// writeIdentitySummary prints the managed identity the env declares: where it
// runs, who it serves, and what is delivered. Names only, like the rest of the
// summary; the issuer is assigned by the control plane when the instance is
// first provisioned, so `forge env status` is where it appears.
func writeIdentitySummary(w io.Writer, id *release.ShapeIdentity) {
	where := id.Runtime
	switch {
	case id.ShareWith != "":
		where += ", sharing " + id.ShareWith + "'s users"
	case id.Domain != "":
		where += ", issuer on " + id.Domain
	}
	exposure := "private"
	if id.Public || id.Login.Mode == release.IdentityLoginHosted {
		exposure = "public"
	}
	fmt.Fprintf(w, "  identity:  %s (%s, %s sign-in, %s)\n", id.Name, where, id.Login.Mode, exposure)
	for _, a := range id.Applications {
		fmt.Fprintf(w, "    application %s [%s] brokered by %s\n", a.Name, a.Kind, a.Workload)
	}
	if len(id.Roles) > 0 {
		keys := make([]string, 0, len(id.Roles))
		for _, r := range id.Roles {
			keys = append(keys, r.Key)
		}
		fmt.Fprintf(w, "    roles: %s\n", strings.Join(keys, ", "))
	}
	if len(id.Consumers) > 0 {
		names := make([]string, 0, len(id.Consumers))
		for _, c := range id.Consumers {
			names = append(names, c.Workload)
		}
		fmt.Fprintf(w, "    consumed by: %s\n", strings.Join(names, ", "))
	}
	for _, d := range id.Deliveries {
		fmt.Fprintf(w, "    delivers %s [%s] on %s via %s\n", d.Namespace+"/"+d.Name, d.Kind, d.Cluster, d.ConnectedCluster)
	}
}

// describeShapeProvenance is the one-line "where this came from": the commit,
// the branch, whether the tree was dirty, and the forge that rendered it. A
// render is a function of (forge, KCL, config), so the forge version is part
// of the answer and not a footnote.
func describeShapeProvenance(p release.Provenance) string {
	if p.Commit == "" {
		return "no git source (forge " + emptyAs(p.ForgeVersion, "unknown") + ")"
	}
	parts := []string{shortCommit(p.Commit)}
	if p.Branch != "" {
		parts = append(parts, "on "+p.Branch)
	}
	if p.Dirty {
		parts = append(parts, "DIRTY")
	}
	if p.Unhashed() {
		parts = append(parts, "tree unhashed")
	}
	return strings.Join(parts, " ") + " (forge " + emptyAs(p.ForgeVersion, "unknown") + ")"
}

func shortCommit(commit string) string {
	if len(commit) <= 12 {
		return commit
	}
	return commit[:12]
}

// hostedBundleObjects turns the env's hosted group into rendered objects under
// the hosted cluster tree. It returns placeholder=true when the records had to
// be planned over placeholder digests (no release pins the artifacts).
func hostedBundleObjects(ctx context.Context, projectDir, envName string, entities *KCLEntities) (objs []renderedObject, placeholder bool, err error) {
	return hostedBundleObjectsRendered(ctx, projectDir, envName, entities, nil)
}

// hostedBundleObjectsRendered is hostedBundleObjects for a caller holding
// env's whole declaration as rendered in this command's render context
// (declaration; nil renders it), which the ledger selection reads instead of
// evaluating the env's KCL again (ledgerForRendered). entities may be a
// narrowed copy; declaration never is.
func hostedBundleObjectsRendered(ctx context.Context, projectDir, envName string, entities, declaration *KCLEntities) (objs []renderedObject, placeholder bool, err error) {
	if entities == nil || !entities.HasHosted() {
		return nil, false, nil
	}
	group, err := buildHostedGroup(envName, entities)
	if err != nil {
		return nil, false, err
	}
	if group == nil {
		return nil, false, nil
	}
	// Required CR features are checked before these records can enter a
	// published bundle or an immutable seal, not just at the later apply.
	if required := deploytarget.RequiredHostedResourceFeatures(*group); len(required) > 0 {
		client, _, err := envDeclarationClient(envName, entities)
		if err != nil {
			return nil, false, err
		}
		if err := deploytarget.RequireHostedResourceFeatures(ctx, client, required); err != nil {
			return nil, false, err
		}
	}
	// A COMPOSITION'S RECORDS COME FROM ITS SNAPSHOT. The ledger and the
	// env's current promotion name what is live, not what the candidate
	// binds: reading pins there sealed the previous SPA (or a placeholder)
	// into a bundle whose snapshot named the new one. No placeholder either:
	// a snapshot that binds no release for a hosted part does not seal.
	if snapshot := compositionSnapshotFrom(ctx); snapshot != nil {
		digests, bound, err := snapshotHostedPins(*snapshot, *group)
		if err != nil {
			return nil, false, err
		}
		version := hostedPinReleaseFrom(ctx)
		if version == "" {
			return nil, false, fmt.Errorf("a composition's hosted records need the release it seals; none was named")
		}
		group.Hosted = &deploytarget.HostedTarget{Release: version, Digests: digests, PushBase: platformPushBase(entities)}
		records, err := deploytarget.HostedRecords(*group)
		if err != nil {
			return nil, false, err
		}
		if err := checkHostedRecordsMatchSnapshot(records, bound); err != nil {
			return nil, false, err
		}
		return hostedRenderedObjects(records), false, nil
	}
	var pins hostedPins
	if ledger, lerr := ledgerForRendered(ctx, projectDir, envName, declaration); lerr == nil {
		if version := hostedPinReleaseFrom(ctx); version != "" {
			if rel, rerr := ledger.Releases.Get(ctx, version); rerr == nil && rel != nil {
				pins = hostedPins{release: version, digests: rel.SharedDigests(), registries: releaseRegistries(rel)}
			}
		}
		if pins.release == "" {
			pins, _ = hostedPinsFromLedger(ctx, ledger, envName)
		}
	}
	group.Hosted = &deploytarget.HostedTarget{
		Release: pins.release, PromotionID: pins.promotionID,
		Digests: pins.digests, Registries: pins.registries,
		PushBase: platformPushBase(entities),
	}
	records, rerr := deploytarget.HostedRecords(*group)
	if rerr != nil {
		records, err = deploytarget.PreflightHostedRecords(*group)
		if err != nil {
			return nil, false, err
		}
		placeholder = true
	}
	return hostedRenderedObjects(records), placeholder, nil
}

func hostedRenderedObjects(records []deploytarget.HostedRecord) []renderedObject {
	var objs []renderedObject
	for _, r := range records {
		objs = append(objs, renderedObject{
			Doc: strings.TrimSpace(string(r.YAML)), Kind: r.Kind, Name: r.Name,
			Clusters: []string{release.BundleHostedCluster},
		})
	}
	return objs
}
