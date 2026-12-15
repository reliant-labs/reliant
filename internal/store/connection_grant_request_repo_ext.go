// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for ConnectionGrantRequest. The generated connection_grant_request_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: connectionGrantRequestRepo (a *crud.Repo[ConnectionGrantRequest]) and the
//     package-level GetConnectionGrantRequestByID / ListConnectionGrantRequest / CreateConnectionGrantRequest / UpdateConnectionGrantRequest / DeleteConnectionGrantRequest
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     ConnectionGrantRequest struct (or your own row type).
//     Placeholders follow the path: bun's `?` off db.Bun() (builders,
//     NewRaw); postgres's $1, $2, … in db.Exec / db.Query / db.QueryRow,
//     which send the SQL as written (`?` there is the jsonb operator).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Each exported func(ctx context.Context, db orm.Context, …) in this file is
// also a method of ConnectionGrantRequestExtStore (connection_grant_request_ext_store_gen.go, regenerated
// from this file every forge generate), the handle bound: name that in a
// service's Deps — forge wires and mocks it — instead of hand-writing an
// adapter over these functions.
//
// Example (uncomment and adapt):
//
//	func FindConnectionGrantRequestBy(ctx context.Context, db orm.Context, /* args */) ([]*ConnectionGrantRequest, error) {
//		var rows []*ConnectionGrantRequest
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("connection_id = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveConnectionGrantRequests(ctx context.Context, db orm.Context) ([]*ConnectionGrantRequest, error) {
//		return ListConnectionGrantRequest(ctx, db, orm.WhereEq("connection_id", true))
//	}
//
// A write over many rows is ONE set-based statement, never List then an
// UpdateConnectionGrantRequestMasked per row (N round trips: it times out at scale). The
// generated UpdateConnectionGrantRequestWhere(ctx, db, values, fields, filters...) is that
// statement over List's own filters. For one it cannot express, go through
// db.Bun() like any raw query (there is no orm.Ident — name columns in the
// SQL, values as `?` arguments):
//
//	func MoveConnectionGrantRequests(ctx context.Context, db orm.Context, from, to any) (int64, error) {
//		res, err := db.Bun().NewUpdate().Model((*ConnectionGrantRequest)(nil)).
//			Set("connection_id = ?", to).
//			Where("connection_id = ?", from).
//			Exec(ctx)
//		if err != nil {
//			return 0, err
//		}
//		return res.RowsAffected()
//	}
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Access requests: the queue an administrator approves from. A request names
// one version of one workflow; asking again for the same version is the same
// request while it is pending.

// upsertRequestAttempts bounds the retry of UpsertGrantRequest when the
// pending request it collided with was decided before it could be read.
const upsertRequestAttempts = 3

// UpsertGrantRequest files r as a pending request and returns it with
// created true, or, when the same (connection, workflow, digest) is already
// pending, returns that request with created false and files nothing. r.ID,
// r.Status and r.CreatedAt are the stored ones on return. Filing writes the
// connection's grant_requested event in the same transaction.
func UpsertGrantRequest(ctx context.Context, db orm.Context, r *core.ConnectionGrantRequest) (out *core.ConnectionGrantRequest, created bool, err error) {
	if r.ConnectionID == "" || r.RequestedBy == "" {
		return nil, false, errors.New("an access request needs a connection and who asked")
	}
	if r.Workflow.Kind != core.GrantPrincipalWorkflow {
		return nil, false, errors.New("an access request is for a workflow")
	}
	if err := r.Workflow.Validate(); err != nil {
		return nil, false, fmt.Errorf("access request workflow: %w", err)
	}
	for range upsertRequestAttempts {
		err = connectionTx(ctx, db, func(ctx context.Context) error {
			row := grantRequestFromCore(r)
			row.ID, row.Status = uuid.NewString(), core.GrantRequestPending
			res, err := db.Bun().NewInsert().Model(row).
				ExcludeColumn(ConnectionGrantRequestFieldCreatedAt).
				On("CONFLICT DO NOTHING").Returning("?TableColumns").Exec(ctx)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 1 {
				created, out = true, grantRequestToCore(row)
				p := out.Workflow
				_, err := InsertConnectionEvent(ctx, db, core.ConnectionEvent{
					ConnectionID: out.ConnectionID, UserID: out.RequestedBy, Kind: core.ConnectionEventGrantRequested,
					Actor: "user:" + out.RequestedBy, RunID: out.RunID, Principal: &p,
				})
				return err
			}
			created, out = false, nil
			var existing ConnectionGrantRequest
			err = db.Bun().NewSelect().Model(&existing).
				Where("? = ?", bun.Ident(ConnectionGrantRequestFieldConnectionID), r.ConnectionID).
				Where("? = ?", bun.Ident(ConnectionGrantRequestFieldWorkflowSource), r.Workflow.Source).
				Where("coalesce(?, '') = ?", bun.Ident(ConnectionGrantRequestFieldWorkflowID), r.Workflow.WorkflowID).
				Where("coalesce(?, '') = ?", bun.Ident(ConnectionGrantRequestFieldProjectID), r.Workflow.ProjectID).
				Where("coalesce(?, '') = ?", bun.Ident(ConnectionGrantRequestFieldPath), r.Workflow.Path).
				Where("? = ?", bun.Ident(ConnectionGrantRequestFieldDefinitionDigest), r.Workflow.Digest).
				Where("? = ?", bun.Ident(ConnectionGrantRequestFieldStatus), core.GrantRequestPending).
				Limit(1).Scan(ctx)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			if r.OwnerConsentBy != "" {
				// Lock/update the still-pending row so a concurrent decision
				// cannot acquire consent after it has been decided.
				err = db.Bun().NewUpdate().Model(&existing).
					Set("owner_consent_by = ?", r.OwnerConsentBy).
					Where("id = ? AND status = ?", existing.ID, core.GrantRequestPending).
					Returning("?TableColumns").Scan(ctx)
				if errors.Is(err, sql.ErrNoRows) {
					return nil
				}
				if err != nil {
					return err
				}
			}
			out = grantRequestToCore(&existing)
			return nil
		})
		if err != nil {
			return nil, false, err
		}
		if out != nil {
			*r = *out
			return out, created, nil
		}
	}
	return nil, false, errors.New("the pending access request kept changing; try again")
}

// GetGrantRequest returns one access request of the connection, or
// core.ErrGrantRequestNotFound. A request of another connection is not found:
// a caller that has established it administers connectionID cannot read, by
// guessing an id, a request of one it does not.
func GetGrantRequest(ctx context.Context, db orm.Context, connectionID, id string) (*core.ConnectionGrantRequest, error) {
	rows, err := ListConnectionGrantRequest(ctx, db,
		orm.WhereEq(ConnectionGrantRequestFieldID, id),
		orm.WhereEq(ConnectionGrantRequestFieldConnectionID, connectionID),
		orm.WithLimit(1))
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, core.ErrGrantRequestNotFound
	}
	return grantRequestToCore(rows[0]), nil
}

// LockPendingGrantRequest reads the request with a row lock, held to the end of
// the ambient transaction, and reports whether it is still pending. A deciding
// transaction's update waits behind the lock and the lock waits behind a
// decision, so a card raised under it is never left open for a request decided
// in between. A request that is gone is core.ErrGrantRequestNotFound.
func LockPendingGrantRequest(ctx context.Context, db orm.Context, connectionID, id string) (bool, error) {
	var status string
	err := db.Bun().NewSelect().Model((*ConnectionGrantRequest)(nil)).
		Column(ConnectionGrantRequestFieldStatus).
		Where("? = ?", bun.Ident(ConnectionGrantRequestFieldID), id).
		Where("? = ?", bun.Ident(ConnectionGrantRequestFieldConnectionID), connectionID).
		For("UPDATE").Limit(1).Scan(ctx, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return false, core.ErrGrantRequestNotFound
	}
	if err != nil {
		return false, err
	}
	return status == core.GrantRequestPending, nil
}

// HasPendingGrantRequestBy is whether requestedBy has a pending request on the
// connection for the workflow p names, at any version. p's digest is not
// compared.
func HasPendingGrantRequestBy(ctx context.Context, db orm.Context, connectionID string, p core.GrantPrincipal, requestedBy string) (bool, error) {
	return db.Bun().NewSelect().Model((*ConnectionGrantRequest)(nil)).
		Where("? = ?", bun.Ident(ConnectionGrantRequestFieldConnectionID), connectionID).
		Where("? = ?", bun.Ident(ConnectionGrantRequestFieldStatus), core.GrantRequestPending).
		Where("? = ?", bun.Ident(ConnectionGrantRequestFieldWorkflowSource), p.Source).
		Where("coalesce(?, '') = ?", bun.Ident(ConnectionGrantRequestFieldWorkflowID), p.WorkflowID).
		Where("coalesce(?, '') = ?", bun.Ident(ConnectionGrantRequestFieldProjectID), p.ProjectID).
		Where("coalesce(?, '') = ?", bun.Ident(ConnectionGrantRequestFieldPath), p.Path).
		Where("(requested_by = ? OR owner_consent_by = ?)", requestedBy, requestedBy).
		Exists(ctx)
}

// GrantRequestConnectionID is the connection an access request is for, or
// core.ErrGrantRequestNotFound. It only routes a request id to the connection
// whose administrators may decide it: it says nothing of who may read or
// decide the request, which is the connection's to answer.
func GrantRequestConnectionID(ctx context.Context, db orm.Context, id string) (string, error) {
	row, err := GetConnectionGrantRequestByID(ctx, db, id)
	if err != nil {
		if errors.Is(err, orm.ErrNoRows) {
			return "", core.ErrGrantRequestNotFound
		}
		return "", err
	}
	return row.ConnectionID, nil
}

// ListPendingGrantRequestsFor lists, newest first and at most limit, the
// pending access requests of the live grants-mode connections userID owns
// personally and of those the organizations orgIDs own. orgIDs are the orgs
// the caller has established it administers; none lists only the person's
// own.
func ListPendingGrantRequestsFor(ctx context.Context, db orm.Context, userID string, orgIDs []string, limit int) ([]core.PendingGrantRequest, error) {
	if userID == "" {
		return nil, errors.New("a user is required")
	}
	var conns []Connection
	q := db.Bun().NewSelect().Model(&conns).Where("access_mode = ?", core.ConnectionAccessGrants).
		WhereGroup(" AND ", func(q *bun.SelectQuery) *bun.SelectQuery {
			q = q.WhereOr("(owner_kind = ? AND user_id = ?)", core.ConnectionOwnerUser, userID)
			if len(orgIDs) > 0 {
				q = q.WhereOr("(owner_kind = ? AND org_id IN (?))", core.ConnectionOwnerOrg, bun.List(orgIDs))
			}
			return q
		})
	if err := q.Scan(ctx); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if len(conns) == 0 {
		return nil, nil
	}
	byID := make(map[string]*Connection, len(conns))
	ids := make([]string, 0, len(conns))
	for i := range conns {
		byID[conns[i].ID] = &conns[i]
		ids = append(ids, conns[i].ID)
	}
	reqs, err := ListGrantRequests(ctx, db, core.GrantRequestFilter{ConnectionIDs: ids, Status: core.GrantRequestPending, Limit: limit})
	if err != nil {
		return nil, err
	}
	out := make([]core.PendingGrantRequest, 0, len(reqs))
	for _, r := range reqs {
		c := byID[r.ConnectionID]
		if c == nil {
			continue
		}
		out = append(out, core.PendingGrantRequest{Request: r, ConnectionName: c.Name, OrgID: deref(c.OrgID)})
	}
	return out, nil
}

// PendingGrantRequestOrgIDs lists, in id order and at most limit, the
// organizations after the id after that own a live grants-mode connection with
// a pending access request; a caller pages with the last id until it gets
// fewer than limit. It names candidates only: it says nothing of who may
// decide their requests, which the caller checks one organization at a time.
func PendingGrantRequestOrgIDs(ctx context.Context, db orm.Context, after string, limit int) ([]string, error) {
	var ids []string
	err := db.Bun().NewSelect().TableExpr("connections AS c").ColumnExpr("DISTINCT c.org_id").
		Where("c.owner_kind = ?", core.ConnectionOwnerOrg).
		Where("c.access_mode = ?", core.ConnectionAccessGrants).
		Where("c.org_id IS NOT NULL").Where("c.deleted_at IS NULL").Where("c.org_id > ?", after).
		Where("EXISTS (SELECT 1 FROM connection_grant_requests r WHERE r.connection_id = c.id AND r.status = ?)", core.GrantRequestPending).
		OrderExpr("c.org_id").Limit(int64(limit)).Scan(ctx, &ids)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return ids, nil
}

// ListGrantRequests lists access requests, newest first, narrowed by the
// filter and paged by (created_at, id) of the last row of the previous page.
// It lists only the connections the filter names: with none it lists nothing
// and runs no query, so an unscoped call can never read every tenant's rows.
func ListGrantRequests(ctx context.Context, db orm.Context, f core.GrantRequestFilter) ([]core.ConnectionGrantRequest, error) {
	if len(f.ConnectionIDs) == 0 {
		return []core.ConnectionGrantRequest{}, nil
	}
	limit := int64(f.Limit)
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var rows []ConnectionGrantRequest
	q := db.Bun().NewSelect().Model(&rows).
		OrderExpr("? DESC, ? DESC", bun.Ident(ConnectionGrantRequestFieldCreatedAt), bun.Ident(ConnectionGrantRequestFieldID)).
		Limit(limit)
	q = q.Where("? IN (?)", bun.Ident(ConnectionGrantRequestFieldConnectionID), bun.List(f.ConnectionIDs))
	if f.Status != "" {
		q = q.Where("? = ?", bun.Ident(ConnectionGrantRequestFieldStatus), f.Status)
	}
	if !f.BeforeCreatedAt.IsZero() {
		q = q.Where("(?, ?) < (?, ?)", bun.Ident(ConnectionGrantRequestFieldCreatedAt), bun.Ident(ConnectionGrantRequestFieldID),
			f.BeforeCreatedAt, f.BeforeID)
	}
	if err := q.Scan(ctx); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	out := make([]core.ConnectionGrantRequest, 0, len(rows))
	for i := range rows {
		out = append(out, *grantRequestToCore(&rows[i]))
	}
	return out, nil
}

// DecideGrantRequest moves a pending request of the connection to status
// (approved, denied or stale) on behalf of decidedBy, and returns it. A request
// of another connection is core.ErrGrantRequestNotFound. It changes the request only:
// making the grant an approval stands for is SupersedeGrant, and checking the
// workflow is still at the requested digest is the caller's. A request
// already decided is core.ErrGrantRequestNotPending. A denial writes the
// connection's grant_denied event in the same transaction.
func DecideGrantRequest(ctx context.Context, db orm.Context, connectionID, id, status, decidedBy string) (*core.ConnectionGrantRequest, error) {
	switch status {
	case core.GrantRequestApproved, core.GrantRequestDenied, core.GrantRequestStale:
	default:
		return nil, fmt.Errorf("a request is decided as approved, denied or stale, not %q", status)
	}
	var out *core.ConnectionGrantRequest
	err := connectionTx(ctx, db, func(ctx context.Context) error {
		var row ConnectionGrantRequest
		err := db.Bun().NewUpdate().Model(&row).
			Set("? = ?", bun.Ident(ConnectionGrantRequestFieldStatus), status).
			Set("? = ?", bun.Ident(ConnectionGrantRequestFieldDecidedBy), decidedBy).
			Set("? = now()", bun.Ident(ConnectionGrantRequestFieldDecidedAt)).
			Where("? = ?", bun.Ident(ConnectionGrantRequestFieldID), id).
			Where("? = ?", bun.Ident(ConnectionGrantRequestFieldConnectionID), connectionID).
			Where("? = ?", bun.Ident(ConnectionGrantRequestFieldStatus), core.GrantRequestPending).
			Returning("?TableColumns").Scan(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			if _, gerr := GetGrantRequest(ctx, db, connectionID, id); gerr != nil {
				return gerr
			}
			return core.ErrGrantRequestNotPending
		}
		if err != nil {
			return err
		}
		out = grantRequestToCore(&row)
		if status != core.GrantRequestDenied {
			return nil
		}
		p := out.Workflow
		_, err = InsertConnectionEvent(ctx, db, core.ConnectionEvent{
			ConnectionID: out.ConnectionID, UserID: decidedBy, Kind: core.ConnectionEventGrantDenied,
			Actor: "user:" + decidedBy, RunID: out.RunID, Principal: &p,
		})
		return err
	})
	return out, err
}

func grantRequestFromCore(r *core.ConnectionGrantRequest) *ConnectionGrantRequest {
	w := r.Workflow
	return &ConnectionGrantRequest{
		ID: r.ID, ConnectionID: r.ConnectionID, WorkflowSource: w.Source,
		WorkflowID: emptyToNil(w.WorkflowID), ProjectID: emptyToNil(w.ProjectID), Path: emptyToNil(w.Path),
		DefinitionDigest: w.Digest, RequestedBy: r.RequestedBy, RunID: emptyToNil(r.RunID), Status: r.Status,
		OwnerConsentBy: emptyToNil(r.OwnerConsentBy),
		ContextUserID:  emptyToNil(r.Context.UserID), ContextProjectID: emptyToNil(r.Context.ProjectID),
		ContextDaemonID: emptyToNil(r.Context.DaemonID), ContextProjectFirst: r.Context.ProjectFirst,
		ContextDraftRoot: emptyToNil(r.Context.DraftRoot),
	}
}

func grantRequestToCore(row *ConnectionGrantRequest) *core.ConnectionGrantRequest {
	return &core.ConnectionGrantRequest{
		ID: row.ID, ConnectionID: row.ConnectionID,
		Workflow: core.GrantPrincipal{
			Kind: core.GrantPrincipalWorkflow, Source: row.WorkflowSource, WorkflowID: deref(row.WorkflowID),
			ProjectID: deref(row.ProjectID), Path: deref(row.Path), Digest: row.DefinitionDigest,
		},
		RequestedBy: row.RequestedBy, RunID: deref(row.RunID), Status: row.Status,
		OwnerConsentBy: deref(row.OwnerConsentBy),
		Context: core.GrantRequestContext{
			UserID: deref(row.ContextUserID), ProjectID: deref(row.ContextProjectID), DaemonID: deref(row.ContextDaemonID),
			ProjectFirst: row.ContextProjectFirst, DraftRoot: deref(row.ContextDraftRoot),
		},
		DecidedBy: deref(row.DecidedBy), DecidedAt: row.DecidedAt, CreatedAt: row.CreatedAt,
	}
}

// ConnectionGrantRequestExtra carries fields on ConnectionGrantRequest that are NOT columns — computed
// values, transient state, anything derived rather than stored. ConnectionGrantRequest is
// embedded on ConnectionGrantRequestExtra (see connection_grant_request_orm.go), so a field added here is a field on
// every ConnectionGrantRequest value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type ConnectionGrantRequestExtra struct {
}
