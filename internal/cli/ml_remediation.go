package cli

// `forge ml remediation plan`: the read-only dry run of ML remediation
// (docs/proposals/ml-remediation.md, §4.2). It reads the env's declared
// forge.Remediation policy (output.ml_remediation) — or the defaults when the
// env declares none — reads the cluster's nodes and pods through the user's
// own kube context, and prints what pkg/mlremediate.Plan would do now: the
// same planner the control plane and the executor run, so the ids match.
// It never writes to the cluster and calls no control plane.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/mlcollect"
	"github.com/reliant-labs/forge/internal/mldiscover"
	"github.com/reliant-labs/forge/pkg/mlremediate"
)

// MLRemediationPlanSchema is the apiVersion of `forge ml remediation plan
// --json`.
const MLRemediationPlanSchema = "forge.dev/ml-remediation-plan/v1"

// MLRemediationPlanDocument is what `forge ml remediation plan --json`
// prints. Keys are only ever added.
type MLRemediationPlanDocument struct {
	// Schema is forge.dev/ml-remediation-plan/v1.
	Schema string `json:"schema"`
	// Env is the env whose policy was read, "" with --context alone.
	Env string `json:"env"`
	// Context is the kube context read.
	Context string `json:"context"`
	// PolicySource is "env" (the env's forge.Remediation) or "default"
	// (mlremediate.DefaultPolicy: the env declares none for this context).
	PolicySource string `json:"policy_source"`
	// Policy is the forge.dev/ml-remediation/v1 document planned with.
	Policy mlremediate.Policy `json:"policy"`
	// ReadAt is when the cluster was read.
	ReadAt time.Time `json:"read_at"`
	// NodesRead and PodsRead count what was read.
	NodesRead int `json:"nodes_read"`
	PodsRead  int `json:"pods_read"`
	// Proposed counts the actions in state proposed (exit 1 when > 0).
	Proposed int `json:"proposed"`
	// The plan: cluster, mode, policy_digest, actions, nodes, not_selected,
	// notes (pkg/mlremediate.Result).
	mlremediate.Result
	// Warnings say what was not read or applied.
	Warnings []string `json:"warnings"`
}

const (
	policySourceEnv     = "env"
	policySourceDefault = "default"
)

type mlRemediationPlanOptions struct {
	env         string
	kubeContext string
	jsonOut     bool
	projectDir  string
	stdout      io.Writer

	// Steps; nil is the real one.
	render func(ctx context.Context, projectDir, env string) ([]byte, error)
	read   func(ctx context.Context, kubeContext string) (mlRemediationCluster, error)
	now    func() time.Time
}

// mlRemediationCluster is the read: the context it went through and the
// planner's input.
type mlRemediationCluster struct {
	Context string
	Nodes   []mlremediate.Node
	Pods    []mlremediate.Pod
}

func newMLRemediationCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remediation",
		Short: "ML remediation: plan what a forge.Remediation policy would do to a cluster now (read-only)",
	}
	cmd.AddCommand(newMLRemediationPlanCmd())
	return cmdutil.StrictGroup(cmd)
}

func newMLRemediationPlanCmd() *cobra.Command {
	o := mlRemediationPlanOptions{}
	cmd := &cobra.Command{
		Use:   "plan [<env>]",
		Short: "Dry run: read a cluster read-only and print the remediations (cordon, replace, resume) its policy would take now",
		Long: `Plan ML remediation for a cluster, read-only: the dry run of
docs/proposals/ml-remediation.md (section 4.2).

It reads the env's declared forge.Remediation policy (the render's
output.ml_remediation entry whose cluster is the kube context), reads the
cluster's nodes and pods through your own kube context, and prints what the
planner (pkg/mlremediate, the same one the control plane runs) would do now:

  gpu_error  a node condition in gpu_conditions is True (default GPUProblem,
             NvidiaXid*), EKS's AcceleratedHardwareReady is False, or
             allocatable accelerators fell below capacity
  node_lost  the node's Ready condition is False or Unknown

and, per faulty node: cordon_node (never the last schedulable node of a pool,
never past max_cordoned), and for each selected run on it (a JobSet by its
UID and restart attempt, or an Indexed Job) replace and resume. Each action
carries the kubectl commands a person would run (with an explicit --context)
and the Kubernetes permissions an executor would need. Suppressed actions say why.

When the env declares no forge.Remediation for the context (or with --context
alone, outside a project or when the env does not render) it plans with the
defaults and says so.

It never writes to the cluster (get/list only, nodes and pods) and calls no
control plane: control-plane findings (Xid signals) are not read in this
release, so only what the cluster itself shows triggers.

  --context  the kube context to read (default: the env's only declared
             remediation cluster, else the kubeconfig's current-context)
  --json     print the forge.dev/ml-remediation-plan/v1 document: schema, env,
             context, policy_source (env|default), policy, read_at,
             nodes_read, pods_read, proposed, cluster, mode, policy_digest,
             actions[] {id, on, do, subject, run, pods, state, suppression,
             reason, approve, evidence, commands, needs}, nodes[] {name, pool,
             triggers, evidence, cordoned_by}, not_selected[], notes[],
             warnings[]. Keys are only ever added.

Exit codes: 0 nothing to do; 1 actions proposed (or bad input: a flag, an
invalid policy); 2 the cluster could not be read.

Examples:
  forge ml remediation plan prod
  forge ml remediation plan prod --context gke_acme_h100 --json
  forge ml remediation plan --context k3d-dev`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				o.env = args[0]
			}
			root, err := cmdutil.FindProjectRoot()
			if err != nil {
				return err
			}
			o.projectDir = root
			o.stdout = cmd.OutOrStdout()
			return runMLRemediationPlan(cmd.Context(), o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.kubeContext, "context", "", "kube context to read (default: the env's declared remediation cluster, else the current-context)")
	f.BoolVar(&o.jsonOut, "json", false, "print the forge.dev/ml-remediation-plan/v1 document on stdout and nothing else")
	return cmd
}

func runMLRemediationPlan(ctx context.Context, o mlRemediationPlanOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if o.render == nil {
		o.render = mlEnvRender
	}
	if o.read == nil {
		o.read = mlRemediationRead
	}
	if o.now == nil {
		o.now = time.Now
	}
	if o.env == "" && o.kubeContext == "" {
		return errors.New("name an env (forge ml remediation plan <env>) or a kube context (--context <ctx>)")
	}
	if o.env != "" && !mlEnvName.MatchString(o.env) {
		return fmt.Errorf("%q is not an env name", o.env)
	}
	doc := MLRemediationPlanDocument{Schema: MLRemediationPlanSchema, Env: o.env, Warnings: []string{}}

	var policies []mlremediate.Policy
	if o.env != "" {
		ps, note := mlEnvRemediation(ctx, o.render, o.projectDir, o.env)
		if note != "" {
			if o.kubeContext == "" {
				return fmt.Errorf("%s; name the cluster with --context to plan with the defaults", note)
			}
			doc.Warnings = append(doc.Warnings, note)
		}
		policies = ps
	}
	kubeContext := o.kubeContext
	if kubeContext == "" && len(policies) == 1 {
		kubeContext = policies[0].Cluster
	}

	cl, err := o.read(ctx, kubeContext)
	if err != nil {
		return undeterminedf("forge ml remediation plan: %v", err)
	}
	doc.Context = cl.Context
	doc.NodesRead, doc.PodsRead = len(cl.Nodes), len(cl.Pods)
	doc.ReadAt = o.now().UTC()

	doc.Policy, doc.PolicySource = mlremediate.DefaultPolicy(cl.Context), policySourceDefault
	for _, p := range policies {
		if p.Cluster == cl.Context {
			doc.Policy, doc.PolicySource = p, policySourceEnv
		}
	}
	if doc.PolicySource == policySourceDefault {
		doc.Warnings = append(doc.Warnings, fmt.Sprintf("no forge.Remediation declared for %s; planning with the defaults", cl.Context))
	}
	if err := doc.Policy.Validate(); err != nil {
		return fmt.Errorf("the env's forge.Remediation for %s is not valid: %w", cl.Context, err)
	}

	doc.Result = mlremediate.Plan(mlremediate.Input{Policy: doc.Policy, Now: doc.ReadAt, Nodes: cl.Nodes, Pods: cl.Pods})
	doc.Proposed = doc.Result.Proposed()

	if o.jsonOut {
		enc := json.NewEncoder(o.stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(doc); err != nil {
			return err
		}
	} else {
		writeMLRemediationPlanHuman(o.stdout, doc)
	}
	if doc.Proposed > 0 {
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%d remediation action(s) proposed for %s", doc.Proposed, cl.Context), verdict: true}
	}
	return nil
}

// mlEnvRemediation reads the env's output.ml_remediation policies. Best
// effort: a note says why there are none when the env could not be read.
// An env that renders without the key declares none (no note).
func mlEnvRemediation(ctx context.Context, render func(context.Context, string, string) ([]byte, error), projectDir, env string) ([]mlremediate.Policy, string) {
	if projectDir == "" {
		return nil, fmt.Sprintf("env %s needs a forge project (no forge.yaml here or above)", env)
	}
	mainK := filepath.Join(projectDir, "deploy", "kcl", env, "main.k")
	if !envHasDeclaration(projectDir, env, mainK) {
		return nil, fmt.Sprintf("env %s has no declaration (%s)", env, displayMLPath(mainK))
	}
	raw, err := render(ctx, projectDir, env)
	if err != nil {
		return nil, fmt.Sprintf("env %s did not render: %v", env, err)
	}
	var wrapper map[string]json.RawMessage
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		return nil, fmt.Sprintf("env %s's render is not JSON: %v", env, err)
	}
	if inner, ok := wrapper["output"]; ok && len(inner) > 0 {
		wrapper = nil
		if err := json.Unmarshal(inner, &wrapper); err != nil {
			return nil, fmt.Sprintf("env %s's render output is not an object: %v", env, err)
		}
	}
	var ps []mlremediate.Policy
	if r, ok := wrapper["ml_remediation"]; ok {
		if err := json.Unmarshal(r, &ps); err != nil {
			return nil, fmt.Sprintf("env %s's ml_remediation did not parse: %v", env, err)
		}
	}
	return ps, ""
}

// mlRemediationRead reads the cluster through the user's kube context.
func mlRemediationRead(ctx context.Context, kubeContext string) (mlRemediationCluster, error) {
	cfg, name, err := mlcollect.RESTConfig(kubeContext)
	if err != nil {
		return mlRemediationCluster{}, err
	}
	cfg.UserAgent = "forge-ml-remediation-plan"
	kube, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return mlRemediationCluster{}, err
	}
	cl, err := readMLRemediationCluster(ctx, kube)
	cl.Context = name
	return cl, err
}

// readMLRemediationCluster lists nodes and the pods not yet terminated,
// paged; it only ever lists.
func readMLRemediationCluster(ctx context.Context, kube kubernetes.Interface) (mlRemediationCluster, error) {
	var cl mlRemediationCluster
	opts := metav1.ListOptions{Limit: 500}
	for {
		l, err := kube.CoreV1().Nodes().List(ctx, opts)
		if err != nil {
			return cl, fmt.Errorf("list nodes: %w", err)
		}
		for i := range l.Items {
			cl.Nodes = append(cl.Nodes, remediationNode(&l.Items[i]))
		}
		if opts.Continue = l.Continue; opts.Continue == "" {
			break
		}
	}
	opts = metav1.ListOptions{Limit: 500, FieldSelector: "status.phase!=Succeeded,status.phase!=Failed"}
	for {
		l, err := kube.CoreV1().Pods(metav1.NamespaceAll).List(ctx, opts)
		if err != nil {
			return cl, fmt.Errorf("list pods: %w", err)
		}
		for i := range l.Items {
			if l.Items[i].Spec.NodeName != "" {
				cl.Pods = append(cl.Pods, remediationPod(&l.Items[i]))
			}
		}
		if opts.Continue = l.Continue; opts.Continue == "" {
			break
		}
	}
	return cl, nil
}

func remediationNode(n *corev1.Node) mlremediate.Node {
	out := mlremediate.Node{Name: n.Name, Labels: n.Labels, Unschedulable: n.Spec.Unschedulable,
		Remediation: n.Annotations[mlremediate.AnnotationRemediation]}
	for _, c := range n.Status.Conditions {
		out.Conditions = append(out.Conditions, mlremediate.Condition{
			Type: string(c.Type), Status: string(c.Status), Reason: c.Reason, Since: c.LastTransitionTime.Time})
	}
	if acc, ok := mldiscover.NodeAcceleratorOf(n); ok && acc.DetectedBy == mldiscover.DetectedByResource {
		out.AcceleratorResource, out.Capacity, out.Allocatable = acc.Resource, acc.Capacity, acc.Allocatable
	}
	return out
}

func remediationPod(p *corev1.Pod) mlremediate.Pod {
	out := mlremediate.Pod{Namespace: p.Namespace, Name: p.Name, UID: string(p.UID), Node: p.Spec.NodeName,
		Phase: string(p.Status.Phase), Labels: p.Labels}
	for _, o := range p.OwnerReferences {
		out.Owners = append(out.Owners, mlremediate.Owner{Kind: o.Kind, Name: o.Name, UID: string(o.UID)})
	}
	return out
}

func writeMLRemediationPlanHuman(w io.Writer, doc MLRemediationPlanDocument) {
	fmt.Fprintf(w, "Remediation plan for %s (mode %s, policy %s, digest %.12s)\n", doc.Context, doc.Mode, doc.PolicySource, doc.PolicyDigest)
	fmt.Fprintf(w, "Read %d nodes and %d pods at %s; nothing was changed.\n", doc.NodesRead, doc.PodsRead, doc.ReadAt.Format(time.RFC3339))
	for _, s := range doc.Warnings {
		fmt.Fprintf(w, "! %s\n", s)
	}
	for _, s := range doc.Notes {
		fmt.Fprintf(w, "- %s\n", s)
	}
	if len(doc.Nodes) == 0 {
		fmt.Fprintln(w, "\nNo node shows a GPU fault or is lost: nothing to do.")
		return
	}
	fmt.Fprintln(w, "\nFaulty nodes:")
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  NODE\tPOOL\tTRIGGERS\tCORDONED BY\tEVIDENCE")
	for _, n := range doc.Nodes {
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n", n.Name, n.Pool, strings.Join(n.Triggers, ","), dash(n.CordonedBy), strings.Join(n.Evidence, "; "))
	}
	_ = tw.Flush()
	if len(doc.Actions) > 0 {
		fmt.Fprintln(w, "\nActions:")
		tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  ID\tSTATE\tON\tDO\tNODE\tRUN\tNEEDS")
		for _, a := range doc.Actions {
			run := "-"
			if a.Run != nil {
				run = fmt.Sprintf("%s/%s (%s %s, attempt %d)", a.Run.Namespace, a.Run.Name, a.Run.Kind, a.Run.UID, a.Run.Attempt)
			}
			state := a.State
			if a.Suppression != "" {
				state += ":" + a.Suppression
			}
			fmt.Fprintf(tw, "  %.12s\t%s\t%s\t%s\t%s\t%s\t%s\n", a.ID, state, a.On, a.Do, a.Subject.Name, run, strings.Join(a.Needs, ", "))
		}
		_ = tw.Flush()
		fmt.Fprintln(w, "\nCommands (what a person would run; nothing was run):")
		for _, a := range doc.Actions {
			fmt.Fprintf(w, "  # %.12s %s %s on %s: %s\n", a.ID, a.State, a.Do, a.Subject.Name, a.Reason)
			for _, c := range a.Commands {
				fmt.Fprintf(w, "  %s\n", c)
			}
		}
	}
	if len(doc.NotSelected) > 0 {
		fmt.Fprintln(w, "\nRuns left alone (the policy does not select them):")
		for _, n := range doc.NotSelected {
			fmt.Fprintf(w, "  %s/%s on %s: %s\n", n.Run.Namespace, n.Run.Name, n.Node, n.Reason)
		}
	}
}
