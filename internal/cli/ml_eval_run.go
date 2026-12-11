package cli

// `forge ml eval run`: the suite's harness as a Kubernetes Job in the env's
// cluster, against an endpoint (decision 52). The Job is the customer's
// evaluator, so samples stay in their cluster; forge collects only the
// forge.eval-results/v1 block the harness prints between the result markers.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/reliant-labs/forge/internal/mlcollect"
	"github.com/reliant-labs/forge/internal/mleval"
)

// schemaEvalRun names `forge ml eval run --json`'s document.
const schemaEvalRun = "forge.eval-run/v1"

// Labels on every eval Job.
const (
	evalLabelManagedBy = "app.kubernetes.io/managed-by"
	evalLabelSuite     = "forge.dev/eval-suite"
	evalLabelEnv       = "forge.dev/env"
	evalLabelRun       = "forge.dev/eval-run"
)

type mlEvalRunOptions struct {
	suite       string
	endpoint    string
	model       string
	modelDigest string
	// The LLM-app subject (decision 10): the release evaluated and the
	// Change variant it ran with (--change key=variant).
	release       string
	releaseDigest string
	change        string
	kubeContext   string
	out           string
	jsonOut       bool
	keep          bool
	projectDir    string
	stdout        io.Writer
	stderr        io.Writer

	// kube is the cluster client; nil builds one from the kube context.
	kube kubernetes.Interface
	// podLogs reads the Job's pod log; nil reads it through kube.
	podLogs func(ctx context.Context, kube kubernetes.Interface, namespace, job string) (string, error)
	// runID names the run; "" makes one.
	runID string
	// execHarness runs an exec harness; nil runs it as a child process.
	execHarness func(ctx context.Context, dir string, argv, env []string, stderr io.Writer) (string, error)
}

// evalJobPoll is how often run reads the Job's status.
var evalJobPoll = 2 * time.Second

func newMLEvalRunCmd() *cobra.Command {
	o := mlEvalRunOptions{}
	cmd := &cobra.Command{
		Use:   "run <env> --suite <suite> --endpoint <url>",
		Short: "Run an eval suite's harness as a Job in the env's cluster against an endpoint, and save its results",
		Long: `Run the suite's harness (Bundle.evals[].harness) as a Kubernetes Job in the
env's cluster, against an OpenAI-compatible endpoint, and save the per-item
results it prints.

The Job gets FORGE_EVAL_ENDPOINT, FORGE_EVAL_SET, FORGE_EVAL_SET_DIGEST,
FORGE_EVAL_SUITE, FORGE_EVAL_MODEL and FORGE_EVAL_MODEL_DIGEST, and prints
forge.eval-results/v1 JSONL between the lines
  ` + mleval.BeginMarker + `
  ` + mleval.EndMarker + `
on stdout. Results are saved to .forge/evals/<env>/<suite>/<run>.jsonl and
latest.jsonl (or --out), which ` + "`ml eval check --baseline <env>`" + ` reads.

The kube context is the harness's ` + "`cluster`" + `, else --context, else the
kubeconfig's current context.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.stdout, o.stderr = cmd.OutOrStdout(), cmd.ErrOrStderr()
			return runMLEvalRun(cmd.Context(), args[0], o)
		},
	}
	addEvalRunFlags(cmd, &o)
	_ = cmd.MarkFlagRequired("endpoint")
	return cmd
}

// addEvalRunFlags is the run flags `ml eval run` and `evals run` share.
func addEvalRunFlags(cmd *cobra.Command, o *mlEvalRunOptions) {
	f := cmd.Flags()
	f.StringVar(&o.suite, "suite", "", "the eval suite (Bundle.evals[].name)")
	f.StringVar(&o.endpoint, "endpoint", "", "the OpenAI-compatible endpoint to evaluate (reachable from the cluster)")
	f.StringVar(&o.model, "model", "", "the model name to request from the endpoint")
	f.StringVar(&o.modelDigest, "model-digest", "", "the model's digest (sha256:…), recorded in the results")
	f.StringVar(&o.release, "release", "", "the release this run evaluates (an app's version), recorded in the results")
	f.StringVar(&o.releaseDigest, "release-digest", "", "the release's digest (sha256:…), recorded in the results")
	f.StringVar(&o.change, "change", "", "the Change variant this run evaluates, as `KEY=VARIANT` (a prompt), recorded in the results")
	f.StringVar(&o.kubeContext, "context", "", "kube context to run the Job in (default: the harness's cluster, else the current context)")
	f.StringVar(&o.out, "out", "", "write the results here instead of .forge/evals/<env>/<suite>/")
	f.BoolVar(&o.jsonOut, "json", false, "print a forge.eval-run/v1 document")
	f.BoolVar(&o.keep, "keep", false, "keep the finished Job (default: delete it once its log is read)")
	_ = cmd.MarkFlagRequired("suite")
}

type evalRunDoc struct {
	Schema        string `json:"schema"`
	OK            bool   `json:"ok"`
	ExitCode      int    `json:"exit_code"`
	Error         string `json:"error,omitempty"`
	Env           string `json:"env"`
	Suite         string `json:"suite"`
	Run           string `json:"run"`
	Context       string `json:"context,omitempty"`
	Namespace     string `json:"namespace,omitempty"`
	Job           string `json:"job,omitempty"`
	Results       string `json:"results,omitempty"`
	Items         int    `json:"items"`
	EvalSetDigest string `json:"eval_set_digest,omitempty"`
	ModelDigest   string `json:"model_digest,omitempty"`
	// Harness is how the harness ran: "job" (an image, in the cluster) or
	// "exec" (a command, on this machine).
	Harness string `json:"harness,omitempty"`
	// Subject is what the results evaluated: a model, a release or a
	// Change variant (mleval.Subject).
	Subject *mleval.Subject `json:"subject,omitempty"`
}

func runMLEvalRun(ctx context.Context, env string, o mlEvalRunOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if o.stderr == nil {
		o.stderr = io.Discard
	}
	doc := evalRunDoc{Schema: schemaEvalRun, Env: env, Suite: o.suite}
	err := mlEvalRun(ctx, env, o, &doc)
	doc.OK, doc.ExitCode = err == nil, exitCodeForError(err)
	if err != nil {
		doc.Error = err.Error()
	}
	if o.jsonOut {
		return errors.Join(err, writeJSONDocument(o.stdout, doc))
	}
	if err == nil {
		if doc.Harness == "exec" {
			fmt.Fprintf(o.stdout, "eval %s on %s: %d item(s) from the exec harness, saved to %s\n", o.suite, env, doc.Items, doc.Results)
		} else {
			fmt.Fprintf(o.stdout, "eval %s on %s: %d item(s) from job %s/%s, saved to %s\n", o.suite, env, doc.Items, doc.Namespace, doc.Job, doc.Results)
		}
	}
	return err
}

func mlEvalRun(ctx context.Context, env string, o mlEvalRunOptions, doc *evalRunDoc) error {
	if o.projectDir == "" {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		o.projectDir = root
	}
	suite, err := loadEvalSuite(ctx, o.projectDir, env, o.suite)
	if err != nil {
		return exitCodeError{code: exitUndetermined, msg: err.Error()}
	}
	if o.runID == "" {
		o.runID = newEvalRunID()
	}
	doc.Run = o.runID
	in := evalJobInputs{Endpoint: o.endpoint, Model: o.model, ModelDigest: o.modelDigest, RunID: o.runID,
		Release: o.release, ReleaseDigest: o.releaseDigest}
	if o.change != "" {
		if in.ChangeKey, in.ChangeVariant, err = mleval.ParseChange(o.change); err != nil {
			return exitCodeError{code: exitWrong, msg: "--change: " + err.Error()}
		}
	}
	var block string
	if len(suite.Harness.Exec) > 0 {
		doc.Harness = "exec"
		if block, err = runEvalExecHarness(ctx, o, suite, in); err != nil {
			return err
		}
	} else {
		doc.Harness = "job"
		if block, err = runEvalJobHarness(ctx, env, o, suite, in, doc); err != nil {
			return err
		}
	}
	return finishEvalRun(env, o, suite, in, block, doc)
}

// runEvalJobHarness runs an image harness as a Job and returns its results
// block.
func runEvalJobHarness(ctx context.Context, env string, o mlEvalRunOptions, suite EvalSuiteEntity, in evalJobInputs, doc *evalRunDoc) (string, error) {
	kubeContext := o.kubeContext
	if suite.Harness.Cluster != "" {
		if kubeContext != "" && kubeContext != suite.Harness.Cluster {
			return "", exitCodeError{code: exitWrong, msg: fmt.Sprintf("--context %s, but suite %s's harness runs in cluster %s", kubeContext, o.suite, suite.Harness.Cluster)}
		}
		kubeContext = suite.Harness.Cluster
	}
	if o.kube == nil {
		cfg, name, err := mlcollect.RESTConfig(kubeContext)
		if err != nil {
			return "", exitCodeError{code: exitUndetermined, msg: err.Error()}
		}
		kubeContext = name
		if o.kube, err = kubernetes.NewForConfig(cfg); err != nil {
			return "", exitCodeError{code: exitUndetermined, msg: err.Error()}
		}
	}
	if o.podLogs == nil {
		o.podLogs = evalPodLogs
	}
	job := renderEvalJob(env, suite, in)
	doc.Context, doc.Namespace, doc.Job = kubeContext, job.Namespace, job.Name
	fmt.Fprintf(o.stderr, "eval %s: creating job %s/%s in %s\n", o.suite, job.Namespace, job.Name, evalOrDash(kubeContext))
	if _, err := o.kube.BatchV1().Jobs(job.Namespace).Create(ctx, job, metav1.CreateOptions{}); err != nil {
		return "", exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("create job %s/%s: %v", job.Namespace, job.Name, err)}
	}
	if !o.keep {
		defer func() {
			bg := metav1.DeletePropagationBackground
			_ = o.kube.BatchV1().Jobs(job.Namespace).Delete(context.WithoutCancel(ctx), job.Name, metav1.DeleteOptions{PropagationPolicy: &bg})
		}()
	}
	timeout := time.Duration(suite.Harness.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = time.Hour
	}
	failed, err := waitEvalJob(ctx, o.kube, job.Namespace, job.Name, timeout)
	if err != nil {
		return "", err
	}
	log, err := o.podLogs(ctx, o.kube, job.Namespace, job.Name)
	if err != nil {
		return "", exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("read job %s/%s's log: %v", job.Namespace, job.Name, err)}
	}
	if failed {
		return "", exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("job %s/%s failed; its log ends:\n%s", job.Namespace, job.Name, evalLogTail(log, 20))}
	}
	block, ok := mleval.ExtractResults(log)
	if !ok {
		return "", exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("job %s/%s printed no results between %q and %q; its log ends:\n%s", job.Namespace, job.Name, mleval.BeginMarker, mleval.EndMarker, evalLogTail(log, 20))}
	}
	return block, nil
}

// runEvalExecHarness runs an exec harness (Harness.exec) in the project
// directory, with no shell, and returns its results block. A path eval set
// present in the project is checked against the suite's digest first: the
// results would otherwise be filed under a version they were not run on.
func runEvalExecHarness(ctx context.Context, o mlEvalRunOptions, suite EvalSuiteEntity, in evalJobInputs) (string, error) {
	evalSet := suite.EvalSet
	if !strings.HasPrefix(evalSet, "oci://") {
		local := evalSet
		if !filepath.IsAbs(local) {
			local = filepath.Join(o.projectDir, local)
		}
		if data, err := os.ReadFile(local); err == nil {
			if got := mleval.DatasetDigest(data); got != suite.EvalSetDigest {
				return "", exitCodeError{code: exitWrong, msg: fmt.Sprintf(
					"eval set %s is %s, suite %s pins %s: the dataset changed since it was pinned; run `%s evals dataset digest %s` and update eval_set_sha256",
					suite.EvalSet, got, o.suite, suite.EvalSetDigest, Name(), suite.EvalSet)}
			}
			evalSet = local
		}
	}
	// Reserved inputs belong to this run, never to the parent process.
	var env []string
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "FORGE_EVAL_") {
			env = append(env, v)
		}
	}
	for _, v := range evalHarnessEnv(suite, in) {
		if v.Name == "FORGE_EVAL_SET" {
			v.Value = evalSet
		}
		env = append(env, v.Name+"="+v.Value)
	}
	timeout := time.Duration(suite.Harness.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = time.Hour
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	run := o.execHarness
	if run == nil {
		run = execEvalHarness
	}
	fmt.Fprintf(o.stderr, "eval %s: running %s\n", o.suite, strings.Join(suite.Harness.Exec, " "))
	stdout, err := run(ctx, o.projectDir, suite.Harness.Exec, env, o.stderr)
	if ctx.Err() == context.DeadlineExceeded {
		return "", exitCodeError{code: exitTimedOut, msg: fmt.Sprintf("the exec harness did not finish within %s", timeout)}
	}
	if err != nil {
		return "", exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("the exec harness %s failed: %v; its output ends:\n%s", suite.Harness.Exec[0], err, evalLogTail(stdout, 20))}
	}
	block, ok := mleval.ExtractResults(stdout)
	if !ok {
		return "", exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("the exec harness printed no results between %q and %q; its output ends:\n%s", mleval.BeginMarker, mleval.EndMarker, evalLogTail(stdout, 20))}
	}
	return block, nil
}

// execEvalHarness runs argv as a child process, stdout captured and stderr
// passed through.
func execEvalHarness(ctx context.Context, dir string, argv, env []string, stderr io.Writer) (string, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // the env's own declared harness, run with no shell
	cmd.Dir, cmd.Env, cmd.Stderr = dir, env, stderr
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.String(), err
}

// finishEvalRun stamps the subject into the results, checks them against
// the suite, and saves them.
func finishEvalRun(env string, o mlEvalRunOptions, suite EvalSuiteEntity, in evalJobInputs, block string, doc *evalRunDoc) error {
	block, err := mleval.StampHeader(block, map[string]string{
		"release": in.Release, "release_digest": in.ReleaseDigest,
		"change_key": in.ChangeKey, "change_variant": in.ChangeVariant,
	})
	if err != nil {
		return exitCodeError{code: exitWrong, msg: err.Error()}
	}
	results, err := mleval.ParseResults(strings.NewReader(block))
	if err != nil {
		return exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("the harness's results: %v", err)}
	}
	if results.Header.EvalSetDigest != suite.EvalSetDigest {
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("the harness evaluated eval set %s, suite %s declares %s", results.Header.EvalSetDigest, o.suite, suite.EvalSetDigest)}
	}
	path, err := saveEvalResults(o.projectDir, env, o.suite, o.runID, o.out, []byte(block+"\n"))
	if err != nil {
		return err
	}
	doc.Results, doc.Items = path, len(results.Items)
	doc.EvalSetDigest, doc.ModelDigest = results.Header.EvalSetDigest, results.Header.ModelDigest
	doc.Subject = results.Header.Subject()
	return nil
}

func newEvalRunID() string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return time.Now().UTC().Format("20060102t150405") + "-" + hex.EncodeToString(b[:])
}

type evalJobInputs struct {
	Endpoint, Model, ModelDigest, RunID string
	// The LLM-app subject: FORGE_EVAL_RELEASE, _RELEASE_DIGEST,
	// _CHANGE_KEY and _CHANGE_VARIANT.
	Release, ReleaseDigest, ChangeKey, ChangeVariant string
}

var evalNameUnsafe = regexp.MustCompile(`[^a-z0-9-]+`)

// renderEvalJob is the harness Job: one pod, never retried (a retried eval
// is a second sample of the endpoint, not a fix), bounded by the harness's
// timeout, and cleaned up by TTL if run never deletes it.
func renderEvalJob(env string, s EvalSuiteEntity, in evalJobInputs) *batchv1.Job {
	suffix := "-" + evalNameUnsafe.ReplaceAllString(strings.ToLower(in.RunID), "-")
	name := evalNameUnsafe.ReplaceAllString(strings.ToLower("forge-eval-"+s.Name), "-")
	// Keep the entire run ID, including its random suffix, for long suites.
	if len(name)+len(suffix) > 63 {
		name = strings.TrimRight(name[:63-len(suffix)], "-")
	}
	name += suffix
	ns := s.Harness.Namespace
	if ns == "" {
		ns = "default"
	}
	labels := map[string]string{
		evalLabelManagedBy: "forge",
		evalLabelSuite:     s.Name,
		evalLabelEnv:       env,
		evalLabelRun:       evalNameUnsafe.ReplaceAllString(strings.ToLower(in.RunID), "-"),
	}
	envVars := evalHarnessEnv(s, in)
	backoff := int32(0)
	ttl := int32(3600)
	deadline := int64(s.Harness.TimeoutSeconds)
	if deadline <= 0 {
		deadline = 3600
	}
	noEscalation := false
	return &batchv1.Job{
		TypeMeta:   metav1.TypeMeta{APIVersion: "batch/v1", Kind: "Job"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: labels},
		Spec: batchv1.JobSpec{
			BackoffLimit:            &backoff,
			ActiveDeadlineSeconds:   &deadline,
			TTLSecondsAfterFinished: &ttl,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					RestartPolicy:      corev1.RestartPolicyNever,
					ServiceAccountName: s.Harness.ServiceAccount,
					Containers: []corev1.Container{{
						Name:            "harness",
						Image:           s.Harness.Image,
						Command:         s.Harness.Command,
						Args:            s.Harness.Args,
						Env:             envVars,
						SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: &noEscalation},
					}},
				},
			},
		},
	}
}

// evalHarnessEnv is the harness's environment: its declared env, sorted,
// then forge's FORGE_EVAL_* inputs. The subject variables are set only when
// the run names one, so a harness can tell "no release" from "release \"\"".
func evalHarnessEnv(s EvalSuiteEntity, in evalJobInputs) []corev1.EnvVar {
	keys := make([]string, 0, len(s.Harness.Env))
	for k := range s.Harness.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var envVars []corev1.EnvVar
	for _, k := range keys {
		envVars = append(envVars, corev1.EnvVar{Name: k, Value: s.Harness.Env[k]})
	}
	envVars = append(envVars,
		corev1.EnvVar{Name: "FORGE_EVAL_ENDPOINT", Value: in.Endpoint},
		corev1.EnvVar{Name: "FORGE_EVAL_SET", Value: s.EvalSet},
		corev1.EnvVar{Name: "FORGE_EVAL_SET_DIGEST", Value: s.EvalSetDigest},
		corev1.EnvVar{Name: "FORGE_EVAL_SUITE", Value: s.Name},
		corev1.EnvVar{Name: "FORGE_EVAL_MODEL", Value: in.Model},
		corev1.EnvVar{Name: "FORGE_EVAL_MODEL_DIGEST", Value: in.ModelDigest},
	)
	for _, v := range []corev1.EnvVar{
		{Name: "FORGE_EVAL_RELEASE", Value: in.Release},
		{Name: "FORGE_EVAL_RELEASE_DIGEST", Value: in.ReleaseDigest},
		{Name: "FORGE_EVAL_CHANGE_KEY", Value: in.ChangeKey},
		{Name: "FORGE_EVAL_CHANGE_VARIANT", Value: in.ChangeVariant},
	} {
		if v.Value != "" {
			envVars = append(envVars, v)
		}
	}
	return envVars
}

// waitEvalJob polls the Job until it finishes, reporting whether it failed.
func waitEvalJob(ctx context.Context, kube kubernetes.Interface, ns, name string, timeout time.Duration) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		job, err := kube.BatchV1().Jobs(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			if ctx.Err() != nil {
				return false, exitCodeError{code: exitTimedOut, msg: fmt.Sprintf("job %s/%s did not finish within %s", ns, name, timeout)}
			}
			return false, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("read job %s/%s: %v", ns, name, err)}
		}
		for _, c := range job.Status.Conditions {
			if c.Status != corev1.ConditionTrue {
				continue
			}
			switch c.Type {
			case batchv1.JobComplete:
				return false, nil
			case batchv1.JobFailed:
				return true, nil
			}
		}
		select {
		case <-ctx.Done():
			return false, exitCodeError{code: exitTimedOut, msg: fmt.Sprintf("job %s/%s did not finish within %s", ns, name, timeout)}
		case <-time.After(evalJobPoll):
		}
	}
}

// evalPodLogs reads the log of the Job's (single) pod.
func evalPodLogs(ctx context.Context, kube kubernetes.Interface, ns, job string) (string, error) {
	pods, err := kube.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: "job-name=" + job})
	if err != nil {
		return "", err
	}
	if len(pods.Items) == 0 {
		return "", fmt.Errorf("job %s has no pod", job)
	}
	// The newest pod: BackoffLimit 0 means one, but a node loss can add one.
	sort.Slice(pods.Items, func(i, j int) bool {
		return pods.Items[i].CreationTimestamp.After(pods.Items[j].CreationTimestamp.Time)
	})
	raw, err := kube.CoreV1().Pods(ns).GetLogs(pods.Items[0].Name, &corev1.PodLogOptions{Container: "harness"}).DoRaw(ctx)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func evalLogTail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
