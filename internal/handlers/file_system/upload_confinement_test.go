package file_system

import (
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/stretchr/testify/require"
)

// Exercise the real RPC handlers against real parent symlinks. No daemon
// command is safe for a legacy ID, even if the machine supports uploads.
func TestLegacyUpload_ParentSymlinksNeverDispatchWrites(t *testing.T) {
	env := newUploadEnv(t)
	outside := t.TempDir()
	git := filepath.Join(env.base, ".git", "hooks")
	require.NoError(t, os.MkdirAll(git, 0o755))
	for _, target := range []string{outside, git} {
		dir := filepath.Base(target) + "-link"
		if err := os.Symlink(target, filepath.Join(env.base, dir)); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		for _, policy := range []pb.UploadConflictPolicy{pb.UploadConflictPolicy_UPLOAD_CONFLICT_POLICY_FAIL, pb.UploadConflictPolicy_UPLOAD_CONFLICT_POLICY_RENAME} {
			router := legacyMachine(t, nil, nil)
			svc := env.service(t, router, nil)
			_, err := svc.BeginFileUpload(fsProxyContext(), connect.NewRequest(&pb.BeginFileUploadRequest{
				ProjectId: env.projectID, Directory: dir, Filename: "payload", Size: 1, OnConflict: policy,
			}))
			require.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
			require.Equal(t, []string{daemon.UploadBeginCommand}, router.commands())
			// Construct an ID directly, without negotiating a legacy session. Use
			// an upload-capable router too: neither may receive a command.
			for _, machine := range []*uploadRouter{legacyMachine(t, nil, nil), {}} {
				wire, err := uploadConflictWire(policy)
				require.NoError(t, err)
				_, err = env.service(t, machine, nil).UploadFileChunk(fsProxyContext(), connect.NewRequest(&pb.UploadFileChunkRequest{
					ProjectId: env.projectID, UploadId: legacyID(dir, "payload", 1, wire), Data: []byte("x"),
				}))
				require.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
				require.Empty(t, machine.commands())
				require.NoFileExists(t, filepath.Join(target, "payload"))
			}
		}
	}
}
