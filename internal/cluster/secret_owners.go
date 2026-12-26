package cluster

// SECRET CHECKS BY OWNER (Bundle.secret_checks = "declared").
//
// The live checks answer "does this Secret carry this key" by reading the
// Secret, and Kubernetes has no keys-only read: whoever may run the check may
// read every value. Declared mode asks the objects AROUND a Secret instead,
// and never gets, lists or patches one:
//
//   - an ExternalSecret that writes it: Ready for its current spec, and the
//     key names its spec lists (ESO's status lists none);
//   - a cert-manager Certificate that writes it: Ready;
//   - a CloudNativePG Cluster that generates it: Ready;
//   - anything else: a ready pod that already starts with the same reference.
//
// What none of those prove is UNVERIFIED, never "missing": a warning when the
// live namespace already references the same key (the release changes
// nothing), a refusal when the release is the first to reference it.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// SecretChecksDeclared is Bundle.secret_checks = "declared". The other value,
// "live", is the default and reads the Secrets.
const SecretChecksDeclared = "declared"

// SecretOwnerReader returns what one namespace holds that can vouch for a
// Secret: its ExternalSecrets, Certificates, CloudNativePG Clusters, pods and
// workload controllers, each as the decoded API object. It never returns, and
// never reads, a Secret. A kind the cluster does not serve contributes
// nothing; any other failed read is an error.
type SecretOwnerReader interface {
	NamespaceObjects(ctx context.Context, kctx, namespace string) ([]map[string]any, error)
}

// SecretState is what declared mode can say about one Secret key.
type SecretState int

const (
	// SecretUnverified means nothing that may be read proves the key either way.
	SecretUnverified SecretState = iota
	// SecretProven means an owner or a ready pod vouches for the key.
	SecretProven
	// SecretMissing means the owner that writes the Secret does not write the key.
	SecretMissing
)

// SecretVerdict is one answer, with why when it is not SecretProven.
type SecretVerdict struct {
	State SecretState
	Why   string
}

// SecretEvidence is one namespace's objects, indexed for Judge.
type SecretEvidence struct {
	objects []map[string]any
	// proven are the references a ready pod started with; referenced are
	// those any live pod or controller declares.
	proven     map[string]map[string]struct{}
	referenced map[string]map[string]struct{}
}

// NewSecretEvidence indexes what a SecretOwnerReader returned.
func NewSecretEvidence(objects []map[string]any) SecretEvidence {
	e := SecretEvidence{
		objects:    objects,
		proven:     map[string]map[string]struct{}{},
		referenced: map[string]map[string]struct{}{},
	}
	for _, o := range objects {
		switch stringAt(o, "kind") {
		case "Pod", "Deployment", "StatefulSet", "DaemonSet", "CronJob", "Job":
		default:
			continue
		}
		addSecretRefs(e.referenced, o, true)
		if stringAt(o, "kind") == "Pod" && conditionTrue(o, "Ready") {
			// Only what stops a pod from starting is proof it was there: a
			// missing pull Secret does not (the image may be cached), and
			// neither does a missing optional reference.
			addSecretRefs(e.proven, withoutImagePullSecrets(o), false)
		}
	}
	return e
}

func addSecretRefs(into map[string]map[string]struct{}, object map[string]any, optionalToo bool) {
	refs := newManifestRefs()
	collectRefs(object, refSink{refs: &refs, contexts: []string{""}})
	sets := []map[ResourceRef]map[string]struct{}{refs.Secrets}
	if optionalToo {
		sets = append(sets, refs.OptionalSecrets)
	}
	for _, set := range sets {
		for ref, keys := range set {
			if into[ref.Name] == nil {
				into[ref.Name] = map[string]struct{}{}
			}
			for k := range keys {
				into[ref.Name][k] = struct{}{}
			}
		}
	}
}

func withoutImagePullSecrets(pod map[string]any) map[string]any {
	spec, ok := mapAt(pod, "spec")
	if !ok {
		return pod
	}
	trimmed := map[string]any{}
	for k, v := range spec {
		if k != "imagePullSecrets" {
			trimmed[k] = v
		}
	}
	return map[string]any{"spec": trimmed}
}

// refersTo reports whether refs holds the reference: any reference to the
// Secret for the whole-Secret key "", else one naming that key.
func refersTo(refs map[string]map[string]struct{}, name, key string) bool {
	keys, ok := refs[name]
	if !ok || key == "" {
		return ok
	}
	_, ok = keys[key]
	return ok
}

// Referenced reports whether the live namespace already references the key, so
// a release that does too introduces nothing.
func (e SecretEvidence) Referenced(name, key string) bool { return refersTo(e.referenced, name, key) }

// Judge answers for key of the Secret name; key "" asks only that the Secret
// exists.
func (e SecretEvidence) Judge(name, key string) SecretVerdict {
	v := e.judgeByOwner(name, key)
	if v.State == SecretUnverified && refersTo(e.proven, name, key) {
		return SecretVerdict{State: SecretProven}
	}
	return v
}

func (e SecretEvidence) judgeByOwner(name, key string) SecretVerdict {
	if v, owned := e.judgeExternalSecrets(name, key); owned {
		return v
	}
	for _, o := range e.objects {
		group, _, _ := strings.Cut(stringAt(o, "apiVersion"), "/")
		switch {
		case stringAt(o, "kind") == "Certificate" && group == "cert-manager.io":
			if spec, _ := mapAt(o, "spec"); stringAt(spec, "secretName") == name {
				return judgeGenerated(o, "Certificate", key, certificateKeys(spec))
			}
		case stringAt(o, "kind") == "Cluster" && group == "postgresql.cnpg.io":
			if keys, ok := cnpgGeneratedKeys(o, name); ok {
				return judgeGenerated(o, "CloudNativePG Cluster", key, keys)
			}
		}
	}
	return SecretVerdict{Why: "no ExternalSecret, Certificate or CloudNativePG Cluster writes it, and no ready pod uses this reference"}
}

// judgeGenerated answers for a Secret an operator generates: its Ready object
// vouches for the Secret and the keys the operator always writes.
func judgeGenerated(owner map[string]any, kind, key string, keys []string) SecretVerdict {
	md, _ := mapAt(owner, "metadata")
	who := kind + " " + stringAt(md, "name")
	if !conditionTrue(owner, "Ready") {
		return SecretVerdict{Why: who + " is not Ready"}
	}
	if key == "" || slices.Contains(keys, key) {
		return SecretVerdict{State: SecretProven}
	}
	return SecretVerdict{Why: fmt.Sprintf("%s is Ready, but %q is not a key it is known to write", who, key)}
}

func certificateKeys(spec map[string]any) []string {
	keys := []string{"tls.crt", "tls.key"}
	formats, _ := spec["additionalOutputFormats"].([]any)
	for _, f := range formats {
		m, _ := f.(map[string]any)
		switch stringAt(m, "type") {
		case "CombinedPEM":
			keys = append(keys, "tls-combined.pem")
		case "DER":
			keys = append(keys, "key.der")
		}
	}
	return keys
}

// cnpgGeneratedKeys is the keys of the Secret `name` when this Cluster
// generates it. A login Secret the Cluster was HANDED (bootstrap.*.secret,
// superuserSecret) is not generated, so its owner is whoever made it.
func cnpgGeneratedKeys(cluster map[string]any, name string) ([]string, bool) {
	md, _ := mapAt(cluster, "metadata")
	suffix, ok := strings.CutPrefix(name, stringAt(md, "name")+"-")
	if !ok {
		return nil, false
	}
	spec, _ := mapAt(cluster, "spec")
	login := []string{"username", "user", "password", "dbname", "host", "port", "uri", "jdbc-uri", "pgpass"}
	switch suffix {
	case "app":
		bootstrap, _ := mapAt(spec, "bootstrap")
		for _, method := range []string{"initdb", "recovery", "pg_basebackup"} {
			if m, ok := mapAt(bootstrap, method); ok {
				if _, handed := mapAt(m, "secret"); handed {
					return nil, false
				}
			}
		}
		return login, true
	case "superuser":
		if _, handed := mapAt(spec, "superuserSecret"); handed || spec["enableSuperuserAccess"] != true {
			return nil, false
		}
		return login, true
	case "ca":
		// The default CA Secret serves both roles; either unset CA
		// still needs the operator to generate it.
		certificates, _ := mapAt(spec, "certificates")
		if stringAt(certificates, "serverCASecret") != "" && stringAt(certificates, "clientCASecret") != "" {
			return nil, false
		}
		return []string{"ca.crt", "ca.key"}, true
	case "server", "replication":
		certificates, _ := mapAt(spec, "certificates")
		field := "serverTLSSecret"
		if suffix == "replication" {
			field = "replicationTLSSecret"
		}
		if stringAt(certificates, field) != "" {
			return nil, false
		}
		return []string{"tls.crt", "tls.key"}, true
	}
	return nil, false
}

// judgeExternalSecrets answers from the ExternalSecrets that write name; owned
// is false when none does.
func (e SecretEvidence) judgeExternalSecrets(name, key string) (verdict SecretVerdict, owned bool) {
	listed := map[string]bool{}
	exhaustive := true
	var synced, unsynced []string
	for _, o := range e.objects {
		group, _, _ := strings.Cut(stringAt(o, "apiVersion"), "/")
		if stringAt(o, "kind") != "ExternalSecret" || group != esoAPIGroup {
			continue
		}
		md, _ := mapAt(o, "metadata")
		spec, _ := mapAt(o, "spec")
		target, _ := mapAt(spec, "target")
		writes := stringAt(target, "name")
		if writes == "" {
			writes = stringAt(md, "name")
		}
		if writes != name || stringAt(target, "creationPolicy") == "None" {
			continue
		}
		var view externalSecretView
		if raw, err := json.Marshal(o); err == nil {
			_ = json.Unmarshal(raw, &view)
		}
		if ok, why := view.ready(); !ok {
			unsynced = append(unsynced, fmt.Sprintf("ExternalSecret %s has not synced: %s", stringAt(md, "name"), why))
			continue
		}
		synced = append(synced, stringAt(md, "name"))
		keys, all := externalSecretKeys(spec)
		for _, k := range keys {
			listed[k] = true
		}
		// A Merge writes into a Secret other writers also fill.
		exhaustive = exhaustive && all && stringAt(target, "creationPolicy") != "Merge"
	}
	switch {
	case len(synced)+len(unsynced) == 0:
		return SecretVerdict{}, false
	case len(synced) > 0 && (key == "" || listed[key]):
		return SecretVerdict{State: SecretProven}, true
	case len(unsynced) > 0:
		return SecretVerdict{Why: strings.Join(unsynced, "; ")}, true
	case exhaustive:
		return SecretVerdict{State: SecretMissing, Why: fmt.Sprintf("ExternalSecret %s writes no key %q", strings.Join(synced, ", "), key)}, true
	}
	return SecretVerdict{Why: fmt.Sprintf("ExternalSecret %s has synced, but its spec does not list %q (dataFrom, templateFrom or a Merge may add it)", strings.Join(synced, ", "), key)}, true
}

// externalSecretKeys is the data keys an ExternalSecret's spec names; all is
// false when the spec can produce keys it does not name.
func externalSecretKeys(spec map[string]any) (keys []string, all bool) {
	var fetched []string
	data, _ := spec["data"].([]any)
	for _, d := range data {
		m, _ := d.(map[string]any)
		fetched = append(fetched, stringAt(m, "secretKey"))
	}
	dataFrom, _ := spec["dataFrom"].([]any)

	target, _ := mapAt(spec, "target")
	template, _ := mapAt(target, "template")
	templated, _ := mapAt(template, "data")
	templateFrom, _ := template["templateFrom"].([]any)
	if len(templated) == 0 && len(templateFrom) == 0 {
		return fetched, len(dataFrom) == 0
	}
	for k := range templated {
		keys = append(keys, k)
	}
	all = len(templateFrom) == 0
	// The default merge policy, Replace, leaves only the template's keys.
	if stringAt(template, "mergePolicy") == "Merge" {
		keys = append(keys, fetched...)
		all = all && len(dataFrom) == 0
	}
	return keys, all
}

// conditionTrue reports whether status.conditions holds type=True for the
// object's current generation (when the condition says which it judged).
func conditionTrue(o map[string]any, conditionType string) bool {
	status, _ := mapAt(o, "status")
	md, _ := mapAt(o, "metadata")
	conditions, _ := status["conditions"].([]any)
	for _, c := range conditions {
		m, _ := c.(map[string]any)
		if stringAt(m, "type") != conditionType {
			continue
		}
		if observed, ok := m["observedGeneration"]; ok && md["generation"] != nil && fmt.Sprint(observed) != fmt.Sprint(md["generation"]) {
			return false
		}
		return stringAt(m, "status") == "True"
	}
	return false
}

// KubectlSecretOwners is the live SecretOwnerReader.
type KubectlSecretOwners struct{}

// secretOwnerReads are the reads, one kubectl get each. The CRD kinds are
// apart so a cluster that does not serve one only loses that one.
var secretOwnerReads = []string{
	"pods,deployments.apps,statefulsets.apps,daemonsets.apps,cronjobs.batch,jobs.batch",
	"externalsecrets.external-secrets.io",
	"certificates.cert-manager.io",
	"clusters.postgresql.cnpg.io",
}

// NamespaceObjects implements SecretOwnerReader.
func (KubectlSecretOwners) NamespaceObjects(ctx context.Context, kctx, namespace string) ([]map[string]any, error) {
	var out []map[string]any
	for _, resources := range secretOwnerReads {
		args := []string{"get", resources, "-o", "json"}
		if namespace != "" {
			args = append(args, "-n", namespace)
		}
		stdout, stderr, err := kubectlRead(ctx, kctx, args...)
		if err != nil {
			if kindNotServed(string(stderr)) {
				continue
			}
			return nil, fmt.Errorf("kubectl get %s: %w: %s", resources, err, strings.TrimSpace(string(stderr)))
		}
		var list struct {
			Items []map[string]any `json:"items"`
		}
		if err := json.Unmarshal(stdout, &list); err != nil {
			return nil, fmt.Errorf("parse kubectl get %s: %w", resources, err)
		}
		out = append(out, list.Items...)
	}
	return out, nil
}

// secretEvidenceCache reads each (cluster, namespace) once per run.
type secretEvidenceCache struct {
	reader SecretOwnerReader
	mu     sync.Mutex
	byAt   map[[2]string]func() (SecretEvidence, error)
}

// NewSecretEvidenceCache returns a lookup that reads each (cluster, namespace)
// at most once. Safe for concurrent use.
func NewSecretEvidenceCache(reader SecretOwnerReader) func(ctx context.Context, kctx, namespace string) (SecretEvidence, error) {
	c := &secretEvidenceCache{reader: reader, byAt: map[[2]string]func() (SecretEvidence, error){}}
	return c.get
}

func (c *secretEvidenceCache) get(ctx context.Context, kctx, namespace string) (SecretEvidence, error) {
	at := [2]string{kctx, namespace}
	c.mu.Lock()
	read := c.byAt[at]
	if read == nil {
		read = sync.OnceValues(func() (SecretEvidence, error) {
			objects, err := c.reader.NamespaceObjects(ctx, kctx, namespace)
			if err != nil {
				return SecretEvidence{}, err
			}
			return NewSecretEvidence(objects), nil
		})
		c.byAt[at] = read
	}
	c.mu.Unlock()
	return read()
}
