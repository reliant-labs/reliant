// Package secretroll renders the SECRET ROLLER: the CronJob that rolls the
// workloads reading a Secret whose store name FOLLOWS the store's latest version
// (StoreSource.follow), when that Secret's value changes.
//
// A pinned store name rolls its consumers through the pod-template annotation
// forge stamps from the pin (release.AnnotationSecretPins): moving the pin is a
// reviewed change and a deploy. A value the PLATFORM rotates (a minted access
// token, renewed every 20 days and dead a day later) cannot wait for a person,
// so its name follows the latest version instead, and something in the cluster
// must roll the pods that read it at start. That is this package.
//
// # What it renders
//
// For each namespace that holds a followed Secret, [Build] emits a
// ServiceAccount, a Role and RoleBinding, a NetworkPolicy and a CronJob, all
// named [Name]. The identity is namespace-scoped: get on the followed Secrets
// only (resourceNames), and get, list and patch on the namespace's
// Deployments, StatefulSets and DaemonSets. It holds nothing cluster-scoped and
// watches nothing: every run is one pass of [Script], and the CronJob forbids
// overlapping runs.
//
// # What a run does
//
// For each workload whose pod template carries release.AnnotationSecretFollow,
// the Script compares the followed Secrets' versions (the data hash ESO stamps
// on a Secret it writes, else the resourceVersion) with those it last saw, kept
// on the workload's metadata: one fingerprint over all of them ([AnnotationSeen])
// and a hash for each ([AnnotationVersions]). The first time it only records
// them, so a deploy never rolls twice. When a Secret the workload followed before
// and still follows has another version, it records them and sets
// [AnnotationRolled] on the pod template. When Secrets were only added to or
// removed from the followed ones it records, and does not roll: the release that
// changed the list started new pods. A Secret that changes between that start and
// the roller's first look at it is therefore not rolled for.
//
// [AnnotationSeen] is what a forge without [AnnotationVersions] wrote, unchanged,
// so neither an upgrade nor a return to an older forge rolls anything by itself.
//
// Setting [AnnotationRolled] rolls the workload as `kubectl rollout restart`
// does. The Script patches under its own field manager ([FieldManager]), so a
// forge apply (which takes back the fields of kubectl's managers) and Flux both
// leave the annotations alone.
//
//forge:exclude-contract: a manifest builder over the Kubernetes API types, one implementation
package secretroll

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/reliant-labs/forge/internal/stsresize"
)

// Script is one pass of the roller as a POSIX shell script that needs only
// kubectl, jq and sha256sum. It reads ROLL_NAMESPACE and exits 0 when it looked
// at every following workload, 1 when it could not read or patch one (the next
// run tries again).
//
//go:embed roll.sh
var Script string

// DefaultImage is the CronJob's image when the Bundle names none: the
// digest-pinned kubectl-and-jq image the StatefulSet resize Job runs.
const DefaultImage = stsresize.DefaultImage

// DefaultSchedule is how often the roller looks when the Bundle does not say.
const DefaultSchedule = "*/5 * * * *"

// Names and annotations of what [Build] emits and the Script writes.
const (
	// Name names every object, and labels the CronJob's pods under
	// [PodLabel], so a default-deny policy elsewhere can select them.
	Name = "forge-secret-roller"
	// PodLabel is the label key the CronJob's pods carry, valued [Name].
	PodLabel = "forge.dev/job-name"
	// ContainerName is the one container.
	ContainerName = "roll"
	// FieldManager is the server-side field manager of the Script's patches.
	FieldManager = "forge-secret-roller"
	// AnnotationSeen is on a workload's metadata: the fingerprint of the
	// followed Secrets' versions the roller last saw.
	AnnotationSeen = "forge.dev/secret-seen"
	// AnnotationVersions is on a workload's metadata: the [AnnotationSeen] it
	// was written with, then NAME=HASH for each followed Secret, every part
	// ended by a semicolon. HASH is 16 hex digits over the Secret's name,
	// version and uid.
	AnnotationVersions = "forge.dev/secret-versions"
	// AnnotationRolled is on a workload's pod template: the fingerprint that
	// last rolled it, with "-again" when that is the one before too. Changing
	// it is what rolls the workload.
	AnnotationRolled = "forge.dev/secret-rolled"

	runAsUser = 65532
	// jobDeadlineSeconds bounds one pass, well inside the default schedule.
	jobDeadlineSeconds = 240
)

const (
	labelName      = "app.kubernetes.io/name"
	labelManagedBy = "app.kubernetes.io/managed-by"
)

// Spec is one namespace's roller.
type Spec struct {
	// Namespace holds the followed Secrets and the workloads that read them.
	// Required.
	Namespace string
	// Secrets are the followed Secrets' names: the only Secrets the roller
	// may read. At least one.
	Secrets []string
	// Image is the CronJob's image; empty is [DefaultImage].
	Image string
	// Schedule is the CronJob's schedule; empty is [DefaultSchedule].
	Schedule string
	// Labels are stamped on the metadata of every object (never a pod): the
	// routing labels of the ExternalSecrets the roller serves, so the objects
	// deploy to the same cluster.
	Labels map[string]string
	// ImagePullSecrets name existing pull Secrets in Namespace, put on the
	// ServiceAccount like every forge-generated one.
	ImagePullSecrets []string
}

// Objects is what [Build] emits for one [Spec].
type Objects struct {
	ServiceAccount *corev1.ServiceAccount
	Role           *rbacv1.Role
	RoleBinding    *rbacv1.RoleBinding
	// NetworkPolicy lets the roller's pods, and only them, reach DNS and the
	// API server in a namespace that runs default-deny. Policies are
	// additive, so it changes nothing where there is none.
	NetworkPolicy *networkingv1.NetworkPolicy
	CronJob       *batchv1.CronJob
}

// Build assembles one namespace's roller.
func Build(spec Spec) (Objects, error) {
	if spec.Namespace == "" {
		return Objects{}, fmt.Errorf("secretroll: the roller needs a namespace")
	}
	if len(spec.Secrets) == 0 {
		return Objects{}, fmt.Errorf("secretroll: the roller in %s follows no Secret", spec.Namespace)
	}
	secrets := map[string]bool{}
	for _, s := range spec.Secrets {
		if s == "" {
			return Objects{}, fmt.Errorf("secretroll: an empty Secret name in %s", spec.Namespace)
		}
		secrets[s] = true
	}
	names := make([]string, 0, len(secrets))
	for s := range secrets {
		names = append(names, s)
	}
	sort.Strings(names)
	image, schedule := spec.Image, spec.Schedule
	if image == "" {
		image = DefaultImage
	}
	if schedule == "" {
		schedule = DefaultSchedule
	}
	meta := func() metav1.ObjectMeta {
		labels := map[string]string{labelName: Name, labelManagedBy: "forge"}
		for k, v := range spec.Labels {
			labels[k] = v
		}
		return metav1.ObjectMeta{Name: Name, Namespace: spec.Namespace, Labels: labels}
	}

	sa := &corev1.ServiceAccount{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ServiceAccount"},
		ObjectMeta: meta(),
	}
	for _, name := range spec.ImagePullSecrets {
		sa.ImagePullSecrets = append(sa.ImagePullSecrets, corev1.LocalObjectReference{Name: name})
	}
	role := &rbacv1.Role{
		TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "Role"},
		ObjectMeta: meta(),
		Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{""}, Resources: []string{"secrets"}, ResourceNames: names, Verbs: []string{"get"}},
			// list cannot be narrowed by name, and the consumers are found
			// by their annotation at run time, so patch is namespace-wide
			// on the three workload kinds the script rolls.
			{APIGroups: []string{"apps"}, Resources: []string{"deployments", "statefulsets", "daemonsets"}, Verbs: []string{"get", "list", "patch"}},
		},
	}
	binding := &rbacv1.RoleBinding{
		TypeMeta:   metav1.TypeMeta{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "RoleBinding"},
		ObjectMeta: meta(),
		Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: Name, Namespace: spec.Namespace}},
		RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: Name},
	}

	tcp, udp := corev1.ProtocolTCP, corev1.ProtocolUDP
	port := func(p int32, proto *corev1.Protocol) networkingv1.NetworkPolicyPort {
		v := intstr.FromInt32(p)
		return networkingv1.NetworkPolicyPort{Protocol: proto, Port: &v}
	}
	policy := &networkingv1.NetworkPolicy{
		TypeMeta:   metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy"},
		ObjectMeta: meta(),
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{PodLabel: Name}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Egress: []networkingv1.NetworkPolicyEgressRule{
				{
					To:    []networkingv1.NetworkPolicyPeer{{NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": "kube-system"}}}},
					Ports: []networkingv1.NetworkPolicyPort{port(53, &udp), port(53, &tcp)},
				},
				// The API server, after the kubernetes Service's translation:
				// 443 on most clusters, 6443 on others.
				{
					To:    []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "0.0.0.0/0"}}},
					Ports: []networkingv1.NetworkPolicyPort{port(443, &tcp), port(6443, &tcp)},
				},
			},
		},
	}

	uid := int64(runAsUser)
	pod := corev1.PodSpec{
		ServiceAccountName:           Name,
		AutomountServiceAccountToken: new(true),
		EnableServiceLinks:           new(false),
		RestartPolicy:                corev1.RestartPolicyNever,
		SecurityContext: &corev1.PodSecurityContext{
			RunAsNonRoot:   new(true),
			RunAsUser:      &uid,
			RunAsGroup:     &uid,
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		},
		Containers: []corev1.Container{{
			Name:            ContainerName,
			Image:           image,
			ImagePullPolicy: corev1.PullIfNotPresent,
			Command:         []string{"sh", "-c"},
			Args:            []string{Script},
			Env:             []corev1.EnvVar{{Name: "ROLL_NAMESPACE", Value: spec.Namespace}},
			SecurityContext: &corev1.SecurityContext{
				RunAsNonRoot:             new(true),
				RunAsUser:                &uid,
				RunAsGroup:               &uid,
				ReadOnlyRootFilesystem:   new(true),
				AllowPrivilegeEscalation: new(false),
				Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			},
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("10m"), corev1.ResourceMemory: resource.MustParse("32Mi")},
				Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("250m"), corev1.ResourceMemory: resource.MustParse("128Mi")},
			},
			VolumeMounts: []corev1.VolumeMount{{Name: "tmp", MountPath: "/tmp"}},
		}},
		Volumes: []corev1.Volume{{Name: "tmp", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}},
	}
	cron := &batchv1.CronJob{
		TypeMeta:   metav1.TypeMeta{APIVersion: "batch/v1", Kind: "CronJob"},
		ObjectMeta: meta(),
		Spec: batchv1.CronJobSpec{
			Schedule:                   schedule,
			ConcurrencyPolicy:          batchv1.ForbidConcurrent,
			StartingDeadlineSeconds:    new(int64(300)),
			SuccessfulJobsHistoryLimit: new(int32(1)),
			FailedJobsHistoryLimit:     new(int32(1)),
			JobTemplate: batchv1.JobTemplateSpec{
				Spec: batchv1.JobSpec{
					// A failed pass is retried by the next run, not by the Job.
					BackoffLimit:            new(int32(0)),
					ActiveDeadlineSeconds:   new(int64(jobDeadlineSeconds)),
					TTLSecondsAfterFinished: new(int32(3600)),
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{labelName: Name, labelManagedBy: "forge", PodLabel: Name}},
						Spec:       pod,
					},
				},
			},
		},
	}
	return Objects{ServiceAccount: sa, Role: role, RoleBinding: binding, NetworkPolicy: policy, CronJob: cron}, nil
}

// Manifests encodes the objects as the plain documents a render stream
// carries, in apply order, without the null creationTimestamp and empty status
// a typed object serializes.
func (o Objects) Manifests() ([]map[string]any, error) {
	var out []map[string]any
	for _, obj := range []any{o.ServiceAccount, o.Role, o.RoleBinding, o.NetworkPolicy, o.CronJob} {
		raw, err := json.Marshal(obj)
		if err != nil {
			return nil, fmt.Errorf("secretroll: encode the roller objects: %w", err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("secretroll: encode the roller objects: %w", err)
		}
		delete(doc, "status")
		stripNulls(doc)
		out = append(out, doc)
	}
	return out, nil
}

// stripNulls removes the null a typed object writes for an unset struct, at
// every depth. An empty map or list is kept (`emptyDir: {}`).
func stripNulls(v any) {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if val == nil {
				delete(t, k)
				continue
			}
			stripNulls(val)
		}
	case []any:
		for _, val := range t {
			stripNulls(val)
		}
	}
}
