package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"

	"github.com/reliant-labs/forge/pkg/dashspec"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/telemetry"
)

// validateEnvTelemetry checks the env's declared telemetry (forge.Telemetry,
// decoded into entities.Telemetry) for what its KCL schema cannot: RE2
// syntax, a service_name used twice, a port name the workload does not
// declare, a cluster the env does not declare, and the hosted rules. Nil when
// the env declares none.
// checkEnvTelemetry validates the env's declared telemetry and, when it is
// valid, prints its notes (envTelemetryWarnings) and the deprecation
// warnings of ML components scraped through their own fields
// (mlScrapeDeprecations), of cluster telemetry targets no node agent
// collects (uncollectedTelemetryWarnings), of forge.NodeAgents that do
// nothing (noopNodeAgentWarnings) and of Kubernetes inventory declarations
// that ship nothing (kubernetesInventoryWarnings) on errOut.
func checkEnvTelemetry(errOut io.Writer, envName string, entities *KCLEntities) error {
	if err := validateEnvTelemetry(envName, entities); err != nil {
		return err
	}
	for _, w := range envTelemetryWarnings(entities) {
		fmt.Fprintln(errOut, w.Error())
	}
	for _, w := range mlScrapeDeprecations(entities) {
		fmt.Fprintln(errOut, w)
	}
	for _, w := range uncollectedTelemetryWarnings(entities) {
		fmt.Fprintln(errOut, w)
	}
	for _, w := range noopNodeAgentWarnings(entities) {
		fmt.Fprintln(errOut, w)
	}
	for _, w := range kubernetesInventoryWarnings(entities) {
		fmt.Fprintln(errOut, w)
	}
	return nil
}

// envTelemetryWarnings are telemetry.Warnings for the env's declared telemetry.
func envTelemetryWarnings(entities *KCLEntities) []telemetry.Problem {
	if entities == nil {
		return nil
	}
	return telemetry.Warnings(entities.Telemetry)
}

func validateEnvTelemetry(envName string, entities *KCLEntities) error {
	if entities == nil || len(entities.Telemetry) == 0 {
		return nil
	}
	return telemetry.Validate(entities.Telemetry, telemetry.Options{
		Env:               envName,
		Clusters:          envKubeContexts(entities),
		ValidateDashboard: validateTelemetryDashboard,
	})
}

// validateTelemetryDashboard is telemetry.Options.ValidateDashboard:
// dashspec.ParseDashboard, the validator a release cut runs, so a declared
// dashboard is refused at render with the same message generate and the cut
// give it. pkg/telemetry takes it as a func to stay a dependency leaf.
func validateTelemetryDashboard(name string, raw []byte) error {
	_, err := dashspec.ParseDashboard(name, raw)
	return err
}

// envKubeContexts is every kubectl context the env's declaration names: its
// clusters, its primary target, its cluster-bound workloads, its manifest
// groups, its HelmCharts' and NodeAgents' clusters and the clusters it
// connects to. Never nil, so an env that declares no cluster refuses a target
// that names one.
func envKubeContexts(e *KCLEntities) []string {
	set := map[string]bool{}
	add := func(c string) {
		if c != "" {
			set[c] = true
		}
	}
	for _, c := range e.Clusters {
		add(c.Context)
		add(c.Name)
	}
	if e.ClusterTarget != nil {
		add(e.ClusterTarget.Cluster)
	}
	for _, w := range e.Workloads {
		if w.Runtime.Cluster != nil {
			add(w.Runtime.Cluster.Cluster)
		}
	}
	for _, g := range e.ManifestOwners {
		add(g.Cluster)
	}
	// A HelmChart installs into its cluster, so its pods are what an
	// Observability.telemetry entry there scrapes, agent or not.
	for _, h := range e.HelmCharts {
		add(h.Cluster)
	}
	for _, m := range e.ManifestClusters {
		add(m.Cluster)
	}
	// A forge.NodeAgent's cluster is one the env declares, agent rendered or
	// not (an env with no destination renders none).
	for _, n := range e.NodeAgents {
		add(n.Cluster)
	}
	for name, ctx := range e.ConnectedClusters {
		add(name)
		add(ctx)
	}
	out := make([]string, 0, len(set))
	for c := range set {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// envRenderJSONSchema names the document `forge env render --json` prints.
const envRenderJSONSchema = "forge.env-render/v1"

// envRenderDocument is `forge env render --json`: the objects the --list
// view prints, and the env's declared telemetry, normalized (the
// pkg/telemetry.Target contract every collector consumes). Fields are added,
// never renamed.
type envRenderDocument struct {
	Schema    string               `json:"schema"`
	Project   string               `json:"project"`
	Env       string               `json:"env"`
	Namespace string               `json:"namespace,omitempty"`
	Clusters  []string             `json:"clusters"`
	Objects   []envRenderDocObject `json:"objects"`
	// Telemetry is [] when the env declares none.
	Telemetry []telemetry.Target `json:"telemetry"`
	// Frontends is each frontend's runtime and runtime config document
	// (env_render_frontends.go). [] when the env declares none.
	Frontends []envRenderDocFrontend `json:"frontends"`
	// Protection is the access gate of each protected hosted workload and
	// frontend, as the release shape records it (release.ShapeProtection).
	// Absent when every binding is public.
	Protection []release.ShapeProtection `json:"protection,omitempty"`
}

// envRenderDocObject is one rendered object, as the --list row shows it.
type envRenderDocObject struct {
	Clusters  []string `json:"clusters"`
	Kind      string   `json:"kind"`
	Namespace string   `json:"namespace,omitempty"`
	Name      string   `json:"name"`
	App       string   `json:"app,omitempty"`
	// Chart names the forge.HelmChart the object was templated from.
	Chart string `json:"chart,omitempty"`
}

func writeRenderedJSON(w io.Writer, project, envName, namespace string, clusters []string, objects []renderedObject, entities *KCLEntities) error {
	doc := envRenderDocument{
		Schema:    envRenderJSONSchema,
		Project:   project,
		Env:       envName,
		Namespace: namespace,
		Clusters:  append([]string{}, clusters...),
		Objects:   make([]envRenderDocObject, 0, len(objects)),
		Telemetry: []telemetry.Target{},
		Frontends: renderDocFrontends(entities),
	}
	for _, o := range objects {
		doc.Objects = append(doc.Objects, envRenderDocObject{
			Clusters: append([]string{}, o.Clusters...), Kind: o.Kind, Namespace: o.Namespace, Name: o.Name, App: o.App, Chart: o.Chart,
		})
	}
	if entities != nil && entities.Telemetry != nil {
		doc.Telemetry = entities.Telemetry
	}
	if entities != nil {
		doc.Protection = entities.Protection
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}
