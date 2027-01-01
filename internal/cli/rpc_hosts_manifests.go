package cli

// The containers of objects an env declares outside forge.Workload: a
// forge.Manifests Deployment may run the project's own image, and so answer
// its rpcs. `forge obs removed-rpcs` counts one whose image an env's build
// produces (rpcHostsOf) and names the rest (rpcHostsUnread).

import (
	"encoding/json"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"

	"github.com/reliant-labs/forge/internal/obsbackend"
)

// manifestContainer is one container of a pod spec in output.manifests.
type manifestContainer struct {
	Object      string // "Deployment/namespace/temporal", or "Deployment/temporal" without a namespace
	Image       string
	Command     []string
	ServiceName string // its OTEL_SERVICE_NAME, when set to a literal
}

// manifestContainers reads every container, init containers and sidecars
// included, of the rendered objects. A forge.Workload is a Workload object
// there, never a pod spec, so these are all declared some other way. Pod specs
// are found by their shape, so a CronJob's, a List item's and a custom
// resource's (an Argo Rollout) are read as a Deployment's is.
func manifestContainers(render []byte) ([]manifestContainer, error) {
	var out struct {
		Manifests []map[string]any `json:"manifests"`
	}
	if err := json.Unmarshal(render, &out); err != nil {
		return nil, err
	}
	var found []manifestContainer
	for _, m := range out.Manifests {
		found = appendContainers(found, "", m)
	}
	return found, nil
}

func appendContainers(out []manifestContainer, object string, v any) []manifestContainer {
	switch v := v.(type) {
	case []any:
		for _, item := range v {
			out = appendContainers(out, object, item)
		}
	case map[string]any:
		if kind, _ := v["kind"].(string); kind != "" {
			if meta, _ := v["metadata"].(map[string]any); meta != nil {
				if n, _ := meta["name"].(string); n != "" {
					object = kind + "/" + n
					if ns, _ := meta["namespace"].(string); ns != "" {
						object = kind + "/" + ns + "/" + n
					}
				}
			}
		}
		for _, key := range slices.Sorted(maps.Keys(v)) {
			field := v[key]
			if list, ok := field.([]any); ok && (key == "containers" || key == "initContainers") {
				for _, item := range list {
					if c, ok := containerOf(object, item); ok {
						out = append(out, c)
					}
				}
				continue
			}
			out = appendContainers(out, object, field)
		}
	}
	return out
}

func containerOf(object string, v any) (manifestContainer, bool) {
	raw, err := json.Marshal(v)
	if err != nil {
		return manifestContainer{}, false
	}
	var c struct {
		Image   string   `json:"image"`
		Command []string `json:"command"`
		Env     []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"env"`
	}
	if json.Unmarshal(raw, &c) != nil || c.Image == "" {
		return manifestContainer{}, false
	}
	out := manifestContainer{Object: object, Image: c.Image, Command: c.Command}
	for _, e := range c.Env {
		if e.Name == "OTEL_SERVICE_NAME" {
			out.ServiceName = e.Value
		}
	}
	return out, true
}

// onlySleeps reports whether the container runs `sleep` in place of its
// image's entrypoint (an image pre-pull), so nothing in the image runs.
func (c manifestContainer) onlySleeps() bool {
	return len(c.Command) > 0 && path.Base(c.Command[0]) == "sleep"
}

// builtBy are the env's workloads whose build produces the container's image,
// by repository: a tag or digest says which build of it, not whose.
func (c manifestContainer) builtBy(e *KCLEntities) []WorkloadEntity {
	repo := canonicalRepository(c.Image)
	var out []WorkloadEntity
	for _, w := range e.Workloads {
		if w.Build.Type == "" {
			continue
		}
		refs := []string{w.Image, w.BuildImage, w.Spec.Image}
		if w.OnRuntime(RuntimeHosted) && w.Image != "" {
			refs = append(refs, hostedImageForDecl(e, imageRepository(w.Image)))
		}
		qualified, matches := false, false
		for _, ref := range refs {
			if strings.Contains(imageRepository(ref), "/") {
				qualified = true
				matches = matches || canonicalRepository(ref) == repo
			}
		}
		// An artifact with no registry declared is pushed wherever the build
		// is told to, under its name.
		if matches || (!qualified && w.Image != "" && imageRepository(w.Image) == repositoryName(repo)) {
			out = append(out, w)
		}
	}
	return out
}

// canonicalRepository is an image's repository with docker's defaults spelled
// out, so "acme/api" and "docker.io/acme/api:v1" are one.
func canonicalRepository(image string) string {
	repo := imageRepository(image)
	if r, err := name.NewRepository(repo, name.WeakValidation); err == nil {
		return r.Name()
	}
	return repo
}

// manifestHosts are the containers among the env's raw objects that run an
// image the env builds, once for each build that produces it. taken are the
// telemetry names of its workloads.
func manifestHosts(e *KCLEntities, taken map[string]bool) []obsbackend.RPCHost {
	var out []obsbackend.RPCHost
	guessed := map[string]string{} // by object: its containers share a pod
	for _, c := range e.ManifestContainers {
		builds := c.builtBy(e)
		if len(builds) == 0 || c.onlySleeps() {
			continue
		}
		service := c.ServiceName
		if service == "" {
			// Its name in telemetry is a guess. Another service's metrics
			// must not vouch for it.
			if service = guessed[c.Object]; service == "" {
				if service = repositoryName(c.Object); taken[service] {
					service = c.Object
				}
				guessed[c.Object] = service
			}
		}
		taken[service] = true
		for _, w := range builds {
			h := buildHost(w)
			h.Service, h.Object = service, c.Object
			if !slices.Contains(out, h) {
				out = append(out, h)
			}
		}
	}
	return out
}

// rpcHostsUnread names what the env runs that rpcHostsOf does not judge,
// "Kind/namespace/name" (or "Kind/name" without a namespace), sorted: raw
// objects running an image no build of the env
// produces, which proves nothing about whose code is in it, and the charts and
// generated YAML that are not in the render.
func rpcHostsUnread(e *KCLEntities) []string {
	judged := map[string]bool{}
	for _, c := range e.ManifestContainers {
		if len(c.builtBy(e)) > 0 {
			judged[c.Object] = true
		}
	}
	var out []string
	for _, c := range e.ManifestContainers {
		if !judged[c.Object] {
			out = append(out, c.Object)
		}
	}
	for _, h := range e.HelmCharts {
		out = append(out, "HelmChart/"+h.Name)
	}
	for _, w := range e.ClusterWork {
		if strings.HasPrefix(w, "HelmChart/") || strings.HasPrefix(w, "Generated/") {
			out = append(out, w)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
