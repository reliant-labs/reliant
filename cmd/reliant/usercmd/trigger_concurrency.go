// Copyright (c) 2025 Reliant Labs
package usercmd

import (
	"fmt"
	"strings"

	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// An activation's own concurrency caps (TriggerConcurrency): --max-running,
// --max-running-per-key and --per-member on `trigger create|update|activate`.
// Only the flags passed are sent, so each is a patch: 0 clears that cap (back
// to the workflow's), above 0 sets it, and an omitted one keeps the stored
// value. Setting any gives the activation its own capacity pool.
const (
	maxRunningFlag       = "max-running"
	maxRunningPerKeyFlag = "max-running-per-key"
	perMemberFlag        = "per-member"
	placementFlag        = "placement-priority"
)

// bindConcurrencyFlags adds the three cap flags to fl.
func bindConcurrencyFlags(fl *pflag.FlagSet) {
	fl.Uint32(maxRunningFlag, 0, "This activation's own cap on its running runs, over the workflow's concurrency.max_running; gives it its own capacity pool (0: back to the workflow's; default: unchanged)")
	fl.Uint32(maxRunningPerKeyFlag, 0, "This activation's own cap on the running runs of one concurrency key, over the workflow's concurrency.max_running_per_key (needs the workflow's key; 0: back to the workflow's; default: unchanged)")
	fl.Uint32(perMemberFlag, 0, "This activation's own runs per machine pool member, over the workflow's concurrency.per_member (0: back to the workflow's; default: unchanged)")
}

// concurrencyPatch is the cap flags passed on fl as a TriggerConcurrency
// patch, nil when none was passed.
func concurrencyPatch(fl *pflag.FlagSet) (*reliantv1.TriggerConcurrency, error) {
	var out *reliantv1.TriggerConcurrency
	for _, f := range []struct {
		name string
		set  func(c *reliantv1.TriggerConcurrency, v uint32)
	}{
		{maxRunningFlag, func(c *reliantv1.TriggerConcurrency, v uint32) { c.MaxRunning = proto.Uint32(v) }},
		{maxRunningPerKeyFlag, func(c *reliantv1.TriggerConcurrency, v uint32) { c.MaxRunningPerKey = proto.Uint32(v) }},
		{perMemberFlag, func(c *reliantv1.TriggerConcurrency, v uint32) { c.PerMember = proto.Uint32(v) }},
	} {
		if fl.Lookup(f.name) == nil || !fl.Changed(f.name) {
			continue
		}
		v, err := fl.GetUint32(f.name)
		if err != nil {
			return nil, err
		}
		if out == nil {
			out = &reliantv1.TriggerConcurrency{}
		}
		f.set(out, v)
	}
	return out, nil
}

// applyActivationPatches writes the per-field flags of an update onto def:
// --placement-priority and the cap flags, each only when passed, so whatever
// was not passed keeps the stored value.
func applyActivationPatches(fl *pflag.FlagSet, def *reliantv1.TriggerDefinition) error {
	if fl.Lookup(placementFlag) != nil && fl.Changed(placementFlag) {
		priority, err := fl.GetInt32(placementFlag)
		if err != nil {
			return err
		}
		def.PlacementPriority = &priority
	}
	patch, err := concurrencyPatch(fl)
	if err != nil {
		return err
	}
	if patch != nil {
		def.Concurrency = patch
	}
	return nil
}

// concurrencyLabel is an activation's own caps for `trigger get`: "" when it
// sets none and shares its workflow's pool.
func concurrencyLabel(c *reliantv1.TriggerConcurrency) string {
	if c == nil {
		return ""
	}
	var parts []string
	if c.MaxRunning != nil {
		parts = append(parts, fmt.Sprintf("max_running %d", c.GetMaxRunning()))
	}
	if c.MaxRunningPerKey != nil {
		parts = append(parts, fmt.Sprintf("max_running_per_key %d", c.GetMaxRunningPerKey()))
	}
	if c.PerMember != nil {
		parts = append(parts, fmt.Sprintf("per_member %d", c.GetPerMember()))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, ", ") + " (its own capacity pool; the rest from the workflow's concurrency block)"
}
