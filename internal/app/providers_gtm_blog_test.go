package app

import (
	"errors"
	"testing"

	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/errreason"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// Only the refusal for want of an email is told apart; every other one keeps
// its answer.
func TestBlogHostErr(t *testing.T) {
	t.Parallel()
	down := errors.New("down")
	refused := func(code, reason string) error {
		return &controlplane.ProjectOrgMoveError{Code: code, Reason: reason, Message: "why"}
	}
	for name, tc := range map[string]struct{ err, want error }{
		"no email":                      {refused("failed_precondition", errreason.AccountRequired), gtmsvc.ErrBlogNeedsEmail},
		"no plan":                       {refused("failed_precondition", ""), gtmsvc.ErrBlogHeld},
		"another reason":                {refused("failed_precondition", "org_closed"), gtmsvc.ErrBlogHeld},
		"that reason, not as a refusal": {refused("permission_denied", errreason.AccountRequired), gtmsvc.ErrBlogUnavailable},
		"never published":               {refused("not_found", ""), gtmsvc.ErrNotFound},
		"no blog hosting":               {controlplane.ErrOrgSiteUnsupported, gtmsvc.ErrBlogUnavailable},
		"an outage":                     {down, down},
	} {
		got := blogHostErr(tc.err)
		if !errors.Is(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
		if tc.want == gtmsvc.ErrBlogNeedsEmail && errors.Is(got, gtmsvc.ErrBlogHeld) {
			t.Errorf("%s: also blames the hosting plan", name)
		}
	}
}
