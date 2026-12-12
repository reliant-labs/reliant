// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for ConnectionGrant. The generated connection_grant_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: connectionGrantRepo (a *crud.Repo[ConnectionGrant]) and the
//     package-level GetConnectionGrantByID / ListConnectionGrant / CreateConnectionGrant / UpdateConnectionGrant / DeleteConnectionGrant
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     ConnectionGrant struct (or your own row type).
//     Placeholders follow the path: bun's `?` off db.Bun() (builders,
//     NewRaw); postgres's $1, $2, … in db.Exec / db.Query / db.QueryRow,
//     which send the SQL as written (`?` there is the jsonb operator).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Each exported func(ctx context.Context, db orm.Context, …) in this file is
// also a method of ConnectionGrantExtStore (connection_grant_ext_store_gen.go, regenerated
// from this file every forge generate), the handle bound: name that in a
// service's Deps — forge wires and mocks it — instead of hand-writing an
// adapter over these functions.
//
// Example (uncomment and adapt):
//
//	func FindConnectionGrantBy(ctx context.Context, db orm.Context, /* args */) ([]*ConnectionGrant, error) {
//		var rows []*ConnectionGrant
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("connection_id = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveConnectionGrants(ctx context.Context, db orm.Context) ([]*ConnectionGrant, error) {
//		return ListConnectionGrant(ctx, db, orm.WhereEq("connection_id", true))
//	}
//
// A write over many rows is ONE set-based statement, never List then an
// UpdateConnectionGrantMasked per row (N round trips: it times out at scale). The
// generated UpdateConnectionGrantWhere(ctx, db, values, fields, filters...) is that
// statement over List's own filters. For one it cannot express, go through
// db.Bun() like any raw query (there is no orm.Ident — name columns in the
// SQL, values as `?` arguments):
//
//	func MoveConnectionGrants(ctx context.Context, db orm.Context, from, to any) (int64, error) {
//		res, err := db.Bun().NewUpdate().Model((*ConnectionGrant)(nil)).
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

// Grants say which principal may use a grants-mode connection. The writes run
// in connectionTx and join a transaction ctx already carries, so a caller can
// make a grant and the decision of the request it answers one unit. Each write
// records its lifecycle row (grant_created, grant_revoked) in the same
// transaction as the change.

// grantPrincipalLockKey serializes the writers of one (connection, principal)
// pair, so two approvals of the same workflow cannot both find the old grant
// live, or both insert.
func grantPrincipalLockKey(connectionID string, p core.GrantPrincipal) string {
	return fmt.Sprintf("connection_grants:%d:%s:%s:%s:%s:%s:%s", len(connectionID), connectionID,
		p.Kind, p.Source, p.WorkflowID, p.ProjectID, p.Path)
}

func lockGrantPrincipal(ctx context.Context, db orm.Context, connectionID string, p core.GrantPrincipal) error {
	_, err := db.Bun().NewRaw(`SELECT pg_advisory_xact_lock(hashtextextended(?0, 0))`, grantPrincipalLockKey(connectionID, p)).Exec(ctx)
	return err
}

// CreateGrant records a live grant of the connection to g.Principal, and its
// grant_created event. g.ID and g.CreatedAt are filled in. A principal that
// already holds a live grant is core.ErrGrantLive: replacing a grant is
// SupersedeGrant.
func CreateGrant(ctx context.Context, db orm.Context, g *core.ConnectionGrant) error {
	if err := validateNewGrant(g); err != nil {
		return err
	}
	return connectionTx(ctx, db, func(ctx context.Context) error {
		if err := lockGrantPrincipal(ctx, db, g.ConnectionID, g.Principal); err != nil {
			return err
		}
		return insertGrant(ctx, db, g)
	})
}

// SupersedeGrant replaces the live grant of g.Principal's workflow (whatever
// digest it holds) with g, in one transaction: the old row is revoked by
// g.GrantedBy, g is inserted, and both lifecycle events are written. The old
// version stops matching the moment this commits. With no live grant it
// behaves as CreateGrant. It returns the grant it revoked, or nil.
func SupersedeGrant(ctx context.Context, db orm.Context, g *core.ConnectionGrant) (*core.ConnectionGrant, error) {
	if err := validateNewGrant(g); err != nil {
		return nil, err
	}
	var revoked *core.ConnectionGrant
	err := connectionTx(ctx, db, func(ctx context.Context) error {
		if err := lockGrantPrincipal(ctx, db, g.ConnectionID, g.Principal); err != nil {
			return err
		}
		var err error
		revoked, err = revokeLiveGrants(ctx, db, g.ConnectionID, g.Principal, g.GrantedBy)
		if err != nil {
			return err
		}
		return insertGrant(ctx, db, g)
	})
	if err != nil {
		return nil, err
	}
	return revoked, nil
}

// RevokeGrant ends the connection's grant by revokedBy, and records its
// grant_revoked event. Revoking a grant that is already revoked returns it
// unchanged and writes nothing; one that is not on the connection is
// core.ErrGrantNotFound.
func RevokeGrant(ctx context.Context, db orm.Context, connectionID, grantID, revokedBy string) (*core.ConnectionGrant, error) {
	var out *core.ConnectionGrant
	err := connectionTx(ctx, db, func(ctx context.Context) error {
		var row ConnectionGrant
		err := db.Bun().NewUpdate().Model(&row).
			Set("? = now()", bun.Ident(ConnectionGrantFieldRevokedAt)).
			Set("? = ?", bun.Ident(ConnectionGrantFieldRevokedBy), revokedBy).
			Where("? = ?", bun.Ident(ConnectionGrantFieldID), grantID).
			Where("? = ?", bun.Ident(ConnectionGrantFieldConnectionID), connectionID).
			Where("? IS NULL", bun.Ident(ConnectionGrantFieldRevokedAt)).
			Returning("?TableColumns").Scan(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			existing, gerr := GetGrant(ctx, db, connectionID, grantID)
			out = existing
			return gerr
		}
		if err != nil {
			return err
		}
		out = grantToCore(&row)
		return appendGrantEvent(ctx, db, core.ConnectionEventGrantRevoked, out, revokedBy)
	})
	return out, err
}

// GetGrant returns one grant of the connection, live or revoked, or
// core.ErrGrantNotFound.
func GetGrant(ctx context.Context, db orm.Context, connectionID, grantID string) (*core.ConnectionGrant, error) {
	rows, err := ListConnectionGrant(ctx, db,
		orm.WhereEq(ConnectionGrantFieldID, grantID),
		orm.WhereEq(ConnectionGrantFieldConnectionID, connectionID),
		orm.WithLimit(1))
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, core.ErrGrantNotFound
	}
	return grantToCore(rows[0]), nil
}

// MatchGrant returns the connection's live grant for exactly this principal,
// or core.ErrGrantNotFound. A workflow matches only at the digest the grant
// was made at, and a principal that is not a complete one (a workflow with no
// digest) matches nothing. The attended agent matches by kind alone.
func MatchGrant(ctx context.Context, db orm.Context, connectionID string, p core.GrantPrincipal) (*core.ConnectionGrant, error) {
	if p.Validate() != nil {
		return nil, core.ErrGrantNotFound
	}
	q := db.Bun().NewSelect().Model((*ConnectionGrant)(nil)).
		Where("? = ?", bun.Ident(ConnectionGrantFieldConnectionID), connectionID).
		Where("? IS NULL", bun.Ident(ConnectionGrantFieldRevokedAt)).
		Where("? = ?", bun.Ident(ConnectionGrantFieldPrincipalKind), p.Kind)
	if p.Kind == core.GrantPrincipalWorkflow {
		q = q.Where("? = ?", bun.Ident(ConnectionGrantFieldWorkflowSource), p.Source).
			Where("coalesce(?, '') = ?", bun.Ident(ConnectionGrantFieldWorkflowID), p.WorkflowID).
			Where("coalesce(?, '') = ?", bun.Ident(ConnectionGrantFieldProjectID), p.ProjectID).
			Where("coalesce(?, '') = ?", bun.Ident(ConnectionGrantFieldPath), p.Path).
			Where("? = ?", bun.Ident(ConnectionGrantFieldDefinitionDigest), p.Digest)
	}
	var row ConnectionGrant
	if err := q.Limit(1).Scan(ctx, &row); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, core.ErrGrantNotFound
		}
		return nil, err
	}
	return grantToCore(&row), nil
}

// HasLiveWorkflowGrantFrom is whether the connection has a live grant of the
// workflow p names, at any version, that an access request filed by
// requestedBy led to: the grant's request_id names a request of this connection
// whose requested_by is requestedBy. A grant an administrator made directly
// has no request behind it and counts for no one. p's digest is not compared.
func HasLiveWorkflowGrantFrom(ctx context.Context, db orm.Context, connectionID string, p core.GrantPrincipal, requestedBy string) (bool, error) {
	return db.Bun().NewSelect().Model((*ConnectionGrant)(nil)).
		Join("JOIN connection_grant_requests AS r ON r.id = ?TableAlias.request_id AND r.connection_id = ?TableAlias.connection_id").
		Where("?TableAlias.connection_id = ?", connectionID).
		Where("?TableAlias.revoked_at IS NULL").
		Where("?TableAlias.principal_kind = ?", core.GrantPrincipalWorkflow).
		Where("?TableAlias.workflow_source = ?", p.Source).
		Where("coalesce(?TableAlias.workflow_id, '') = ?", p.WorkflowID).
		Where("coalesce(?TableAlias.project_id, '') = ?", p.ProjectID).
		Where("coalesce(?TableAlias.path, '') = ?", p.Path).
		Where("(r.requested_by = ? OR r.owner_consent_by = ?)", requestedBy, requestedBy).
		Exists(ctx)
}

// ListGrants lists the connection's grants, newest first: the live ones, and
// with includeRevoked the ended ones too.
func ListGrants(ctx context.Context, db orm.Context, connectionID string, includeRevoked bool) ([]core.ConnectionGrant, error) {
	opts := []orm.QueryOption{
		orm.WhereEq(ConnectionGrantFieldConnectionID, connectionID),
		orm.WithOrderBy(ConnectionGrantFieldCreatedAt, orm.Desc),
	}
	if !includeRevoked {
		opts = append(opts, orm.WhereIsNull(ConnectionGrantFieldRevokedAt))
	}
	rows, err := ListConnectionGrant(ctx, db, opts...)
	if err != nil {
		return nil, err
	}
	out := make([]core.ConnectionGrant, 0, len(rows))
	for _, row := range rows {
		out = append(out, *grantToCore(row))
	}
	return out, nil
}

func validateNewGrant(g *core.ConnectionGrant) error {
	if g.ConnectionID == "" || g.GrantedBy == "" {
		return errors.New("a grant needs a connection and the person who granted it")
	}
	if err := g.Principal.Validate(); err != nil {
		return fmt.Errorf("grant principal: %w", err)
	}
	return nil
}

// insertGrant writes g and its grant_created event, once it has checked the
// connection is a live grants-mode one; the caller holds the principal's lock
// and the transaction.
func insertGrant(ctx context.Context, db orm.Context, g *core.ConnectionGrant) error {
	// A grant is for a live grants-mode connection, and the connection stays
	// so until this transaction ends (FOR SHARE blocks its deletion).
	live, err := db.Bun().NewSelect().Table("connections").ColumnExpr("1").
		Where("id = ?", g.ConnectionID).
		Where("deleted_at IS NULL").
		Where("access_mode = ?", core.ConnectionAccessGrants).
		For("SHARE").Exists(ctx)
	if err != nil {
		return err
	}
	if !live {
		return core.ErrGrantConnectionNotGrantsMode
	}
	if g.ID == "" {
		g.ID = uuid.NewString()
	}
	row := grantFromCore(g)
	if err := CreateConnectionGrant(ctx, db, row); err != nil {
		if orm.ConstraintName(err) == ConnectionGrantConstraintLive {
			return core.ErrGrantLive
		}
		return err
	}
	g.CreatedAt = row.CreatedAt
	return appendGrantEvent(ctx, db, core.ConnectionEventGrantCreated, g, g.GrantedBy)
}

// revokeLiveGrants ends the live grants of the principal's workflow (any
// digest) and writes a grant_revoked event for each. It returns the first, of
// which there is at most one.
func revokeLiveGrants(ctx context.Context, db orm.Context, connectionID string, p core.GrantPrincipal, revokedBy string) (*core.ConnectionGrant, error) {
	var rows []ConnectionGrant
	err := db.Bun().NewUpdate().Model(&rows).
		Set("? = now()", bun.Ident(ConnectionGrantFieldRevokedAt)).
		Set("? = ?", bun.Ident(ConnectionGrantFieldRevokedBy), revokedBy).
		Where("? = ?", bun.Ident(ConnectionGrantFieldConnectionID), connectionID).
		Where("? IS NULL", bun.Ident(ConnectionGrantFieldRevokedAt)).
		Where("? = ?", bun.Ident(ConnectionGrantFieldPrincipalKind), p.Kind).
		Where("coalesce(?, '') = ?", bun.Ident(ConnectionGrantFieldWorkflowSource), p.Source).
		Where("coalesce(?, '') = ?", bun.Ident(ConnectionGrantFieldWorkflowID), p.WorkflowID).
		Where("coalesce(?, '') = ?", bun.Ident(ConnectionGrantFieldProjectID), p.ProjectID).
		Where("coalesce(?, '') = ?", bun.Ident(ConnectionGrantFieldPath), p.Path).
		Returning("?TableColumns").Scan(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var first *core.ConnectionGrant
	for i := range rows {
		old := grantToCore(&rows[i])
		if err := appendGrantEvent(ctx, db, core.ConnectionEventGrantRevoked, old, revokedBy); err != nil {
			return nil, err
		}
		if first == nil {
			first = old
		}
	}
	return first, nil
}

// appendGrantEvent writes a grant's lifecycle row, attributed to the person
// who made the change.
func appendGrantEvent(ctx context.Context, db orm.Context, kind string, g *core.ConnectionGrant, userID string) error {
	p := g.Principal
	_, err := InsertConnectionEvent(ctx, db, core.ConnectionEvent{
		ConnectionID: g.ConnectionID, UserID: userID, Kind: kind, Actor: "user:" + userID,
		GrantID: g.ID, Principal: &p,
	})
	return err
}

func grantFromCore(g *core.ConnectionGrant) *ConnectionGrant {
	p := g.Principal
	return &ConnectionGrant{
		ID: g.ID, ConnectionID: g.ConnectionID, PrincipalKind: p.Kind,
		WorkflowSource: emptyToNil(p.Source), WorkflowID: emptyToNil(p.WorkflowID),
		ProjectID: emptyToNil(p.ProjectID), Path: emptyToNil(p.Path), DefinitionDigest: emptyToNil(p.Digest),
		GrantedBy: g.GrantedBy, RequestID: emptyToNil(g.RequestID),
	}
}

func grantToCore(row *ConnectionGrant) *core.ConnectionGrant {
	return &core.ConnectionGrant{
		ID: row.ID, ConnectionID: row.ConnectionID,
		Principal: core.GrantPrincipal{
			Kind: row.PrincipalKind, Source: deref(row.WorkflowSource), WorkflowID: deref(row.WorkflowID),
			ProjectID: deref(row.ProjectID), Path: deref(row.Path), Digest: deref(row.DefinitionDigest),
		},
		GrantedBy: row.GrantedBy, RequestID: deref(row.RequestID),
		CreatedAt: row.CreatedAt, RevokedAt: row.RevokedAt, RevokedBy: deref(row.RevokedBy),
	}
}

// ConnectionGrantExtra carries fields on ConnectionGrant that are NOT columns — computed
// values, transient state, anything derived rather than stored. ConnectionGrant is
// embedded on ConnectionGrantExtra (see connection_grant_orm.go), so a field added here is a field on
// every ConnectionGrant value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type ConnectionGrantExtra struct {
}
