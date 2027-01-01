// Copyright (c) 2025 Reliant Labs

package workersetup

import (
	"context"
	"reflect"

	"go.temporal.io/sdk/interceptor"

	"github.com/reliant-labs/reliant/internal/nomachine"
)

// machineFence puts the chat an activity works for on its context
// (nomachine.WithChat), so the daemon router can ask whether that chat may use
// a machine when something wants one. It reads nothing itself. An input that
// names no chat leaves the context as it was: see the list in
// machine_fence_test.go for why each such activity is safe.
type machineFence struct {
	interceptor.WorkerInterceptorBase
}

// InterceptActivity implements interceptor.WorkerInterceptor. It runs for
// local activities too.
func (*machineFence) InterceptActivity(_ context.Context, next interceptor.ActivityInboundInterceptor) interceptor.ActivityInboundInterceptor {
	return &machineFenceInbound{ActivityInboundInterceptorBase: interceptor.ActivityInboundInterceptorBase{Next: next}}
}

type machineFenceInbound struct {
	interceptor.ActivityInboundInterceptorBase
}

func (a *machineFenceInbound) ExecuteActivity(ctx context.Context, in *interceptor.ExecuteActivityInput) (any, error) {
	if chatID := chatOfActivity(in.Args); chatID != "" {
		ctx = nomachine.WithChat(ctx, chatID)
	}
	return a.Next.ExecuteActivity(ctx, in)
}

// chatOfActivity is the chat an activity's first argument names: its ChatID,
// else its Runtime's (a workflow node's activity), or chat_id in a map. ""
// when it names none. It reads fields: nothing is encoded, so no activity pays
// for its input's size here.
func chatOfActivity(args []any) string {
	if len(args) == 0 {
		return ""
	}
	if in, ok := args[0].(map[string]any); ok {
		chatID, _ := in["chat_id"].(string)
		return chatID
	}
	in := reflect.Indirect(reflect.ValueOf(args[0]))
	if in.Kind() != reflect.Struct {
		return ""
	}
	if chatID := stringField(in, "ChatID"); chatID != "" {
		return chatID
	}
	return stringField(in, "Runtime", "ChatID")
}

// stringField is the string at path in the struct in, "" when there is none.
func stringField(in reflect.Value, path ...string) string {
	for _, name := range path {
		if in.Kind() != reflect.Struct {
			return ""
		}
		field, ok := in.Type().FieldByName(name)
		if !ok {
			return ""
		}
		// An error is a nil embedded struct on the way.
		value, err := in.FieldByIndexErr(field.Index)
		if err != nil {
			return ""
		}
		in = value
	}
	if in.Kind() != reflect.String {
		return ""
	}
	return in.String()
}
