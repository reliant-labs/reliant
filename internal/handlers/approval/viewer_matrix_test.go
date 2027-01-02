package approval

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/approvalwrite"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// The viewer matrix for ApprovalService (control-plane docs/design/org-sharing.md
// §4): every rpc that takes a chat or a project answers a viewer of a shared
// one per viewertest.Matrix.
func TestApprovalServiceViewerMatrix(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	svc := NewTestApproval(t, WithApprovalDeps(Deps{Repo: rowreads.WithRepo(repo), ApprovalWrites: approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)), Approvals: store.NewApprovalExtStore(repo.ORM()), Chats: store.NewChatExtStore(repo.ORM()), Deliveries: store.NewApprovalDecisionDeliveryExtStore(repo.ORM())}))
	viewertest.RunService(t, f, svc, "reliant.v1.ApprovalService", nil)
}
