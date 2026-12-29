package cluster

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/forge/internal/secretroll"
	"github.com/reliant-labs/forge/pkg/release"
)

// FOLLOWED store names: a Secret whose value the platform rotates rolls the
// workloads that read it, with no reviewed change.
//
// A pinned name rolls its consumers through the pin annotation (secret_pins.go):
// the pin moves in a reviewed change, and the deploy that ships it rolls them. A
// FOLLOWED name (StoreSource.follow, and every access_token a source generates)
// reads the store's latest version, and nothing ships when it changes. So two
// pieces carry it instead:
//
//   - KCL marks each ExternalSecret that writes a followed name
//     (release.AnnotationSecretFollow, the followed store names);
//   - stampSecretFollows marks each consumer's pod template with the followed
//     Secrets it reads (the same annotation, Secret names), the way
//     stampSecretPins marks pins, after the overrides and in the one extraction
//     hook, so every consumer of the stream sees the same bytes;
//   - expandSecretRollers renders, for each namespace holding a followed
//     Secret, the roller CronJob (internal/secretroll) that rolls exactly the
//     workloads so marked when a Secret's version changes.
//
// The roller is a CronJob with a namespace-scoped identity, not a controller:
// it watches nothing, holds nothing cluster-scoped, and patches under its own
// field manager, so neither forge's apply nor Flux takes its annotation back.

// followKinds are the workloads whose pods read a Secret at start and keep it: a
// CronJob is not one (each run is a fresh pod that reads the current value).
var followKinds = map[string][]string{
	"Deployment":  {"spec", "template"},
	"StatefulSet": {"spec", "template"},
	"DaemonSet":   {"spec", "template"},
}

// followedSecrets is every Secret an ExternalSecret in items writes that
// follows a store name, by (namespace, Secret name), with the ExternalSecret's
// labels (where it deploys).
func followedSecrets(items []any) map[secretKey]map[string]string {
	out := map[secretKey]map[string]string{}
	for _, it := range items {
		doc, _ := it.(map[string]any)
		apiVersion, _ := doc["apiVersion"].(string)
		if kind, _ := doc["kind"].(string); kind != "ExternalSecret" || !release.IsESOKind(apiVersion, kind) {
			continue
		}
		md, _ := doc["metadata"].(map[string]any)
		ann, _ := md["annotations"].(map[string]any)
		if v, _ := ann[release.AnnotationSecretFollow].(string); v == "" {
			continue
		}
		name, _ := md["name"].(string)
		ns, _ := md["namespace"].(string)
		spec, _ := doc["spec"].(map[string]any)
		if target, _ := spec["target"].(map[string]any); target != nil {
			if t, _ := target["name"].(string); t != "" {
				name = t
			}
		}
		labels := map[string]string{}
		if l, _ := md["labels"].(map[string]any); l != nil {
			for k, v := range l {
				if s, ok := v.(string); ok {
					labels[k] = s
				}
			}
		}
		out[secretKey{ns, name}] = labels
	}
	return out
}

// stampSecretFollows sets release.AnnotationSecretFollow on the pod template of
// every workload in items that reads a followed Secret: the Secret names,
// sorted and comma-joined. It returns items unchanged when nothing follows.
func stampSecretFollows(items []any) []any {
	followed := followedSecrets(items)
	if len(followed) == 0 {
		return items
	}
	for _, it := range items {
		doc, _ := it.(map[string]any)
		kind, _ := doc["kind"].(string)
		path, ok := followKinds[kind]
		if !ok {
			continue
		}
		if read := consumedFollows(doc, followed); len(read) > 0 {
			setPodTemplateAnnotation(doc, path, release.AnnotationSecretFollow, strings.Join(read, ","))
		}
	}
	return items
}

// consumedFollows is the sorted names of the followed Secrets doc reads,
// optional references included (as consumedPins says why).
func consumedFollows(doc map[string]any, followed map[secretKey]map[string]string) []string {
	b, err := yaml.Marshal(doc)
	if err != nil {
		return nil
	}
	md, _ := doc["metadata"].(map[string]any)
	ns, _ := md["namespace"].(string)
	refs := CollectManifestRefs(string(b), RefPlacement{Namespace: ns})
	seen := map[string]bool{}
	var out []string
	for _, read := range []map[ResourceRef]map[string]struct{}{refs.Secrets, refs.OptionalSecrets} {
		for ref := range read {
			if _, ok := followed[secretKey{ref.Namespace, ref.Name}]; ok && !seen[ref.Name] {
				seen[ref.Name] = true
				out = append(out, ref.Name)
			}
		}
	}
	sort.Strings(out)
	return out
}

// secretRollerOpts is the render-time input to [expandSecretRollers], decoded
// from `output.secret_roller` and `output.lifecycle`.
type secretRollerOpts struct {
	// Lifecycle is Bundle.lifecycle ("local", "ephemeral", or "").
	Lifecycle string
	// Disabled, Image and Schedule are Bundle.secret_roller's.
	Disabled bool
	Image    string
	Schedule string
	// ReleaseOwner and ReleaseConsumers are the roller's explicit snapshot
	// ownership, as in resizeJobOpts.
	ReleaseOwner     string
	ReleaseConsumers any
	// ImagePullSecrets are the pull Secrets declared per (cluster, namespace)
	// group, as expandTierDeclarations reads them.
	ImagePullSecrets map[workloadGroupKey][]string
}

// enabled reports whether the env gets rollers at all. A local or ephemeral
// env is scratch whose pods restart with every `forge env up`, and whose nodes
// may have no route to the roller's image.
func (o secretRollerOpts) enabled() bool {
	return !o.Disabled && o.Lifecycle != "local" && o.Lifecycle != "ephemeral"
}

// decodeSecretRoller reads `output.secret_roller`, absent when not declared,
// into the options it carries.
func decodeSecretRoller(raw any) (opts secretRollerOpts, err error) {
	if raw == nil {
		return opts, nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return opts, fmt.Errorf("output.secret_roller: %w", err)
	}
	var v struct {
		Image        string `json:"image"`
		Schedule     string `json:"schedule"`
		ReleaseOwner string `json:"release_owner"`
		Disabled     bool   `json:"disabled"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return opts, fmt.Errorf("output.secret_roller: %w", err)
	}
	return secretRollerOpts{Disabled: v.Disabled, Image: v.Image, Schedule: v.Schedule, ReleaseOwner: v.ReleaseOwner}, nil
}

// expandSecretRollers inserts, right after the last ExternalSecret of each
// (cluster, namespace) that writes a followed Secret, the roller for that
// namespace. It returns items unchanged when nothing follows or the env does
// not get rollers.
func expandSecretRollers(items []any, opts secretRollerOpts) ([]any, error) {
	if !opts.enabled() {
		return items, nil
	}
	type group struct {
		last    int
		secrets []string
		labels  map[string]string
	}
	groups := map[workloadGroupKey]*group{}
	var order []workloadGroupKey
	for i, it := range items {
		one := followedSecrets([]any{it})
		for k, labels := range one {
			key := workloadGroupKey{cluster: labels[ClusterRoutingLabel], namespace: k.namespace}
			g := groups[key]
			if g == nil {
				g = &group{labels: map[string]string{}}
				groups[key] = g
				order = append(order, key)
			}
			g.last = i
			g.secrets = append(g.secrets, k.name)
			for _, l := range []string{ClusterRoutingLabel, "app.kubernetes.io/part-of", release.LabelDeliveryUnit} {
				if v := labels[l]; v != "" && g.labels[l] == "" {
					g.labels[l] = v
				}
			}
		}
	}
	if len(order) == 0 {
		return items, nil
	}
	emitted := map[int][]any{}
	for _, key := range order {
		g := groups[key]
		if key.namespace == "" {
			return nil, fmt.Errorf("secret roller: an ExternalSecret writing a followed Secret (%s) names no namespace", strings.Join(g.secrets, ", "))
		}
		image := opts.Image
		if image == "" {
			image = secretroll.DefaultImage
		}
		if err := validateHookReleaseOwner("SecretRoller", "container:"+secretroll.ContainerName, opts.ReleaseOwner, key.cluster, image, opts.ReleaseConsumers); err != nil {
			return nil, err
		}
		objs, err := secretroll.Build(secretroll.Spec{
			Namespace: key.namespace, Secrets: g.secrets, Image: opts.Image, Schedule: opts.Schedule,
			Labels: g.labels, ImagePullSecrets: opts.ImagePullSecrets[key],
		})
		if err != nil {
			return nil, fmt.Errorf("secret roller (cluster %q, namespace %s): %w", key.cluster, key.namespace, err)
		}
		docs, err := objs.Manifests()
		if err != nil {
			return nil, err
		}
		for _, d := range docs {
			stampReleaseOwner(d, opts.ReleaseOwner)
			emitted[g.last] = append(emitted[g.last], d)
		}
	}
	out := make([]any, 0, len(items)+len(emitted)*5)
	for i, it := range items {
		out = append(out, it)
		out = append(out, emitted[i]...)
	}
	return out, nil
}
