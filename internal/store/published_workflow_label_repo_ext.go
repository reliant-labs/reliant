// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// The custom-query seam for PublishedWorkflowLabel: the promote labels of the
// published workflow catalog (internal/workflowcatalog), each pointing at one
// version. Every function takes and returns internal/db/core types.
package store

import (
	"context"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// SetPublishedWorkflowLabel points an org's published workflow's label at
// version, creating the label when it is new. previous is the version it
// pointed at before, 0 when it is new.
func SetPublishedWorkflowLabel(ctx context.Context, db orm.Context, orgID, name, label string, version int, by string, at time.Time) (previous int, err error) {
	var prev []int32
	if err := db.Bun().NewRaw(`
SELECT version FROM published_workflow_labels WHERE org_id = ? AND name = ? AND label = ? FOR UPDATE`,
		orgID, name, label).Scan(ctx, &prev); err != nil {
		return 0, fmt.Errorf("read label %q of published workflow %q: %w", label, name, err)
	}
	if _, err := db.Exec(ctx, `
INSERT INTO published_workflow_labels (org_id, name, label, version, updated_by, updated_at)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (org_id, name, label) DO UPDATE
SET version = EXCLUDED.version, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at`,
		orgID, name, label, version, by, at); err != nil {
		return 0, fmt.Errorf("point label %q of published workflow %q at version %d: %w", label, name, version, err)
	}
	if len(prev) > 0 {
		previous = int(prev[0])
	}
	return previous, nil
}

// GetPublishedWorkflowLabel is a label of an org's published workflow; nil
// when there is none.
func GetPublishedWorkflowLabel(ctx context.Context, db orm.Context, orgID, name, label string) (*core.PublishedWorkflowLabel, error) {
	rows, err := ListPublishedWorkflowLabel(ctx, db,
		orm.WhereEq(PublishedWorkflowLabelFieldOrgID, orgID),
		orm.WhereEq(PublishedWorkflowLabelFieldName, name),
		orm.WhereEq(PublishedWorkflowLabelFieldLabel, label),
		orm.WithLimit(1))
	if err != nil {
		return nil, fmt.Errorf("read label %q of published workflow %q: %w", label, name, err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return publishedLabelOf(rows[0]), nil
}

// ListPublishedWorkflowLabels is every label of an org's published workflow,
// by label.
func ListPublishedWorkflowLabels(ctx context.Context, db orm.Context, orgID, name string) ([]*core.PublishedWorkflowLabel, error) {
	rows, err := ListPublishedWorkflowLabel(ctx, db,
		orm.WhereEq(PublishedWorkflowLabelFieldOrgID, orgID),
		orm.WhereEq(PublishedWorkflowLabelFieldName, name),
		orm.WithOrderBy(PublishedWorkflowLabelFieldLabel, orm.Asc))
	if err != nil {
		return nil, fmt.Errorf("list labels of published workflow %q: %w", name, err)
	}
	out := make([]*core.PublishedWorkflowLabel, len(rows))
	for i, r := range rows {
		out[i] = publishedLabelOf(r)
	}
	return out, nil
}

func publishedLabelOf(r *PublishedWorkflowLabel) *core.PublishedWorkflowLabel {
	return &core.PublishedWorkflowLabel{
		OrgID: r.OrgID, Name: r.Name, Label: r.Label, Version: int(r.Version),
		UpdatedBy: r.UpdatedBy, UpdatedAt: r.UpdatedAt,
	}
}

// PublishedWorkflowLabelExtra carries fields on PublishedWorkflowLabel that
// are NOT columns. Every field MUST carry the `bun:"-"` tag.
type PublishedWorkflowLabelExtra struct {
}
