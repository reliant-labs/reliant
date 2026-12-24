// Copyright (c) 2025 Reliant Labs
package wfyaml

import (
	"fmt"
	"math"
	"strconv"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/cputier"
	"gopkg.in/yaml.v3"
)

// placementPriorityHint is the shape placement.priority takes, for errors.
const placementPriorityHint = "an integer (e.g. 10) or a CEL expression over trigger yielding one, e.g. \"'urgent' in trigger.payload.labels ? 10 : 0\""

// placementCPUWeightHint is the shape placement.cpu_weight takes, for errors.
const placementCPUWeightHint = "an integer from 1 to 10000 (the default cpu.weight is 100)"

// placementTierHint is the shape placement.tier takes, for errors.
const placementTierHint = "a CPU tier name: release, gate, pr, automation, chat, or lowercase letters, digits, '-' and '_'"

// placementMinFreeDiskHint is the shape placement.min_free_disk takes, for errors.
const placementMinFreeDiskHint = "a size with a unit (e.g. 100GiB) or a CEL expression over trigger yielding one, e.g. \"'urgent' in trigger.payload.labels ? '30GiB' : '100GiB'\""

// placementDiskPerRunHint is the shape placement.disk_per_run takes, for errors.
const placementDiskPerRunHint = "a size with a unit (e.g. 10GiB)"

// placementFields lists the fields, for errors.
var placementFields = fmt.Sprintf("priority (%s), cpu_weight (%s), tier (%s), min_free_disk (%s), disk_per_run (%s)",
	placementPriorityHint, placementCPUWeightHint, placementTierHint, placementMinFreeDiskHint, placementDiskPerRunHint)

// unmarshalWorkflowPlacement parses `placement: {priority: <int | CEL>,
// cpu_weight: <int>, tier: <name>, min_free_disk: <size | CEL>, disk_per_run:
// <size>}`, at least one of them (reliant#4091). The disk sizes are strings
// here; validation reads them. A
// priority that is an integer literal is stored in its canonical decimal
// spelling and must fit an int32; a string is a CEL expression, compiled by
// validation. cpu_weight is an integer literal within the kernel's cpu.weight
// range. tier is a CPU tier's name (cputier.ValidName).
func unmarshalWorkflowPlacement(node *yaml.Node) (*reliantv1.WorkflowPlacement, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("placement must be a mapping with priority, cpu_weight, tier, min_free_disk, disk_per_run or several")
	}
	placement := &reliantv1.WorkflowPlacement{}
	seen := map[string]bool{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		name, value := node.Content[i].Value, node.Content[i+1]
		if seen[name] {
			return nil, fmt.Errorf("placement.%s is set twice", name)
		}
		seen[name] = true
		switch name {
		case "priority":
			priority, err := unmarshalPlacementPriority(value)
			if err != nil {
				return nil, err
			}
			placement.Priority = priority
		case "cpu_weight":
			weight, err := unmarshalPlacementCPUWeight(value)
			if err != nil {
				return nil, err
			}
			placement.CpuWeight = weight
		case "tier":
			if value.Kind != yaml.ScalarNode || value.Tag != "!!str" {
				return nil, fmt.Errorf("placement.tier must be %s", placementTierHint)
			}
			if err := cputier.ValidName(value.Value); err != nil {
				return nil, fmt.Errorf("placement.tier: %v", err)
			}
			placement.Tier = value.Value
		case "min_free_disk":
			if value.Kind != yaml.ScalarNode || value.Tag != "!!str" || value.Value == "" {
				return nil, fmt.Errorf("placement.min_free_disk must be %s", placementMinFreeDiskHint)
			}
			placement.MinFreeDisk = value.Value
		case "disk_per_run":
			if value.Kind != yaml.ScalarNode || value.Tag != "!!str" || value.Value == "" {
				return nil, fmt.Errorf("placement.disk_per_run must be %s", placementDiskPerRunHint)
			}
			placement.DiskPerRun = value.Value
		default:
			return nil, unknownField(name, "unknown placement field %q (priority, cpu_weight, tier, min_free_disk, disk_per_run)", name)
		}
	}
	if len(seen) == 0 {
		return nil, fmt.Errorf("placement requires at least one of %s", placementFields)
	}
	return placement, nil
}

func unmarshalPlacementCPUWeight(value *yaml.Node) (int32, error) {
	if value.Kind != yaml.ScalarNode || value.Tag != "!!int" {
		return 0, fmt.Errorf("placement.cpu_weight must be %s", placementCPUWeightHint)
	}
	n, err := strconv.ParseInt(value.Value, 10, 32)
	if err != nil || n < minPlacementCPUWeight || n > maxPlacementCPUWeight {
		return 0, fmt.Errorf("placement.cpu_weight must be %s, not %s", placementCPUWeightHint, value.Value)
	}
	return int32(n), nil
}

// The kernel's cpu.weight range.
const (
	minPlacementCPUWeight = 1
	maxPlacementCPUWeight = 10000
)

func unmarshalPlacementPriority(value *yaml.Node) (string, error) {
	if value.Kind != yaml.ScalarNode {
		return "", fmt.Errorf("placement.priority must be %s", placementPriorityHint)
	}
	switch value.Tag {
	case "!!int":
		n, err := strconv.ParseInt(value.Value, 10, 32)
		if err != nil {
			return "", fmt.Errorf("placement.priority must be a decimal integer between %d and %d, not %s", math.MinInt32, math.MaxInt32, value.Value)
		}
		return strconv.FormatInt(n, 10), nil
	case "!!str":
		if value.Value == "" {
			return "", fmt.Errorf("placement.priority must be %s", placementPriorityHint)
		}
		return value.Value, nil
	}
	return "", fmt.Errorf("placement.priority must be %s", placementPriorityHint)
}

// marshalWorkflowPlacement is the inverse of unmarshalWorkflowPlacement: a
// priority that is an integer literal is emitted as one, anything else as the
// CEL string it is; the other fields, when set, after it.
func marshalWorkflowPlacement(placement *reliantv1.WorkflowPlacement) (*yaml.Node, error) {
	if placement.GetPriority() == "" && placement.GetCpuWeight() == 0 && placement.GetTier() == "" &&
		placement.GetMinFreeDisk() == "" && placement.GetDiskPerRun() == "" {
		return nil, fmt.Errorf("placement requires at least one of %s", placementFields)
	}
	node := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	if placement.GetPriority() != "" {
		tag := "!!str"
		if _, err := strconv.ParseInt(placement.GetPriority(), 10, 32); err == nil {
			tag = "!!int"
		}
		node.Content = append(node.Content, scalarNode("priority", ""), scalarNode(placement.GetPriority(), tag))
	}
	if w := placement.GetCpuWeight(); w != 0 {
		node.Content = append(node.Content, scalarNode("cpu_weight", ""), scalarNode(strconv.Itoa(int(w)), "!!int"))
	}
	if tier := placement.GetTier(); tier != "" {
		node.Content = append(node.Content, scalarNode("tier", ""), scalarNode(tier, "!!str"))
	}
	if size := placement.GetMinFreeDisk(); size != "" {
		node.Content = append(node.Content, scalarNode("min_free_disk", ""), scalarNode(size, "!!str"))
	}
	if size := placement.GetDiskPerRun(); size != "" {
		node.Content = append(node.Content, scalarNode("disk_per_run", ""), scalarNode(size, "!!str"))
	}
	return node, nil
}
