package project_group

import (
	"context"
	"errors"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/projectgroups"
)

// FOLDER RULES (a request's folder_rules, which the folder screens set).
//
// A project is in one group and its owner picks it: adding one takes the
// project's owner, and it leaves every other group in the same transaction.
// Every group change locks the projects it lists before any group, so two
// requests adding one project take turns and the second sees the first's row.
//
// A request without folder_rules is accepted as before them: any project of
// the org the caller may read, in as many groups as list it.

// addable refuses a project among added that the caller does not own.
func addable(ctx context.Context, userID string, added []string, readable map[string]projectgroups.Member) error {
	for _, id := range added {
		p := readable[id].Project
		if err := authz.ProjectFolderChange(ctx, userID, p, true, nil); err != nil {
			return memberRefusal(err, "only the owner of "+p.Name+" can add it to a folder")
		}
	}
	return nil
}

// memberRefusal is the answer to a member change authz refused.
func memberRefusal(err error, message string) error {
	if errors.Is(err, authz.ErrMembershipUnavailable) {
		return svcerr.WithCause(svcerr.Unavailable("could not verify organization membership; try again"), err)
	}
	return svcerr.PermissionDenied(message)
}
