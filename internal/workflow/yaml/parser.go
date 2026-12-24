package wfyaml

import (
	"fmt"
	"strconv"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"gopkg.in/yaml.v3"
)

// ParseWorkflow parses YAML bytes into a *reliantv1.Workflow proto message.
// It preserves the user-facing YAML syntax with CEL expression detection,
// type-dispatched node args, and string-or-array flexibility.
func ParseWorkflow(data []byte) (*reliantv1.Workflow, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("v2yaml: parse YAML: %w", err)
	}

	// yaml.Unmarshal wraps the top-level node in a document node
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil, fmt.Errorf("v2yaml: expected document node")
	}

	// Aliases and merge keys read as the text they point to, so their
	// templates expand like any other field's (expandYAMLAliases).
	root, err := expandYAMLAliases(doc.Content[0])
	if err != nil {
		return nil, err
	}

	wf, err := unmarshalWorkflow(root)
	if err != nil {
		return nil, withVersionSkewHint(err)
	}
	bindNodeSecretRefs(wf)
	return wf, nil
}

// MarshalWorkflow serializes a *reliantv1.Workflow to YAML bytes.
// It produces the user-facing YAML syntax with CEL expressions using `{{}}`
// delimiters, type-dispatched node args, and compact string-or-array formatting.
func MarshalWorkflow(wf *reliantv1.Workflow) ([]byte, error) {
	node, err := marshalWorkflow(wf)
	if err != nil {
		return nil, fmt.Errorf("v2yaml: marshal workflow: %w", err)
	}

	doc := &yaml.Node{
		Kind:    yaml.DocumentNode,
		Content: []*yaml.Node{node},
	}

	return yaml.Marshal(doc)
}

// ---------------------------------------------------------------------------
// Unmarshal Workflow
// ---------------------------------------------------------------------------

func unmarshalWorkflow(node *yaml.Node) (*reliantv1.Workflow, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("V2Workflow: expected mapping, got kind %v", node.Kind)
	}

	wf := &reliantv1.Workflow{}

	// Track sugar fields for post-processing
	var sequenceNode *yaml.Node
	var nodesNode *yaml.Node
	var hasEntry bool

	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i].Value
		val := node.Content[i+1]
		var err error

		switch key {
		case "name":
			wf.Name = val.Value
		case "title":
			wf.Title = val.Value
		case "hidden":
			err = val.Decode(&wf.Hidden)
		case "automation_only", "automationOnly":
			err = val.Decode(&wf.AutomationOnly)
		case "description":
			var desc string
			if err := val.Decode(&desc); err == nil {
				wf.Description = desc
			}
		case "apiVersion", "api_version":
			wf.ApiVersion = val.Value

		case "entry":
			wf.Entry, err = unmarshalStringOrStringSlice(val)
			hasEntry = true

		case "presets":
			wf.Presets, err = unmarshalPresetsConfig(val)

		case "inputs":
			wf.Inputs, err = unmarshalInputMap(val)

		case "outputs":
			wf.Outputs, err = unmarshalOutputMap(val)

		case "nodes":
			nodesNode = val // defer parsing — need to check for parallel sugar

		case "edges":
			wf.Edges, err = unmarshalEdgeList(val)

		case "ui":
			wf.Ui, err = unmarshalWorkflowUI(val)

		case "daemon":
			wf.Daemon, err = unmarshalCelDaemonSelector(val)

		case "resumeNode", "resume_node":
			wf.ResumeNode = val.Value

		case "transitionTo", "transition_to":
			wf.TransitionTo = val.Value

		case "triggers":
			wf.Triggers, err = unmarshalWorkflowTriggers(val)

		case "concurrency":
			wf.Concurrency, err = unmarshalWorkflowConcurrency(val)

		case "placement":
			wf.Placement, err = unmarshalWorkflowPlacement(val)

		case "timeout":
			wf.Timeout, err = unmarshalCelString(val)

		case "attention":
			if wf.Attention != nil {
				return nil, fmt.Errorf("workflow.attention is set twice")
			}
			wf.Attention, err = unmarshalWorkflowAttention(val)

		case "check":
			wf.Check, err = unmarshalWorkflowCheck(val)

		case "carry":
			wf.Carry, err = unmarshalCarryMap(val)

		case "carry_version":
			err = val.Decode(&wf.CarryVersion)

		case "observe":
			wf.Observe, err = unmarshalNodeObserve(val)

		case "requires":
			wf.Requires, err = unmarshalWorkflowRequirements(val)

		case "secrets":
			wf.Secrets, err = unmarshalWorkflowSecrets(val)

		case "permissions":
			wf.Permissions, err = unmarshalWorkflowPermissions(val)

		case "approval":
			if wf.Approval != nil {
				return nil, fmt.Errorf("workflow.approval is set twice")
			}
			wf.Approval, err = unmarshalWorkflowApproval(val)

		case "memory":
			if wf.Memory != nil {
				return nil, fmt.Errorf("workflow.memory is set twice")
			}
			wf.Memory, err = unmarshalWorkflowMemory(val)

		case "on_failure", "onFailure":
			wf.OnFailure, err = unmarshalWorkflow(val)

		case "finally":
			wf.Finally, err = unmarshalWorkflow(val)

		// Syntactic sugar: sequence: is a shorthand for entry + nodes + edges
		// for linear chains. See sugar.go for documentation.
		case "sequence":
			sequenceNode = val

		default:
			return nil, unknownField(key, "unknown workflow field: %q", key)
		}

		if err != nil {
			return nil, fmt.Errorf("workflow.%s: %w", key, err)
		}
	}

	// --- Desugar sequence: ---
	if sequenceNode != nil {
		if hasEntry {
			return nil, fmt.Errorf("workflow: cannot use both 'sequence' and 'entry' (sequence implies entry)")
		}
		seqNodes, seqEdges, seqEntry, err := desugarSequence(sequenceNode)
		if err != nil {
			return nil, fmt.Errorf("workflow.%s", err)
		}
		wf.Entry = seqEntry
		// Prepend sequence nodes (so they appear first)
		wf.Nodes = append(seqNodes, wf.Nodes...)
		// Prepend sequence edges (so sequential flow comes first)
		wf.Edges = append(seqEdges, wf.Edges...)
	}

	// --- Parse nodes: with parallel sugar expansion ---
	if nodesNode != nil {
		expandedNodes, parallelEdges, parallelFanout, err := expandParallelNodes(nodesNode)
		if err != nil {
			return nil, fmt.Errorf("workflow.nodes: %w", err)
		}
		wf.Nodes = append(wf.Nodes, expandedNodes...)

		// Rewrite existing edges and entry that target parallel nodes.
		// This must happen BEFORE appending branch→join edges, since those
		// edges target the join node (which shares the parallel node's ID)
		// and should NOT be rewritten.
		if len(parallelFanout) > 0 {
			wf.Edges = rewriteEdgesForParallel(wf.Edges, parallelFanout)
			wf.Entry = rewriteEntryForParallel(wf.Entry, parallelFanout)
		}
		wf.Edges = append(wf.Edges, parallelEdges...)
	}

	return wf, nil
}

func unmarshalPresetsConfig(node *yaml.Node) (*reliantv1.PresetsConfig, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("expected mapping for presets config")
	}
	pc := &reliantv1.PresetsConfig{}
	pc.Tag = getYAMLFieldString(node, "tag")
	pc.Default = getYAMLFieldString(node, "default")
	return pc, nil
}

func unmarshalInputMap(node *yaml.Node) (map[string]*reliantv1.Input, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("expected mapping for inputs")
	}
	result := make(map[string]*reliantv1.Input)
	for i := 0; i < len(node.Content); i += 2 {
		name := node.Content[i].Value
		val := node.Content[i+1]
		input, err := unmarshalInput(val)
		if err != nil {
			return nil, fmt.Errorf("input '%s': %w", name, err)
		}
		result[name] = input
	}
	return result, nil
}

func unmarshalOutputMap(node *yaml.Node) (map[string]string, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("expected mapping for outputs")
	}
	result := make(map[string]string)
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i].Value
		var val string
		if err := node.Content[i+1].Decode(&val); err != nil {
			return nil, fmt.Errorf("output '%s': %w", key, err)
		}
		result[key] = val
	}
	return result, nil
}

// unmarshalCarryMap reads `carry:`, a map of keys to templates: a value
// that is not a string (a number, a bool) is its YAML text, as an output's.
func unmarshalCarryMap(node *yaml.Node) (map[string]string, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("carry: expected a mapping of keys to templates")
	}
	out := make(map[string]string, len(node.Content)/2)
	for i := 0; i < len(node.Content); i += 2 {
		key, val := node.Content[i].Value, node.Content[i+1]
		if val.Kind != yaml.ScalarNode {
			return nil, fmt.Errorf("carry %q: expected a template string", key)
		}
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("carry %q is declared twice", key)
		}
		out[key] = val.Value
	}
	return out, nil
}

func unmarshalEdgeList(node *yaml.Node) ([]*reliantv1.Edge, error) {
	if node.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("expected sequence for edges")
	}
	var edges []*reliantv1.Edge
	for i, item := range node.Content {
		e, err := unmarshalEdge(item)
		if err != nil {
			return nil, fmt.Errorf("edge[%d]: %w", i, err)
		}
		edges = append(edges, e)
	}
	return edges, nil
}

// ---------------------------------------------------------------------------
// UI types unmarshal
// ---------------------------------------------------------------------------

func unmarshalWorkflowUI(node *yaml.Node) (*reliantv1.WorkflowUI, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("expected mapping for UI")
	}
	ui := &reliantv1.WorkflowUI{}
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i].Value
		val := node.Content[i+1]
		var err error
		switch key {
		case "positions":
			ui.Positions, err = unmarshalPositionMap(val)
		case "switches":
			ui.Switches, err = unmarshalSwitchMap(val)
		case "locked":
			var b bool
			if err := val.Decode(&b); err == nil {
				ui.Locked = b
			}
		}
		if err != nil {
			return nil, fmt.Errorf("ui.%s: %w", key, err)
		}
	}
	return ui, nil
}

func unmarshalPositionMap(node *yaml.Node) (map[string]*reliantv1.Position, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("expected mapping for positions")
	}
	result := make(map[string]*reliantv1.Position)
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i].Value
		val := node.Content[i+1]
		pos, err := unmarshalPosition(val)
		if err != nil {
			return nil, fmt.Errorf("position '%s': %w", key, err)
		}
		result[key] = pos
	}
	return result, nil
}

func unmarshalPosition(node *yaml.Node) (*reliantv1.Position, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("expected mapping for position")
	}
	pos := &reliantv1.Position{}
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i].Value
		val := node.Content[i+1]
		switch key {
		case "x":
			var f float64
			if err := val.Decode(&f); err != nil {
				return nil, err
			}
			pos.X = f
		case "y":
			var f float64
			if err := val.Decode(&f); err != nil {
				return nil, err
			}
			pos.Y = f
		}
	}
	return pos, nil
}

func unmarshalSwitchMap(node *yaml.Node) (map[string]*reliantv1.SwitchMetadata, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("expected mapping for switches")
	}
	result := make(map[string]*reliantv1.SwitchMetadata)
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i].Value
		val := node.Content[i+1]
		sw, err := unmarshalSwitchMetadata(val)
		if err != nil {
			return nil, fmt.Errorf("switch '%s': %w", key, err)
		}
		result[key] = sw
	}
	return result, nil
}

func unmarshalSwitchMetadata(node *yaml.Node) (*reliantv1.SwitchMetadata, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("expected mapping for switch metadata")
	}
	sm := &reliantv1.SwitchMetadata{}
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i].Value
		val := node.Content[i+1]
		var err error
		switch key {
		case "source_node":
			sm.SourceNode = val.Value
		case "position":
			sm.Position, err = unmarshalPosition(val)
		case "cases":
			sm.Cases, err = unmarshalSwitchCases(val)
		}
		if err != nil {
			return nil, fmt.Errorf("switch.%s: %w", key, err)
		}
	}
	return sm, nil
}

func unmarshalSwitchCases(node *yaml.Node) ([]*reliantv1.SwitchCase, error) {
	if node.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("expected sequence for switch cases")
	}
	var cases []*reliantv1.SwitchCase
	for _, item := range node.Content {
		sc := &reliantv1.SwitchCase{}
		for i := 0; i < len(item.Content); i += 2 {
			key := item.Content[i].Value
			val := item.Content[i+1]
			switch key {
			case "id":
				sc.Id = val.Value
			case "condition":
				dcb, err := unmarshalDirectCelBool(val)
				if err != nil {
					return nil, err
				}
				sc.Condition = dcb
			case "label":
				sc.Label = val.Value
			}
		}
		cases = append(cases, sc)
	}
	return cases, nil
}

// ---------------------------------------------------------------------------
// Marshal Workflow
// ---------------------------------------------------------------------------

func marshalWorkflow(wf *reliantv1.Workflow) (*yaml.Node, error) {
	m := &yaml.Node{Kind: yaml.MappingNode}

	// name
	if wf.Name != "" {
		m.Content = append(m.Content, scalarNode("name", ""), scalarNode(wf.Name, ""))
	}

	// title
	if wf.Title != "" {
		m.Content = append(m.Content, scalarNode("title", ""), scalarNode(wf.Title, ""))
	}

	// hidden — emitted only when true; false is the default and noise.
	if wf.Hidden {
		m.Content = append(m.Content, scalarNode("hidden", ""), scalarNode("true", "!!bool"))
	}

	// automation_only — the Chat trigger turned off. Emitted only when true:
	// a chat starting the workflow is the default.
	if wf.AutomationOnly {
		m.Content = append(m.Content, scalarNode("automation_only", ""), scalarNode("true", "!!bool"))
	}
	if wf.Concurrency != nil {
		policy, err := marshalWorkflowConcurrency(wf.Concurrency)
		if err != nil {
			return nil, err
		}
		m.Content = append(m.Content, scalarNode("concurrency", ""), policy)
	}
	if wf.Placement != nil {
		placement, err := marshalWorkflowPlacement(wf.Placement)
		if err != nil {
			return nil, err
		}
		m.Content = append(m.Content, scalarNode("placement", ""), placement)
	}
	// timeout — the run's bound (Workflow.timeout); unset means none.
	if tn, _ := marshalCelString(wf.Timeout); tn != nil {
		m.Content = append(m.Content, scalarNode("timeout", ""), tn)
	}
	if wf.Attention != nil {
		policy, err := marshalWorkflowAttention(wf.Attention)
		if err != nil {
			return nil, err
		}
		m.Content = append(m.Content, scalarNode("attention", ""), policy)
	}
	if wf.Check != nil {
		m.Content = append(m.Content, scalarNode("check", ""), marshalWorkflowCheck(wf.Check))
	}
	if wf.Observe != nil {
		m.Content = append(m.Content, scalarNode("observe", ""), marshalNodeObserve(wf.Observe))
	}
	if req := marshalWorkflowRequirements(wf.Requires); req != nil {
		m.Content = append(m.Content, scalarNode("requires", ""), req)
	}

	if secrets, err := marshalWorkflowSecrets(wf.Secrets); err != nil {
		return nil, err
	} else if secrets != nil {
		m.Content = append(m.Content, scalarNode("secrets", ""), secrets)
	}

	if perms := marshalWorkflowPermissions(wf.Permissions); perms != nil {
		m.Content = append(m.Content, scalarNode("permissions", ""), perms)
	}
	if approval := marshalWorkflowApproval(wf.Approval); approval != nil {
		m.Content = append(m.Content, scalarNode("approval", ""), approval)
	}
	if memory := marshalWorkflowMemory(wf.Memory); memory != nil {
		m.Content = append(m.Content, scalarNode("memory", ""), memory)
	}

	// apiVersion
	if wf.ApiVersion != "" {
		m.Content = append(m.Content, scalarNode("apiVersion", ""), scalarNode(wf.ApiVersion, ""))
	}

	// description
	if wf.Description != "" {
		descNode := scalarNode(wf.Description, "")
		if len(wf.Description) > 80 {
			descNode.Style = yaml.LiteralStyle
		}
		m.Content = append(m.Content, scalarNode("description", ""), descNode)
	}

	// presets
	if wf.Presets != nil {
		pn := &yaml.Node{Kind: yaml.MappingNode}
		if wf.Presets.Tag != "" {
			pn.Content = append(pn.Content, scalarNode("tag", ""), scalarNode(wf.Presets.Tag, ""))
		}
		if wf.Presets.Default != "" {
			pn.Content = append(pn.Content, scalarNode("default", ""), scalarNode(wf.Presets.Default, ""))
		}
		m.Content = append(m.Content, scalarNode("presets", ""), pn)
	}

	// inputs
	if len(wf.Inputs) > 0 {
		inputsNode, err := marshalInputMap(wf.Inputs)
		if err != nil {
			return nil, err
		}
		m.Content = append(m.Content, scalarNode("inputs", ""), inputsNode)
	}

	// outputs
	if len(wf.Outputs) > 0 {
		outputsNode := &yaml.Node{Kind: yaml.MappingNode}
		for _, k := range sortedKeys(wf.Outputs) {
			outputsNode.Content = append(outputsNode.Content, scalarNode(k, ""), scalarNode(wf.Outputs[k], ""))
		}
		m.Content = append(m.Content, scalarNode("outputs", ""), outputsNode)
	}
	// carry — what a run remembers for the activation's next run.
	if len(wf.Carry) > 0 {
		carryNode := &yaml.Node{Kind: yaml.MappingNode}
		for _, k := range sortedKeys(wf.Carry) {
			carryNode.Content = append(carryNode.Content, scalarNode(k, ""), scalarNode(wf.Carry[k], ""))
		}
		m.Content = append(m.Content, scalarNode("carry", ""), carryNode)
	}
	if wf.CarryVersion != "" {
		m.Content = append(m.Content, scalarNode("carry_version", ""), scalarNode(wf.CarryVersion, "!!str"))
	}

	// daemon
	if wf.Daemon != nil {
		dn, err := marshalCelDaemonSelector(wf.Daemon)
		if err != nil {
			return nil, err
		}
		if dn != nil {
			m.Content = append(m.Content, scalarNode("daemon", ""), dn)
		}
	}

	// entry — always emit as array
	if len(wf.Entry) > 0 {
		seq := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
		for _, s := range wf.Entry {
			seq.Content = append(seq.Content, scalarNode(s, ""))
		}
		m.Content = append(m.Content, scalarNode("entry", ""), seq)
	}

	// resume_node
	if wf.ResumeNode != "" {
		m.Content = append(m.Content, scalarNode("resume_node", ""), scalarNode(wf.ResumeNode, ""))
	}

	// transition_to
	if wf.TransitionTo != "" {
		m.Content = append(m.Content, scalarNode("transition_to", ""), scalarNode(wf.TransitionTo, ""))
	}

	// triggers — what makes the workflow run, read before its graph.
	if len(wf.Triggers) > 0 {
		triggersNode, err := marshalWorkflowTriggers(wf.Triggers)
		if err != nil {
			return nil, err
		}
		m.Content = append(m.Content, scalarNode("triggers", ""), triggersNode)
	}

	// nodes
	if len(wf.Nodes) > 0 {
		nodesNode := &yaml.Node{Kind: yaml.SequenceNode}
		for _, node := range wf.Nodes {
			nn, err := marshalNode(node)
			if err != nil {
				return nil, err
			}
			nodesNode.Content = append(nodesNode.Content, nn)
		}
		m.Content = append(m.Content, scalarNode("nodes", ""), nodesNode)
	}

	// edges
	if len(wf.Edges) > 0 {
		edgesNode := &yaml.Node{Kind: yaml.SequenceNode}
		for _, edge := range wf.Edges {
			en, err := marshalEdge(edge)
			if err != nil {
				return nil, err
			}
			edgesNode.Content = append(edgesNode.Content, en)
		}
		m.Content = append(m.Content, scalarNode("edges", ""), edgesNode)
	}

	// on_failure — the finally-style handler, after the graph it guards.
	if wf.OnFailure != nil {
		handlerNode, err := marshalWorkflow(wf.OnFailure)
		if err != nil {
			return nil, fmt.Errorf("on_failure: %w", err)
		}
		m.Content = append(m.Content, scalarNode("on_failure", ""), handlerNode)
	}

	// finally — the handler for however the run ends, after on_failure.
	if wf.Finally != nil {
		handlerNode, err := marshalWorkflow(wf.Finally)
		if err != nil {
			return nil, fmt.Errorf("finally: %w", err)
		}
		m.Content = append(m.Content, scalarNode("finally", ""), handlerNode)
	}

	// ui
	if wf.Ui != nil {
		uiNode, err := marshalWorkflowUI(wf.Ui)
		if err != nil {
			return nil, err
		}
		m.Content = append(m.Content, scalarNode("ui", ""), uiNode)
	}

	return m, nil
}

// ---------------------------------------------------------------------------
// UI types marshal
// ---------------------------------------------------------------------------

func marshalWorkflowUI(ui *reliantv1.WorkflowUI) (*yaml.Node, error) {
	m := &yaml.Node{Kind: yaml.MappingNode}
	if len(ui.Positions) > 0 {
		posNode := &yaml.Node{Kind: yaml.MappingNode}
		for _, k := range sortedKeys(ui.Positions) {
			v := ui.Positions[k]
			pn := &yaml.Node{Kind: yaml.MappingNode}
			pn.Content = append(pn.Content,
				scalarNode("x", ""), &yaml.Node{Kind: yaml.ScalarNode, Value: strconv.FormatFloat(v.X, 'f', -1, 64), Tag: "!!float"},
				scalarNode("y", ""), &yaml.Node{Kind: yaml.ScalarNode, Value: strconv.FormatFloat(v.Y, 'f', -1, 64), Tag: "!!float"},
			)
			posNode.Content = append(posNode.Content, scalarNode(k, ""), pn)
		}
		m.Content = append(m.Content, scalarNode("positions", ""), posNode)
	}
	if len(ui.Switches) > 0 {
		swNode := &yaml.Node{Kind: yaml.MappingNode}
		for _, k := range sortedKeys(ui.Switches) {
			smNode, err := marshalSwitchMetadata(ui.Switches[k])
			if err != nil {
				return nil, err
			}
			swNode.Content = append(swNode.Content, scalarNode(k, ""), smNode)
		}
		m.Content = append(m.Content, scalarNode("switches", ""), swNode)
	}
	if ui.Locked {
		m.Content = append(m.Content, scalarNode("locked", ""), &yaml.Node{Kind: yaml.ScalarNode, Value: "true", Tag: "!!bool"})
	}
	return m, nil
}

func marshalSwitchMetadata(sm *reliantv1.SwitchMetadata) (*yaml.Node, error) {
	m := &yaml.Node{Kind: yaml.MappingNode}
	if sm.SourceNode != "" {
		m.Content = append(m.Content, scalarNode("source_node", ""), scalarNode(sm.SourceNode, ""))
	}
	if sm.Position != nil {
		pn := &yaml.Node{Kind: yaml.MappingNode}
		pn.Content = append(pn.Content,
			scalarNode("x", ""), &yaml.Node{Kind: yaml.ScalarNode, Value: strconv.FormatFloat(sm.Position.X, 'f', -1, 64), Tag: "!!float"},
			scalarNode("y", ""), &yaml.Node{Kind: yaml.ScalarNode, Value: strconv.FormatFloat(sm.Position.Y, 'f', -1, 64), Tag: "!!float"},
		)
		m.Content = append(m.Content, scalarNode("position", ""), pn)
	}
	if len(sm.Cases) > 0 {
		casesNode := &yaml.Node{Kind: yaml.SequenceNode}
		for _, sc := range sm.Cases {
			scNode := &yaml.Node{Kind: yaml.MappingNode}
			if sc.Id != "" {
				scNode.Content = append(scNode.Content, scalarNode("id", ""), scalarNode(sc.Id, ""))
			}
			if sc.Condition != nil {
				cn, _ := marshalDirectCelBool(sc.Condition)
				if cn != nil {
					scNode.Content = append(scNode.Content, scalarNode("condition", ""), cn)
				} else {
					// Empty condition (default case)
					scNode.Content = append(scNode.Content, scalarNode("condition", ""), scalarNode("", ""))
				}
			}
			if sc.Label != "" {
				scNode.Content = append(scNode.Content, scalarNode("label", ""), scalarNode(sc.Label, ""))
			}
			casesNode.Content = append(casesNode.Content, scNode)
		}
		m.Content = append(m.Content, scalarNode("cases", ""), casesNode)
	}
	return m, nil
}
