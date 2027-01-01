package cli

// The port-forward transport of `forge admin call`: an env the control plane
// does not reach (a connected or self-managed cluster). The control plane
// still authorizes, audits and mints (MintOperatorToken); forge delivers the
// token the way a developer would reach the pod, with their own kube context:
//
//	kube context   the workload's declared cluster (this checkout's KCL)
//	namespace      the workload's, else the env's cluster target's, else
//	               the rendered manifests', else <project>-<env>
//	service        the workload's own (named after it), port forge-admin:
//	               the internal admin listener, which nothing routes
//	pod            one ready pod behind it, chosen BEFORE the mint: the
//	               token is bound to that pod (claim inst = its HOSTNAME)
//	tunnel         pkg/dbquery/kubedial: a pods/portforward stream through
//	               the API server, no local port
//
// The call is Connect unary JSON: POST /<pkg.Service>/<Method>, the exact
// bytes whose SHA-256 the token binds, "Authorization: Bearer <token>", the
// Idempotency-Key when there is one, and "Forge-Admin-Dry-Run: 1" exactly
// when the run is a dry run (the token's dry claim must match it). The
// outcome, never the response body, goes back with ReportAdminActionResult.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"k8s.io/client-go/tools/clientcmd"

	"github.com/reliant-labs/forge/pkg/adminaction"
	"github.com/reliant-labs/forge/pkg/dbquery/kubedial"
	"github.com/reliant-labs/forge/pkg/release"
)

// adminKube is what the port-forward transport needs from a cluster.
// *kubedial.Client satisfies it.
type adminKube interface {
	ReadyPods(ctx context.Context, t kubedial.Target, portName string) ([]kubedial.PodPort, error)
	DialPod(ctx context.Context, namespace, pod string, port int) (net.Conn, error)
}

// adminKubeOpen opens the cluster a kube context names. A variable so a test
// can substitute pods that are httptest servers.
var adminKubeOpen = func(kubeContext string) (adminKube, error) {
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		clientcmd.NewDefaultClientConfigLoadingRules(), &clientcmd.ConfigOverrides{CurrentContext: kubeContext}).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("kube context %q: %w", kubeContext, err)
	}
	return kubedial.New(cfg)
}

// adminPlacement is where a workload's pods are.
type adminPlacement struct {
	kubeContext string
	namespace   string
}

// adminClusterPlacement renders env and finds where workload runs. A
// variable so a test needs no KCL.
var adminClusterPlacement = func(ctx context.Context, env, workload string) (adminPlacement, error) {
	e, err := RenderKCL(ctx, projectDirForKCL(), env)
	if err != nil {
		return adminPlacement{}, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("env %s: render its KCL to find workload %q's cluster: %v", env, workload, err)}
	}
	return adminPlacementOf(e, env, workload)
}

// adminPlacementOf finds workload in a render of env: its declared cluster
// (the kube context) and namespace, else the env's cluster target's, else the
// rendered manifests' namespace, else forge's <project>-<env> convention.
func adminPlacementOf(e *KCLEntities, env, workload string) (adminPlacement, error) {
	var w *WorkloadEntity
	for i := range e.Workloads {
		if e.Workloads[i].Name == workload {
			w = &e.Workloads[i]
		}
	}
	if w == nil {
		return adminPlacement{}, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("the running release serves this action from workload %q, which this checkout's KCL for %s does not declare: check out the code that was deployed", workload, env)}
	}
	if w.Runtime.Type != RuntimeCluster || w.Runtime.Cluster == nil {
		return adminPlacement{}, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("the control plane does not reach %s's app, so forge must call it, but workload %q runs %s in this checkout's KCL, not on a cluster forge can port-forward to", env, workload, w.Runtime.Type)}
	}
	p := adminPlacement{kubeContext: w.Runtime.Cluster.Cluster, namespace: w.Runtime.Cluster.Namespace}
	if p.kubeContext == "" {
		p.kubeContext = e.ClusterTarget.field("cluster")
	}
	if p.namespace == "" {
		p.namespace = e.ClusterTarget.field("namespace")
	}
	if p.namespace == "" {
		p.namespace = e.ManifestNamespace
	}
	if p.namespace == "" && e.Project != "" {
		p.namespace = e.Project + "-" + env
	}
	if p.kubeContext == "" || p.namespace == "" {
		return adminPlacement{}, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("workload %q in %s declares no cluster (kube context) or namespace: bind `runtime = forge.OnCluster {target = ...}` on it", workload, env)}
	}
	return p, nil
}

// adminPickPod picks one of n ready pods. A variable so a test can fix it.
var adminPickPod = rand.IntN

// adminReadyPod picks a ready pod of workload's Service behind port
// forge-admin. No ready pod is exit 2, before anything is minted.
func adminReadyPod(ctx context.Context, kube adminKube, p adminPlacement, env, workload string) (kubedial.PodPort, error) {
	pods, err := kube.ReadyPods(ctx, kubedial.Target{Namespace: p.namespace, Service: workload}, release.AdminPortName)
	if err != nil {
		hint := ""
		if errors.Is(err, kubedial.ErrNoReadyEndpoint) {
			hint = fmt.Sprintf("\nis admin actions enabled for %s (forge.AdminActions, enabled = True) and deployed? `%s env status %s` shows its pods", env, Name(), env)
		}
		return kubedial.PodPort{}, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("workload %q in %s (namespace %s on %s): no pod to call: %v%s", workload, env, p.namespace, p.kubeContext, err, hint)}
	}
	return pods[adminPickPod(len(pods))], nil
}

// adminCallTimeout bounds one call to the app, the control plane's own
// deadline for the calls it makes.
var adminCallTimeout = 30 * time.Second

// adminMaxResponseBytes bounds the app's response read back.
const adminMaxResponseBytes = 8 << 20

// adminAppOutcome is how a call to the app ended.
type adminAppOutcome struct {
	// code is the Connect code the app answered, lower snake; "" for
	// success.
	code string
	// message is the app's error message, or why forge could not tell.
	message string
	// response is the app's response on success.
	response json.RawMessage
	// notCalled: the tunnel never opened, so the app saw nothing.
	notCalled bool
	// unknown: the request may have reached the app and no answer came
	// back, so whether it ran is unknown.
	unknown bool
}

// adminAppCall is one call forge delivers to the app.
type adminAppCall struct {
	namespace string
	pod       kubedial.PodPort
	procedure string
	// body is sent byte for byte: the token binds its SHA-256.
	body []byte
	// token is the operator token, sent as the bearer and nowhere else.
	token          string
	idempotencyKey string
	dryRun         bool
}

// adminPost calls the app: one tunnel to the pod, one Connect unary JSON POST.
func adminPost(ctx context.Context, kube adminKube, c adminAppCall) adminAppOutcome {
	namespace, pod := c.namespace, c.pod
	ctx, cancel := context.WithTimeout(ctx, adminCallTimeout)
	defer cancel()
	var dialed atomic.Bool
	hc := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			c, err := kube.DialPod(ctx, namespace, pod.Pod, pod.Port)
			dialed.Store(err == nil)
			return c, err
		},
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+pod.Pod+c.procedure, bytes.NewReader(c.body))
	if err != nil {
		return adminAppOutcome{code: "internal", message: err.Error(), notCalled: true}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("Authorization", "Bearer "+c.token)
	if c.idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", c.idempotencyKey)
	}
	if c.dryRun {
		req.Header.Set(adminaction.DryRunHeader, "1")
	}
	resp, err := hc.Do(req)
	if err != nil {
		if !dialed.Load() {
			return adminAppOutcome{code: "unavailable", message: fmt.Sprintf("forge could not open a tunnel to pod %s/%s: %v", namespace, pod.Pod, err), notCalled: true}
		}
		return adminAppOutcome{code: "unknown", message: fmt.Sprintf("no answer from pod %s/%s, so whether the action ran is unknown: %v", namespace, pod.Pod, err), unknown: true}
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, adminMaxResponseBytes+1))
	if err != nil {
		return adminAppOutcome{code: "unknown", message: fmt.Sprintf("reading pod %s/%s's answer: %v", namespace, pod.Pod, err), unknown: true}
	}
	if resp.StatusCode == http.StatusOK {
		if len(raw) > adminMaxResponseBytes || !json.Valid(raw) {
			return adminAppOutcome{code: "unknown", message: fmt.Sprintf("pod %s/%s answered 200 with a body forge cannot read (not JSON, or over %d bytes)", namespace, pod.Pod, adminMaxResponseBytes), unknown: true}
		}
		return adminAppOutcome{response: json.RawMessage(raw)}
	}
	var ce struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &ce) != nil || ce.Code == "" {
		ce.Code = connectCodeOfHTTPStatus(resp.StatusCode)
		ce.Message = fmt.Sprintf("HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(raw[:min(len(raw), 200)])))
	}
	if reason := resp.Header.Get("x-forge-error-reason"); reason != "" && !strings.Contains(ce.Message, reason) {
		ce.Message += " (" + reason + ")"
	}
	return adminAppOutcome{code: ce.Code, message: ce.Message}
}

// connectCodeOfHTTPStatus is the Connect protocol's code for a unary
// response that carries no Connect error body.
func connectCodeOfHTTPStatus(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "internal"
	case http.StatusUnauthorized:
		return "unauthenticated"
	case http.StatusForbidden:
		return "permission_denied"
	case http.StatusNotFound:
		return "unimplemented"
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return "unavailable"
	}
	return "unknown"
}

// maxReportedErrorRunes is ReportAdminActionResultRequest.error_message's
// bound.
const maxReportedErrorRunes = 1024

// reportAdminResult records the call's outcome on the run. Best effort: a
// run never reported shows UNREPORTED, so a failure is a warning, not the
// command's outcome.
func reportAdminResult(ctx context.Context, t adminTarget, runID, pod string, o adminAppOutcome) (*wireAdminRun, error) {
	msg := o.message
	if utf8.RuneCountInString(msg) > maxReportedErrorRunes {
		msg = string([]rune(msg)[:maxReportedErrorRunes-1]) + "…"
	}
	body := map[string]any{"runId": runID, "pod": pod}
	if o.code != "" {
		body["connectCode"] = o.code
		body["errorMessage"] = msg
	}
	var w wireAdminRunReply
	if err := t.caller.Call(ctx, procReportAdminActionResult, body, &w); err != nil {
		return nil, err
	}
	return w.Run, nil
}
