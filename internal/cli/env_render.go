// File: internal/cli/env_render.go
//
// `forge env render <env>` — print the Kubernetes objects an environment
// renders, and the cluster each one lands on, without touching a cluster.
//
// The question this answers is "what does this environment actually own",
// and until now forge had no way to ask it. `kcl run` on a real project
// fails, because a forge project's KCL calls kcl_plugin.forge.* and only
// forge registers that namespace. `forge doctor` renders every environment
// internally and then reports a COUNT ("5 env(s), 341 manifest(s)") — the
// objects it read never leave the check. `forge env deploy --dry-run` does
// print manifests, but it is the deploy command: it resolves a kubectl
// context, runs the declared-cluster guard, may stand up a k3d cluster and
// push images, and refuses outright when the recorded build is behind HEAD.
// None of that is available to someone who only wants to LOOK.
//
// So the answer got reconstructed by hand, and the reconstruction is where
// the damage happens. An audit of which objects an environment owns read
// 1,886 lines of KCL and inferred each workload's target lexically — HOST
// from the presence of a `host = forge.HostOverrides` block, cluster from a
// per-service `k8s = K8sOverrides{cluster = ...}` override a thousand lines
// further down. One misread there deletes the wrong object out of the wrong
// cluster.
//
// CLUSTER ATTRIBUTION is therefore not decoration, it is the point. An
// environment renders ONE manifest stream but may deploy it to SEVERAL
// clusters (control-plane's dev puts most workloads on k3d-control-plane and
// workspace-proxy on k3d-cp-daemon), and which document goes where is
// decided by internal/cluster.ScopeManifestsToGroup at apply time. This
// command calls THAT function, one document at a time, rather than modelling
// its rules again — a printer that disagrees with the router would describe
// a deploy that never happens, which is the failure mode it exists to
// prevent.
//
// SIDE EFFECTS: forge cannot promise this is a pure read, and does not.
// KCL's `file.write` runs during evaluation, so a project whose deploy KCL
// generates a file (control-plane's dev main.k calls `nats.write_conf`,
// which materialises deploy/nats/nats.conf) writes it every time anything
// renders — `forge doctor` and this command included. forge has no hook to
// suppress a project's own writes: the write happens inside the embedded KCL
// runtime, which offers no read-only mode, and the alternatives (rendering
// from a copy of the tree, sandboxing the process) are neither portable nor
// cheap. What forge CAN do it does: it reverts its own render-state writes
// (the resolve_port store), and it watches the tree so the report is
// evidence rather than a promise. See renderWriteScan.
package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/forge/internal/cluster"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/dirpath"
	"github.com/reliant-labs/forge/internal/hostlaunch"
	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/pkg/release"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/cloud"
)

// renderedObject is one document of the env's rendered manifest stream,
// plus the clusters it lands on.
//
// Clusters is a LIST because routing genuinely replicates: an unattributed
// env-level resource (a Namespace, a ConfigMap left on the bundle rather
// than on an infra service) is applied to EVERY cluster the env deploys to —
// ScopeManifestsToGroup keeps it for every group rather than guessing a
// primary. Printing such a document once, with both clusters named, keeps
// the object count equal to the render's own count (what `forge doctor`
// reports) while still saying where it goes. `--cluster` then narrows to
// exactly the stream one cluster receives.
type renderedObject struct {
	// Doc is the document's exact rendered YAML, trimmed of surrounding
	// whitespace — the bytes `kubectl apply` would read.
	Doc       string
	Kind      string
	Name      string
	Namespace string
	// App is the `app.kubernetes.io/name` label: the KCL-declared deploy
	// GROUP (`forge env deploy --target`), empty for env-shared resources
	// that belong to no service.
	App      string
	Clusters []string
	// Chart names the forge.HelmChart this document was templated from, or
	// "" for a document the env's KCL rendered. Chart output is not in the
	// KCL stream at all — deploy runs `helm template` for it — so the printer
	// labels it rather than letting it pass as something the project's KCL
	// declared object by object.
	Chart string
}

// renderedObjectMeta is the slice of a manifest this command reads. Anything
// else is passed through untouched — the printer's job is to hand back the
// render, not to reformat it.
type renderedObjectMeta struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
	Metadata   struct {
		Name      string            `yaml:"name"`
		Namespace string            `yaml:"namespace"`
		Labels    map[string]string `yaml:"labels"`
	} `yaml:"metadata"`
}

func newEnvRenderCmd() *cobra.Command {
	var (
		tag          string
		namespace    string
		clusterName  string
		kinds        []string
		nameFilter   string
		targets      []string
		list         bool
		count        bool
		asJSON       bool
		noDigest     bool
		failOnWrite  bool
		noWriteCheck bool
		noCharts     bool
		options      []string
	)

	cmd := &cobra.Command{
		Use:   "render <environment>",
		Short: "Print the Kubernetes objects deploy/kcl/<env>/ renders, with the cluster each lands on",
		Args:  cobra.ExactArgs(1),
		Long: `Print the manifests ` + Name() + ` env deploy would apply, as a ` + "`---`" + `-separated
YAML stream, without contacting a cluster.

Every document is preceded by a ` + "`# cluster:`" + ` comment naming the cluster(s) it
lands on. An environment renders one stream but may deploy it to several
clusters, and the routing is decided per document by the same function the
deploy performs it with (internal/cluster.ScopeManifestsToGroup): a document
carrying the first-class ` + "`forge.dev/cluster`" + ` label goes to that cluster; otherwise
one labelled ` + "`app.kubernetes.io/name`" + ` goes to the cluster its owning workload
declares; otherwise it is replicated to EVERY cluster the environment deploys
to. A replicated document is printed ONCE with every cluster named, so the
object count matches the render's own — pass --cluster to see exactly the
stream one cluster receives.

Declared platform dependencies (forge.HelmChart — cert-manager, Envoy Gateway,
Flux, …) are rendered too, through the SAME code path deploy applies them
with: ` + "`helm template`" + ` with the declared values, forge's pinned CRD bundle, and the
chart's own CRDs. Each chart document is labelled ` + "`# source: helm chart <name>`" + `
and attributed to the chart's declared cluster. Templating a chart pulls it from
its repository (helm caches it after the first pull), so it needs ` + "`helm`" + ` on PATH
and registry access; --no-charts skips them and says so in the summary.

The render is READ-ONLY as far as forge is concerned: no kubectl context is
resolved, no cluster is created, no image is built or pushed, and none of the
deploy-time refusals (stale build state, declared-context guard) apply. It is
NOT guaranteed pure, because KCL evaluates ` + "`file.write`" + `: a project whose deploy
KCL generates a file writes it on every render, forge's included. Rather than
promise otherwise, ` + Name() + ` watches the tree and reports on stderr every file that
changed while rendering; --fail-on-write turns that report into a non-zero
exit for callers that need the guarantee.

-D name=value binds a render option the env's KCL declares (` + "`option(\"<name>\")`" + `), with
the same parsing and declared-name check as ` + Name() + ` env up and ` + Name() + ` env build,
so the render previews the env under that option: the workloads, host
commands and manifests it declares. ` + Name() + ` env options <env> lists them. A deploy
takes no -D (it renders from the repo alone), so a render with -D is a preview
of the option, not of what ` + Name() + ` env deploy applies.

Exits non-zero with the KCL error when the environment does not render, so it
is usable as a CI gate.

Examples:
  ` + Name() + ` env render dev                              # every object, cluster-annotated
  ` + Name() + ` env render dev --list                       # one line per object (kind/name/cluster)
  ` + Name() + ` env render prod --count                     # objects per cluster, and per kind on each
  ` + Name() + ` env render dev --json | jq .telemetry         # the env's declared telemetry, normalized
  ` + Name() + ` env render demo --json | jq .frontends        # each frontend's runtime config (config.js), fixtures included
  ` + Name() + ` env render dev --cluster k3d-cp-daemon      # only what that cluster receives
  ` + Name() + ` env render prod --kind Deployment,Job       # only those kinds
  ` + Name() + ` env render prod --target workspace-proxy    # only that app's objects
  ` + Name() + ` env render prod | kubectl diff -f -         # diff the render against a live cluster
  ` + Name() + ` env render dev --fail-on-write >/dev/null   # assert the render touched nothing
  ` + Name() + ` env render dev -D platform=amd64             # the env under a declared option`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runEnvRender(cmd, args[0], envRenderOptions{
				noCharts:     noCharts,
				imageTag:     tag,
				namespace:    namespace,
				cluster:      clusterName,
				kinds:        kinds,
				name:         nameFilter,
				targets:      targets,
				list:         list,
				count:        count,
				json:         asJSON,
				noDigest:     noDigest,
				failOnWrite:  failOnWrite,
				noWriteCheck: noWriteCheck,
				options:      options,
			})
		},
	}

	cmd.Flags().StringVar(&tag, "tag", "", "Image tag to render with (default: the same source forge env deploy reads — .forge/state/build-<env>.json, then git describe)")
	cmd.Flags().StringVar(&namespace, "namespace", "", "Override the namespace the environment declares")
	cmd.Flags().StringVar(&clusterName, "cluster", "", "Print ONLY the objects that land on this cluster (the kubectl context named by forge.K8sCluster.cluster)")
	cmd.Flags().StringSliceVar(&kinds, "kind", nil, "Print only these kinds (comma-separated or repeated; case-insensitive)")
	cmd.Flags().StringVar(&nameFilter, "name", "", "Print only objects with this metadata.name")
	cmd.Flags().StringArrayVar(&targets, "target", nil, "Print only the named application's objects (the app.kubernetes.io/name group forge env deploy --target selects; repeatable)")
	cmd.Flags().BoolVar(&list, "list", false, "Print one line per object (cluster, kind, namespace, name) instead of the YAML stream")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Print one JSON document ("+envRenderJSONSchema+") instead of the YAML stream: the objects --list shows, the env's declared telemetry (forge.Telemetry), normalized, and each frontend's runtime config document (fixtures included)")
	cmd.Flags().BoolVar(&count, "count", false, "Print how many objects land on each cluster (and per kind on each), instead of the YAML stream")
	cmd.Flags().BoolVar(&noDigest, "no-digest", false, "Render image references as the mutable :tag even when a build state captured an immutable digest (matches forge env deploy --no-digest)")
	cmd.Flags().BoolVar(&failOnWrite, "fail-on-write", false, "Exit non-zero if any file in the project changed while rendering (the render is not guaranteed side-effect-free — see the command description)")
	cmd.Flags().BoolVar(&noWriteCheck, "no-write-check", false, "Skip the before/after scan that detects files the render wrote")
	cmd.Flags().BoolVar(&noCharts, "no-charts", false, "Skip templating declared forge.HelmChart platform deps (no helm, no network); the summary names what was left out")
	cmd.MarkFlagsMutuallyExclusive("json", "list", "count")
	cmd.Flags().StringArrayVarP(&options, "option", "D", nil, "Set a render option the env's KCL declares, as name=value (repeatable). Relayed to KCL verbatim, except that an option declared type=\"bool\" takes true/false (1/0, yes/no accepted). List an env's options with 'forge env options <env>'.")

	return cmd
}

// envRenderOptions is the command's resolved input. Grouped so the flag
// wiring and the implementation don't drift apart argument by argument.
type envRenderOptions struct {
	imageTag     string
	namespace    string
	cluster      string
	kinds        []string
	name         string
	targets      []string
	list         bool
	count        bool
	json         bool
	noDigest     bool
	failOnWrite  bool
	noWriteCheck bool
	noCharts     bool
	// options are the raw `-D name=value` values (see up_options.go). They
	// bind EVERY render this command makes — the declaration and the
	// manifest stream — so the preview cannot disagree with itself.
	options []string
}

// runEnvRender prints the render with a hard guarantee: STDOUT CARRIES ONLY
// THE MANIFESTS (or the --list table). Every diagnostic goes to stderr.
//
// The documented use is `forge env render prod | kubectl diff -f -`, and a
// single prose line on stdout breaks it: kubectl reads it as the first YAML
// document and refuses the whole stream. That is not hypothetical. The
// render shares resolveDeployDigests with deploy, which announces a release
// overriding a fresher build with a `Note:` on stdout; with prod bound to a
// release, the render's first line was that Note, and
// `forge env render prod | kubectl apply --dry-run=client -f -` failed with
// "mapping values are not allowed in this context".
//
// So os.Stdout is DIVERTED to stderr for the whole render, and the stream is
// written to the writer captured before the divert. That makes the
// guarantee structural rather than a property of every callee: the render
// reaches into the deploy, KCL and ledger paths, which print with
// fmt.Printf in dozens of places, and a later Printf added anywhere on that
// path lands on stderr by construction instead of silently corrupting the
// stream. Diverting rather than suppressing keeps the Note visible — it is
// still true, and still worth reading — just not where kubectl reads.
// (`forge env deploy --json` guards its document the same way; see
// runDeployReported.)
func runEnvRender(cmd *cobra.Command, envName string, opts envRenderOptions) error {
	out := cmd.OutOrStdout()
	realStdout := os.Stdout
	os.Stdout = os.Stderr
	defer func() { os.Stdout = realStdout }()
	return renderEnvTo(cmd, out, envName, opts)
}

// declarationFor is env's declaration for the render: probed when
// activateDevStackRendered already rendered it, else a fresh RenderKCL.
//
// The declaration is evaluated ONCE per render. Deciding the purpose already
// rendered it when the env runs nowhere on this machine (every cloud env), in
// the very render context every later read shares, so that render IS the
// declaration; and the ledger selection reads these entities
// (ledgerForRendered) rather than rendering them again. Each of those used to
// be its own evaluation of the env's KCL: four per `forge env render`, ~20
// CPU-seconds for a large prod env, where two do the work.
func declarationFor(ctx context.Context, projectDir, envName string, probed *KCLEntities) (*KCLEntities, error) {
	if probed != nil {
		return probed, nil
	}
	entities, err := RenderKCL(ctx, projectDir, envName)
	if err != nil {
		return nil, fmt.Errorf("render deploy/kcl/%s/: %w", envName, err)
	}
	return entities, nil
}

// envRenderMainK is env's deploy/kcl/<env>/main.k (under kclDir when the
// project moved it), or an error naming the declared environments when the
// env has none.
func envRenderMainK(kclDir, projectDir, envName string) (string, error) {
	if kclDir == "" {
		kclDir = "deploy/kcl"
	}
	shown, mainK := envEntrypoint(projectDir, kclDir, envName)
	if !envHasDeclaration(projectDir, envName, mainK) {
		envs, _ := ListEnvs(projectDir)
		return "", fmt.Errorf("environment %q not found: neither %s nor an env document (deploy/envs/%s.yaml) exists (declared environments: %s)",
			envName, shown, envName, strings.Join(envs, ", "))
	}
	return mainK, nil
}

// bindEnvRenderOptions binds the -D options before the first render, exactly
// as `forge env up` does (parse first for its reserved-name message, then the
// declared-name check). The declaration renders read them through
// activeRenderOptionDArgs; the manifest render takes the returned bindings.
// restore puts back the options that were active before; it is a no-op when
// no -D was given.
func bindEnvRenderOptions(projectDir, envName string, values []string) (dArgs []string, restore func(), err error) {
	dArgs, err = resolveRenderOptions(projectDir, envName, values)
	if err != nil {
		return nil, nil, err
	}
	if dArgs == nil {
		return nil, func() {}, nil
	}
	prev := activeRenderOptionDArgs()
	setRenderOptions(dArgs)
	return dArgs, func() { setRenderOptions(prev) }, nil
}

// renderEnvTo is the render itself. out receives the manifest stream (or the
// --list table) and nothing else; see runEnvRender.
func renderEnvTo(cmd *cobra.Command, out io.Writer, envName string, opts envRenderOptions) error {
	ctx := cmd.Context()
	errOut := cmd.ErrOrStderr()

	store, err := loadProjectStore()
	if err != nil {
		return err
	}
	projectDir := projectDirForKCL()

	mainK, err := envRenderMainK(store.K8s().KCLDir, projectDir, envName)
	if err != nil {
		return err
	}

	// Arm the SAME render context `forge env deploy` arms before its first
	// render: option("worktree")/option("branch") and the port primitives.
	// Without it a keyed allocate_port / resolve_port resolves differently
	// here than at deploy time, and the printed manifests would be a stack
	// nobody deploys. The returned restore is deliberately unused —
	// pinFile below is the narrower version of it, reverting the store only
	// when the render actually moved it so an untouched file keeps even its
	// mtime (and stays out of the write report as a phantom forge wrote).
	//
	// renderDeclaration: rendering a cloud env from a linked worktree used
	// to register a NEW "prod-<worktree>" block in the PRIMARY checkout's
	// .forge/blocks.json — outside this tree, so the write scan below never
	// saw it — and failed outright once the registry reached the ceiling.
	//
	// Pinned and scanned BEFORE activation, because deciding the purpose is
	// itself a render (envRunsOnThisMachine), and any file.write it fires
	// belongs in the write report as much as the main render's does.
	optionDArgs, restoreOptions, err := bindEnvRenderOptions(projectDir, envName, opts.options)
	if err != nil {
		return err
	}
	defer restoreOptions()

	unpin := pinFile(filepath.Join(projectDir, ".forge", "ports-"+envName+".json"))

	scan := newRenderWriteScan(projectDir, opts.noWriteCheck)
	_, _, probed := activateDevStackRendered(ctx, projectDir, envName, renderDeclaration, inspectBlocks)

	// Report what the render touched no matter how it ends: a render that
	// fails half-way has still run whatever file.write it reached, and
	// that is exactly when a caller most needs to know.
	defer func() {
		unpin()
		scan.report(errOut, envName)
		reportDeclinedWrites(errOut, kclplugin.SuppressedWrites())
	}()

	entities, kerr := dashboardDeclarationFor(ctx, projectDir, envName, probed)
	if kerr != nil {
		return kerr
	}
	// On stderr with the render's other notes: the manifest stream is the
	// only thing out carries.
	writeDeclarationRenderNotices(errOut, envName, entities)
	// Declared telemetry is checked here, before anything is printed: a
	// render is what the deploy applies, and a regex the collector cannot
	// compile or a port nothing listens on fails there, far from its cause.
	if terr := checkEnvTelemetry(errOut, envName, entities); terr != nil {
		return terr
	}

	namespace := renderEnvNamespace(opts.namespace, entities, store.Meta().Name, envName)

	imageTag, tagSource := renderImageTag(ctx, projectDir, envName, opts.imageTag)
	var (
		digests      map[string]string
		boundRelease string
	)
	ledger, derr := ledgerForRendered(ctx, projectDir, envName, entities)
	if derr == nil {
		digests, boundRelease, derr = resolveDeployDigests(ctx, projectDir, envName, opts.noDigest, ledger.Bindings, ledger.Releases)
	}
	// Fail closed BEFORE rendering: a release-bound env whose declared images
	// did not all resolve a digest would render the mutable tag while the
	// banner below announced "image digests pinned". The render is what an
	// operator diffs against the cluster, so a wrong answer here is worse
	// than no answer.
	if derr == nil {
		if perr := checkReleaseHonoured(ctx, ledger.Releases, entities, digests, boundRelease, envName); perr != nil {
			return perr
		}
	}
	// A hosted image the control plane would refuse to publish, reported HERE
	// rather than at publish time.
	//
	// It is an ERROR on a hosted env for the same reason the pinning check
	// above is: this render is what the deploy applies, so printing manifests
	// the platform will reject makes the render a document nobody can act on.
	// `forge lint` reports the same findings as findings, because it judges
	// envs nobody is deploying right now.
	//
	// Offline: the push base comes from the last ensure's cache, and when
	// none is known the finding claims strictly less (see
	// hostedOffBaseImageFinding.Message) rather than asserting something
	// forge did not verify.
	//
	// VERIFIED off-base is an error; UNVERIFIED is a warning. The base is
	// composed from the env's OWN declaration, so it is known whenever the
	// env declares an organization — which KCL requires of anything hosted.
	// The unverified half therefore survives only for an env that declares a
	// control plane and nothing hosted, where forge has no base to compare
	// against and failing a render would assert something it never checked.
	offBase := hostedOffBaseImageFindings(entities)
	if verified := verifiedOffBaseImages(offBase); len(verified) > 0 {
		return errHostedImagesOffBase(envName, verified)
	}
	for _, f := range offBase {
		fmt.Fprintf(errOut, "warning: %s\n", f.Message())
	}
	if derr != nil {
		// Digest pinning is an optimisation of WHICH bytes deploy ships, not
		// of what the environment declares. A caller reading the object graph
		// is better served by a render on the mutable tag than by no render.
		fmt.Fprintf(errOut, "warning: image digests unresolved (%v) — rendering on tag %q instead\n", derr, imageTag)
		digests = nil
	}
	// The release this env is promoted to is the version its pods report:
	// runDeploy binds it before its render, so this render must too, or every
	// workload's OTEL_RESOURCE_ATTRIBUTES lacks service.version and
	// `forge env render <env> | kubectl diff -f -` reports a change to every
	// pod that no deploy would make. Its release order likewise
	// (release_seqs.go), from the same ledger the deploy reads; a ledger
	// that could not be opened (nil Releases) binds none.
	ctx = withReleaseOrder(kclrender.WithRelease(ctx, boundRelease), ledger.Releases, boundRelease, entities, errOut)

	manifests, appliedOverrides, rerr := cluster.RenderManifestsWithOverrides(ctx, mainK, imageTag, namespace, envName, withRenderOptionKV(loadDeployEnvConfigKV(projectDir, envName), optionDArgs), digests)
	if rerr != nil {
		return fmt.Errorf("render %s: %w", mainK, rerr)
	}
	// Counted BEFORE any filter, so the summary's "N of M rendered" measures
	// the environment rather than the slice of it being printed. A --target
	// view that reported its own 8 objects as the whole env would understate
	// exactly what an audit is trying to size.
	totalRendered := len(cluster.SplitManifestDocs(manifests))

	if len(opts.targets) > 0 {
		// Reuse the deploy path's own validation and filter: a typo'd
		// --target that silently prints nothing is the worst possible
		// answer to "does this app own anything".
		if verr := validateTargetsAgainstRender(entities, opts.targets, manifests); verr != nil {
			return verr
		}
		manifests = cluster.SelectManifestsByGroup(manifests, opts.targets)
	}

	groups, gerr := buildDeployGroupsForEnv(envName, entities, namespace, imageTag, false)
	if gerr != nil {
		return gerr
	}

	objects, clusters, hostedTotal, gerr := attributeWithHosted(ctx, projectDir, manifests, groups, entities, envName, opts)
	if gerr != nil {
		return gerr
	}

	charts, cerr := renderEnvCharts(ctx, entities, groups, opts, cluster.ChartOwner(store.Meta().Name, envName))
	if cerr != nil {
		return cerr
	}
	objects = append(objects, charts.objects...)
	// The hosted tier records are part of the environment too: a hosted-only
	// env rendered "3 object(s) of 0 rendered" when only the cluster stream
	// was counted.
	totalRendered += hostedTotal + charts.total
	clusters = mergeClusters(clusters, charts.clusters)

	if opts.cluster != "" && !containsString(clusters, opts.cluster) {
		return fmt.Errorf("environment %q deploys to no cluster named %q (it deploys to: %s)",
			envName, opts.cluster, describeClusters(clusters))
	}
	objects = filterRenderedObjects(objects, opts)
	if len(objects) == 0 {
		reportNoObjects(errOut, envName, totalRendered, entities)
	}

	if werr := writeRenderedOutput(out, opts, store.Meta().Name, envName, namespace, clusters, objects, entities); werr != nil {
		return werr
	}
	writeRenderSummary(errOut, renderProvenance{
		envName:      envName,
		mainK:        mainK,
		tagSource:    tagSource,
		imageTag:     imageTag,
		boundRelease: boundRelease,
		namespace:    namespace,
	}, clusters, objects, totalRendered)
	writeOverridesSummary(errOut, appliedOverrides)
	writeChartSummary(errOut, charts)
	writeHostedAndHostSummary(errOut, envName, entities)

	// The write report runs in the deferred close, so the fail-on-write
	// verdict has to be taken after it — hence the sentinel here and the
	// check in the caller-visible error below.
	if opts.failOnWrite {
		unpin()
		if changes := scan.changes(); len(changes) > 0 {
			return fmt.Errorf("--fail-on-write: %d file(s) changed while rendering %q (see the report on stderr)", len(changes), envName)
		}
	}
	return nil
}

// reportNoObjects says why a render printed nothing. A compose- or host-bound
// env renders no objects by design: its workloads are started by `forge env
// up`, not applied, so "rendered 0" would read as a broken env.
func reportNoObjects(w io.Writer, envName string, total int, entities *KCLEntities) {
	if total == 0 && entities != nil && (len(entities.WorkloadsOn(RuntimeCompose)) > 0 || len(entities.WorkloadsOn(RuntimeHost)) > 0) {
		fmt.Fprintf(w, "environment %q renders no cluster or hosted objects: its workloads run under compose or on the host (forge env up)\n", envName)
		return
	}
	fmt.Fprintf(w, "no objects matched (environment %q rendered %d)\n", envName, total)
}

// writeRenderedOutput prints the render in the form opts asks for: the
// --json document, --count, the --list table, or (by default) the YAML stream.
func writeRenderedOutput(out io.Writer, opts envRenderOptions, project, envName, namespace string, clusters []string, objects []renderedObject, entities *KCLEntities) error {
	switch {
	case opts.json:
		return writeRenderedJSON(out, project, envName, namespace, clusters, objects, entities)
	case opts.count:
		return writeRenderedCounts(out, clusters, objects)
	case opts.list:
		return writeRenderedTable(out, objects)
	default:
		return writeRenderedStream(out, objects)
	}
}

// renderEnvNamespace honors the flag, then the declaration, then the project default.
func renderEnvNamespace(flag string, entities *KCLEntities, project, env string) string {
	if flag != "" {
		return flag
	}
	if ns := k8sClusterFieldFromEntities(entities, "namespace"); ns != "" {
		return ns
	}
	return project + "-" + env
}

// renderImageTag resolves the tag the manifests are rendered with.
//
// It reads the SAME sources `forge env deploy` does, in the same order —
// --tag, the recorded build state for this env, the env-agnostic `default`
// record a plain `forge build` writes, then `git describe` — but deliberately
// skips the GUARDS layered on top of them there. The stale-build refusal and
// the dirty/untagged warnings exist to stop you SHIPPING an image you have
// moved past; neither has any bearing on reading what an environment
// declares, and a printer that refused because a build record is behind HEAD
// would be unavailable exactly when it is needed — mid-incident, or on a
// machine that has never built this env at all.
//
// An unresolvable tag is not an error either: it is passed as the empty
// string, which leaves the KCL `option("image_tag") or "<default>"` idiom on
// its own default. The objects still render; only their image refs are
// generic.
func renderImageTag(ctx context.Context, projectDir, envName, flagTag string) (tag, source string) {
	if flagTag != "" {
		return flagTag, "--tag"
	}
	if named := releaseTagFor(ctx, "", false); named != "" {
		return named, "release " + named
	}
	for _, key := range buildStateLookupEnvs(envName) {
		st, err := ReadBuildState(projectDir, key)
		if err != nil || st == nil || st.Tag == "" {
			continue
		}
		return st.Tag, ".forge/state/build-" + key + ".json"
	}
	if t, err := resolveImageTag(ctx, envName); err == nil && t != "" {
		return t, "git describe"
	}
	return "", "unresolved (the KCL default applies)"
}

// attributeRenderedObjects splits the env's rendered stream into documents
// and answers, for each, which cluster(s) a deploy would apply it to.
//
// The routing is NOT re-implemented here. Each document is handed to
// internal/cluster.ScopeManifestsToGroup — the function the deploy path uses
// to partition the stream — once per cluster, with that cluster's real
// GroupScope built by the deploy path's own clusterScopeForGroups. A
// document survives for the clusters it belongs to and is dropped for the
// rest, so "which clusters does this land on" is answered by the router
// itself rather than by a second model of its rules that can drift out of
// agreement with it.
//
// Single-cluster environments never scope at all at deploy time
// (ApplyOpts.ClusterScope stays nil, the whole stream applies), so every
// object is attributed to the one cluster. An environment that declares no
// cluster — host-only, compose-only — attributes to none, which is reported
// as such rather than guessed.
func attributeRenderedObjects(manifests string, groups []deploytarget.ServiceGroup, entities *KCLEntities) ([]renderedObject, []string) {
	clusters := envClusterOrder(groups, entities)
	scopes := envClusterScopes(groups, entities)

	docs := cluster.SplitManifestDocs(manifests)
	objects := make([]renderedObject, 0, len(docs))
	for _, doc := range docs {
		obj := renderedObject{Doc: doc}
		var meta renderedObjectMeta
		if err := yaml.Unmarshal([]byte(doc), &meta); err == nil {
			obj.Kind = meta.Kind
			obj.Name = meta.Metadata.Name
			obj.Namespace = meta.Metadata.Namespace
			obj.App = cluster.ManifestGroup(meta.Metadata.Labels)
		}
		obj.Clusters = clustersForDoc(doc, clusters, scopes)
		objects = append(objects, obj)
	}
	return objects, clusters
}

// envClusterOrder is every cluster the environment deploys to, sorted.
//
// Deterministic order is not cosmetic: this command is meant to be diffed
// (against a previous render, against a live cluster, in CI), and a set that
// came out of a map would reorder the per-cluster summary and every
// multi-cluster annotation run to run.
//
// Sorted rather than "main cluster first" on purpose. forge does have a
// notion of a main cluster — mainClusterForEntities, the FIRST cluster-shaped
// service in render order, which is what an operator or cronjob attributes to
// — but it is a resolution rule, not a claim about importance, and it does
// not survive contact with a host-mode environment: in control-plane's dev
// every big service runs on the host, so the first CLUSTER-shaped service is
// the lone cross-cluster exception (workspace-proxy on k3d-cp-daemon) and
// "main" names the cluster holding a third of the objects. Printing that
// first would editorialise, wrongly. Alphabetical says nothing it cannot
// back up. The fallback below still uses the rule, because for an
// environment with no deploy groups at all it is the only cluster fact
// there is.
func envClusterOrder(groups []deploytarget.ServiceGroup, entities *KCLEntities) []string {
	seen := map[string]bool{}
	var clusters []string
	for _, g := range groups {
		if g.ProviderID != "k8s-cluster" || g.Cluster == "" || seen[g.Cluster] {
			continue
		}
		seen[g.Cluster] = true
		clusters = append(clusters, g.Cluster)
	}
	if len(clusters) == 0 {
		if main := mainClusterForEntities(entities, groups); main != "" {
			return []string{main}
		}
		return nil
	}
	sort.Strings(clusters)
	return clusters
}

// envClusterScopes builds each cluster's GroupScope through the deploy
// path's clusterScopeForGroups, so the filter this command applies per
// document is byte-for-byte the filter the deploy applies to the stream.
// A nil entry means "no scoping" — the single-cluster case, where the whole
// stream applies.
func envClusterScopes(groups []deploytarget.ServiceGroup, entities *KCLEntities) map[string]*cluster.GroupScope {
	scopeFor := clusterScopeForGroups(groups, entities)
	scopes := map[string]*cluster.GroupScope{}
	for _, g := range groups {
		if g.ProviderID != "k8s-cluster" || g.Cluster == "" {
			continue
		}
		if _, done := scopes[g.Cluster]; done {
			continue
		}
		scopes[g.Cluster] = scopeFor(g)
	}
	return scopes
}

// clustersForDoc answers which of the env's clusters keep this document.
// One cluster (or none) needs no filtering — nothing is partitioned at
// deploy time either.
func clustersForDoc(doc string, clusters []string, scopes map[string]*cluster.GroupScope) []string {
	if len(clusters) <= 1 {
		return clusters
	}
	var lands []string
	for _, c := range clusters {
		scope := scopes[c]
		if scope == nil {
			// No scope for a declared cluster should not happen once the env
			// declares two; keeping the document is the same conservative
			// choice ScopeManifestsToGroup makes for anything it cannot
			// confirm belongs elsewhere.
			lands = append(lands, c)
			continue
		}
		if strings.TrimSpace(cluster.ScopeManifestsToGroup(doc, *scope)) != "" {
			lands = append(lands, c)
		}
	}
	return lands
}

// filterRenderedObjects narrows the printed set. Filters compose (AND), and
// each is exact rather than fuzzy: a substring match on --name would quietly
// widen an audit that is about to delete something.
func filterRenderedObjects(objects []renderedObject, opts envRenderOptions) []renderedObject {
	kinds := map[string]bool{}
	for _, k := range opts.kinds {
		if k = strings.TrimSpace(k); k != "" {
			kinds[strings.ToLower(k)] = true
		}
	}
	out := make([]renderedObject, 0, len(objects))
	for _, o := range objects {
		if opts.cluster != "" && !containsString(o.Clusters, opts.cluster) {
			continue
		}
		if len(kinds) > 0 && !kinds[strings.ToLower(o.Kind)] {
			continue
		}
		if opts.name != "" && o.Name != opts.name {
			continue
		}
		out = append(out, o)
	}
	return out
}

// writeRenderedStream prints the documents as a `---`-separated YAML stream,
// each preceded by a comment naming the cluster(s) it lands on.
//
// A comment is the right carrier for the attribution: it is legal YAML that
// every consumer ignores, so the stream still pipes into `kubectl apply -f -`
// or `kubectl diff -f -` unchanged, and the fact a reader most needs is
// attached to the object rather than to a section header they have to scroll
// back to.
func writeRenderedStream(w io.Writer, objects []renderedObject) error {
	for i, o := range objects {
		if i > 0 {
			if _, err := fmt.Fprintln(w, "---"); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(w, "# cluster: %s\n", describeClusters(o.Clusters)); err != nil {
			return err
		}
		if o.Chart != "" {
			if _, err := fmt.Fprintf(w, "# source: %s\n", chartSourceLabel(o.Chart)); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintln(w, o.Doc); err != nil {
			return err
		}
	}
	return nil
}

// writeRenderedTable prints one line per object, in render order (which is
// apply order). The inventory view: what an audit reads before it decides
// anything.
//
// APP is the object's `app.kubernetes.io/name` label — the deploy GROUP, and
// the same key `forge env deploy --target` selects on. It earns a column
// because it is the OWNERSHIP fact routing is decided by, and because it is
// the one an audit otherwise guesses: an object with no app is env-shared
// and belongs to no service (shown as a dash), which is exactly the class
// that gets replicated to every cluster.
func writeRenderedTable(w io.Writer, objects []renderedObject) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "CLUSTER\tKIND\tNAMESPACE\tNAME\tAPP")
	for _, o := range objects {
		app := orDash(o.App)
		if o.Chart != "" {
			// A chart document's app label IS the chart name (stampAppLabel
			// forces it), so the column would not distinguish it from a KCL
			// service of the same name. Say where it came from.
			app = o.App + " (" + chartSourceLabel(o.Chart) + ")"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n",
			describeClusters(o.Clusters), orDash(o.Kind), orDash(o.Namespace), orDash(o.Name), app)
	}
	return tw.Flush()
}

// writeRenderedCounts is --count: per cluster, how many objects land there
// and how many of each kind — ON STDOUT, so it pipes. The stderr summary has
// had per-cluster totals all along, but stderr is the channel a script throws
// away, and "how many objects does prod-daemon get" was being answered with
// `forge env shape --json | jq`.
//
// An object that lands on several clusters is counted on each, and the TOTAL
// line counts it once, so the column sums can exceed it — said on the line.
func writeRenderedCounts(w io.Writer, clusters []string, objects []renderedObject) error {
	type tally struct {
		total int
		kinds map[string]int
	}
	by := map[string]*tally{}
	get := func(c string) *tally {
		if by[c] == nil {
			by[c] = &tally{kinds: map[string]int{}}
		}
		return by[c]
	}
	order := append([]string(nil), clusters...)
	for _, o := range objects {
		cs := o.Clusters
		if len(cs) == 0 {
			cs = []string{""}
		}
		for _, c := range cs {
			if _, seen := by[c]; !seen && !containsString(order, c) {
				order = append(order, c)
			}
			t := get(c)
			t.total++
			t.kinds[orDash(o.Kind)]++
		}
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "CLUSTER\tOBJECTS\tBY KIND")
	for _, c := range order {
		t := get(c)
		kinds := make([]string, 0, len(t.kinds))
		for k := range t.kinds {
			kinds = append(kinds, k)
		}
		sort.Strings(kinds)
		parts := make([]string, 0, len(kinds))
		for _, k := range kinds {
			parts = append(parts, fmt.Sprintf("%s=%d", k, t.kinds[k]))
		}
		name := c
		if name == "" {
			name = "(no cluster)"
		}
		fmt.Fprintf(tw, "%s\t%d\t%s\n", name, t.total, strings.Join(parts, " "))
	}
	fmt.Fprintf(tw, "TOTAL\t%d\t(an object on several clusters is counted once here, and on each above)\n", len(objects))
	return tw.Flush()
}

// writeRenderSummary states, on stderr, what was rendered and from what —
// the provenance a reader needs to trust the stream on stdout, kept off
// stdout so the stream stays pipeable.
//
// Per-cluster counts can sum to MORE than the total: an unattributed
// env-level resource is applied to every cluster, and is counted for each.
// The line says so rather than leaving a reader to find the discrepancy.
// renderProvenance is where a render came from: the env and its main.k, the
// image tag and what resolved it, the namespace, and the release the env is
// promoted to (empty when it is not). Grouped into one value because they are
// one fact — the answer to "what produced this stream" — and because passing
// six strings positionally invites a silent swap of two of them.
type renderProvenance struct {
	envName      string
	mainK        string
	tagSource    string
	imageTag     string
	boundRelease string
	namespace    string
}

func writeRenderSummary(w io.Writer, p renderProvenance, clusters []string, objects []renderedObject, total int) {
	envName, mainK := p.envName, p.mainK
	tagSource, imageTag := p.tagSource, p.imageTag
	boundRelease, namespace := p.boundRelease, p.namespace

	fmt.Fprintf(w, "\n[render] %s — %d object(s)", envName, len(objects))
	if len(objects) != total {
		fmt.Fprintf(w, " of %d rendered", total)
	}
	fmt.Fprintf(w, "\n[render]   source:    %s\n", mainK)
	fmt.Fprintf(w, "[render]   namespace: %s\n", namespace)
	if imageTag != "" {
		fmt.Fprintf(w, "[render]   image tag: %s  (source: %s)\n", imageTag, tagSource)
	} else {
		fmt.Fprintf(w, "[render]   image tag: %s\n", tagSource)
	}
	if boundRelease != "" {
		fmt.Fprintf(w, "[render]   release:   %s  (env is promoted to it — image digests pinned)\n", boundRelease)
	}
	if len(clusters) == 0 {
		fmt.Fprintf(w, "[render]   clusters:  none declared (host-only / compose environment)\n")
		return
	}
	counts := map[string]int{}
	replicated := 0
	for _, o := range objects {
		if len(o.Clusters) > 1 {
			replicated++
		}
		for _, c := range o.Clusters {
			counts[c]++
		}
	}
	for _, c := range clusters {
		fmt.Fprintf(w, "[render]   cluster:   %-24s %d object(s)\n", c, counts[c])
	}
	if replicated > 0 {
		fmt.Fprintf(w, "[render]   (%d object(s) land on more than one cluster and are counted for each)\n", replicated)
	}
}

// writeOverridesSummary reports which Bundle.overrides landed, key → object.
//
// It prints the RESOLVED object next to the key the author wrote, because an
// override key may be partial (`Deployment/api` with no namespace or cluster)
// and the mistake worth catching is a key that matched something other than
// what its author pictured. A silent success would make that invisible —
// forge refuses an AMBIGUOUS key, but a key with exactly one match in a
// single-namespace env is unambiguous and still worth showing.
func writeOverridesSummary(w io.Writer, applied []cluster.AppliedOverride) {
	if len(applied) == 0 {
		return
	}
	fmt.Fprintf(w, "[render]   overrides applied: %d\n", len(applied))
	for _, a := range applied {
		fmt.Fprintf(w, "[render]     %-36s → %s\n", a.Key, a.Object())
	}
}

// describeClusters renders a document's landing sites for humans. The
// no-cluster case is spelled out rather than blank: an empty column in an
// audit reads as "nothing here", and the truth is "this environment declares
// no cluster at all".
func describeClusters(clusters []string) string {
	if len(clusters) == 0 {
		return "(none declared)"
	}
	return strings.Join(clusters, ", ")
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// pinFile snapshots path's bytes, mode and mtime, and returns a revert that
// puts all three back — but only if something actually changed them.
//
// Two departures from the unconditional restore forge's `env up` path uses,
// both for the same reason: this command REPORTS every file that changed on
// disk while rendering, so forge's own restore must not appear in that
// report. A restore that rewrote the file either way would list it as
// touched; one that rewrote it without replacing the mtime would list it as
// rewritten. Both train a reader to ignore exactly the signal the report
// exists to carry.
//
// Returned funcs are idempotent — the first call reverts, later ones observe
// the reverted content and do nothing — so a caller may both defer it and
// call it early.
func pinFile(path string) func() {
	before, rerr := os.ReadFile(path)
	info, serr := os.Stat(path)
	existed := rerr == nil && serr == nil
	return func() {
		after, aerr := os.ReadFile(path)
		switch {
		case existed && aerr == nil && !bytes.Equal(before, after):
			if werr := atomicfile.WriteFile(path, before, info.Mode().Perm()); werr == nil {
				_ = os.Chtimes(path, time.Now(), info.ModTime())
			}
		case !existed && aerr == nil:
			_ = os.Remove(path)
		}
	}
}

// ── write detection ─────────────────────────────────────────────────────
//
// forge cannot make a project's KCL stop writing files. `file.write` is a
// KCL builtin evaluated inside the embedded runtime, which exposes no
// read-only mode, and the ways to impose one from outside — render from a
// copy of the tree, sandbox the process — are either expensive (a project
// tree is arbitrarily large) or unportable (per-OS filesystem sandboxing).
// A symlink farm does not help: a write follows the symlink and truncates
// the original.
//
// So this is evidence instead of a promise. Stat every file under the
// project before and after the render and report what moved. The bracket
// holds the project's generate lock as a reader (observeGenerateLock), so a
// concurrent `forge generate` or `forge scaffold` — the forge processes that
// write this tree — finishes before the first scan or waits until after the
// second; its writes (and its transient .forge-tmp-* files) are never reported
// as the render's. It is honest about its remaining limits: it cannot
// attribute a change to the render (any OTHER process writing in the same
// tree also shows up), and it reads
// size and modification time rather than content, because hashing a real
// project tree costs an order of magnitude more than the render it is
// watching (measured on a 47k-file repo: 0.3s to stat, 7s to hash).

// renderFileStamp is the per-file evidence: enough to see a write, cheap
// enough to collect twice around every render.
type renderFileStamp struct {
	size  int64
	mtime time.Time
}

// renderTreeChange is one file that moved during the render.
type renderTreeChange struct {
	path string
	how  string // "created" | "removed" | "rewritten" | "modified"
	from int64
	to   int64
}

// renderWriteScan holds the before-picture and answers what changed.
type renderWriteScan struct {
	root    string
	enabled bool
	before  map[string]renderFileStamp
	scanned int
	err     error
	// after is memoised so report() and the --fail-on-write verdict cannot
	// disagree about what happened (and so a second walk is not paid for).
	after   []renderTreeChange
	settled bool
	// unlock releases the generate lock held across the bracket; nil once
	// released. lockErr says why the bracket ran without it.
	unlock  func()
	lockErr error
}

// renderScanSkipDirs are directories excluded from the walk because Forge,
// Git or Next.js writes runtime or build output there independently of a render:
//
//   - .git — object churn from any concurrent git command, never a render
//     target.
//
//   - .forge/logs — the per-process log files forge's own dev loop appends
//     to continuously; on a machine with a stack up they change during ANY
//     command, and listing them would bury the one line that matters.
//
//   - .forge/hostinfra — the runtime and data of forge's own host-run
//     infrastructure (forge.HostInfra: postgres, the dev IdP). `forge env up`
//     extracts those binaries and starts those servers CONCURRENTLY with
//     the build's render, so a live postgres rewriting its WAL — or a first
//     run unpacking its runtime — landed in the report as files "the render
//     wrote", and refused the bundle on every fresh project's first
//     `env up`. No render writes here; forge's own supervisor does.
//
//   - .forge/state/compose-owned — Forge's local container ownership records,
//     published by the Compose phase while the build renders its shape.
//
//   - .next — Next.js build and dev-server output, including the route cache
//     and manifests written by a simultaneous frontend build.
//
// Source and configuration, including generated code, vendored trees and
// node_modules, are still scanned. The check is evidence about the files
// it scans, since KCL can write to any path.
var renderScanSkipDirs = map[string]bool{
	".git":                       true,
	".forge/logs":                true,
	".forge/hostinfra":           true,
	".forge/state/compose-owned": true,
	".next":                      true,
}

// renderScanSkipFiles are file names the desktop shell writes into any
// directory a person browses: Finder's .DS_Store, Explorer's Thumbs.db and
// desktop.ini. Opening deploy/ in Finder while a render runs rewrote
// deploy/.DS_Store, and the report blamed KCL for it. No module writes these
// names, so listing them only teaches the reader to ignore the report.
// AppleDouble files (._<name>, written beside each file on non-Apple
// volumes) are skipped by their prefix in isOSMetadataFile.
var renderScanSkipFiles = map[string]bool{
	".DS_Store":   true,
	"Thumbs.db":   true,
	"desktop.ini": true,
}

// isOSMetadataFile reports whether name is one the operating system's file
// browser writes on its own (renderScanSkipFiles, or an AppleDouble ._ file).
func isOSMetadataFile(name string) bool {
	return renderScanSkipFiles[name] || strings.HasPrefix(name, "._")
}

func newRenderWriteScan(root string, disabled bool) *renderWriteScan {
	s := &renderWriteScan{root: root, enabled: !disabled}
	if !s.enabled {
		return s
	}
	// Taken BEFORE the first scan and released after the second (changes):
	// a generate running when the render starts finishes first, and one
	// started during the render waits for the verdict.
	s.unlock, s.lockErr = observeGenerateLock(root)
	s.before, s.scanned, s.err = scanRenderTree(root)
	return s
}

// releaseLock ends the bracket's hold on the generate lock. Idempotent.
func (s *renderWriteScan) releaseLock() {
	if s.unlock != nil {
		s.unlock()
		s.unlock = nil
	}
}

// changes walks the tree a second time and diffs it against the before
// picture, then releases the generate lock. Memoised: the first call settles
// the verdict.
func (s *renderWriteScan) changes() []renderTreeChange {
	if !s.enabled || s.settled {
		return s.after
	}
	s.settled = true
	defer s.releaseLock()
	if s.err != nil {
		return nil
	}
	after, _, err := scanRenderTree(s.root)
	if err != nil {
		s.err = err
		return nil
	}
	s.after = diffRenderTrees(s.before, after)
	return s.after
}

// report states the outcome on stderr — always, including the clean case.
// "No files changed" is the claim a read-only auditor came for, and a check
// that only speaks when it fails cannot be distinguished from one that was
// never run.
func (s *renderWriteScan) report(w io.Writer, envName string) {
	defer s.releaseLock()
	if !s.enabled {
		fmt.Fprintln(w, "[render] write check skipped (--no-write-check): forge cannot say whether this render wrote files")
		return
	}
	if s.err != nil {
		fmt.Fprintf(w, "[render] write check unavailable (%v): forge cannot say whether this render wrote files\n", s.err)
		return
	}
	changes := s.changes()
	if len(changes) == 0 {
		if !cloud.ClaimableActive() {
			fmt.Fprintf(w, "[render] wrote nothing: %d path(s) unchanged across the render\n", s.scanned)
		}
		return
	}
	fmt.Fprintf(w, "[render] NOT side-effect-free — %d file(s) changed while rendering %q:\n", len(changes), envName)
	for _, c := range changes {
		switch c.how {
		case "rewritten":
			fmt.Fprintf(w, "[render]   %s  rewritten (%d bytes, size unchanged)\n", c.path, c.to)
		case "modified":
			fmt.Fprintf(w, "[render]   %s  modified (%d -> %d bytes)\n", c.path, c.from, c.to)
		case "created":
			fmt.Fprintf(w, "[render]   %s  created (%d bytes)\n", c.path, c.to)
		case "removed":
			fmt.Fprintf(w, "[render]   %s  removed (was %d bytes)\n", c.path, c.from)
		}
	}
	fmt.Fprintln(w, "[render] These changes may come from KCL file.write or from another process writing to the checkout.")
	fmt.Fprintln(w, "[render] Caveats: size and mtime are compared, not content, so a rewrite may be byte-identical;")
	fmt.Fprintln(w, "[render] .git/, .forge/logs/, .forge/hostinfra/, Compose state, .next/ and file-browser metadata (.DS_Store, Thumbs.db, desktop.ini, ._*) are not scanned.")
	if s.lockErr == nil {
		fmt.Fprintln(w, "[render] Concurrent forge generate and scaffold writes are excluded by the generate lock.")
	}
	if s.lockErr != nil {
		fmt.Fprintf(w, "[render] This render could not take the project's generate lock (%v), so a concurrent forge generate or scaffold may also appear above.\n", s.lockErr)
	}
}

// scanRenderTree stats every regular file under root, keyed by root-relative
// path. Symlinks are recorded by their own metadata and never followed —
// following would make a link into a repo-external tree look like part of
// this project.
func scanRenderTree(root string) (map[string]renderFileStamp, int, error) {
	stamps := map[string]renderFileStamp{}
	err := dirpath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// An unreadable subtree is not a reason to abandon the scan; the
			// rest of the tree is still evidence.
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return nil
		}
		if d.IsDir() {
			if rel != "." && renderScanSkipDirs[filepath.ToSlash(rel)] {
				return fs.SkipDir
			}
			if renderScanSkipDirs[d.Name()] {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || isOSMetadataFile(d.Name()) {
			return nil
		}
		// Compose also records its rendered config hash as compose-<env>-<service>.json.
		if filepath.ToSlash(filepath.Dir(rel)) == ".forge/state" &&
			strings.HasPrefix(d.Name(), "compose-") && strings.HasSuffix(d.Name(), ".json") {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		stamps[filepath.ToSlash(rel)] = renderFileStamp{size: info.Size(), mtime: info.ModTime()}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return stamps, len(stamps), nil
}

// diffRenderTrees reports the files that differ between two stat snapshots,
// sorted by path so the report is stable and diffable.
//
// "rewritten" (same size, later mtime) is kept distinct from "modified"
// (size changed) because it is the shape a deterministic generator produces
// — control-plane's nats.conf is rewritten byte-identically on every render
// — and collapsing the two would make a harmless regeneration look like a
// content change.
func diffRenderTrees(before, after map[string]renderFileStamp) []renderTreeChange {
	var changes []renderTreeChange
	for path, a := range after {
		b, existed := before[path]
		switch {
		case !existed:
			changes = append(changes, renderTreeChange{path: path, how: "created", to: a.size})
		case a.size != b.size:
			changes = append(changes, renderTreeChange{path: path, how: "modified", from: b.size, to: a.size})
		case !a.mtime.Equal(b.mtime):
			changes = append(changes, renderTreeChange{path: path, how: "rewritten", from: b.size, to: a.size})
		}
	}
	for path, b := range before {
		if _, still := after[path]; !still {
			changes = append(changes, renderTreeChange{path: path, how: "removed", from: b.size})
		}
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].path < changes[j].path })
	return changes
}

// reportDeclinedWrites names the files the env's KCL generates through
// fp.write_file that this render deliberately did NOT write. A render is a
// read: those files are materialized by `forge env up` (and an applying
// `forge env deploy` of a local env), so a reader auditing "what would this
// env do" learns about them here rather than finding them silently absent.
func reportDeclinedWrites(w io.Writer, paths []string) {
	if len(paths) == 0 {
		return
	}
	seen := map[string]bool{}
	var uniq []string
	for _, p := range paths {
		if !seen[p] {
			seen[p] = true
			uniq = append(uniq, p)
		}
	}
	sort.Strings(uniq)
	fmt.Fprintf(w, "[render] %d generated file(s) not written — `forge env up` materializes them:\n", len(uniq))
	for _, p := range uniq {
		fmt.Fprintf(w, "[render]   %s\n", p)
	}
}

// writeHostedAndHostSummary reports the two parts of an env that are NOT in
// the applied stream above, so `forge env render` shows the whole env:
//
//   - the forge.dev Workload CRs (and StaticSite / ManagedDatabase specs) the
//     env PUBLISHES to its control plane, each admitted — or refused, with
//     the deploy path's own words — by deploytarget.PreflightHosted, which is
//     Workload.Validate(ProfileRestricted) per workload plus a restricted
//     render of the set;
//   - the argv each HOST workload runs, as hostlaunch.BuildCmd derives it.
func writeHostedAndHostSummary(w io.Writer, envName string, e *KCLEntities) {
	if e == nil {
		return
	}
	// Last, after both sections: which frontends serve fixtures in this env.
	defer writeFixturesSummary(w, e)
	if e.HasHosted() {
		fmt.Fprintf(w, "\nhosted (published to the control plane, not applied):\n")
		hosted, err := buildHostedGroup(envName, e)
		if err == nil && hosted != nil {
			// Only the push base: a third-party image previews at the
			// mirror address its release will pin.
			hosted.Hosted = &deploytarget.HostedTarget{PushBase: platformPushBase(e)}
		}
		if err != nil {
			fmt.Fprintf(w, "  refused: %v\n", err)
		} else if items, perr := deploytarget.PreflightHosted(*hosted); perr != nil {
			fmt.Fprintf(w, "  refused: %v\n", perr)
		} else {
			for _, it := range items {
				switch {
				case it.Workload != nil:
					// Name and kind only: the stream on stdout already
					// carries each record in full, and repeating it here as
					// JSON printed every hosted workload twice.
					fmt.Fprintf(w, "  %s (%s)\n", it.Name, it.Workload.EffectiveKind())
				default:
					fmt.Fprintf(w, "  %s (%s)\n", it.Name, it.Tier)
				}
			}
		}
	}
	hosts := e.WorkloadsOn(RuntimeHost)
	if len(hosts) == 0 {
		return
	}
	fmt.Fprintf(w, "\nhost (run on this machine by `forge env up`):\n")
	for _, h := range hosts {
		// With the dev-loop -ldflags env up adds, judged against this shell
		// and the workload's declared env (FORGE_DEV_DWARF, GOFLAGS).
		spec := withDevLinkFlags(hostRunnerSpec(h), hostlaunch.LayerHostEnv(os.Environ(), nil, nil, h.HostEnv()))
		cmd, err := hostlaunch.BuildCmd(context.Background(), h.Name, spec)
		if err != nil {
			fmt.Fprintf(w, "  %s: %v\n", h.Name, err)
			continue
		}
		// The project root is every host process's default directory, so
		// only a declared working_dir elsewhere is worth naming.
		dir := ""
		if cmd.Dir != "" && cmd.Dir != projectDirForKCL() {
			dir = "  (in " + cmd.Dir + ")"
		}
		// air's argv is its config's: name the declared flags it builds with.
		if env, _ := hostlaunch.WithGoBuildFlags(spec, nil); len(env) > 0 {
			dir += "  (" + env[0] + ")"
		}
		fmt.Fprintf(w, "  %s (%s): %s%s\n", h.Name, h.Kind, strings.Join(cmd.Args, " "), dir)
	}
}

// attributeWithHosted attributes the stream and adds the hosted tier records to the rendered stream under
// the hosted tree. It is the same function the bundle's shape projection
// calls (hostedBundleObjects), so the render a human reads and the bundle a
// deploy ships cannot disagree. A --target selection renders no hosted part.
//
// hostedTotal is how many hosted records the env declares, whether or not the
// selection printed them, so the summary's "N of M rendered" counts them.
func attributeWithHosted(ctx context.Context, projectDir, manifests string, groups []deploytarget.ServiceGroup, entities *KCLEntities,
	envName string, opts envRenderOptions,
) (objects []renderedObject, clusters []string, hostedTotal int, err error) {
	objects, clusters = attributeRenderedObjects(manifests, groups, entities)
	hosted, _, err := hostedBundleObjects(ctx, projectDir, envName, entities)
	if err != nil {
		return nil, nil, 0, err
	}
	if len(opts.targets) == 0 && len(hosted) > 0 {
		objects = append(objects, hosted...)
		clusters = mergeClusters(clusters, []string{release.BundleHostedCluster})
	}
	return objects, clusters, len(hosted), nil
}
