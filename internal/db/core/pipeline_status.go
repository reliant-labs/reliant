package core

import (
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// What the pipeline's status reads return (PipelineService, build plan task
// M2), beside the rows in pipeline_rows.go.

// ReasonProjectPipelineEnrolled is the x-forge-error-reason of
// ErrProjectPipelineEnrolled.
const ReasonProjectPipelineEnrolled = "pipeline_enrolled"

// ErrProjectPipelineEnrolled refuses moving a project to another org while
// one of its repositories is enrolled in the pipeline with a mode other than
// off: its pipeline rows carry the org (pipeline redesign §13, G1). Setting
// the mode off is unenrolling.
var ErrProjectPipelineEnrolled = svcerr.WithReason(svcerr.FailedPrecondition(
	"a repository of this project is enrolled in Reliant's pipeline; unenroll first "+
		"(reliant pipeline mode <owner/repo> off), then move the project"), ReasonProjectPipelineEnrolled)

// ReasonProjectOwnsHostedApp is the x-forge-error-reason of
// ErrProjectOwnsHostedApp.
const ReasonProjectOwnsHostedApp = "owns_hosted_app"

// ErrProjectOwnsHostedApp refuses moving a project to another org while it
// owns a hosted app (project_hosted_apps): the app stays in its org, and a
// link counts only while its project is in that org, so the app would be
// left with no project.
var ErrProjectOwnsHostedApp = svcerr.WithReason(svcerr.FailedPrecondition(
	"this project owns an app, which can't move with it; "+
		"give the app to another project, or delete it, then move the project"), ReasonProjectOwnsHostedApp)

// ProjectOwnsHostedAppsError is ErrProjectOwnsHostedApp naming the apps
// (at least one).
func ProjectOwnsHostedAppsError(names []string) error {
	what, them := "the app", "it"
	if len(names) > 1 {
		what, them = "the apps", "them"
	}
	return svcerr.WithReason(svcerr.FailedPrecondition(fmt.Sprintf(
		"this project owns %s %s, which can't move with it; give %s to another project, or delete %s, then move the project",
		what, strings.Join(names, ", "), them, them)), ReasonProjectOwnsHostedApp)
}

// PRPipelineStateCount is how many of a repository's PRs are in State.
type PRPipelineStateCount struct {
	State PRPipelineState
	Count int
}

// QueueEntryListing is a queue entry with its pull request's number.
type QueueEntryListing struct {
	QueueEntry
	Number int
}
