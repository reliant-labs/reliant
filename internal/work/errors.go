// Copyright (c) 2026 Reliant Labs

package work

import "github.com/reliant-labs/forge/pkg/svcerr"

// Every refusal is a forge svcerr error, so svcerr.Wrap maps it to its Connect
// code, and its message is written for the caller. Match them with errors.Is:
// a returned error may carry a more specific message.
var (
	// ErrNotFound is a row the org does not have, and every gate refusal: a
	// caller outside work, or whose gate check failed, sees only this.
	ErrNotFound = svcerr.ErrNotFound

	// ErrInvalidArgument is bad input; the message names the field.
	ErrInvalidArgument = svcerr.ErrInvalidArgument

	// ErrStaleVersion is an update naming a version the row has moved past
	// (Aborted).
	ErrStaleVersion = svcerr.Sentinel(svcerr.ErrAborted, "it changed since it was read; read it again")

	// ErrPersonOnly is an agent doing what only a person may
	// (PermissionDenied, reason human_only).
	ErrPersonOnly = svcerr.Sentinel(svcerr.ErrPermissionDenied, "only a person can do this")

	// ErrTriage is an agent moving a task out of triage (PermissionDenied).
	ErrTriage = svcerr.Sentinel(svcerr.ErrPermissionDenied, "only a person, or a trigger's run, can move a task out of triage")

	// ErrWaiting is a new claim on a waiting task (FailedPrecondition).
	ErrWaiting = svcerr.Sentinel(svcerr.ErrFailedPrecondition, "the task is waiting")

	// ErrClaimed is a claim on a role someone else holds
	// (FailedPrecondition).
	ErrClaimed = svcerr.Sentinel(svcerr.ErrFailedPrecondition, "someone else holds this role on the task")

	// ErrStaleClaim is a run acting on a claim that lapsed, was given back or
	// was replaced, or a fence that is not the claim's (FailedPrecondition).
	// The message names who holds the role now.
	ErrStaleClaim = svcerr.Sentinel(svcerr.ErrFailedPrecondition, "this claim is no longer held")

	// ErrBuiltIt is a review claim by a run that built or fixed the task
	// (FailedPrecondition).
	ErrBuiltIt = svcerr.Sentinel(svcerr.ErrFailedPrecondition, "a run that built or fixed a task cannot review it")

	// ErrLaneRequired is removing the last lane of triage, ready, done or
	// dropped (FailedPrecondition).
	ErrLaneRequired = svcerr.Sentinel(svcerr.ErrFailedPrecondition, "this is the only lane of a category every board needs")

	// ErrLaneHasTasks is deleting a lane that holds tasks without naming the
	// lane to move them to (FailedPrecondition).
	ErrLaneHasTasks = svcerr.Sentinel(svcerr.ErrFailedPrecondition, "the lane holds tasks; name a lane to move them to")

	// ErrCycle is a goal or tag parent, or a task wait, that would make a
	// cycle (FailedPrecondition).
	ErrCycle = svcerr.Sentinel(svcerr.ErrFailedPrecondition, "that would make a cycle")

	// ErrTooDeep is a goal or tag nested past MaxDepth (FailedPrecondition).
	ErrTooDeep = svcerr.Sentinel(svcerr.ErrFailedPrecondition, "goals and tags nest at most 5 deep")

	// ErrDuplicate is a second open wait on the same thing, or a name taken
	// (AlreadyExists).
	ErrDuplicate = svcerr.Sentinel(svcerr.ErrAlreadyExists, "it already exists")

	// ErrConflict is an act the row's state refuses: clearing a cleared wait,
	// removing a tag with children, waiting on a finished task
	// (FailedPrecondition).
	ErrConflict = svcerr.Sentinel(svcerr.ErrFailedPrecondition, "it cannot be done in the current state")
)
