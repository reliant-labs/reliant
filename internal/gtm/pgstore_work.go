// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/store"
)

// The work ledger (gtm_work_attempts; work.go).

func (p pgStore) GetWorkAttempts(ctx context.Context, orgID, workflowKey string, kind WorkSubjectKind, ids []string) ([]*store.GtmWorkAttempt, error) {
	rows, err := store.ListGtmWorkAttempt(ctx, p.db,
		orm.WhereEq(store.GtmWorkAttemptFieldOrgID, orgID), orm.WhereEq(store.GtmWorkAttemptFieldWorkflowKey, workflowKey),
		orm.WhereEq(store.GtmWorkAttemptFieldSubjectKind, string(kind)), orm.WhereIn(store.GtmWorkAttemptFieldSubjectID, ids))
	if err != nil {
		return nil, fmt.Errorf("get gtm work attempts: %w", err)
	}
	return rows, nil
}

func (p pgStore) ListSubjectWorkAttempts(ctx context.Context, orgID string, kind WorkSubjectKind, ids []string) ([]*store.GtmWorkAttempt, error) {
	rows, err := store.ListGtmWorkAttempt(ctx, p.db,
		orm.WhereEq(store.GtmWorkAttemptFieldOrgID, orgID), orm.WhereEq(store.GtmWorkAttemptFieldSubjectKind, string(kind)),
		orm.WhereIn(store.GtmWorkAttemptFieldSubjectID, ids),
		orm.WithOrderBy("subject_id ASC, workflow_key ASC", orm.Asc))
	if err != nil {
		return nil, fmt.Errorf("list gtm work attempts: %w", err)
	}
	return rows, nil
}

func (p pgStore) PutWorkAttempt(ctx context.Context, row *store.GtmWorkAttempt) error {
	return classify(store.UpsertGtmWorkAttempt(ctx, p.db, row), "put gtm work attempt")
}

func (p pgStore) DeleteWorkAttempt(ctx context.Context, orgID, workflowKey string, kind WorkSubjectKind, subjectID string) error {
	res, err := p.db.Exec(ctx, `DELETE FROM gtm_work_attempts WHERE org_id = $1 AND workflow_key = $2 AND subject_kind = $3 AND subject_id = $4`,
		orgID, workflowKey, string(kind), subjectID)
	return deleted(res, err, "delete gtm work attempt")
}

func (p pgStore) DeleteSubjectWorkAttempts(ctx context.Context, orgID string, kind WorkSubjectKind, subjectID string) error {
	if _, err := p.db.Exec(ctx, `DELETE FROM gtm_work_attempts WHERE org_id = $1 AND subject_kind = $2 AND subject_id = $3`,
		orgID, string(kind), subjectID); err != nil {
		return fmt.Errorf("delete gtm work attempts: %w", err)
	}
	return nil
}
