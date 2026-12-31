// Copyright (c) 2026 Reliant Labs

package work

import "errors"

// New builds the domain. The implementation follows the contract: until then
// there is nothing to build, and callers test against MockService.
func New(Deps) (Service, error) {
	return nil, errors.New("work: the domain is not built yet")
}
