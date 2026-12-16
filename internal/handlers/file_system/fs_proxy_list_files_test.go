// Copyright (c) 2025 Reliant Labs
package file_system

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/toolexec/toolexectest"
)

// listFilesRouter records fs.list_files requests and answers with reply.
type listFilesRouter struct {
	toolexectest.Stub
	commands []string
	payloads []map[string]any
	reply    func(commandType string) ([]byte, error)
}

func (r *listFilesRouter) SendDaemonCommandToDaemon(ctx context.Context, userID, _ string, commandType string, payload []byte, timeoutMs int32) ([]byte, error) {
	return r.SendDaemonCommand(ctx, userID, commandType, payload, timeoutMs)
}

func (r *listFilesRouter) SendDaemonCommand(_ context.Context, _ string, commandType string, payload []byte, _ int32) ([]byte, error) {
	r.commands = append(r.commands, commandType)
	var req map[string]any
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, err
	}
	r.payloads = append(r.payloads, req)
	return r.reply(commandType)
}

// ListFilePaths walks the request's workspace root on its machine, passing
// the query and limit through, and returns the daemon's paths as they are.
func TestListFilePaths_ListsTheWorkspaceRoot(t *testing.T) {
	repo, projectID, base := seedFSProxyProject(t)
	router := &listFilesRouter{reply: func(string) ([]byte, error) {
		return []byte(`{"paths":["src/components/Layout/QuickFileOpen.tsx"],"truncated":true}`), nil
	}}

	query, limit := "quickfile", int32(20)
	resp, err := newProxy(t, router, repo).ListFilePaths(fsProxyContext(), connect.NewRequest(&reliantv1.ListFilePathsRequest{
		ProjectId: projectID,
		Query:     &query,
		Limit:     &limit,
	}))
	require.NoError(t, err)
	assert.Equal(t, []string{"src/components/Layout/QuickFileOpen.tsx"}, resp.Msg.Paths)
	assert.True(t, resp.Msg.Truncated)

	assert.Equal(t, []string{listFilesCommand}, router.commands)
	assert.Equal(t, base, router.payloads[0]["path"], "the walk starts at the workspace root")
	assert.Equal(t, base, router.payloads[0]["viewer_root"])
	assert.Equal(t, "quickfile", router.payloads[0]["query"])
	assert.EqualValues(t, 20, router.payloads[0]["limit"])
}

// A daemon from before fs.list_files answers with the registry's "older
// version" refusal: FailedPrecondition with the reason the web falls back to
// GetFileTree on, never an Internal error.
func TestListFilePaths_OlderDaemon(t *testing.T) {
	repo, projectID, _ := seedFSProxyProject(t)
	outdated := &listFilesRouter{reply: func(commandType string) ([]byte, error) {
		return nil, toolexec.DaemonReportedFailure(commandType, fmt.Sprintf(
			"this machine is running an older version of Reliant (v1.20.0) that doesn't support %q — update it to continue", commandType))
	}}

	_, err := newProxy(t, outdated, repo).ListFilePaths(fsProxyContext(), connect.NewRequest(&reliantv1.ListFilePathsRequest{ProjectId: projectID}))
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
	reason, _ := svcerr.ReasonOf(err)
	assert.Equal(t, errreason.FileListUnsupported, reason)
}

// An empty workspace is an empty list, never a null one.
func TestListFilePaths_EmptyWorkspace(t *testing.T) {
	repo, projectID, _ := seedFSProxyProject(t)
	router := &listFilesRouter{reply: func(string) ([]byte, error) { return []byte(`{"paths":null}`), nil }}

	resp, err := newProxy(t, router, repo).ListFilePaths(fsProxyContext(), connect.NewRequest(&reliantv1.ListFilePathsRequest{ProjectId: projectID}))
	require.NoError(t, err)
	assert.NotNil(t, resp.Msg.Paths)
	assert.Empty(t, resp.Msg.Paths)
}
