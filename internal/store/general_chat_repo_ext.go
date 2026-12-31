package store

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectconfig"
)

// EnsureGeneralChatProject creates the private backing project and main workspace
// atomically, or returns the existing one for this user and acting organization.
func EnsureGeneralChatProject(ctx context.Context, db orm.Context, userID, orgID string) (string, error) {
	var id string
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		// A transaction-scoped lock covers both the missing-row check and creation.
		if _, err := db.Bun().NewRaw(`SELECT pg_advisory_xact_lock(hashtextextended(?, 0))`, "general-chat:"+userID+":"+orgID).Exec(ctx); err != nil {
			return err
		}
		var ids []string
		if err := db.Bun().NewRaw(`SELECT id FROM projects WHERE user_id = ? AND COALESCE(org_id, '') = ? AND system_general_chat`, userID, orgID).Scan(ctx, &ids); err != nil {
			return err
		}
		if len(ids) > 0 {
			id = ids[0]
			return nil
		}
		id = uuid.NewString()
		path := "reliant://general-chat/" + id
		now := time.Now().UTC()
		var org *string
		if orgID != "" {
			org = &orgID
		}
		branch := "main"
		p := &core.Project{ID: id, UserID: userID, OrgID: org, Name: "General chats", Path: path, NoCheckout: true, SystemGeneralChat: true, DefaultBranch: &branch, CreatedAt: now, UpdatedAt: now, LastActive: now}
		if err := InsertProject(ctx, db, p); err != nil {
			return err
		}
		if err := InsertWorktree(ctx, db, &core.Worktree{
			ID: uuid.NewString(), Name: branch, Path: path, Branch: branch, BaseBranch: branch,
			ProjectID: id, Status: int32(pb.WorktreeStatus_WORKTREE_STATUS_ACTIVE), IsMain: true,
			CreatedAt: now, UpdatedAt: now, LastActive: now,
		}); err != nil {
			return err
		}
		return UpsertProjectConfigRecord(ctx, db, &core.ProjectConfigRecord{ProjectID: id, DaemonID: projectconfig.SeedDaemonID})
	})
	if err != nil {
		return "", fmt.Errorf("ensure general chat project: %w", err)
	}
	return id, nil
}
