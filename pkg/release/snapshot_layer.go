package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// ReadSnapshotResources validates the archive with the existing shared ingest
// gate, then returns every desired object with its exact serialized bytes and
// delivery placement. It does not infer ownership; callers must declare it.
func ReadSnapshotResources(layer []byte) ([]SnapshotResource, error) {
	summary, err := ValidateManifestsLayer(bytes.NewReader(layer))
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	gz, err := gzip.NewReader(bytes.NewReader(layer))
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(io.LimitReader(gz, manifestsLayerMaxStream+1))
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, e
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		b, e := io.ReadAll(io.LimitReader(tr, ManifestsLayerMaxFileBytes+1))
		if e != nil {
			return nil, e
		}
		files[h.Name] = b
	}
	var out []SnapshotResource
	for _, o := range summary.Objects {
		group := ""
		if p := strings.Split(o.APIVersion, "/"); len(p) == 2 {
			group = p[0]
		}
		clusterSegment := strings.Split(o.Path, "/")[1]
		// Summary.Cluster is the sanitized path segment, not the actual destination.
		// Callers map it to the declared destination; validation below does the same.
		phase := o.Phase
		if phase == "" {
			phase = "rollout"
		}
		orderText := strings.SplitN(path.Base(o.Path), "-", 2)[0]
		order, err := strconv.Atoi(orderText)
		if err != nil || order < 0 {
			return nil, snapshotBad("manifest filename does not preserve apply order")
		}
		out = append(out, SnapshotResource{Order: order, Key: ResourceKey{Cluster: clusterSegment, Group: group, Kind: o.Kind, Namespace: o.Namespace, Name: o.Name}, Spec: files[o.Path], Digest: SpecDigest(files[o.Path]), Tree: path.Dir(o.Path), Phase: phase})
	}
	return out, nil
}

// ReadSnapshotAssets validates and reads the non-applied layer inventory.
func ReadSnapshotAssets(layer []byte) ([]SnapshotAsset, error) {
	summary, err := ValidateManifestsLayer(bytes.NewReader(layer))
	if err != nil {
		return nil, err
	}
	wanted := map[string]bool{}
	for _, name := range summary.Artifacts {
		wanted[name] = true
	}
	gz, err := gzip.NewReader(bytes.NewReader(layer))
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(io.LimitReader(gz, manifestsLayerMaxStream+1))
	var out []SnapshotAsset
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, e
		}
		if !wanted[h.Name] {
			continue
		}
		// Artifacts are bounded by the layer total, as in ValidateManifestsLayer.
		b, e := io.ReadAll(io.LimitReader(tr, ManifestsLayerMaxBytes+1))
		if e != nil {
			return nil, e
		}
		out = append(out, SnapshotAsset{Path: h.Name, Data: b, Digest: SpecDigest(b)})
	}
	return out, nil
}

// ValidateSnapshotLayer proves exact config/layer agreement, including named
// runtime container slots. Registry callers must additionally verify OCI
// manifest/config/layer descriptor digests and admission/authorization.
func ValidateSnapshotLayer(s Snapshot, layer []byte) error {
	if err := s.Validate(); err != nil {
		return err
	}
	actual, err := ReadSnapshotResources(layer)
	if err != nil {
		return err
	}
	if len(actual) != len(s.Resources) {
		return snapshotBad("snapshot/layer resource count mismatch")
	}
	clusters := map[string]string{}
	for _, c := range s.Consumers {
		segment := strings.TrimPrefix(BundleClusterPath(c.Key.Cluster), BundleManifestsPrefix+"/")
		if old, ok := clusters[segment]; ok && old != c.Key.Cluster {
			return snapshotBad("ambiguous cluster path")
		}
		clusters[segment] = c.Key.Cluster
	}
	expected := map[ResourceKey]SnapshotResource{}
	for _, r := range s.Resources {
		expected[r.Key] = r
	}
	for _, r := range actual {
		cluster, ok := clusters[r.Key.Cluster]
		if !ok {
			return snapshotBad("layer contains undeclared destination")
		}
		r.Key.Cluster = cluster
		want, ok := expected[r.Key]
		if !ok || !bytes.Equal(r.Spec, want.Spec) || r.Tree != want.Tree || r.Phase != want.Phase || r.Order != want.Order {
			return snapshotBad("snapshot/layer bytes or placement disagree for %v", r.Key)
		}
		delete(expected, r.Key) // duplicate objects may not hide a missing one
	}
	assets, err := ReadSnapshotAssets(layer)
	if err != nil {
		return err
	}
	if len(assets) != len(s.Assets) {
		return snapshotBad("snapshot/layer asset count mismatch")
	}
	byPath := map[string]SnapshotAsset{}
	for _, a := range s.Assets {
		byPath[a.Path] = a
	}
	for _, a := range assets {
		want, ok := byPath[a.Path]
		if !ok || !bytes.Equal(want.Data, a.Data) || want.Digest != a.Digest {
			return snapshotBad("snapshot/layer asset bytes mismatch")
		}
	}
	return ValidateSnapshotBindings(s)
}

// ValidateSnapshotBindings checks all runtime container images against exact
// workload/slot identities. Every image-bearing resource needs known owners;
// no bare repository or container-list-position fallback is permitted.
func ValidateSnapshotBindings(s Snapshot) error {
	type boundSlot struct {
		artifact SnapshotArtifact
		ref      string // BindingReference: the exact image a container carries
	}
	bindings := map[ConsumerKey]map[string]boundSlot{}
	for _, b := range s.Bindings {
		if bindings[b.Consumer] == nil {
			bindings[b.Consumer] = map[string]boundSlot{}
		}
		a := s.Artifacts[b.Artifact]
		bindings[b.Consumer][b.Slot] = boundSlot{artifact: a, ref: BindingReference(a, b)}
	}
	seen := map[ConsumerKey]map[string]bool{}
	for _, r := range s.Resources {
		var body map[string]any
		if err := yaml.Unmarshal(r.Spec, &body); err != nil {
			return snapshotBad("invalid resource bytes: %v", err)
		}
		meta, _ := body["metadata"].(map[string]any)
		api, _ := body["apiVersion"].(string)
		kind, _ := body["kind"].(string)
		name, _ := meta["name"].(string)
		ns, _ := meta["namespace"].(string)
		group := ""
		if p := strings.Split(api, "/"); len(p) == 2 {
			group = p[0]
		}
		if name != r.Key.Name || kind != r.Key.Kind || ns != r.Key.Namespace || group != r.Key.Group {
			return snapshotBad("resource key/body mismatch %v", r.Key)
		}
		spec, _ := body["spec"].(map[string]any)
		if api == "forge.dev/v1alpha1" && kind == "Workload" {
			// Managed Workload's primary image is spec.image, not a Pod
			// template, and each sidecar's is spec.sidecars[].image: the
			// runtime slots are exactly those, named as the release binds
			// them (container:<workload>, then container:<sidecar> or, for a
			// native one, init:<sidecar>). Its explicit sole owner names them.
			// Do not infer any other runtime slot, even when its digest
			// happens to agree.
			if len(r.Owners) != 1 || r.Owners[0].Cluster != r.Key.Cluster || r.Owners[0].Workload != name {
				return snapshotBad("managed Workload requires its exact sole consumer owner")
			}
			owner := r.Owners[0]
			image, _ := spec["image"].(string)
			slots := map[string]string{"container:" + owner.Workload: image}
			for _, field := range []string{"initContainers", "containers"} {
				if value, present := spec[field]; present && value != nil {
					list, ok := value.([]any)
					if !ok || len(list) != 0 {
						return snapshotBad("managed Workload supports only its declared primary and sidecar runtime slots")
					}
				}
			}
			if value, present := spec["sidecars"]; present && value != nil {
				list, ok := value.([]any)
				if !ok {
					return snapshotBad("managed Workload sidecars are not a list")
				}
				for _, raw := range list {
					sc, ok := raw.(map[string]any)
					if !ok {
						return snapshotBad("invalid managed Workload sidecar")
					}
					scName, _ := sc["name"].(string)
					scImage, _ := sc["image"].(string)
					prefix := "container:"
					if native, _ := sc["native"].(bool); native {
						prefix = "init:"
					}
					slot := prefix + scName
					if _, dup := slots[slot]; dup || scName == "" {
						return snapshotBad("managed Workload sidecar slot %s is declared twice or unnamed", slot)
					}
					slots[slot] = scImage
				}
			}
			runtimeSlots := 0
			for candidate := range bindings[owner] {
				if strings.HasPrefix(candidate, "container:") || strings.HasPrefix(candidate, "init:") {
					runtimeSlots++
				}
			}
			if runtimeSlots != len(slots) {
				return snapshotBad("managed Workload image/primary binding mismatch for %v", owner)
			}
			for slot, ref := range slots {
				a, exists := bindings[owner][slot]
				if !exists || a.artifact.Kind != KindOCI || ref != a.ref {
					return snapshotBad("managed Workload image/primary binding mismatch for %v/%s", owner, slot)
				}
			}
			if seen[owner] == nil {
				seen[owner] = map[string]bool{}
			}
			for slot := range slots {
				seen[owner][slot] = true
			}
			continue
		}
		if api == "forge.dev/v1alpha1" && kind == "StaticSite" {
			// A hosted site serves `releaseRepository@liveDigest`. It must be
			// EXACTLY its frontend consumer's bound site release: the record
			// the platform applies and the binding a reader audits cannot
			// name different bytes. The owner is the frontend of the same
			// name in the record's own tree.
			owner := ConsumerKey{Cluster: r.Key.Cluster, Workload: name}
			owned := false
			for _, o := range r.Owners {
				owned = owned || o == owner
			}
			a, exists := bindings[owner]["frontend"]
			repository, _ := spec["releaseRepository"].(string)
			digest, _ := spec["liveDigest"].(string)
			if !owned || !exists || a.artifact.Kind != KindOCI || repository != a.artifact.Location || digest != a.artifact.Content {
				return snapshotBad("StaticSite %s does not serve its frontend's bound site release", name)
			}
			if seen[owner] == nil {
				seen[owner] = map[string]bool{}
			}
			seen[owner]["frontend"] = true
			continue
		}
		if kind == "CronJob" {
			jt, _ := spec["jobTemplate"].(map[string]any)
			spec, _ = jt["spec"].(map[string]any)
		}
		if kind != "Pod" {
			tpl, _ := spec["template"].(map[string]any)
			spec, _ = tpl["spec"].(map[string]any)
		}
		for _, list := range []struct{ field, prefix string }{{"containers", "container:"}, {"initContainers", "init:"}} {
			containers, _ := spec[list.field].([]any)
			for _, raw := range containers {
				container, ok := raw.(map[string]any)
				if !ok {
					return snapshotBad("invalid container")
				}
				name, _ := container["name"].(string)
				image, _ := container["image"].(string)
				slot := list.prefix + name
				matched := false
				for _, owner := range r.Owners {
					a, exists := bindings[owner][slot]
					if exists {
						if a.artifact.Kind != KindOCI || image != a.ref {
							return snapshotBad("image/binding mismatch for %v/%s", owner, slot)
						}
						if seen[owner] == nil {
							seen[owner] = map[string]bool{}
						}
						seen[owner][slot] = true
						matched = true
					}
				}
				if !matched {
					return snapshotBad("undeclared runtime image slot %s in %v", slot, r.Key)
				}
			}
		}
	}
	for key, slots := range bindings {
		for slot := range slots {
			if (strings.HasPrefix(slot, "container:") || strings.HasPrefix(slot, "init:")) && !seen[key][slot] {
				return fmt.Errorf("%w: consumer %v slot %s has no runtime resource", ErrInvalid, key, slot)
			}
			// A hosted frontend's site release is served only by its record.
			if slot == "frontend" && key.Cluster == BundleHostedCluster && !seen[key][slot] {
				return fmt.Errorf("%w: hosted frontend %v has no StaticSite record", ErrInvalid, key)
			}
		}
	}
	return nil
}
