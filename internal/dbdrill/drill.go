package dbdrill

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

// Label marks every object a drill creates, with the drilled database's name.
// The drill deletes nothing that does not carry it.
const Label = "forge.dev/restore-drill"

const (
	barmanPlugin = "barman-cloud.cloudnative-pg.io"
	sourceName   = "origin"
	// teardownTimeout bounds the cleanup, which runs even when the drill's own
	// time is up: a restored copy of the data does not stay behind.
	teardownTimeout = 10 * time.Minute
)

// pollInterval is how often a drill looks whether what it waits for has
// happened. A var, so the tests need not wait seconds.
var pollInterval = 5 * time.Second

var (
	clusterGVR = schema.GroupVersionResource{Group: "postgresql.cnpg.io", Version: "v1", Resource: "clusters"}
	storeGVR   = schema.GroupVersionResource{Group: "barmancloud.cnpg.io", Version: "v1", Resource: "objectstores"}
)

// Drill restores, checks and removes one database.
type Drill struct {
	Config  Config
	Dynamic dynamic.Interface
	Kube    kubernetes.Interface
	Log     *slog.Logger
	// Inspect runs the checks against the restored cluster as its owner, whose
	// password it is given, adding to the report. Nil connects with pgx.
	Inspect func(ctx context.Context, password string, reference time.Time, r *Report) error
	// Now defaults to time.Now.
	Now func() time.Time
}

// Report is one drill's outcome. It holds counts, versions and times, never a
// value from a row.
type Report struct {
	Database string    `json:"database"`
	Success  bool      `json:"success"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	// DurationSeconds runs from the first object created to the checks done.
	DurationSeconds float64 `json:"duration_seconds"`
	// TargetTime is the recovery target; nil recovered to the archive's end.
	TargetTime *time.Time `json:"target_time,omitempty"`
	// RecoveredTo is the newest timestamp a freshness check read, else the
	// target.
	RecoveredTo   *time.Time    `json:"recovered_to,omitempty"`
	SchemaVersion *int64        `json:"schema_version,omitempty"`
	Checks        []CheckResult `json:"checks,omitempty"`
	Error         string        `json:"error,omitempty"`
	// CleanupError means the restored cluster may still exist: remove it by
	// hand, it holds real data.
	CleanupError string `json:"cleanup_error,omitempty"`
}

// CheckResult is one check's outcome.
type CheckResult struct {
	Check  string `json:"check"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// Run performs the drill. The report says what happened; a failed restore,
// check or cleanup leaves Success false.
func (d *Drill) Run(ctx context.Context) Report {
	now := d.now()
	r := Report{Database: d.Config.Name, Started: now}
	finish := func() Report {
		r.Finished = d.now()
		r.Success = r.Error == "" && r.CleanupError == ""
		return r
	}

	// A run that was killed leaves its cluster behind, and the name is reused.
	clearCtx, cancelClear := context.WithTimeout(ctx, teardownTimeout)
	err := d.remove(clearCtx)
	cancelClear()
	if err != nil {
		r.Error = "clearing the previous run: " + err.Error()
		return finish()
	}

	run, cancel := context.WithTimeout(ctx, d.Config.timeout)
	secret, err := d.restoreAndInspect(run, now, &r)
	cancel()
	r.DurationSeconds = d.now().Sub(now).Seconds()
	if err != nil {
		r.Error = err.Error()
	}

	down, cancelDown := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
	defer cancelDown()
	var cleanup []error
	if secret != "" {
		if err := d.Kube.CoreV1().Secrets(d.Config.Namespace).Delete(down, secret, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			cleanup = append(cleanup, fmt.Errorf("delete Secret %s: %w", secret, err))
		}
	}
	cleanup = append(cleanup, d.remove(down))
	if err := errors.Join(cleanup...); err != nil {
		r.CleanupError = err.Error()
	}
	return finish()
}

// restoreAndInspect creates the store, the password and the cluster, waits for
// the restore and runs the checks. It returns the Secret it created.
func (d *Drill) restoreAndInspect(ctx context.Context, start time.Time, r *Report) (string, error) {
	c := d.Config
	reference := start
	if c.targetAge > 0 {
		t := start.Add(-c.targetAge).UTC().Truncate(time.Second)
		r.TargetTime, r.RecoveredTo, reference = &t, &t, t
	}

	if _, err := d.Dynamic.Resource(storeGVR).Namespace(c.Namespace).Create(ctx, d.objectStore(), metav1.CreateOptions{}); err != nil {
		return "", fmt.Errorf("create ObjectStore: %w", err)
	}
	password := randomHex(24)
	name := c.Cluster.Name + "-owner-" + randomHex(4)
	cluster, err := d.cluster(name, r.TargetTime)
	if err != nil {
		return "", err
	}
	created, err := d.Dynamic.Resource(clusterGVR).Namespace(c.Namespace).Create(ctx, cluster, metav1.CreateOptions{})
	if err != nil {
		return "", fmt.Errorf("create Cluster: %w", err)
	}
	// Made after the Cluster so the Cluster can own it: a run that is killed
	// leaves no password behind once the next one removes the Cluster. The
	// operator reads it when the restore finishes, not before.
	labels := d.labels()
	labels["cnpg.io/reload"] = "true" // the operator watches it
	if _, err := d.Kube.CoreV1().Secrets(c.Namespace).Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: c.Namespace, Labels: labels, OwnerReferences: []metav1.OwnerReference{{
			APIVersion: created.GetAPIVersion(), Kind: created.GetKind(), Name: created.GetName(), UID: created.GetUID(),
		}}},
		Type:       corev1.SecretTypeBasicAuth,
		StringData: map[string]string{corev1.BasicAuthUsernameKey: c.Owner, corev1.BasicAuthPasswordKey: password},
	}, metav1.CreateOptions{}); err != nil {
		return "", fmt.Errorf("create the owner's password Secret: %w", err)
	}
	d.log().InfoContext(ctx, "restoring", "database", c.Name, "cluster", c.Cluster.Name, "namespace", c.Namespace)
	if err := d.waitReady(ctx); err != nil {
		return name, err
	}
	inspect := d.Inspect
	if inspect == nil {
		inspect = d.inspect
	}
	return name, inspect(ctx, password, reference, r)
}

func (d *Drill) waitReady(ctx context.Context) error {
	c := d.Config
	var phase string
	var last error
	return d.until(ctx, func() (bool, error) {
		u, err := d.Dynamic.Resource(clusterGVR).Namespace(c.Namespace).Get(ctx, c.Cluster.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return false, fmt.Errorf("the Cluster %s was deleted during the restore", c.Cluster.Name)
		}
		// A restore outlasts an API server's bad moment: ask again.
		if last = err; err != nil {
			return false, nil
		}
		phase, _, _ = unstructured.NestedString(u.Object, "status", "phase")
		conditions, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
		for _, raw := range conditions {
			if m, ok := raw.(map[string]any); ok && m["type"] == "Ready" && m["status"] == "True" {
				return true, nil
			}
		}
		return false, nil
	}, func() string {
		msg := fmt.Sprintf("the restore did not finish (cluster phase %q); read the recovery pod's log in namespace %s", phase, c.Namespace)
		if last != nil {
			msg += fmt.Sprintf("; reading the Cluster: %v", last)
		}
		return msg
	})
}

// remove deletes the drill's Cluster and ObjectStore and waits for them and
// the volumes to be gone. An object of that name without the drill's label is
// somebody else's: it is refused, never deleted.
func (d *Drill) remove(ctx context.Context) error {
	c := d.Config
	var errs []error
	for _, gvr := range []schema.GroupVersionResource{clusterGVR, storeGVR} {
		client := d.Dynamic.Resource(gvr).Namespace(c.Namespace)
		u, err := client.Get(ctx, c.Cluster.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("read %s/%s: %w", gvr.Resource, c.Cluster.Name, err))
			continue
		}
		if u.GetLabels()[Label] != c.Name {
			errs = append(errs, fmt.Errorf("%s %s/%s exists without the label %s=%s: forge-dbdrill deletes only what it created, so set cluster.name to a name nothing else uses", gvr.Resource, c.Namespace, c.Cluster.Name, Label, c.Name))
			continue
		}
		uid := u.GetUID()
		foreground := metav1.DeletePropagationForeground
		if err := client.Delete(ctx, c.Cluster.Name, metav1.DeleteOptions{PropagationPolicy: &foreground, Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil && !apierrors.IsNotFound(err) {
			errs = append(errs, fmt.Errorf("delete %s/%s: %w", gvr.Resource, c.Cluster.Name, err))
			continue
		}
		errs = append(errs, d.until(ctx, func() (bool, error) {
			_, err := client.Get(ctx, c.Cluster.Name, metav1.GetOptions{})
			if apierrors.IsNotFound(err) {
				return true, nil
			}
			return false, err
		}, func() string { return gvr.Resource + "/" + c.Cluster.Name + " was not deleted" }))
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	return d.until(ctx, func() (bool, error) {
		list, err := d.Kube.CoreV1().PersistentVolumeClaims(c.Namespace).List(ctx, metav1.ListOptions{LabelSelector: "cnpg.io/cluster=" + c.Cluster.Name})
		if err != nil {
			return false, fmt.Errorf("list volumes: %w", err)
		}
		return len(list.Items) == 0, nil
	}, func() string { return "volumes of " + c.Cluster.Name + " are still there" })
}

// until polls done until it reports true, errors, or ctx ends.
func (d *Drill) until(ctx context.Context, done func() (bool, error), waiting func() string) error {
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	for {
		ok, err := done()
		if ok || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s: %w", waiting(), ctx.Err())
		case <-tick.C:
		}
	}
}

func (d *Drill) labels() map[string]string {
	return map[string]string{Label: d.Config.Name, "app.kubernetes.io/managed-by": "forge"}
}

func (d *Drill) object(apiVersion, kind string, spec map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": apiVersion, "kind": kind, "spec": spec}}
	u.SetName(d.Config.Cluster.Name)
	u.SetNamespace(d.Config.Namespace)
	u.SetLabels(d.labels())
	return u
}

// objectStore is the read side of the source's backups. It carries no
// retention policy: nothing archives to it.
func (d *Drill) objectStore() *unstructured.Unstructured {
	s := d.Config.Source
	configuration := map[string]any{"destinationPath": s.DestinationPath}
	if s.EndpointURL != "" {
		configuration["endpointURL"] = s.EndpointURL
	}
	switch {
	case s.CredentialSecret != "":
		configuration["s3Credentials"] = map[string]any{
			"accessKeyId":     map[string]any{"name": s.CredentialSecret, "key": "ACCESS_KEY_ID"},
			"secretAccessKey": map[string]any{"name": s.CredentialSecret, "key": "ACCESS_SECRET_KEY"},
		}
	case strings.HasPrefix(s.DestinationPath, "s3://"):
		configuration["s3Credentials"] = map[string]any{"inheritFromIAMRole": true}
	default:
		configuration["googleCredentials"] = map[string]any{"gkeEnvironment": true}
	}
	return d.object("barmancloud.cnpg.io/v1", "ObjectStore", map[string]any{"configuration": configuration})
}

// cluster is the throwaway: one instance bootstrapped by recovery, with no
// plugins stanza, so it never writes to the store.
func (d *Drill) cluster(passwordSecret string, target *time.Time) (*unstructured.Unstructured, error) {
	c := d.Config
	shape := c.Cluster
	recovery := map[string]any{
		"source": sourceName, "database": c.Database, "owner": c.Owner,
		"secret": map[string]any{"name": passwordSecret},
	}
	if target != nil {
		recovery["recoveryTarget"] = map[string]any{"targetTime": target.Format(time.RFC3339)}
	}
	storage := map[string]any{"size": fmt.Sprintf("%dGi", shape.StorageGiB)}
	if shape.StorageClass != "" {
		storage["storageClass"] = shape.StorageClass
	}
	spec := map[string]any{
		"instances":             int64(1),
		"imageName":             shape.Image,
		"enableSuperuserAccess": false,
		// One instance and nothing to protect: a node drain must not wait.
		"enablePDB":         false,
		"storage":           storage,
		"inheritedMetadata": map[string]any{"labels": anyMap(d.labels())},
		"bootstrap":         map[string]any{"recovery": recovery},
		"externalClusters": []any{map[string]any{
			"name": sourceName,
			"plugin": map[string]any{"name": barmanPlugin, "parameters": map[string]any{
				"barmanObjectName": shape.Name, "serverName": c.Source.ServerName,
			}},
		}},
	}
	requests := map[string]any{}
	if shape.CPU != "" {
		requests["cpu"] = shape.CPU
	}
	if shape.Memory != "" {
		requests["memory"] = shape.Memory
	}
	if len(requests) > 0 {
		resources := map[string]any{"requests": requests}
		if shape.Memory != "" {
			resources["limits"] = map[string]any{"memory": shape.Memory}
		}
		spec["resources"] = resources
	}
	if len(shape.Parameters) > 0 {
		spec["postgresql"] = map[string]any{"parameters": anyMap(shape.Parameters)}
	}
	affinity := map[string]any{}
	if len(shape.NodeSelector) > 0 {
		affinity["nodeSelector"] = anyMap(shape.NodeSelector)
	}
	if len(shape.Tolerations) > 0 {
		var tolerations []any
		for i := range shape.Tolerations {
			m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&shape.Tolerations[i])
			if err != nil {
				return nil, fmt.Errorf("toleration: %w", err)
			}
			tolerations = append(tolerations, m)
		}
		affinity["tolerations"] = tolerations
	}
	if len(affinity) > 0 {
		spec["affinity"] = affinity
	}
	if len(shape.ServiceAccountAnnotations) > 0 {
		spec["serviceAccountTemplate"] = map[string]any{"metadata": map[string]any{"annotations": anyMap(shape.ServiceAccountAnnotations)}}
	}
	return d.object("postgresql.cnpg.io/v1", "Cluster", spec), nil
}

func (d *Drill) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d *Drill) log() *slog.Logger {
	if d.Log != nil {
		return d.Log
	}
	return slog.Default()
}

func anyMap(in map[string]string) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // never fails (crypto/rand)
	return hex.EncodeToString(b)
}
