package project_group

import (
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// requestedVisibility is the visibility an update asks for, and whether it
// asks for one at all (an unset field leaves the group's alone).
func requestedVisibility(msg *pb.UpdateProjectGroupRequest) (pb.ResourceVisibility, bool) {
	if msg.Visibility == nil {
		return pb.ResourceVisibility_RESOURCE_VISIBILITY_UNSPECIFIED, false
	}
	return *msg.Visibility, true
}

// needsEditRight reports whether msg, with folder_rules, asks for anything
// but a member change: a name, who sees the group, how its members are chosen,
// or sharing. An empty update asks for the edit right too.
func needsEditRight(msg *pb.UpdateProjectGroupRequest) bool {
	return msg.Members == nil || msg.Name != nil || msg.Visibility != nil || msg.Membership != nil ||
		msg.GetTagRule() != nil || //nolint:staticcheck // SA1019: a deprecated rule is still written.
		msg.ShareAddedProjects != nil || len(msg.GetShareProjectIds()) > 0
}
