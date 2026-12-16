package engine_workflow

import (
	"sort"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/workflowcatalog"
)

// bundleIn is a request's bundle as the catalog takes it.
func bundleIn(b *pb.WorkflowBundle) workflowcatalog.Bundle {
	var out workflowcatalog.Bundle
	for _, f := range b.GetWorkflows() {
		out.Workflows = append(out.Workflows, workflowcatalog.File{Path: f.GetPath(), Content: []byte(f.GetContent())})
	}
	for _, f := range b.GetPresets() {
		out.Presets = append(out.Presets, workflowcatalog.File{Path: f.GetPath(), Content: []byte(f.GetContent())})
	}
	return out
}

// bundleOut is a version's bundle on the wire.
func bundleOut(b workflowcatalog.Bundle) *pb.WorkflowBundle {
	out := &pb.WorkflowBundle{}
	for _, f := range b.Workflows {
		out.Workflows = append(out.Workflows, &pb.WorkflowFile{Path: f.Path, Content: string(f.Content)})
	}
	for _, f := range b.Presets {
		out.Presets = append(out.Presets, &pb.WorkflowFile{Path: f.Path, Content: string(f.Content)})
	}
	return out
}

// versionOut is a version on the wire, with the labels pointing at it.
func versionOut(v *core.PublishedWorkflowVersion, labels []string) *pb.WorkflowVersion {
	if v == nil {
		return nil
	}
	out := &pb.WorkflowVersion{
		Name: v.Name, Version: int32(v.Version), VersionId: v.ID, BundleHash: v.BundleHash,
		Description: v.Description, Labels: labels, Deprecated: v.Deprecated(),
		DeprecationReason: v.DeprecationReason, RequiresMachine: v.MachineRequirements,
		SizeBytes: int32(v.SizeBytes), CreateTime: timestamp(v.CreatedAt),
	}
	if v.DeprecatedAt != nil {
		out.DeprecateTime = timestamppb.New(*v.DeprecatedAt)
	}
	return out
}

// workflowOut is a catalog list entry on the wire.
func workflowOut(s *workflowcatalog.WorkflowSummary) *pb.PublishedWorkflow {
	out := &pb.PublishedWorkflow{
		Name: s.Workflow.Name, LatestVersion: int32(s.Workflow.LatestVersion),
		Labels:     map[string]int32{},
		CreateTime: timestamp(s.Workflow.CreatedAt), UpdateTime: timestamp(s.Workflow.UpdatedAt),
	}
	for _, l := range s.Labels {
		out.Labels[l.Label] = int32(l.Version)
	}
	if s.Newest != nil {
		out.Current = versionOut(s.Newest, labelsAt(s.Labels, s.Newest.Version))
	}
	return out
}

// labelsAt is the labels pointing at version, sorted.
func labelsAt(labels []*core.PublishedWorkflowLabel, version int) []string {
	var out []string
	for _, l := range labels {
		if l.Version == version {
			out = append(out, l.Label)
		}
	}
	sort.Strings(out)
	return out
}

func timestamp(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}
