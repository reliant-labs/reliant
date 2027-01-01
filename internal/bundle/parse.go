package bundle

// ONE pass over the render, feeding both halves of a bundle.
//
// The shape and the manifest layer are produced from the same parsed
// documents, in the same order, with the same redaction already applied. That
// is not an optimization — it is the invariant doc §4.2 names: "`shape` is
// computed by the same function that writes the manifests, so the two cannot
// disagree". A bundle whose shape described objects its layer did not carry
// would be a record of a deploy that never happened, and nothing downstream
// could detect it: both halves are sealed under the same digest, so they
// would be consistently wrong.
//
// It is also what makes F-13 structural. [parseStream] redacts every Secret
// value on the way through, so a caller cannot obtain an UNREDACTED document
// from this package at all. [Build]'s canary check is then a proof that the
// one path works, not a filter that has to catch what a second path let
// through.

import (
	"fmt"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/forge/pkg/release"
)

// parsedDoc is one rendered document, decoded, redacted, and placed.
type parsedDoc struct {
	// index is the document's 0-based position in the rendered stream,
	// which IS its apply order: a Namespace before the objects in it, a
	// CRD before its custom resources. The manifest layer's filenames
	// carry it so an unpacked bundle applies in the order it was rendered
	// rather than in whatever order a directory listing returns.
	index int
	// body is the decoded document AFTER secret redaction.
	body any
	meta docMeta
	// phase is where the object sits relative to the release's workloads,
	// from the SAME classifier forge's direct apply uses.
	phase release.Phase
	// clusters are the clusters the deploy layer routes this document to,
	// read off the stream's `# cluster:` header. Empty means the document
	// is attributed to no cluster.
	clusters []string
	// rendered is the document's original YAML text, which
	// [release.ImagesIn] searches. It is the UNREDACTED text and is never
	// written anywhere: a Secret's text would carry its value.
	rendered string
}

// parseStream decodes the annotated manifest stream into documents, redacting
// every Secret value as it goes.
func parseStream(stream string) ([]parsedDoc, error) {
	var out []parsedDoc
	for i, doc := range splitStream(stream) {
		var body any
		if err := yaml.Unmarshal([]byte(doc.yaml), &body); err != nil {
			return nil, fmt.Errorf("manifest document %d does not parse as YAML: %w", i+1, err)
		}
		if body == nil {
			continue
		}
		body = release.RedactSecrets(body)
		meta := readMeta(body)
		if meta.kind == "" || meta.name == "" {
			return nil, fmt.Errorf("manifest document %d has no kind or metadata.name", i+1)
		}
		phase, err := release.ClassifyPhase(meta.kind, meta.name, meta.annotations)
		if err != nil {
			return nil, fmt.Errorf("manifest document %d: %w", i+1, err)
		}
		out = append(out, parsedDoc{
			index:    len(out),
			body:     body,
			meta:     meta,
			phase:    phase,
			clusters: doc.clusters,
			rendered: doc.yaml,
		})
	}
	return out, nil
}

// shapeObjects projects parsed documents into one [release.ShapeObject] per
// (document, cluster) pair.
//
// PER PAIR, not per document: an unattributed env-level resource is applied
// to every cluster the env deploys to, and drift is a per-cluster fact — the
// same Namespace can be correct on one cluster and missing from another. A
// shape that named it once could not say which.
// docUnit is the delivery unit an object belongs to.
func docUnit(doc parsedDoc) string {
	if doc.meta.unit != "" {
		return doc.meta.unit
	}
	return release.DefaultDeliveryUnit
}

// treeLabel is "<unit>/<phase>" for a document on a v2 cluster, "" on a flat
// one.
func treeLabel(doc parsedDoc, cluster string) string {
	if release.FlatCluster(cluster) {
		return ""
	}
	return docUnit(doc) + "/" + string(doc.phase)
}

func shapeObjects(docs []parsedDoc, images map[string]string, statefulWorkloads []string) ([]release.ShapeObject, error) {
	stateful := map[string]bool{}
	for _, name := range statefulWorkloads {
		stateful[name] = true
	}
	var out []release.ShapeObject
	for _, doc := range docs {
		hash, configHash, err := release.ObjectHashes(doc.body, images)
		if err != nil {
			return nil, fmt.Errorf("hash %s %s: %w", doc.meta.kind, doc.meta.name, err)
		}
		obj := release.ShapeObject{
			APIVersion: doc.meta.apiVersion,
			Kind:       doc.meta.kind,
			Namespace:  doc.meta.namespace,
			Name:       doc.meta.name,
			Workload:   doc.meta.workload,
			Hash:       hash,
			ConfigHash: configHash,
			Images:     release.ImagesIn(doc.rendered, images),
			Stateful:   stateful[doc.meta.workload],
			Identity:   identityOf(doc.meta.kind, doc.body),
		}
		// A document attributed to no cluster is still part of the env's
		// shape — a host-only env renders objects nobody applies, and a
		// reader has to see them rather than have them silently dropped.
		if len(doc.clusters) == 0 {
			out = append(out, obj)
			continue
		}
		for _, c := range doc.clusters {
			perCluster := obj
			perCluster.Cluster = c
			perCluster.Tree = treeLabel(doc, c)
			out = append(out, perCluster)
		}
	}
	return collapseIdentical(out)
}

// objectSummaries describes every object of shape ([release.SummarizeObject])
// from the same documents shapeObjects hashed, replicated per cluster the way
// shapeObjects replicates them, and ordered like shape.Objects. Two documents
// on one key were already proved identical by collapseIdentical, so the first
// one's summary is the object's.
func objectSummaries(docs []parsedDoc, shape release.Shape) []release.ObjectSummary {
	byKey := map[release.ObjectKey]release.ObjectSummary{}
	for _, doc := range docs {
		summary, parts := release.SummarizeObject(doc.meta.kind, doc.body)
		clusters := doc.clusters
		if len(clusters) == 0 {
			clusters = []string{""}
		}
		for _, c := range clusters {
			key := release.ObjectKey{Cluster: c, Kind: doc.meta.kind, Namespace: doc.meta.namespace, Name: doc.meta.name}
			if _, seen := byKey[key]; !seen {
				byKey[key] = release.ObjectSummary{Key: key, Summary: summary, Parts: parts}
			}
		}
	}
	out := make([]release.ObjectSummary, 0, len(shape.Objects))
	for _, o := range shape.Objects {
		if s, ok := byKey[o.Key()]; ok {
			out = append(out, s)
		}
	}
	return release.BoundObjectSummaries(out)
}

// collapseIdentical resolves two documents that land on ONE ObjectKey, which
// is what a deploy does to them and therefore what the projection must say.
//
// This agrees with `kubectl apply`, which is the projection's whole contract.
// Two IDENTICAL documents under one key are indistinguishable to a deploy:
// applying the same bytes twice leaves the same object, so the shape names it
// once. That case is legitimate — two independent declarations can each
// require a namespace to exist, and forge's own render replicates an
// unattributed env-level object to every cluster.
//
// Two DIFFERENT bodies under one key are REFUSED, because `kubectl apply` is
// last-wins: the surviving object depends on document order, so the render
// silently decides which writer won. That is the "two writers, one object"
// conflict a shape exists to expose, and a shape that merged it would record
// a deploy nobody declared.
//
// The error names the key AND what differs, because the question a reader has
// next is which declaration to change, and a bare "duplicate" sends them to
// re-derive it from the render.
func collapseIdentical(objects []release.ShapeObject) ([]release.ShapeObject, error) {
	seen := map[release.ObjectKey]release.ShapeObject{}
	out := make([]release.ShapeObject, 0, len(objects))
	for _, obj := range objects {
		key := obj.Key()
		prior, duplicate := seen[key]
		if !duplicate {
			seen[key] = obj
			out = append(out, obj)
			continue
		}
		if prior.Hash == obj.Hash {
			// Same bytes: one apply, one object, named once.
			continue
		}
		return nil, fmt.Errorf(
			"%w: %s is declared twice with different content (%s vs %s) — a deploy applies both and the last one wins, so one declaration silently overwrites the other; make them identical or remove one",
			release.ErrInvalid, key, prior.Hash, obj.Hash)
	}
	return out, nil
}

// splitSecrets separates every `kind: Secret` document from the rest.
//
// A SECRET NEVER RIDES THE BUNDLE, not even redacted. A redacted Secret in the
// manifest layer is applied by the reconciler as-is, so the cluster receives
// the redaction marker instead of the value — and a reconciler with prune on
// owns the object, so dropping it from a later render deletes it. Both are
// wrong for a credential. The bundle names the Secrets the env requires
// instead, and `forge env deploy` syncs the values to the cluster itself.
func splitSecrets(docs []parsedDoc) ([]parsedDoc, []release.BundleSecretRef) {
	kept := make([]parsedDoc, 0, len(docs))
	seen := map[release.BundleSecretRef]bool{}
	var refs []release.BundleSecretRef
	for _, doc := range docs {
		if doc.meta.kind != "Secret" {
			kept = append(kept, doc)
			continue
		}
		clusters := doc.clusters
		if len(clusters) == 0 {
			clusters = []string{""}
		}
		for _, cluster := range clusters {
			ref := release.BundleSecretRef{Cluster: cluster, Namespace: doc.meta.namespace, Name: doc.meta.name}
			if !seen[ref] {
				seen[ref] = true
				refs = append(refs, ref)
			}
		}
	}
	sort.Slice(refs, func(i, j int) bool {
		a, b := refs[i], refs[j]
		if a.Cluster != b.Cluster {
			return a.Cluster < b.Cluster
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.Name < b.Name
	})
	for i := range kept {
		kept[i].index = i
	}
	return kept, refs
}

// mergeSecretRefs unions two name lists, sorted and de-duplicated.
func mergeSecretRefs(a, b []release.BundleSecretRef) []release.BundleSecretRef {
	seen := map[release.BundleSecretRef]bool{}
	var out []release.BundleSecretRef
	for _, ref := range append(append([]release.BundleSecretRef(nil), a...), b...) {
		if !seen[ref] {
			seen[ref] = true
			out = append(out, ref)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		x, y := out[i], out[j]
		if x.Cluster != y.Cluster {
			return x.Cluster < y.Cluster
		}
		if x.Namespace != y.Namespace {
			return x.Namespace < y.Namespace
		}
		return x.Name < y.Name
	})
	return out
}

// SecretDocument is one rendered `kind: Secret`, UNREDACTED, with the clusters
// the deploy layer routes it to. It exists for the deploy-time Secret sync and
// must never be written to a bundle.
type SecretDocument struct {
	Clusters  []string
	Namespace string
	Name      string
	Body      map[string]any
}

// SecretDocuments extracts the Secret documents of a rendered stream with
// their values intact, in stream order.
func SecretDocuments(stream string) ([]SecretDocument, error) {
	var out []SecretDocument
	for i, doc := range splitStream(stream) {
		var body map[string]any
		if err := yaml.Unmarshal([]byte(doc.yaml), &body); err != nil {
			return nil, fmt.Errorf("manifest document %d does not parse as YAML: %w", i+1, err)
		}
		if body == nil || body["kind"] != "Secret" {
			continue
		}
		meta := readMeta(body)
		out = append(out, SecretDocument{Clusters: doc.clusters, Namespace: meta.namespace, Name: meta.name, Body: body})
	}
	return out, nil
}

// staticSitesWithNamedAPIs names every forge StaticSite in docs whose spec
// declares named same-origin APIs (spec.apis), in stream order.
func staticSitesWithNamedAPIs(docs []parsedDoc) []string {
	var out []string
	for _, d := range docs {
		if d.meta.kind != "StaticSite" || !strings.HasPrefix(d.meta.apiVersion, "forge.dev/") {
			continue
		}
		body, _ := d.body.(map[string]any)
		if len(mapAt(mapAt(body, "spec"), "apis")) > 0 {
			out = append(out, d.meta.name)
		}
	}
	return out
}

// staticSitesWhere names every forge StaticSite in docs whose spec satisfies
// want, in stream order.
func staticSitesWhere(docs []parsedDoc, want func(spec map[string]any) bool) []string {
	var out []string
	for _, d := range docs {
		if d.meta.kind != "StaticSite" || !strings.HasPrefix(d.meta.apiVersion, "forge.dev/") {
			continue
		}
		body, _ := d.body.(map[string]any)
		if want(mapAt(body, "spec")) {
			out = append(out, d.meta.name)
		}
	}
	return out
}

// specClusterAPIs: the spec names a workload on the control plane's own
// cluster as a same-origin API.
func specClusterAPIs(spec map[string]any) bool {
	return len(mapAt(spec, "clusterAPIs")) > 0
}

// specMarkdownNegotiation: the spec asks for Markdown negotiation.
func specMarkdownNegotiation(spec map[string]any) bool {
	v, _ := spec["markdownNegotiation"].(bool)
	return v
}

// specKeepAssetReleases: the spec declares its asset retention depth.
func specKeepAssetReleases(spec map[string]any) bool {
	_, ok := spec["keepAssetReleases"]
	return ok
}

// specEdgeLogsOff: the spec opts out of edge logs (an explicit false).
func specEdgeLogsOff(spec map[string]any) bool {
	v, ok := spec["edgeLogs"].(bool)
	return ok && !v
}

// EdgeLogsOffIfHonouredAnnotation marks a forge StaticSite carrying the
// IMPLICIT edge-log opt-out: its env disabled observability
// (`Observability {enabled = False}`) without naming edge logs. Build
// removes it, and writes `edgeLogs: false` into the spec only for a reader
// that advertises release.CapabilityHonorsEdgeLogOptOut; for one that does
// not, the site is recorded exactly as before the field, never refused. The
// opt-out still holds there: a control plane without the capability collects
// no per-env edge logs, and its edge worker ships only with it.
const EdgeLogsOffIfHonouredAnnotation = "forge.dev/edge-logs-off-if-honoured"

// resolveImplicitEdgeLogOptOut applies EdgeLogsOffIfHonouredAnnotation to
// docs in place.
func resolveImplicitEdgeLogOptOut(docs []parsedDoc, honoured bool) {
	for _, d := range docs {
		if d.meta.kind != "StaticSite" || !strings.HasPrefix(d.meta.apiVersion, "forge.dev/") {
			continue
		}
		body, _ := d.body.(map[string]any)
		meta := mapAt(body, "metadata")
		ann := mapAt(meta, "annotations")
		if _, ok := ann[EdgeLogsOffIfHonouredAnnotation]; !ok {
			continue
		}
		delete(ann, EdgeLogsOffIfHonouredAnnotation)
		if len(ann) == 0 {
			delete(meta, "annotations")
		}
		spec := mapAt(body, "spec")
		if !honoured || spec == nil {
			continue
		}
		if _, set := spec["edgeLogs"]; !set {
			spec["edgeLogs"] = false
		}
	}
}

// parseStreamFor is parseStream with the implicit edge-log opt-out resolved
// for the reader the bundle is recorded in.
func parseStreamFor(stream string, r *release.BundleReader) ([]parsedDoc, error) {
	docs, err := parseStream(stream)
	if err != nil {
		return nil, err
	}
	resolveImplicitEdgeLogOptOut(docs, r.Supports(release.CapabilityHonorsEdgeLogOptOut))
	return docs, nil
}
