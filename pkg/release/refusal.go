package release

import "errors"

// ErrRefused marks a refusal forge makes itself, before it calls a control
// plane: what the env declares is not sent, because the control plane would
// not honour it. It is never a delivery failure, so no caller may warn about
// it and carry on.
var ErrRefused = errors.New("refused by forge")

// ErrRefusedUnlessRollback marks an [ErrRefused] that stops a NEW release
// only. A release the env already ran goes on past it, with a warning that
// what it names is not enforced: an incident's rollback is not the moment to
// find that out by being stopped. An [ErrRefused] without it stops a
// rollback too.
var ErrRefusedUnlessRollback = errors.New("refused by forge unless this is a rollback")

// RefuseUnlessRollback is err marked with [ErrRefused] and
// [ErrRefusedUnlessRollback], its message unchanged.
func RefuseUnlessRollback(err error) error { return rollbackRefusal{refusal{err}} }

// refusal is err marked with [ErrRefused], its message unchanged.
type refusal struct{ error }

func (r refusal) Is(target error) bool { return target == ErrRefused }

func (r refusal) Unwrap() error { return r.error }

// rollbackRefusal is a refusal a rollback goes on past.
type rollbackRefusal struct{ refusal }

func (r rollbackRefusal) Is(target error) bool {
	return target == ErrRefusedUnlessRollback || r.refusal.Is(target)
}
