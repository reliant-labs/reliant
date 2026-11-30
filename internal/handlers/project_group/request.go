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
