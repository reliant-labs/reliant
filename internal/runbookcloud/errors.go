package runbookcloud

import (
	"errors"
	"net/http"
	"strings"

	"github.com/reliant-labs/forge/internal/cloud"
)

// The stable reasons (x-forge-error-reason) a RunbooksService refusal
// carries. Branch on these, never on the message.
const (
	// ReasonRevisionConflict means the write named a base revision that is no
	// longer the page's current one. Nothing was written.
	ReasonRevisionConflict = "runbook_revision_conflict"
	// ReasonHashMismatch means a review named a content hash that is not the
	// revision's.
	ReasonHashMismatch = "runbook_hash_mismatch"
	// ReasonSecret means the page holds something shaped like a credential; the
	// message names its line.
	ReasonSecret = "runbook_secret"
	// ReasonInvalidPage means the page does not parse or validate; the message
	// names every problem.
	ReasonInvalidPage = "runbook_invalid_page"
	// ReasonCLILoginNotAllowed means the control plane does not admit a CLI login
	// to this procedure (it fails closed until it decides the procedure's
	// scope).
	ReasonCLILoginNotAllowed = "cli_login_not_allowed"
)

// Class is what a failed call means to the caller.
type Class int

const (
	// ClassUnavailable means forge could not use the hosted store at all: no
	// credential, a refused one, a control plane that does not serve
	// runbooks, or one that could not be reached.
	ClassUnavailable Class = iota
	// ClassConflict means a compare-and-set lost (a stale base revision, a review
	// of content that is not the revision's). Re-read and try again.
	ClassConflict
	// ClassWrong means the request is wrong: an invalid page, a secret in it, a
	// name that does not exist or already does, an archived page.
	ClassWrong
)

// Classify sorts a failed call into a Class.
func Classify(err error) Class {
	var ce *cloud.Error
	if !errors.As(err, &ce) {
		if errors.Is(err, cloud.ErrHostedProjectUnavailable) {
			return ClassWrong
		}
		return ClassUnavailable
	}
	switch {
	case ce.HasReason(ReasonRevisionConflict), ce.HasReason(ReasonHashMismatch):
		return ClassConflict
	}
	switch ce.Code {
	case cloud.CodeInvalidArgument, cloud.CodeNotFound, cloud.CodeAlreadyExists, cloud.CodeFailedPrecondition, "aborted", "out_of_range":
		if ce.Code == cloud.CodeNotFound && ce.HTTPStatus == http.StatusNotFound && ce.Message == "" {
			// A 404 with no Connect envelope is a server without the route.
			return ClassUnavailable
		}
		return ClassWrong
	}
	return ClassUnavailable
}

// HasReason reports whether err is a control-plane refusal carrying reason.
func HasReason(err error, reason string) bool {
	var ce *cloud.Error
	return errors.As(err, &ce) && ce.HasReason(reason)
}

// IsNotFound reports whether the control plane answered that the page or
// revision does not exist.
func IsNotFound(err error) bool {
	var ce *cloud.Error
	return errors.As(err, &ce) && ce.Code == cloud.CodeNotFound && ce.Message != ""
}

// ServerMessage is the control plane's own sentence for a refusal (a secret's
// line, every problem of an invalid page, the revision a conflict lost to),
// else err's first line.
func ServerMessage(err error) string {
	var ce *cloud.Error
	if errors.As(err, &ce) && ce.Message != "" {
		return ce.Message
	}
	return firstLine(err.Error())
}

// Why says in one line why the hosted store could not be used, for the note a
// read verb prints when it falls back to repo pages.
func Why(err error) string {
	if errors.Is(err, cloud.ErrNoCredential) {
		return "not signed in (" + cloud.SignInHint() + ")"
	}
	if errors.Is(err, cloud.ErrHostedProjectUnavailable) {
		return "this project is not on the control plane, or not one you can see"
	}
	var ce *cloud.Error
	if !errors.As(err, &ce) {
		return firstLine(err.Error())
	}
	switch {
	case ce.HasReason(ReasonCLILoginNotAllowed):
		return "the control plane does not admit a CLI login to hosted runbooks yet (the console does)"
	case ce.Code == cloud.CodeUnimplemented || ce.HTTPStatus == http.StatusNotImplemented ||
		(ce.HTTPStatus == http.StatusNotFound && ce.Message == ""):
		return "this control plane does not serve hosted runbooks yet"
	case ce.Unauthenticated():
		return "the control plane refused the credential (" + cloud.SignInHint() + ")"
	case ce.Code == cloud.CodePermissionDenied:
		return "the control plane refused: " + msgOr(ce)
	case ce.Code == cloud.CodeUnavailable:
		return "the control plane cannot serve hosted runbooks right now: " + msgOr(ce)
	}
	return firstLine(ce.Error())
}

func msgOr(ce *cloud.Error) string {
	if ce.Message != "" {
		return ce.Message
	}
	return firstLine(ce.Error())
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
