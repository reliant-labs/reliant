package obsbackend

import (
	"context"
	"testing"
	"time"
)

type refusingCaller struct{ t *testing.T }

func (r refusingCaller) Call(_ context.Context, procedure string, _, _ any) error {
	r.t.Errorf("%s was called", procedure)
	return nil
}

// An absent env id is every environment to the control plane, so an env whose
// id is unknown must not be sent as one.
func TestDeclareMaintenanceWindowNeverWidensAnUnresolvedEnv(t *testing.T) {
	c := Cloud{Env: "prod", OrgID: "org-1", Caller: refusingCaller{t}}
	now := time.Now()
	_, err := c.DeclareMaintenanceWindow(context.Background(), DeclareMaintenanceWindowRequest{StartsAt: now, EndsAt: now.Add(time.Hour), Reason: "x"})
	if err == nil {
		t.Fatal("a window for an env with no id was declared")
	}
}
