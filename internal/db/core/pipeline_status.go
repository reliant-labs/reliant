package core

import (
	"fmt"
	"strings"
	"time"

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
// left with no project. A deleted app counts until it is purged, because its
// deletion can be cancelled.
var ErrProjectOwnsHostedApp = svcerr.WithReason(svcerr.FailedPrecondition(
	"this project owns an app, which can't move with it; "+
		"give the app to another project, or delete it and wait until it is purged, 7 days later, then move the project"),
	ReasonProjectOwnsHostedApp)

// BlockingApp is an owned app that refuses a project's move.
type BlockingApp struct {
	Name string
	// PurgeAfter is set only on an app scheduled for deletion: when it may
	// be purged. It blocks the move until then.
	PurgeAfter *time.Time
}

// ProjectOwnsHostedAppsError is ErrProjectOwnsHostedApp naming the apps
// (at least one), and when each scheduled for deletion will be gone.
func ProjectOwnsHostedAppsError(apps []BlockingApp) error {
	var names, live, scheduled []string
	for _, a := range apps {
		names = append(names, a.Name)
		if a.PurgeAfter == nil {
			live = append(live, a.Name)
			continue
		}
		scheduled = append(scheduled, fmt.Sprintf(
			"%s is scheduled for deletion and blocks the move until it is purged, on or after %s, unless you give it to another project",
			a.Name, a.PurgeAfter.UTC().Format("2006-01-02 15:04 MST")))
	}
	what := "the app"
	if len(names) > 1 {
		what = "the apps"
	}
	steps := scheduled
	if len(live) > 0 {
		them, are := "it", "it is"
		if len(live) > 1 {
			them, are = "them", "they are"
		}
		steps = append([]string{fmt.Sprintf(
			"give %s to another project, or delete %s and wait until %s purged, 7 days later",
			strings.Join(live, ", "), them, are)}, scheduled...)
	}
	return svcerr.WithReason(svcerr.FailedPrecondition(fmt.Sprintf(
		"this project owns %s %s, which can't move with it; %s; then move the project",
		what, strings.Join(names, ", "), strings.Join(steps, "; "))), ReasonProjectOwnsHostedApp)
}

// ErrAppProjectChanged refuses moving an app between projects when it is no
// longer in the project the caller saw it in.
var ErrAppProjectChanged = svcerr.Aborted("the app is no longer in the project you moved it from; reload and try again")

// ErrAppProjectDeleted refuses moving an app out of a project scheduled for
// deletion.
var ErrAppProjectDeleted = svcerr.FailedPrecondition("the project that holds this app was deleted; restore it, then move the app")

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
