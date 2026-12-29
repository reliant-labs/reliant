package deploy

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

// The images a ManagedKeyValueStore runs, pinned by digest. The version is a
// platform decision (the spec declares none), so moving a pin is a forge
// change, reviewed like any other, and it rolls every store's single pod.
//
// A Valkey MAJOR is never moved here casually: RDB and AOF files are
// forward-only across majors, so a store a newer major has written cannot be
// rolled back to the older image.
const (
	// KeyValueStoreValkeyImage is the official Valkey image (BSD-3), Alpine
	// variant: it carries the sh and sha256sum the auth init container
	// needs, and runs as the image's valkey user (uid 999, gid 1000).
	KeyValueStoreValkeyImage = "docker.io/valkey/valkey:9.2.1-alpine@sha256:3ad5a213cb1bc2fd4a113c89b6248a88655a6bf1dda69519d04e03cd3e3d2742"
	// KeyValueStoreExporterImage is oliver006/redis_exporter (MIT), the
	// Prometheus exporter the store's telemetry scrapes. It speaks to Valkey
	// over the same protocol as any client, under the same ACL.
	KeyValueStoreExporterImage = "docker.io/oliver006/redis_exporter:v1.99.0@sha256:2c0cdc2452096b5af460d870e72fa6ee2ebb971780f443a616885685d2c0ebad"
)

// The ports a ManagedKeyValueStore's pod serves. Clients reach
// KeyValueStorePort through the store's Service; KeyValueStoreMetricsPort is
// the exporter's, read only by a collector scraping the pod.
const (
	KeyValueStorePort        int32 = 6379
	KeyValueStoreMetricsPort int32 = 9121
)

// KeyValueStoreUsername is the ACL user a ManagedKeyValueStore's clients log
// in as. It is Valkey's "default" user, so a password-only URL
// (redis://:<password>@host) authenticates in every client, including the
// ones that predate ACL usernames.
const KeyValueStoreUsername = "default"

// The identity of a key-value store's pod: the official image's valkey user.
// Running as it (rather than as forge's RunAsUser) means the image's
// entrypoint never needs root to chown /data, and files a store wrote under
// one image stay readable after a pin moves.
const (
	keyValueStoreRunAsUser  int64 = 999
	keyValueStoreRunAsGroup int64 = 1000
)

// labelKindKeyValueStore is the forge.dev/kind a store's objects carry: not a
// workload kind, so nothing that groups workloads by role mistakes it for one.
const labelKindKeyValueStore = "key-value-store"

// keyValueStoreACLRules is the default user's ACL after its password: every
// key, every channel, every command, then an explicit DENY LIST.
//
// NOT -@dangerous. That category also removes INFO, KEYS, CLIENT LIST,
// FLUSHDB, SORT and more, which Sidekiq, BullMQ and Celery call (BullMQ reads
// INFO and CONFIG GET at startup; Sidekiq's web UI reads INFO). What is
// denied instead is what lets a client reach past its own data: reconfigure
// or stop the server (CONFIG SET/REWRITE, SHUTDOWN, the ACL writers, MODULE,
// DEBUG), make it a replica of, or replicate it to, an arbitrary host
// (REPLICAOF/SLAVEOF, SYNC/PSYNC/REPLCONF, FAILOVER, MIGRATE, CLUSTER),
// force persistence on the platform's schedule rather than its own (SAVE,
// BGSAVE, BGREWRITEAOF), watch every connection (MONITOR), or hand the
// server a serialized payload to deserialize (RESTORE), a recurring CVE
// path. Lua and functions run under the same ACL, so a script cannot call a
// denied command either.
//
// Verified against Valkey 9.2.1 (KeyValueStoreValkeyImage): the rule loads,
// INFO, KEYS, EVAL/EVALSHA, FUNCTION, BRPOP/BLMOVE, XADD, CLIENT SETNAME/LIST,
// CONFIG GET and FLUSHDB succeed, and every denied command (including
// redis.call('RESTORE', ...) from a script) answers NOPERM. The exporter
// collects under it.
const keyValueStoreACLRules = "~* &* +@all" +
	" -debug -module -monitor -shutdown" +
	" -replicaof -slaveof -failover -sync -psync -replconf" +
	" -save -bgsave -bgrewriteaof" +
	" -config|set -config|rewrite -config|resetstat" +
	" -acl|setuser -acl|deluser -acl|save -acl|load" +
	" -cluster -migrate -restore -restore-asking"

// Where a store's pod mounts what. The ACL file is written at start into an
// in-memory volume, so the credential reaches Valkey without appearing in a
// ConfigMap, an argument list or the volume.
const (
	keyValueStoreConfigDir     = "/etc/valkey"
	keyValueStoreAuthDir       = "/run/valkey"
	keyValueStoreSecretDir     = "/secret"
	keyValueStoreDataDir       = "/data"
	keyValueStoreConfigFile    = "valkey.conf"
	keyValueStoreACLRulesFile  = "acl-rules"
	keyValueStoreACLFile       = "users.acl"
	keyValueStoreDataVolume    = "data"
	keyValueStoreConfigVolume  = "config"
	keyValueStoreAuthVolume    = "auth"
	keyValueStoreSecretVolume  = "credential"
	keyValueStoreConfigHashKey = "forge.dev/config-hash"
)

// KeyValueStoreCredentialSecretName is the Secret holding a
// ManagedKeyValueStore's credential: "forge-kvs-<store>", in the store's
// namespace, with one key per v1alpha1.KeyValueStoreCredentialKey (url, host,
// port, username, password). Like BucketCredentialSecretName it is forge's
// choice: the hosted operator writes exactly it, an OnCluster env's secret
// provider materializes it, the store's pod reads its password from it, and a
// keyValueStoreRef env var reads it directly.
func KeyValueStoreCredentialSecretName(storeName string) string { return "forge-kvs-" + storeName }

// keyValueStoreConfigMapName is the ConfigMap holding a store's valkey.conf.
func keyValueStoreConfigMapName(name string) string { return name + "-valkey-config" }

// keyValueStoreHeadlessServiceName is the StatefulSet's governing Service.
func keyValueStoreHeadlessServiceName(name string) string { return name + "-hl" }

// keyValueStoreHost is the name clients dial: the store's ClusterIP Service,
// namespace-qualified so a workload's own search path cannot shadow it, and
// without the cluster domain, which is a cluster fact forge does not know.
func keyValueStoreHost(name, namespace string) string { return name + "." + namespace + ".svc" }

// KeyValueStoreCredentialSecret renders the Secret
// KeyValueStoreCredentialSecretName names for the ManagedKeyValueStore called
// name, in ctx.Namespace: every v1alpha1.KeyValueStoreCredentialKey, all
// derived from the one password, so the URL a client reads and the password
// the store checks can never disagree.
//
// THE CALLER SUPPLIES THE PASSWORD and must create the Secret only if absent,
// for the reasons ReadOnlyRoleSecret gives: a render is pure, and rotating
// the password on every apply would lock out every connected client. The
// store reads the password when its pod starts, so a deliberate rotation is
// a Secret change followed by a pod restart.
func KeyValueStoreCredentialSecret(name, password string, ctx Context) (*unstructured.Unstructured, error) {
	if err := ctx.validate(); err != nil {
		return nil, err
	}
	if err := v1alpha1.ValidateKeyValueStoreName(name); err != nil {
		return nil, err
	}
	if password == "" {
		return nil, fmt.Errorf("deploy: key-value store %s needs a password", name)
	}
	host := keyValueStoreHost(name, ctx.Namespace)
	port := strconv.Itoa(int(KeyValueStorePort))
	u := url.URL{
		Scheme: "redis",
		User:   url.UserPassword(KeyValueStoreUsername, password),
		Host:   net.JoinHostPort(host, port),
		Path:   "/0",
	}
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Secret",
		"type":       "Opaque",
		"metadata": map[string]any{
			"name":      KeyValueStoreCredentialSecretName(name),
			"namespace": ctx.Namespace,
			"labels":    keyValueStoreLabels(name, ctx.PartOf),
		},
		"stringData": map[string]any{
			string(v1alpha1.KeyValueStoreKeyURL):      u.String(),
			string(v1alpha1.KeyValueStoreKeyHost):     host,
			string(v1alpha1.KeyValueStoreKeyPort):     port,
			string(v1alpha1.KeyValueStoreKeyUsername): KeyValueStoreUsername,
			string(v1alpha1.KeyValueStoreKeyPassword): password,
		},
	}}
	stampEnv([]*unstructured.Unstructured{obj}, ctx.Env)
	return obj, nil
}

// RenderManagedKeyValueStore renders a ManagedKeyValueStore into a
// single-node Valkey: a ConfigMap (valkey.conf and the ACL rules), a
// ClusterIP Service clients dial, the StatefulSet's headless Service, and a
// StatefulSet of one pod with a redis_exporter sidecar and, when durable, a
// volume claim. It is the ONE render both executors use: forge applies it on
// forge.OnCluster, and the hosted control plane applies it after decorating
// the pod (isolation, placement, priority, attribution labels), so growing
// off the platform is a change of binding, not of objects.
//
// # Plain objects, not an operator's CR
//
// No Valkey operator is production-ready the way CloudNativePG is, and a
// single-node store is a handful of objects, so a self-hosted cluster needs
// nothing installed to run one. If an operator matures (and supports
// standalone mode), swapping this render for its CR is a forge minor.
//
// # The mode decides persistence and what full means
//
//   - cache: no persistence (save "", appendonly no) and allkeys-lru, so a
//     full store evicts. Its /data is a small emptyDir; a restart empties it.
//   - durable: AOF (appendfsync everysec, RDB preamble) plus RDB snapshots,
//     and noeviction, so a full store REFUSES writes rather than dropping a
//     queued job. /data is a volume claim of spec.Sizing().StorageGiB.
//
// maxmemory is spec.Sizing().MaxMemoryMiB, below the pod's memory (request
// equals limit) so a persistence fork has headroom and the kernel's OOM
// killer is never the eviction policy.
//
// # The credential never leaves the Secret
//
// The pod reads KeyValueStoreCredentialSecretName(name), which this render
// does NOT create (the password is the executor's to mint; see
// KeyValueStoreCredentialSecret). An init container hashes its password key
// into an ACL file in an in-memory volume (the file holds the SHA-256, not
// the password), so the password is never in an argument, a ConfigMap or on
// disk. The readiness probe and the exporter read it as environment from the
// same Secret.
//
// # Hardening
//
// The pod is Pod Security restricted: non-root as the image's valkey user,
// read-only root filesystem, no privilege escalation, every capability
// dropped, RuntimeDefault seccomp, no service account token and no service
// links. DEBUG, MODULE and protected configs are disabled, and the ACL denies
// what reaches past the client's own data (keyValueStoreACLRules).
//
// The release version is deliberately NOT stamped on the pod template: a
// store is not part of the app's rollout, and restarting it on every release
// would empty a cache and pause a queue for nothing. A config change rolls it
// instead (the template carries the config's hash).
//
// No NetworkPolicy is rendered, as for ManagedDatabase: one selecting the pod
// would deny every caller the env does not know about. The hosted operator
// converges its own.
func RenderManagedKeyValueStore(name string, spec v1alpha1.ManagedKeyValueStoreSpec, ctx Context) ([]*unstructured.Unstructured, error) {
	if err := ctx.validate(); err != nil {
		return nil, err
	}
	if err := v1alpha1.ValidateKeyValueStoreName(name); err != nil {
		return nil, fmt.Errorf("managedkeyvaluestore: %w", err)
	}
	if err := spec.Validate(); err != nil {
		return nil, fmt.Errorf("managedkeyvaluestore %s: %w", name, err)
	}
	spec = spec.WithDefaults()
	sizing := spec.Sizing()
	durable := spec.Mode == v1alpha1.KeyValueStoreModeDurable

	conf := keyValueStoreConfig(spec.Mode, sizing)
	labels := keyValueStoreLabels(name, ctx.PartOf)

	configMap := &corev1.ConfigMap{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
		ObjectMeta: metav1.ObjectMeta{Name: keyValueStoreConfigMapName(name), Namespace: ctx.Namespace, Labels: stringLabels(labels)},
		Data: map[string]string{
			keyValueStoreConfigFile:   conf,
			keyValueStoreACLRulesFile: keyValueStoreACLRules,
		},
	}

	selector := map[string]string{LabelName: name}
	servicePort := corev1.ServicePort{
		Name: "valkey", Port: KeyValueStorePort, TargetPort: intstr.FromString("valkey"), Protocol: corev1.ProtocolTCP,
	}
	service := &corev1.Service{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ctx.Namespace, Labels: stringLabels(labels)},
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeClusterIP,
			Selector: selector,
			Ports:    []corev1.ServicePort{servicePort},
		},
	}
	headless := &corev1.Service{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
		ObjectMeta: metav1.ObjectMeta{Name: keyValueStoreHeadlessServiceName(name), Namespace: ctx.Namespace, Labels: stringLabels(labels)},
		Spec: corev1.ServiceSpec{
			ClusterIP: corev1.ClusterIPNone,
			Selector:  selector,
			Ports:     []corev1.ServicePort{servicePort},
		},
	}

	sts := keyValueStoreStatefulSet(name, spec, sizing, ctx, labels, configHash(conf, keyValueStoreACLRules))
	if !durable {
		// The volume would be retained by nobody: a cache has no data worth
		// keeping, so whatever prunes it may (v1alpha1: deleting a cache
		// always deletes it).
		sts.Annotations[AnnotationDeletionPolicy] = string(v1alpha1.DeletionPolicyDelete)
	}

	objs, err := toUnstructured([]runtime.Object{configMap, service, headless, sts})
	if err != nil {
		return nil, err
	}
	// The typed encoding gives each claim template an empty status, which
	// is server-owned (toUnstructured strips only the object's own), and an
	// empty updateStrategy, which means the API's default.
	unstructured.RemoveNestedField(objs[3].Object, "spec", "updateStrategy")
	if tmpls, ok, _ := unstructured.NestedSlice(objs[3].Object, "spec", "volumeClaimTemplates"); ok {
		for _, t := range tmpls {
			if m, ok := t.(map[string]any); ok {
				delete(m, "status")
			}
		}
		if err := unstructured.SetNestedSlice(objs[3].Object, tmpls, "spec", "volumeClaimTemplates"); err != nil {
			return nil, err
		}
	}
	stampEnv(objs, ctx.Env)
	return objs, nil
}

// keyValueStoreLabels is managedLabels plus the store's forge.dev/kind.
func keyValueStoreLabels(name, partOf string) map[string]any {
	labels := map[string]any{LabelKind: labelKindKeyValueStore}
	for k, v := range managedLabels(name, partOf) {
		labels[k] = v
	}
	return labels
}

func stringLabels(m map[string]any) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v.(string)
	}
	return out
}

// configHash is the pod template's forge.dev/config-hash: a ConfigMap change
// does not restart the pods that mount it, and Valkey reads its config only
// at start, so the template carries the hash and a change rolls the pod.
func configHash(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// keyValueStoreConfig is the store's valkey.conf.
func keyValueStoreConfig(mode v1alpha1.KeyValueStoreMode, sizing v1alpha1.KeyValueStoreSizing) string {
	lines := []string{
		"# Rendered by forge (pkg/deploy RenderManagedKeyValueStore). Do not edit:",
		"# the next render replaces it.",
		"port " + strconv.Itoa(int(KeyValueStorePort)),
		"bind * -::*",
		// With the default user password-protected, protected mode refuses
		// nothing; it stays on so a store whose ACL failed to load is not
		// left open.
		"protected-mode yes",
		"daemonize no",
		"dir " + keyValueStoreDataDir,
		"aclfile " + keyValueStoreAuthDir + "/" + keyValueStoreACLFile,
		"enable-debug-command no",
		"enable-module-command no",
		"enable-protected-configs no",
		"latency-tracking yes",
		fmt.Sprintf("maxmemory %dmb", sizing.MaxMemoryMiB),
	}
	if mode == v1alpha1.KeyValueStoreModeCache {
		lines = append(lines,
			"maxmemory-policy allkeys-lru",
			`save ""`,
			"appendonly no",
		)
	} else {
		lines = append(lines,
			"maxmemory-policy noeviction",
			"appendonly yes",
			"appendfsync everysec",
			"aof-use-rdb-preamble yes",
			"appenddirname appendonlydir",
			"save 3600 1 300 100 60 10000",
			"auto-aof-rewrite-percentage 100",
			"auto-aof-rewrite-min-size 64mb",
		)
	}
	return strings.Join(lines, "\n") + "\n"
}

// keyValueStoreAuthScript is the init container's script: hash the Secret's
// password into the ACL file Valkey loads. umask 077 keeps the file the valkey
// user's alone; an empty password fails the pod rather than starting a store
// anyone can log in to.
func keyValueStoreAuthScript(name string) string {
	return strings.Join([]string{
		"set -eu",
		"umask 077",
		fmt.Sprintf(`test -s %s/password || { echo "secret %s has no password key" >&2; exit 1; }`, keyValueStoreSecretDir, KeyValueStoreCredentialSecretName(name)),
		fmt.Sprintf(`hash=$(sha256sum %s/password | cut -d' ' -f1)`, keyValueStoreSecretDir),
		fmt.Sprintf(`printf 'user %s on #%%s %%s\n' "$hash" "$(cat %s/%s)" > %s/%s`,
			KeyValueStoreUsername, keyValueStoreConfigDir, keyValueStoreACLRulesFile, keyValueStoreAuthDir, keyValueStoreACLFile),
	}, "\n")
}

// keyValueStorePingProbe passes once the server answers PONG to an
// authenticated PING: not while it is still loading its AOF (it answers
// LOADING), and not on a NOAUTH error, which valkey-cli prints with exit
// status 0, hence the grep.
func keyValueStorePingProbe(period, failures int32) *corev1.Probe {
	return &corev1.Probe{
		ProbeHandler: corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: []string{
			"sh", "-c", fmt.Sprintf("valkey-cli -p %d ping | grep -qx PONG", KeyValueStorePort),
		}}},
		PeriodSeconds:    period,
		TimeoutSeconds:   5,
		FailureThreshold: failures,
	}
}

func keyValueStoreSecurityContext() *corev1.SecurityContext {
	return &corev1.SecurityContext{
		RunAsNonRoot:             new(true),
		RunAsUser:                new(keyValueStoreRunAsUser),
		RunAsGroup:               new(keyValueStoreRunAsGroup),
		ReadOnlyRootFilesystem:   new(true),
		AllowPrivilegeEscalation: new(false),
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
	}
}

func keyValueStoreResources(cpuReq, cpuLim int64, memMiB int64) corev1.ResourceRequirements {
	mem := *resource.NewQuantity(memMiB<<20, resource.BinarySI)
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    *resource.NewMilliQuantity(cpuReq, resource.DecimalSI),
			corev1.ResourceMemory: mem,
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    *resource.NewMilliQuantity(cpuLim, resource.DecimalSI),
			corev1.ResourceMemory: mem,
		},
	}
}

// The sidecars' fixed resources. They count toward the pod's billed total.
const (
	keyValueStoreExporterMemoryMiB = 32
	keyValueStoreInitMemoryMiB     = 32
	keyValueStoreSidecarCPUMilli   = 10
	keyValueStoreSidecarCPULimit   = 100
)

// keyValueStoreStartupFailures bounds how long a durable store may take to
// load its AOF before the kubelet gives up on it: 180 x 5s = 15 minutes,
// comfortably above an 8 GiB load. Liveness does not start until then, so a
// long load is never killed half way.
const keyValueStoreStartupFailures = 180

func keyValueStoreStatefulSet(name string, spec v1alpha1.ManagedKeyValueStoreSpec, sizing v1alpha1.KeyValueStoreSizing, ctx Context, labels map[string]any, hash string) *appsv1.StatefulSet {
	durable := spec.Mode == v1alpha1.KeyValueStoreModeDurable
	secret := KeyValueStoreCredentialSecretName(name)
	passwordEnv := func(envName string) corev1.EnvVar {
		return corev1.EnvVar{Name: envName, ValueFrom: secretKey(secret, string(v1alpha1.KeyValueStoreKeyPassword))}
	}

	volumes := []corev1.Volume{
		{Name: keyValueStoreConfigVolume, VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: keyValueStoreConfigMapName(name)},
		}}},
		{Name: keyValueStoreAuthVolume, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{
			Medium: corev1.StorageMediumMemory, SizeLimit: new(resource.MustParse("1Mi")),
		}}},
		{Name: keyValueStoreSecretVolume, VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
			SecretName:  secret,
			Items:       []corev1.KeyToPath{{Key: string(v1alpha1.KeyValueStoreKeyPassword), Path: "password"}},
			DefaultMode: new(int32(0o440)),
		}}},
		{Name: v1alpha1.TmpVolumeName, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
	}
	var claims []corev1.PersistentVolumeClaim
	var retention *appsv1.StatefulSetPersistentVolumeClaimRetentionPolicy
	if durable {
		claims = []corev1.PersistentVolumeClaim{{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaim"},
			// ONLY labels that can never change: a StatefulSet's claim
			// templates are immutable, so a part-of or env label here
			// would make a later re-label an update the API refuses.
			ObjectMeta: metav1.ObjectMeta{Name: keyValueStoreDataVolume, Labels: map[string]string{LabelName: name, LabelManagedBy: "forge"}},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{
					corev1.ResourceStorage: resource.MustParse(fmt.Sprintf("%dGi", sizing.StorageGiB)),
				}},
			},
		}}
		// The author's deletion policy, stated where Kubernetes enforces
		// it: deleting the StatefulSet keeps (retain) or deletes (delete)
		// the volume. Scaling to zero (a lapse) always keeps it.
		whenDeleted := appsv1.RetainPersistentVolumeClaimRetentionPolicyType
		if spec.DeletionPolicy == v1alpha1.DeletionPolicyDelete {
			whenDeleted = appsv1.DeletePersistentVolumeClaimRetentionPolicyType
		}
		retention = &appsv1.StatefulSetPersistentVolumeClaimRetentionPolicy{
			WhenDeleted: whenDeleted,
			WhenScaled:  appsv1.RetainPersistentVolumeClaimRetentionPolicyType,
		}
	} else {
		volumes = append(volumes, corev1.Volume{Name: keyValueStoreDataVolume, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{
			SizeLimit: new(resource.MustParse("64Mi")),
		}}})
	}

	initContainer := corev1.Container{
		Name:            "auth",
		Image:           KeyValueStoreValkeyImage,
		ImagePullPolicy: corev1.PullIfNotPresent,
		Command:         []string{"sh", "-c", keyValueStoreAuthScript(name)},
		VolumeMounts: []corev1.VolumeMount{
			{Name: keyValueStoreSecretVolume, MountPath: keyValueStoreSecretDir, ReadOnly: true},
			{Name: keyValueStoreConfigVolume, MountPath: keyValueStoreConfigDir, ReadOnly: true},
			{Name: keyValueStoreAuthVolume, MountPath: keyValueStoreAuthDir},
		},
		Resources:       keyValueStoreResources(keyValueStoreSidecarCPUMilli, keyValueStoreSidecarCPULimit, keyValueStoreInitMemoryMiB),
		SecurityContext: keyValueStoreSecurityContext(),
	}
	valkey := corev1.Container{
		Name:            "valkey",
		Image:           KeyValueStoreValkeyImage,
		ImagePullPolicy: corev1.PullIfNotPresent,
		// Replaces the image's entrypoint, whose only job (chown /data and
		// drop root) a non-root pod does not need. Valkey handles SIGTERM
		// itself as PID 1: it flushes the AOF and exits.
		Command: []string{"valkey-server", keyValueStoreConfigDir + "/" + keyValueStoreConfigFile},
		Ports:   []corev1.ContainerPort{{Name: "valkey", ContainerPort: KeyValueStorePort, Protocol: corev1.ProtocolTCP}},
		Env:     []corev1.EnvVar{passwordEnv("REDISCLI_AUTH")},
		VolumeMounts: []corev1.VolumeMount{
			{Name: keyValueStoreConfigVolume, MountPath: keyValueStoreConfigDir, ReadOnly: true},
			{Name: keyValueStoreAuthVolume, MountPath: keyValueStoreAuthDir, ReadOnly: true},
			{Name: keyValueStoreDataVolume, MountPath: keyValueStoreDataDir},
			{Name: v1alpha1.TmpVolumeName, MountPath: "/tmp"},
		},
		Resources:      keyValueStoreResources(int64(sizing.CPURequestMillicores), int64(sizing.CPULimitMillicores), int64(sizing.MemoryMiB)),
		StartupProbe:   keyValueStorePingProbe(5, keyValueStoreStartupFailures),
		ReadinessProbe: keyValueStorePingProbe(10, 3),
		LivenessProbe: &corev1.Probe{
			ProbeHandler:     corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromString("valkey")}},
			PeriodSeconds:    20,
			TimeoutSeconds:   5,
			FailureThreshold: 3,
		},
		SecurityContext: keyValueStoreSecurityContext(),
	}
	exporter := corev1.Container{
		Name:            "metrics",
		Image:           KeyValueStoreExporterImage,
		ImagePullPolicy: corev1.PullIfNotPresent,
		Ports:           []corev1.ContainerPort{{Name: "metrics", ContainerPort: KeyValueStoreMetricsPort, Protocol: corev1.ProtocolTCP}},
		Env: []corev1.EnvVar{
			{Name: "REDIS_ADDR", Value: fmt.Sprintf("redis://127.0.0.1:%d", KeyValueStorePort)},
			{Name: "REDIS_USER", Value: KeyValueStoreUsername},
			passwordEnv("REDIS_PASSWORD"),
		},
		Resources:       keyValueStoreResources(keyValueStoreSidecarCPUMilli, keyValueStoreSidecarCPULimit, keyValueStoreExporterMemoryMiB),
		SecurityContext: keyValueStoreSecurityContext(),
	}

	return &appsv1.StatefulSet{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "StatefulSet"},
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   ctx.Namespace,
			Labels:      stringLabels(labels),
			Annotations: map[string]string{AnnotationDeletionPolicy: string(spec.DeletionPolicy)},
		},
		Spec: appsv1.StatefulSetSpec{
			Replicas:                             new(int32(1)),
			ServiceName:                          keyValueStoreHeadlessServiceName(name),
			PodManagementPolicy:                  appsv1.ParallelPodManagement,
			Selector:                             &metav1.LabelSelector{MatchLabels: map[string]string{LabelName: name}},
			PersistentVolumeClaimRetentionPolicy: retention,
			VolumeClaimTemplates:                 claims,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels:      stringLabels(labels),
					Annotations: map[string]string{keyValueStoreConfigHashKey: hash},
				},
				Spec: corev1.PodSpec{
					AutomountServiceAccountToken: new(false),
					EnableServiceLinks:           new(false),
					// Room for Valkey's shutdown: an AOF flush, and in
					// durable mode a final RDB save.
					TerminationGracePeriodSeconds: new(int64(60)),
					SecurityContext: &corev1.PodSecurityContext{
						RunAsNonRoot:        new(true),
						RunAsUser:           new(keyValueStoreRunAsUser),
						RunAsGroup:          new(keyValueStoreRunAsGroup),
						FSGroup:             new(keyValueStoreRunAsGroup),
						FSGroupChangePolicy: new(corev1.FSGroupChangeOnRootMismatch),
						SeccompProfile:      &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
					},
					InitContainers: []corev1.Container{initContainer},
					Containers:     []corev1.Container{valkey, exporter},
					Volumes:        volumes,
				},
			},
		},
	}
}
