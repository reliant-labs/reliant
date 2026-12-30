// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/workflow/capacitywake"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// Resume says on its wake whether another run asked for it (control_run). Only
// the server's own call can: a request with extra fields and headers is a
// person's.
func TestResumeChat_SaysWhetherAnotherRunAsked(t *testing.T) {
	t.Parallel()

	for _, status := range []db.WorkflowStatus{db.Active(), db.Paused()} {
		t.Run(status.Label(), func(t *testing.T) {
			t.Parallel()
			repo, cleanup := db.SetupTestDB(t)
			t.Cleanup(cleanup)
			ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
			chatID := seedChatRun(t, repo, ctx, "test-user", status)
			temporal := &usageLimitTemporalClient{}
			svc := scopeService(repo, temporal, &questionSignalPause{})
			last := func() v2.CapacityWakeSignal {
				t.Helper()
				require.NotEmpty(t, temporal.payloads)
				sig, ok := temporal.payloads[len(temporal.payloads)-1].(v2.CapacityWakeSignal)
				require.True(t, ok)
				require.True(t, sig.AllStopped)
				return sig
			}

			_, err := svc.ResumeChat(capacitywake.WithResumeByRun(ctx), connect.NewRequest(&reliantv1.ResumeChatRequest{ChatId: chatID}))
			require.NoError(t, err)
			assert.True(t, last().KeepsRunIdentity)

			mux := http.NewServeMux()
			mux.Handle("/resume", connect.NewUnaryHandler("/resume", svc.ResumeChat, connect.WithInterceptors(
				connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
					return func(c context.Context, r connect.AnyRequest) (connect.AnyResponse, error) {
						return next(context.WithValue(c, auth.UserIDContextKey, "test-user"), r)
					}
				}))))
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)
			msg := &reliantv1.ResumeChatRequest{ChatId: chatID}
			unknown := protowire.AppendTag(nil, 99, protowire.VarintType)
			msg.ProtoReflect().SetUnknown(protowire.AppendVarint(unknown, 1))
			req := connect.NewRequest(msg)
			for _, h := range []string{"Keeps-Run-Identity", "X-Keeps-Run-Identity", "X-Resume-By-Run"} {
				req.Header().Set(h, "true")
			}
			before := len(temporal.payloads)
			_, err = connect.NewClient[reliantv1.ResumeChatRequest, reliantv1.ResumeChatResponse](srv.Client(), srv.URL+"/resume").CallUnary(ctx, req)
			require.NoError(t, err)
			require.Greater(t, len(temporal.payloads), before)
			assert.False(t, last().KeepsRunIdentity, "a request cannot claim to be a run")
		})
	}
}

// A wake from a sender that predates the mark is a person's.
func TestCapacityWakeSignal_WithoutTheMarkIsAPersons(t *testing.T) {
	t.Parallel()
	var sig v2.CapacityWakeSignal
	require.NoError(t, json.Unmarshal([]byte(`{"all_stopped":true}`), &sig))
	assert.False(t, sig.KeepsRunIdentity)
}
