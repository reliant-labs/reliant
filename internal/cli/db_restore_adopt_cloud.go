package cli

// The control-plane half of `forge db restore <env> --adopt <id|name>`: which
// restored database the person means, and what it is. A restored database is
// a copy the platform made from another database's backups (the control
// plane's RestoreManagedDatabase); it is not in main.k until it is declared
// there by name, which is what --adopt writes.
//
// Two reads, the second a fallback. forge vendors none of the control plane's
// protos, so both are declared here as their protojson shapes:
//
//   - DeployService.ListDatabaseRestores: the env's restores, each with its
//     id, the source database, the point in time, its state and its name.
//     It is what names a restore by id, and what supplies the provenance the
//     declaration records.
//   - DeployService.GetManagedDatabase, for the restored database by name:
//     its bound size, which the declaration states (a smaller one would ask
//     for a shrink). On a control plane that does not serve
//     ListDatabaseRestores, it is also the only read: the database's origin
//     says it is a restored copy, and the source is the one --database names
//     (or the env's only one), its point in time unknown.

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
)

const (
	procListDatabaseRestores  = "controlplane.v1.DeployService/ListDatabaseRestores"
	procGetManagedDatabaseRPC = "controlplane.v1.DeployService/GetManagedDatabase"
)

// The DatabaseRestoreState values, as protojson spells them.
const (
	restoreStateRequested = "DATABASE_RESTORE_STATE_REQUESTED"
	restoreStateRestoring = "DATABASE_RESTORE_STATE_RESTORING"
	restoreStateReady     = "DATABASE_RESTORE_STATE_READY"
	restoreStateFailed    = "DATABASE_RESTORE_STATE_FAILED"
	restoreStateAdopted   = "DATABASE_RESTORE_STATE_ADOPTED"
	restoreStateDiscarded = "DATABASE_RESTORE_STATE_DISCARDED"
	restoreStateExpired   = "DATABASE_RESTORE_STATE_EXPIRED"

	managedDatabaseOriginBundle  = "MANAGED_DATABASE_ORIGIN_BUNDLE"
	managedDatabaseOriginRestore = "MANAGED_DATABASE_ORIGIN_RESTORE"
)

// The `source` of a restoredDatabase: which read named it.
const (
	adoptSourceRestores        = "list_database_restores"
	adoptSourceManagedDatabase = "get_managed_database"
)

type wireDatabaseRestore struct {
	ID             string `json:"id"`
	SourceDatabase string `json:"sourceDatabase"`
	PointInTime    string `json:"pointInTime"`
	TargetDatabase string `json:"targetDatabase"`
	State          string `json:"state"`
	FailureReason  string `json:"failureReason"`
	CreatedAt      string `json:"createdAt"`
	ReadyAt        string `json:"readyAt"`
	ExpiresAt      string `json:"expiresAt"`
	DeploymentID   string `json:"deploymentId"`
}

type wireManagedDatabaseRef struct {
	Name            string `json:"name"`
	Phase           string `json:"phase"`
	Origin          string `json:"origin"`
	StorageGiBBound int    `json:"storageGibBound"`
	DeploymentID    string `json:"deploymentId"`
}

// restoredDatabase is the restored copy --adopt declares.
type restoredDatabase struct {
	// ID is the restore's id; empty when only GetManagedDatabase named it.
	ID string `json:"id,omitempty"`
	// Name is the restored database's name: the ManagedDatabase main.k
	// declares.
	Name string `json:"name"`
	// SourceDatabase is the database it was restored from; empty when the
	// control plane did not say (the caller supplies it).
	SourceDatabase string `json:"source_database,omitempty"`
	// PointInTime is the moment restored to, RFC 3339 UTC; empty for the
	// latest archived point, or when unknown.
	PointInTime string `json:"point_in_time,omitempty"`
	// RestoredToLatest is true when the restore asked for no moment: the
	// copy holds the newest WAL archived when it ran, from RequestedAt.
	// False when unknown (only GetManagedDatabase named it).
	RestoredToLatest bool `json:"restored_to_latest,omitempty"`
	// RequestedAt and ReadyAt are when the restore was asked for and when
	// the copy became ready, RFC 3339 UTC; empty when not known.
	RequestedAt string `json:"requested_at,omitempty"`
	ReadyAt     string `json:"ready_at,omitempty"`
	// State is the restore's state, lowercased (ready, restoring, ...);
	// empty when only GetManagedDatabase named it.
	State string `json:"state,omitempty"`
	// StorageGiB is the copy's bound volume size; 0 when not observed.
	StorageGiB int `json:"storage_gib,omitempty"`
	// ExpiresAt is when an unadopted copy is discarded, RFC 3339 UTC.
	ExpiresAt string `json:"expires_at,omitempty"`
	// Source is which read named it (list_database_restores or
	// get_managed_database).
	Source string `json:"source"`
}

// dbAdoptCaller is what --adopt needs from a control-plane client.
// *cloud.Client satisfies it.
type dbAdoptCaller interface {
	Call(ctx context.Context, procedure string, req, out any) error
}

// dbAdoptOpen resolves env's control plane. A variable so a test substitutes
// a fake control plane.
var dbAdoptOpen = func(ctx context.Context, env string) (dbAdoptCaller, error) {
	ep, cred, err := resolveCloudTarget(ctx, env, "")
	if err != nil {
		return nil, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("env %s: cannot reach its control plane: %v", env, err)}
	}
	return cloud.NewClient(ep, cred), nil
}

// dbAdoptRefusal is a request --adopt declines, with its stable reason.
type dbAdoptRefusal struct {
	reason string
	msg    string
}

func (e dbAdoptRefusal) Error() string { return e.msg }
func (e dbAdoptRefusal) ExitCode() int { return exitWrong }

// The --adopt refusal reasons forge decides (the document's `reason`).
const (
	adoptReasonNotFound      = "restore_not_found"
	adoptReasonNotReady      = "restore_not_ready"
	adoptReasonGone          = "restore_gone"
	adoptReasonNotRestored   = "not_a_restored_database"
	adoptReasonOriginUnknown = "origin_unknown"
	adoptReasonNeedsSource   = "source_required"
	adoptReasonSourceDiffers = "source_mismatch"
	adoptReasonNoReference   = "nothing_to_repoint"
	adoptReasonRepointMissed = "repoint_incomplete"
	adoptReasonNotHosted     = "not_hosted"
)

// lookupRestoredDatabase finds the restored database ref names (a restore id,
// or the restored database's name) in env, through ListDatabaseRestores, or,
// where the control plane does not serve it, GetManagedDatabase by name.
func lookupRestoredDatabase(ctx context.Context, c dbAdoptCaller, project, env, ref string) (restoredDatabase, error) {
	var list struct {
		Restores []wireDatabaseRestore `json:"restores"`
	}
	err := c.Call(ctx, procListDatabaseRestores, map[string]any{"project": project, "environment": env}, &list)
	switch {
	case err == nil:
		r, err := pickRestore(list.Restores, env, ref)
		if err != nil {
			return restoredDatabase{}, err
		}
		out := restoredDatabase{
			ID: r.ID, Name: r.TargetDatabase, SourceDatabase: r.SourceDatabase, PointInTime: utcRFC3339(r.PointInTime),
			State: restoreStateWord(r.State), ExpiresAt: utcRFC3339(r.ExpiresAt), Source: adoptSourceRestores,
			RestoredToLatest: r.PointInTime == "", RequestedAt: utcRFC3339(r.CreatedAt), ReadyAt: utcRFC3339(r.ReadyAt),
		}
		// Never let the declaration default to a size smaller than the copy.
		db, err := getManagedDatabaseRef(ctx, c, project, env, r.TargetDatabase)
		if err != nil {
			return restoredDatabase{}, dbAdoptCloudError(err, "read database "+r.TargetDatabase)
		}
		if err := checkRestoreSize(db); err != nil {
			return restoredDatabase{}, err
		}
		out.StorageGiB = db.StorageGiBBound
		return out, nil
	case rpcUnserved(err):
		return lookupRestoredByName(ctx, c, project, env, ref)
	default:
		return restoredDatabase{}, dbAdoptCloudError(err, "list the env's restores")
	}
}

// pickRestore is the restore ref names: by id, else by the restored
// database's name (the newest restore of that name when several share it).
// Only a READY restore is adopted; an adopted one is answered as such, for
// the caller to find main.k already declaring it.
func pickRestore(rs []wireDatabaseRestore, env, ref string) (wireDatabaseRestore, error) {
	var byName []wireDatabaseRestore
	for _, r := range rs {
		if r.ID == ref {
			return checkRestoreState(r)
		}
		if r.TargetDatabase == ref {
			byName = append(byName, r)
		}
	}
	if len(byName) == 0 {
		var known []string
		for _, r := range rs {
			known = append(known, fmt.Sprintf("%s (%s, %s)", r.TargetDatabase, r.ID, restoreStateWord(r.State)))
		}
		msg := fmt.Sprintf("env %s has no restore %q (by id or restored database name)", env, ref)
		if len(known) > 0 {
			msg += "; its restores: " + strings.Join(known, ", ")
		} else {
			msg += "; it has no restores: a restore is made in the Reliant web app (the database's Backups) or with the control plane's RestoreManagedDatabase"
		}
		return wireDatabaseRestore{}, dbAdoptRefusal{reason: adoptReasonNotFound, msg: msg}
	}
	// Newest first, by created_at; an active one wins over a finished one.
	sort.SliceStable(byName, func(i, j int) bool {
		ai, aj := restoreActive(byName[i].State), restoreActive(byName[j].State)
		if ai != aj {
			return ai
		}
		return byName[i].CreatedAt > byName[j].CreatedAt
	})
	return checkRestoreState(byName[0])
}

func restoreActive(state string) bool {
	switch state {
	case restoreStateRequested, restoreStateRestoring, restoreStateReady, restoreStateAdopted:
		return true
	}
	return false
}

func checkRestoreState(r wireDatabaseRestore) (wireDatabaseRestore, error) {
	switch r.State {
	case restoreStateReady, restoreStateAdopted:
		return r, nil
	case restoreStateRequested, restoreStateRestoring:
		return r, dbAdoptRefusal{reason: adoptReasonNotReady, msg: fmt.Sprintf(
			"restored database %s (restore %s) is still %s: a deploy that declares it before it is ready is refused (restore_in_progress). Wait for it to be ready, then adopt it",
			r.TargetDatabase, r.ID, restoreStateWord(r.State))}
	case restoreStateFailed:
		why := ""
		if r.FailureReason != "" {
			why = ": " + r.FailureReason
		}
		return r, dbAdoptRefusal{reason: adoptReasonGone, msg: fmt.Sprintf(
			"restore %s of %s failed%s; there is no restored database to adopt. Discard it to free the name %s, then restore again",
			r.ID, r.SourceDatabase, why, r.TargetDatabase)}
	default:
		return r, dbAdoptRefusal{reason: adoptReasonGone, msg: fmt.Sprintf(
			"restored database %s (restore %s) was %s; there is nothing to adopt", r.TargetDatabase, r.ID, restoreStateWord(r.State))}
	}
}

// lookupRestoredByName is the fallback on a control plane that does not
// serve ListDatabaseRestores: GetManagedDatabase names the database, and its
// origin must say it is a restored copy.
func lookupRestoredByName(ctx context.Context, c dbAdoptCaller, project, env, name string) (restoredDatabase, error) {
	db, err := getManagedDatabaseRef(ctx, c, project, env, name)
	if err != nil {
		if hostedErrorHasCode(err, cloud.CodeNotFound) {
			return restoredDatabase{}, dbAdoptRefusal{reason: adoptReasonNotFound, msg: fmt.Sprintf(
				"env %s has no database %q. This control plane does not list restores (ListDatabaseRestores), so --adopt takes the restored database's NAME, not a restore id", env, name)}
		}
		return restoredDatabase{}, dbAdoptCloudError(err, "read database "+name)
	}
	switch db.Origin {
	case managedDatabaseOriginRestore:
	case managedDatabaseOriginBundle:
		return restoredDatabase{}, dbAdoptRefusal{reason: adoptReasonNotRestored, msg: fmt.Sprintf(
			"database %s of env %s is declared by main.k already, not a restored copy: there is nothing to adopt", name, env)}
	default:
		return restoredDatabase{}, dbAdoptRefusal{reason: adoptReasonOriginUnknown, msg: fmt.Sprintf(
			"the control plane does not say where database %s of env %s comes from (no origin): it predates restored databases, so forge cannot tell it is one", name, env)}
	}
	switch db.Phase {
	case "MANAGED_DATABASE_PHASE_READY":
	case "MANAGED_DATABASE_PHASE_FAILED", "MANAGED_DATABASE_PHASE_DELETING":
		return restoredDatabase{}, dbAdoptRefusal{reason: adoptReasonGone, msg: fmt.Sprintf(
			"restored database %s is %s; there is nothing to adopt", name, db.Phase)}
	default:
		return restoredDatabase{}, dbAdoptRefusal{reason: adoptReasonNotReady, msg: fmt.Sprintf(
			"restored database %s is not ready (phase %s); wait for it to be ready, then adopt it", name, db.Phase)}
	}
	if err := checkRestoreSize(db); err != nil {
		return restoredDatabase{}, err
	}
	return restoredDatabase{Name: db.Name, StorageGiB: db.StorageGiBBound, Source: adoptSourceManagedDatabase}, nil
}

func checkRestoreSize(db wireManagedDatabaseRef) error {
	if db.StorageGiBBound <= 0 {
		return dbAdoptRefusal{reason: adoptReasonNotReady, msg: fmt.Sprintf(
			"restored database %s has no observed bound storage size; wait for its size to be observed, then adopt it", db.Name)}
	}
	return nil
}

func getManagedDatabaseRef(ctx context.Context, c dbAdoptCaller, project, env, name string) (wireManagedDatabaseRef, error) {
	var resp struct {
		Database wireManagedDatabaseRef `json:"database"`
	}
	err := c.Call(ctx, procGetManagedDatabaseRPC, map[string]any{"project": project, "environment": env, "database": name}, &resp)
	return resp.Database, err
}

// dbAdoptCloudError maps a failed control-plane read onto the exit table:
// the request's fault (1) for a refusal, could-not-look (2) otherwise.
func dbAdoptCloudError(err error, what string) error {
	var ce *cloud.Error
	if !errors.As(err, &ce) {
		return exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("could not %s: the control plane could not be reached: %v", what, err)}
	}
	code := exitUndetermined
	switch ce.Code {
	case cloud.CodeInvalidArgument, cloud.CodePermissionDenied, cloud.CodeNotFound, cloud.CodeFailedPrecondition:
		code = exitWrong
	}
	msg := ce.Message
	if msg == "" || ce.Unauthenticated() || ce.Code == cloud.CodeUnauthenticated {
		msg = ce.Error()
	}
	return exitCodeError{code: code, msg: fmt.Sprintf("could not %s: %s", what, msg)}
}

// restoreStateWord is a DatabaseRestoreState as a word: "ready".
func restoreStateWord(s string) string {
	return strings.ToLower(strings.TrimPrefix(s, "DATABASE_RESTORE_STATE_"))
}

// utcRFC3339 respells a protojson Timestamp in RFC 3339 UTC at seconds, the
// form a ManagedDatabase's restore.pointInTime takes; "" stays "".
func utcRFC3339(s string) string {
	if s == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return s
	}
	return t.UTC().Truncate(time.Second).Format(time.RFC3339)
}
