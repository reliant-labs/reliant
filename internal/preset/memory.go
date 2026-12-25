// Copyright (c) 2026 Reliant Labs
package preset

import (
	"fmt"

	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/reliant/internal/memory/mempolicy"
)

// MemoryPolicy is a preset's `memory:` block (MEMORY_DESIGN.md §3.6): which
// namespaces of the person's memory the run draws on and files into. It
// beats the workflow's own `memory:`, so picking a "GTM" preset on the plain
// agent workflow gives the run GTM memory.
//
//	memory:
//	  namespace: gtm         # shorthand: write gtm, read [gtm, general]
//	  read: [gtm, general]   # order is priority
//	  write: gtm
type MemoryPolicy struct {
	Namespace string   `yaml:"namespace,omitempty" json:"namespace,omitempty"`
	Read      []string `yaml:"read,omitempty" json:"read,omitempty"`
	Write     string   `yaml:"write,omitempty" json:"write,omitempty"`
}

// UnmarshalYAML rejects unknown keys, which yaml.Unmarshal would drop.
func (m *MemoryPolicy) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("memory must be a mapping with namespace, read and write")
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		switch key := node.Content[i].Value; key {
		case "namespace", "read", "write":
		default:
			return fmt.Errorf("unknown key %q in memory (allowed: namespace, read, write)", key)
		}
	}
	type plain MemoryPolicy
	var p plain
	if err := node.Decode(&p); err != nil {
		return err
	}
	*m = MemoryPolicy(p)
	return nil
}

// Resolve is the policy the block declares: names valid, read containing
// write.
func (m *MemoryPolicy) Resolve() (mempolicy.Policy, error) {
	if m == nil {
		return mempolicy.DefaultPolicy(), nil
	}
	return mempolicy.ResolvePolicy(mempolicy.PolicySpec{Namespace: m.Namespace, Read: m.Read, Write: m.Write})
}

// Inputs is the policy as the runtime input it becomes (mempolicy.InputKey).
// Nil when the preset declares none, or an invalid one (ParsePreset refuses
// those).
func (m *MemoryPolicy) Inputs() map[string]interface{} {
	if m == nil {
		return nil
	}
	pol, err := m.Resolve()
	if err != nil {
		return nil
	}
	return map[string]interface{}{mempolicy.InputKey: pol.Input(mempolicy.FromPreset)}
}

// IsRunInput reports whether key is a runtime input a preset's `providers:`
// or `memory:` block writes: facts about the run, which belong at the TOP of
// its inputs, never inside a preset group's map.
func IsRunInput(key string) bool {
	return IsProviderInput(key) || key == mempolicy.InputKey
}

// runInputs is everything a preset writes besides its params.
func (p *Preset) runInputs() map[string]interface{} {
	out := p.Providers.Inputs()
	for k, v := range p.Memory.Inputs() {
		if out == nil {
			out = map[string]interface{}{}
		}
		out[k] = v
	}
	return out
}
