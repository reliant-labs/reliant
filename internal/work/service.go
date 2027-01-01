// Copyright (c) 2026 Reliant Labs

package work

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/store"
)

// How writes stay correct, all under READ COMMITTED:
//
//   - A change to one task locks its row (lockTask) before it reads what it
//     decides on, so claims, moves and waits of a task serialize.
//   - The board lock (per org) is exclusive for a change to lanes, to the
//     shape of the goal or tag trees, or to task positions. Position writers
//     take it before task locks, serializing gap allocation and renumbering.
//     Other operations that need a stable board take it shared.
//   - The wait lock (per org) is exclusive while a wait on another task is
//     added, so two cannot make a cycle together.
//
// Locks are always taken board, wait, task.
type service struct {
	deps Deps
}

// New builds the domain.
func New(deps Deps) (Service, error) {
	if deps.DB == nil || deps.Gate == nil {
		return nil, errors.New("work: Deps.DB and Deps.Gate are required")
	}
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &service{deps: deps}, nil
}

// now is the clock, at the precision Postgres stores.
func (s *service) now() time.Time { return s.deps.Now().UTC().Truncate(time.Microsecond) }

func newID() string { return uuid.NewString() }

// system is Reliant acting on an org's rows with no person or agent.
func system(orgID string) Actor { return Actor{OrgID: orgID, Kind: ActorSystem} }

// admit is the first line of every method that takes an actor. Anything but a
// plain yes is ErrNotFound.
func (s *service) admit(ctx context.Context, a Actor) error {
	if a.UserID == "" || a.OrgID == "" || (a.Kind != ActorPerson && a.Kind != ActorAgent) {
		return ErrNotFound
	}
	ok, err := s.deps.Gate.Allowed(ctx, featuregate.Work, a.UserID, a.OrgID)
	if err != nil {
		s.deps.Logger.WarnContext(ctx, "work: the gate could not be checked; refusing", "org_id", a.OrgID, "error", err)
		return ErrNotFound
	}
	if !ok {
		return ErrNotFound
	}
	// The gate admits an app's end-user session as the app (it decides
	// entitlement); an org's tasks are never an end user's to read.
	if errors.Is(authz.OrgMemberDenial(ctx, a.UserID, a.OrgID), authz.ErrDenied) {
		return ErrNotFound
	}
	if endUser, known := authz.RunEndUser(ctx); known && endUser != "" {
		return ErrNotFound
	}
	return nil
}

// GetAccess implements Service.
func (s *service) GetAccess(ctx context.Context, actor Actor) (bool, error) {
	return s.admit(ctx, actor) == nil, nil
}

// personOnly refuses an actor that is not a person.
func personOnly(a Actor, action string) error {
	if a.Person() {
		return nil
	}
	return svcerr.WithReason(svcerr.WithMessage(ErrPersonOnly, "only a person can "+action), orgs.ReasonHumanOnly)
}

func invalid(field, what string) error {
	return svcerr.InvalidArgument(field + ": " + what)
}

func refuse(sentinel error, msg string) error { return svcerr.WithMessage(sentinel, msg) }

// tx runs fn in one transaction; a deadlock is retried.
func (s *service) tx(ctx context.Context, fn func(ctx context.Context) error) error {
	return s.deps.DB.RunTx(ctx, orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts).WithRetryOn(store.RetryTxAborted), fn)
}

func (s *service) advisoryLock(ctx context.Context, key string, shared bool) error {
	fn := "pg_advisory_xact_lock"
	if shared {
		fn = "pg_advisory_xact_lock_shared"
	}
	if _, err := s.deps.DB.Exec(ctx, "SELECT "+fn+"(hashtextextended($1, 0))", key); err != nil {
		return fmt.Errorf("work: take %s: %w", key, err)
	}
	return nil
}

func (s *service) lockBoard(ctx context.Context, orgID string) error {
	return s.advisoryLock(ctx, store.WorkBoardLockPrefix+orgID, false)
}

func (s *service) shareBoard(ctx context.Context, orgID string) error {
	return s.advisoryLock(ctx, store.WorkBoardLockPrefix+orgID, true)
}

func (s *service) lockWaits(ctx context.Context, orgID string) error {
	return s.advisoryLock(ctx, "work-waits:"+orgID, false)
}

// rows reads the rows of one table that where selects.
func rows[T any](ctx context.Context, db orm.Context, where func(*bun.SelectQuery) *bun.SelectQuery) ([]*T, error) {
	var out []*T
	if err := where(db.Bun().NewSelect().Model(&out)).Scan(ctx); err != nil {
		return nil, fmt.Errorf("work: read %T: %w", out, err)
	}
	return out, nil
}

// row reads the org's row of id, or NotFound naming what.
func row[T any](ctx context.Context, db orm.Context, orgID, id, what, lock string) (*T, error) {
	out := new(T)
	q := db.Bun().NewSelect().Model(out).Where("?TableAlias.org_id = ?", orgID).Where("?TableAlias.id = ?", id)
	if lock != "" {
		q = q.For(lock)
	}
	if err := q.Scan(ctx); err != nil {
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, orm.ErrNoRows) {
			return nil, svcerr.NotFound(what)
		}
		return nil, fmt.Errorf("work: read %s: %w", what, err)
	}
	return out, nil
}

// lockTask reads the org's task and holds it until the transaction ends. NO
// KEY UPDATE: rows that reference the task may still be written.
func (s *service) lockTask(ctx context.Context, orgID, taskID string) (*store.WorkTask, error) {
	return row[store.WorkTask](ctx, s.deps.DB, orgID, taskID, "task", "NO KEY UPDATE")
}

// isMember reports whether userID is still a live member of orgID. Only a
// definite no is false: an outage keeps the name.
func (s *service) isMember(ctx context.Context, userID, orgID string) bool {
	if s.deps.Membership == nil {
		return true
	}
	member, ok, err := s.deps.Membership.IsMember(ctx, userID, orgID)
	return err != nil || !ok || member
}

// requireMember refuses a name that is not a live member of the org.
func (s *service) requireMember(ctx context.Context, field, userID, orgID string) error {
	if s.isMember(ctx, userID, orgID) {
		return nil
	}
	return invalid(field, "not a member of this organization")
}

// named fills the actor's workflow and chat from its run record, when the
// caller did not say.
func (s *service) named(ctx context.Context, a Actor) Actor {
	if a.Kind != ActorAgent || a.RunID == "" || (a.WorkflowName != "" && a.ChatID != "") {
		return a
	}
	run, err := store.LoadWorkflow(ctx, s.deps.DB, a.RunID)
	if err != nil {
		return a
	}
	if a.WorkflowName == "" {
		a.WorkflowName = run.WorkflowName
	}
	if a.ChatID == "" {
		a.ChatID = run.ChatID
	}
	return a
}

// checkText trims v and bounds it, in runes.
func checkText(field, v string, required bool, max int) (string, error) {
	v = strings.TrimSpace(v)
	switch {
	case required && v == "":
		return "", invalid(field, "required")
	case utf8.RuneCountInString(v) > max:
		return "", invalid(field, "at most "+strconv.Itoa(max)+" characters")
	case !utf8.ValidString(v) || strings.ContainsRune(v, 0):
		return "", invalid(field, "not valid text")
	}
	return v, nil
}

// Text limits, in characters.
const (
	maxTitle       = 500
	maxDescription = 100_000
	maxComment     = 20_000
	maxName        = 80
	maxNote        = 2000
	maxReason      = 500
	maxIDs         = 50
	maxSearch      = 200
)

// checkIDs trims and de-duplicates a set of ids.
func checkIDs(field string, ids []string) ([]string, error) {
	if len(ids) > maxIDs {
		return nil, invalid(field, fmt.Sprintf("at most %d", maxIDs))
	}
	out := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		if id = strings.TrimSpace(id); id == "" {
			return nil, invalid(field, "an empty id")
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

// page is a list's window.
type page struct{ limit, offset int64 }

func pageOf(in PageInput) (page, error) {
	p := page{limit: DefaultPageSize}
	switch {
	case in.PageSize < 0:
		return p, invalid("page_size", "0 or more")
	case in.PageSize > MaxPageSize:
		p.limit = MaxPageSize
	case in.PageSize > 0:
		p.limit = int64(in.PageSize)
	}
	if in.PageToken != "" {
		n, err := strconv.ParseInt(in.PageToken, 10, 64)
		if err != nil || n < 0 {
			return p, invalid("page_token", "not a token this list returned")
		}
		p.offset = n
	}
	return p, nil
}

func (p page) result(got int, total int64) PageResult {
	out := PageResult{TotalCount: int32(total)}
	if next := p.offset + int64(got); got > 0 && next < total {
		out.NextPageToken = strconv.FormatInt(next, 10)
	}
	return out
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// nullable is nil for "", for a column whose unset value is NULL.
func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
