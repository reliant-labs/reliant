package cluster

// THE PULL PROBE (declared mode's answer to an auth-denied image lookup).
//
// When a registry refuses the deployer's own login, live mode retries with the
// cluster's pull Secrets, which means reading them. With
// Bundle.secret_checks = "declared" the cluster is asked instead: one
// short-lived pod per distinct place the images run, with that place's
// imagePullSecrets, and the kubelet's status says whether each image was
// pulled.
//
// Nothing from the image runs. Every container's command is a path that does
// not exist, so a container that "starts" fails at exec; the PULL is judged,
// never the exit.

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"sigs.k8s.io/yaml"
)

// PullState is what the cluster did with one image.
type PullState int

const (
	// PullUnknown means the probe could not tell: the pod was refused, never
	// scheduled, or was still pulling when the wait ran out.
	PullUnknown PullState = iota
	// PullSucceeded means the kubelet pulled the image.
	PullSucceeded
	// PullFailed means the kubelet could not pull it.
	PullFailed
)

// PullOutcome is one image's answer, with why when it is not PullSucceeded.
type PullOutcome struct {
	State PullState
	Why   string
}

// PullSite is where and as what a pod pulls: everything that decides whether
// the kubelet can.
type PullSite struct {
	Context        string         `json:"context"`
	Namespace      string         `json:"namespace"`
	ServiceAccount string         `json:"serviceAccount,omitempty"`
	PullSecrets    []string       `json:"pullSecrets,omitempty"`
	NodeSelector   map[string]any `json:"nodeSelector,omitempty"`
	Tolerations    []any          `json:"tolerations,omitempty"`
	// Prerequisites are bundle-provided Namespace and ServiceAccount objects.
	// A real probe creates them if absent; preview never wires a prober.
	Prerequisites []map[string]any `json:"prerequisites,omitempty"`
}

// ImagePullProber asks the cluster to pull images as a pod at site would.
// Every image gets an outcome. An error means no image could be asked about.
type ImagePullProber interface {
	ProbePulls(ctx context.Context, site PullSite, images []string) (map[string]PullOutcome, error)
}

// pullSites maps each image of images to the places the rendered pod specs run
// it. An image no pod spec runs (a custom resource's field) has none.
func pullSites(manifests string, place RefPlacement, images map[string]error) map[string][]PullSite {
	out := map[string][]PullSite{}
	seen := map[string]bool{}
	for _, doc := range splitDocs(manifests) {
		var node any
		if err := yaml.Unmarshal([]byte(doc), &node); err != nil {
			continue
		}
		namespace, contexts := place.place(doc, node)
		walkPodSpecs(node, func(spec map[string]any) {
			site := PullSite{Namespace: namespace, ServiceAccount: stringAt(spec, "serviceAccountName")}
			secrets, _ := spec["imagePullSecrets"].([]any)
			for _, s := range secrets {
				m, _ := s.(map[string]any)
				if name := stringAt(m, "name"); name != "" {
					site.PullSecrets = append(site.PullSecrets, name)
				}
			}
			site.NodeSelector, _ = mapAt(spec, "nodeSelector")
			site.Tolerations, _ = spec["tolerations"].([]any)
			for _, field := range []string{"initContainers", "containers"} {
				list, _ := spec[field].([]any)
				for _, c := range list {
					m, _ := c.(map[string]any)
					image := strings.TrimSpace(stringAt(m, "image"))
					if _, wanted := images[image]; !wanted {
						continue
					}
					for _, kctx := range contexts {
						site.Context = kctx
						site.Prerequisites = pullPrerequisites(manifests, place, site)
						key, err := json.Marshal(site)
						if err != nil || seen[image+"\x00"+string(key)] {
							continue
						}
						seen[image+"\x00"+string(key)] = true
						out[image] = append(out[image], site)
					}
				}
			}
		})
	}
	return out
}

// pullPrerequisites keeps the bundle's exact admission and pull configuration.
// Namespace first: the ServiceAccount cannot be created before it.
func pullPrerequisites(manifests string, place RefPlacement, site PullSite) []map[string]any {
	var namespaces, accounts []map[string]any
	for _, doc := range splitDocs(manifests) {
		var obj map[string]any
		if yaml.Unmarshal([]byte(doc), &obj) != nil {
			continue
		}
		ns, contexts := place.place(doc, obj)
		found := false
		for _, c := range contexts {
			found = found || c == site.Context
		}
		if !found {
			continue
		}
		meta, _ := mapAt(obj, "metadata")
		switch stringAt(obj, "kind") {
		case "Namespace":
			if stringAt(meta, "name") == site.Namespace {
				namespaces = append(namespaces, obj)
			}
		case "ServiceAccount":
			if ns == site.Namespace && stringAt(meta, "name") == site.ServiceAccount {
				accounts = append(accounts, obj)
			}
		}
	}
	return append(namespaces, accounts...)
}

func walkPodSpecs(node any, visit func(spec map[string]any)) {
	switch v := node.(type) {
	case map[string]any:
		if _, ok := v["containers"].([]any); ok {
			visit(v)
		}
		for _, child := range v {
			walkPodSpecs(child, visit)
		}
	case []any:
		for _, child := range v {
			walkPodSpecs(child, visit)
		}
	}
}

// settleDeniedImages is what becomes of the images the deployer's login was
// refused and nothing running vouches for.
func settleDeniedImages(ctx context.Context, opts PreflightOpts, denied map[string]error, result *PreflightResult) {
	if len(denied) == 0 {
		return
	}
	images := make([]string, 0, len(denied))
	for image := range denied {
		images = append(images, image)
	}
	sort.Strings(images)
	if opts.PullProbe == nil {
		for _, image := range images {
			result.ImageWarnings = append(result.ImageWarnings, fmt.Sprintf(
				"the registry refused this machine's login for image %q (%v); a run that writes nothing does not ask the cluster to pull it, the deploy does before it applies",
				image, denied[image]))
		}
		return
	}

	sites := pullSites(opts.Manifests, opts.refPlacement(), denied)
	type probe struct {
		site   PullSite
		images []string
	}
	probes := map[string]*probe{}
	var order []string
	for _, image := range images {
		for _, site := range sites[image] {
			key, err := json.Marshal(site)
			if err != nil {
				continue
			}
			if probes[string(key)] == nil {
				probes[string(key)] = &probe{site: site}
				order = append(order, string(key))
			}
			probes[string(key)].images = append(probes[string(key)].images, image)
		}
	}

	// An image must pull at every place it runs: the worst answer stands.
	verdicts := map[string]PullOutcome{}
	worse := func(image string, o PullOutcome) {
		rank := map[PullState]int{PullSucceeded: 0, PullUnknown: 1, PullFailed: 2}
		if have, ok := verdicts[image]; !ok || rank[o.State] > rank[have.State] {
			verdicts[image] = o
		}
	}
	for _, key := range order {
		p := probes[key]
		outcomes, err := opts.PullProbe.ProbePulls(ctx, p.site, p.images)
		for _, image := range p.images {
			switch o, answered := outcomes[image]; {
			case err != nil:
				worse(image, PullOutcome{Why: fmt.Sprintf("%s/%s: %v", p.site.Context, p.site.Namespace, err)})
			case !answered:
				worse(image, PullOutcome{Why: "the probe gave no answer"})
			default:
				worse(image, o)
			}
		}
	}

	// A successful pull at every referencing site can settle a pull-only
	// Secret prerequisite, but never an env/volume or named-key dependency.
	refs := CollectManifestRefs(opts.Manifests, opts.refPlacement())
	for ref := range refs.ImagePullSecrets {
		if len(refs.DataSecrets[ref]) != 0 {
			continue
		}
		proven, failed := false, false
		for _, key := range order {
			p := probes[key]
			if p.site.Context != ref.Context || p.site.Namespace != ref.Namespace {
				continue
			}
			for _, name := range p.site.PullSecrets {
				if name != ref.Name {
					continue
				}
				for _, image := range p.images {
					proven = true
					failed = failed || verdicts[image].State != PullSucceeded
				}
			}
		}
		if proven && !failed {
			delete(result.UnverifiedNewSecretKeys, ref.subject(false))
			delete(result.UnverifiedNewSecretKeys, ref.subject(true))
		}
	}

	for _, image := range images {
		o, asked := verdicts[image]
		switch {
		case !asked:
			result.UnverifiableImages = append(result.UnverifiableImages, fmt.Sprintf(
				"%s (%v; no rendered pod spec runs it, so the cluster could not be asked to pull it)", image, denied[image]))
		case o.State == PullSucceeded:
			result.ImageWarnings = append(result.ImageWarnings, fmt.Sprintf(
				"the registry refused this machine's login for image %q, and the cluster pulled it; proceeding", image))
		case o.State == PullFailed:
			result.UnverifiableImages = append(result.UnverifiableImages, fmt.Sprintf(
				"%s (%v; the cluster could not pull it either: %s)", image, denied[image], o.Why))
		default:
			result.UnverifiableImages = append(result.UnverifiableImages, fmt.Sprintf(
				"%s (%v; the pull probe could not tell: %s)", image, denied[image], o.Why))
		}
	}
}

// The probe's pacing. Vars so a test shrinks them.
var (
	pullProbePoll = 2 * time.Second
	// pullProbeTimeout bounds one probe pod: a large image takes minutes.
	pullProbeTimeout = 4 * time.Minute
	// pullProbeSettle is how long a pull must keep failing to be the answer:
	// past the kubelet's first retry, so one bad registry response is not.
	pullProbeSettle = 25 * time.Second
)

const (
	pullProbeName = "forge-pull-probe"
	// The command's directory is masked by a fresh, read-only emptyDir.
	pullProbeCommand = "/forge-pull-probe/absent"
)

// KubectlPullProber is the live ImagePullProber. Its pod is the one cluster
// write a preflight makes, and it lifts the write fence to make it: the pod is
// no object of the release, and is deleted before the probe returns. A run
// that promises to write nothing must not wire it.
type KubectlPullProber struct{}

func pullProbePod(site PullSite, images []string) map[string]any {
	containers := make([]any, len(images))
	for i, image := range images {
		containers[i] = map[string]any{
			"name":            fmt.Sprintf("c%d", i),
			"image":           image,
			"imagePullPolicy": "Always",
			"command":         []any{pullProbeCommand},
			"volumeMounts": []any{map[string]any{
				"name": "command", "mountPath": "/forge-pull-probe", "readOnly": true,
			}},
			"resources": map[string]any{
				"requests": map[string]any{"cpu": "1m", "memory": "8Mi"},
				"limits":   map[string]any{"cpu": "50m", "memory": "64Mi"},
			},
			"securityContext": map[string]any{
				"allowPrivilegeEscalation": false,
				"readOnlyRootFilesystem":   true,
				"capabilities":             map[string]any{"drop": []any{"ALL"}},
			},
		}
	}
	spec := map[string]any{
		"restartPolicy":                "Never",
		"automountServiceAccountToken": false,
		"enableServiceLinks":           false,
		// A pod forge failed to delete ends itself.
		"activeDeadlineSeconds": int(pullProbeTimeout/time.Second) + 60,
		"securityContext": map[string]any{
			"runAsNonRoot": true, "runAsUser": 65534,
			"seccompProfile": map[string]any{"type": "RuntimeDefault"},
		},
		"containers": containers,
		"volumes":    []any{map[string]any{"name": "command", "emptyDir": map[string]any{}}},
	}
	if site.ServiceAccount != "" {
		spec["serviceAccountName"] = site.ServiceAccount
	}
	if len(site.PullSecrets) > 0 {
		refs := make([]any, len(site.PullSecrets))
		for i, name := range site.PullSecrets {
			refs[i] = map[string]any{"name": name}
		}
		spec["imagePullSecrets"] = refs
	}
	if len(site.NodeSelector) > 0 {
		spec["nodeSelector"] = site.NodeSelector
	}
	if len(site.Tolerations) > 0 {
		spec["tolerations"] = site.Tolerations
	}
	return map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		// Labels of its own only: nothing may select it as part of a workload.
		"metadata": map[string]any{
			"generateName": pullProbeName + "-",
			"namespace":    site.Namespace,
			"labels":       map[string]any{"app.kubernetes.io/managed-by": "forge", "app.kubernetes.io/name": pullProbeName},
		},
		"spec": spec,
	}
}

type pullProbeStatus struct {
	Status struct {
		Conditions []struct {
			Type    string `json:"type"`
			Status  string `json:"status"`
			Message string `json:"message"`
		} `json:"conditions"`
		ContainerStatuses []pullContainerStatus `json:"containerStatuses"`
	} `json:"status"`
}

type pullContainerStatus struct {
	Name    string `json:"name"`
	ImageID string `json:"imageID"`
	State   struct {
		Waiting *struct {
			Reason  string `json:"reason"`
			Message string `json:"message"`
		} `json:"waiting"`
		Running    *struct{} `json:"running"`
		Terminated *struct{} `json:"terminated"`
	} `json:"state"`
}

// judgePull reads one container's status.
func judgePull(c pullContainerStatus) PullOutcome {
	if w := c.State.Waiting; w != nil {
		switch w.Reason {
		case "ErrImagePull", "ImagePullBackOff", "InvalidImageName", "ErrImageNeverPull", "RegistryUnavailable", "SignatureValidationFailed":
			return PullOutcome{State: PullFailed, Why: strings.TrimSpace(w.Reason + ": " + w.Message)}
		case "CreateContainerConfigError", "CreateContainerError", "RunContainerError", "CrashLoopBackOff":
			// Reached only once the image is on the node.
			return PullOutcome{State: PullSucceeded}
		}
	}
	if c.State.Running != nil || c.State.Terminated != nil || c.ImageID != "" {
		return PullOutcome{State: PullSucceeded}
	}
	return PullOutcome{Why: "the image was still being pulled"}
}

// ProbePulls implements ImagePullProber.
func (KubectlPullProber) ProbePulls(ctx context.Context, site PullSite, images []string) (map[string]PullOutcome, error) {
	ctx = withoutWriteFence(ctx)
	// Create only missing bundle prerequisites. Never replace an existing
	// account or namespace. Keep these release objects for the subsequent
	// apply (deleting a namespace could delete unrelated concurrent writes).
	for _, obj := range site.Prerequisites {
		body, err := json.Marshal(obj)
		if err != nil {
			return nil, err
		}
		args := []string{"create", "-f", "-", "-n", site.Namespace}
		if _, err := runChartJSON(ctx, site.Context, args, json.RawMessage(body)); err != nil && !strings.Contains(err.Error(), "AlreadyExists") {
			return nil, fmt.Errorf("create pull probe prerequisite: %w", err)
		}
	}
	body, err := json.Marshal(pullProbePod(site, images))
	if err != nil {
		return nil, err
	}
	out, err := runChartJSON(ctx, site.Context, []string{"create", "-f", "-", "-o", "json"}, json.RawMessage(body))
	if err != nil {
		return nil, fmt.Errorf("create the pull probe pod: %w", err)
	}
	var created struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(out, &created); err != nil || created.Metadata.Name == "" {
		return nil, fmt.Errorf("the pull probe pod was created, but its name could not be read: %v", err)
	}
	name := created.Metadata.Name
	defer func() {
		// Deleted even when the deploy is being cancelled.
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if _, err := runChartJSON(dctx, site.Context, []string{"delete", "pod", name, "-n", site.Namespace, "--wait=false", "--ignore-not-found"}, nil); err != nil {
			fmt.Printf("preflight: could not delete pull probe pod %s/%s (it ends itself): %v\n", site.Namespace, name, err)
		}
	}()

	outcomes := make(map[string]PullOutcome, len(images))
	failingSince := map[string]time.Time{}
	deadline := time.Now().Add(pullProbeTimeout)
	for {
		var pod pullProbeStatus
		raw, _, err := kubectlRead(ctx, site.Context, "get", "pod", name, "-n", site.Namespace, "-o", "json")
		if err == nil {
			err = json.Unmarshal(raw, &pod)
		}
		byName := map[string]pullContainerStatus{}
		for _, c := range pod.Status.ContainerStatuses {
			byName[c.Name] = c
		}
		unscheduled := ""
		for _, c := range pod.Status.Conditions {
			if c.Type == "PodScheduled" && c.Status == "False" {
				unscheduled = "the probe pod was not scheduled: " + c.Message
			}
		}
		expired := ctx.Err() != nil || !time.Now().Add(pullProbePoll).Before(deadline)
		settled := 0
		for i, image := range images {
			o := judgePull(byName[fmt.Sprintf("c%d", i)])
			if o.State == PullUnknown {
				switch {
				case err != nil:
					o.Why = "the probe pod could not be read: " + err.Error()
				case unscheduled != "":
					o.Why = unscheduled
				}
			}
			outcomes[image] = o
			switch o.State {
			case PullSucceeded:
				settled++
			case PullFailed:
				if _, ok := failingSince[image]; !ok {
					failingSince[image] = time.Now()
				}
				if time.Since(failingSince[image]) >= pullProbeSettle {
					settled++
				}
			}
		}
		if settled == len(images) || expired {
			return outcomes, nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(pullProbePoll):
		}
	}
}
