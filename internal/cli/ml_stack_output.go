package cli

import (
	"fmt"
	"strings"
)

// MLStackOutput is one `output.ml_stacks` entry: a declared forge.MLStack
// (kcl/ml.k), projected so tools read the stack and its decisions from
// `forge env render <env> --json` without parsing KCL. Every key is always
// present (empty when unset), but for MLComponentOutput.ServiceNameDeclared;
// keys are only ever added.
type MLStackOutput struct {
	// Cluster is the stack's kube context (ClusterTarget.cluster).
	Cluster string `json:"cluster"`
	// Namespace is the stack's ClusterTarget.namespace.
	Namespace string `json:"namespace"`
	// Observed are the component kinds the last `forge ml discover` found
	// running that forge did not install.
	Observed []string `json:"observed"`
	// ObservedAt is when that discovery ran (YYYY-MM-DD), or empty.
	ObservedAt string `json:"observed_at"`
	// Accelerators are the stack's accelerator vendors.
	Accelerators []MLAcceleratorsOutput `json:"accelerators"`
	// Components are every adopted or installed component, in slot order.
	Components []MLComponentOutput `json:"components"`
	// Decisions are the recommendations the stack dismisses.
	Decisions []MLDecisionOutput `json:"decisions"`
}

// MLRemediationOutput is one `output.ml_remediation` entry: the
// forge.dev/ml-remediation/v1 policy document a forge.Remediation renders
// (kcl/ml.k). Every key is always present (empty when unset); keys are only
// ever added. pkg/mlremediate decodes the same document.
type MLRemediationOutput struct {
	// Schema is "forge.dev/ml-remediation/v1".
	Schema string `json:"schema"`
	// Cluster is the stack's kube context.
	Cluster string `json:"cluster"`
	// Mode is "off" or "recommend".
	Mode string `json:"mode"`
	// Namespaces are the namespaces whose runs it considers; empty = every one.
	Namespaces []string `json:"namespaces"`
	// Queues narrow the runs by Kueue queue; empty = every queue.
	Queues []string `json:"queues"`
	// GPUConditions are the node conditions that mean a bad GPU when "True"
	// (a trailing `*` is a prefix).
	GPUConditions []string `json:"gpu_conditions"`
	// Rules map a trigger to the actions it proposes.
	Rules []MLRemediationRuleOutput `json:"rules"`
	// MaxActionsPerHour bounds the actions proposed per hour.
	MaxActionsPerHour int `json:"max_actions_per_hour"`
	// MaxCordoned is the most of a node pool cordoned: "N%" or a count.
	MaxCordoned string `json:"max_cordoned"`
	// SignalMaxAge is how old a control-plane finding may be to trigger.
	SignalMaxAge string `json:"signal_max_age"`
	// Notify are alert receiver names.
	Notify []string `json:"notify"`
}

// MLSpareOutput is one `output.ml_spares` entry: a declared forge.Spares
// (kcl/ml.k). Every key is always present (empty when unset); keys are only
// ever added.
type MLSpareOutput struct {
	// Cluster is the stack's kube context.
	Cluster string `json:"cluster"`
	// Kind is "kueue" (placeholder pods admitted through a LocalQueue) or
	// "standby" (nodes the team keeps tainted forge.dev/spare=standby:NoSchedule).
	Kind string `json:"kind"`
	// Queue is the LocalQueue of a Kueue spare, else empty.
	Queue string `json:"queue"`
	// Namespace is where a Kueue spare's placeholders run, else empty.
	Namespace string `json:"namespace"`
	// Selector selects a standby spare's nodes, else empty.
	Selector map[string]string `json:"selector"`
	// Nodes is how many whole nodes the spare holds.
	Nodes int `json:"nodes"`
	// Prepull is whether the placeholders pre-pull Image.
	Prepull bool `json:"prepull"`
	// Image is the run image pre-pulled, by digest, or empty.
	Image string `json:"image"`
}

// MLRemediationRuleOutput is one forge.RemediationRule.
type MLRemediationRuleOutput struct {
	// On is the trigger: gpu_error, node_lost, hang, straggler or loss_spike.
	On string `json:"on"`
	// Do are the actions, in order.
	Do []string `json:"do"`
	// After is how long the trigger must hold, or empty.
	After string `json:"after"`
	// Approve marks a proposal a person approves.
	Approve bool `json:"approve"`
	// SkipData (rewind only) skips the spike's data; present only when set.
	SkipData bool `json:"skip_data,omitempty"`
}

// MLAcceleratorsOutput is one forge.Accelerators of a stack.
type MLAcceleratorsOutput struct {
	// Vendor is nvidia, amd, tpu, neuron, gaudi or generic.
	Vendor string `json:"vendor"`
	// Resource is the extended resource its device plugin advertises,
	// defaulted from the vendor.
	Resource string `json:"resource"`
	// NodeSelector narrows the nodes that carry it.
	NodeSelector map[string]string `json:"node_selector"`
}

// MLComponentOutput is one component of a stack: a forge.Adopt or a
// forge.Install in one of its slots.
type MLComponentOutput struct {
	// Slot is accelerators, node_health, queue, training, serving,
	// monitoring or pull_cache.
	Slot string `json:"slot"`
	// Vendor is the Accelerators vendor of an accelerators-slot component,
	// else empty.
	Vendor string `json:"vendor"`
	// Mode is "adopt" (read where it runs) or "install" (forge's own chart).
	Mode string `json:"mode"`
	// Kind is the component id, e.g. dcgm-exporter.
	Kind string `json:"kind"`
	// Namespace is where an adopted component runs, or the Install chart's
	// namespace.
	Namespace string `json:"namespace"`
	// Version is what discovery found for an adoption, or the Install
	// chart's pinned version.
	Version string `json:"version"`
	// Selector is the pod selector of the component's own scrape. Deprecated
	// (v1.14.0): a scrape is a forge.Telemetry entry in
	// Observability.telemetry; the key stays until a future major.
	Selector map[string]string `json:"selector"`
	// Port is the metrics port of the component's own scrape (0: none).
	// Deprecated (v1.14.0), as Selector.
	Port int `json:"port"`
	// Allow are the exposition names the component's own scrape keeps.
	// Deprecated (v1.14.0), as Selector.
	Allow []string `json:"allow"`
	// Note is an adoption's reviewer note.
	Note string `json:"note"`
	// ServiceName is the service.name of the component's own scrape when it
	// renders (a port, and the env's observability on), else empty.
	// Deprecated (v1.14.0), as Selector.
	ServiceName string `json:"service_name"`
	// Chart is the Install chart's name, else empty.
	Chart string `json:"chart"`
	// Reason is why forge installs it (required for an adopt-only kind).
	Reason string `json:"reason"`
	// ServiceNameDeclared is true when the component declares service_name
	// itself, which ServiceName cannot tell (it carries the derived default
	// too). The key is present only then, so a project that declares none
	// renders the v1.13.0 document. Deprecated (v1.14.0), as Selector.
	ServiceNameDeclared bool `json:"service_name_declared,omitempty"`
}

// MLDecisionOutput is one forge.RecommendationDecision.
type MLDecisionOutput struct {
	// ID is the recommendation rule's id.
	ID string `json:"id"`
	// Decision is "dismiss".
	Decision string `json:"decision"`
	// Reason is the claim a reviewer can check.
	Reason string `json:"reason"`
	// Expires is the YYYY-MM-DD past which the recommendation shows again.
	Expires string `json:"expires"`
}

// mlScrapeDeprecationVersion is the release that deprecated the scrape
// fields of forge.Adopt and forge.Install.
const mlScrapeDeprecationVersion = "v1.14.0"

// scrapeFields are the deprecated scrape fields of forge.Adopt /
// forge.Install the component declares, in declaration order (empty: none).
// KCL refuses allow or service_name without a port, so a render never shows
// them alone, but any one of the four marks the component.
func (c MLComponentOutput) scrapeFields() []string {
	var fields []string
	if len(c.Selector) > 0 {
		fields = append(fields, "selector")
	}
	if c.Port != 0 {
		fields = append(fields, "port")
	}
	if len(c.Allow) > 0 {
		fields = append(fields, "allow")
	}
	if c.ServiceNameDeclared {
		fields = append(fields, "service_name")
	}
	return fields
}

// mlScrapeDeprecations are the render's warnings for components that scrape
// through their own fields: one per component, naming the stack, the
// component, the fields it sets and the forge.Telemetry that replaces them.
// A warning only: the fields keep working within major 1.
func mlScrapeDeprecations(entities *KCLEntities) []string {
	if entities == nil {
		return nil
	}
	var out []string
	for _, s := range entities.MLStacks {
		for _, c := range s.Components {
			fields := c.scrapeFields()
			if len(fields) == 0 {
				continue
			}
			schema := "forge.Adopt"
			if c.Mode == "install" {
				schema = "forge.Install"
			}
			msg := fmt.Sprintf("warning: ml stack %q: %s %q (%s) sets %s, deprecated in %s: declare the scrape as a forge.Telemetry entry in Observability.telemetry "+
				"(service_name, scope = \"platform\", cluster = %q, namespaces, selector, metrics = [forge.MetricsScrape {port = ...}]) and drop the fields from the %s. They still work; removal only in a future major",
				s.Cluster, schema, c.Kind, c.Slot, strings.Join(fields, ", "), mlScrapeDeprecationVersion, s.Cluster, schema)
			if c.ServiceName != "" {
				msg += fmt.Sprintf(". Until then it scrapes as service %q, and a forge.Telemetry of that service_name replaces it", c.ServiceName)
				// The derived scrape is what places the agent on an otherwise
				// agentless stack cluster; its replacement does not.
				msg += fmt.Sprintf(". The fields also run forge's node agent on %q, which a forge.Telemetry alone does not: if no forge workload runs there, declare forge.NodeAgent {target = <the stack's cluster target>} in Observability.node_agents too", s.Cluster)
			}
			out = append(out, msg)
		}
	}
	return out
}

// ModelOutput is one `output.models` entry: a declared forge.Model
// (kcl/ml.k), which every release cut records by digest. Keys are only
// ever added; Modelcar and Contract are omitted when unset.
type ModelOutput struct {
	// Name is the model's name, unique in the env.
	Name string `json:"name"`
	// Ref is the digest-pinned ModelPack reference: the model's identity.
	Ref string `json:"ref"`
	// Modelcar is the digest-pinned modelcar image built from the same files.
	Modelcar string `json:"modelcar,omitempty"`
	// Contract names the model's input/output contract.
	Contract string `json:"contract,omitempty"`
}
