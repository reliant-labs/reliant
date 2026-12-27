package release

import "errors"

// ErrRefused marks a refusal forge makes itself, before it calls a control
// plane: what the env declares is not sent, because the control plane would
// not honour it. It is never a delivery failure, so no caller may warn about
// it and carry on.
var ErrRefused = errors.New("refused by forge")

// refusal is err marked with [ErrRefused], its message unchanged.
type refusal struct{ error }

func (r refusal) Is(target error) bool { return target == ErrRefused }

func (r refusal) Unwrap() error { return r.error }
