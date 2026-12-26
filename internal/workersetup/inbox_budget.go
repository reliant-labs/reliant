// Copyright (c) 2025 Reliant Labs
package workersetup

import (
	"context"

	"go.temporal.io/sdk/interceptor"

	"github.com/reliant-labs/reliant/internal/chatupdates"
)

// inboxBudgets makes each activity's announcements to its users' Inboxes share
// one budget (chatupdates.WithInboxBudget), as a unary RPC's do.
type inboxBudgets struct {
	interceptor.WorkerInterceptorBase
}

// InterceptActivity implements interceptor.WorkerInterceptor.
func (*inboxBudgets) InterceptActivity(_ context.Context, next interceptor.ActivityInboundInterceptor) interceptor.ActivityInboundInterceptor {
	return &budgetedActivity{interceptor.ActivityInboundInterceptorBase{Next: next}}
}

type budgetedActivity struct {
	interceptor.ActivityInboundInterceptorBase
}

func (a *budgetedActivity) ExecuteActivity(ctx context.Context, in *interceptor.ExecuteActivityInput) (interface{}, error) {
	ctx, done := chatupdates.WithInboxBudget(ctx)
	defer done()
	return a.Next.ExecuteActivity(ctx, in)
}
