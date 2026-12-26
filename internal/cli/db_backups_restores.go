package cli

// The restored copies `forge db backups <env>` lists beside the backups: the
// restores the control plane made of the env's databases
// (DeployService.ListDatabaseRestores; the Reliant web app's restore, or
// RestoreManagedDatabase). A restored copy is a NEW database beside its
// source, not in main.k until `forge db restore <env> --adopt` declares it,
// and discarded when it expires unadopted, so the listing says what each one
// is, what moment it holds, and when it goes.
//
// A control plane that does not serve ListDatabaseRestores lists none: the
// document carries no restores and the text says nothing. A read that fails
// otherwise never fails the backups answer; it is named in restores_error.

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"
)

// dbBackupsRestore is one restored copy. Times are RFC 3339 in UTC; a value
// the control plane has not set is absent.
type dbBackupsRestore struct {
	ID string `json:"id"`
	// Name is the restored database's name.
	Name           string `json:"name"`
	SourceDatabase string `json:"source_database"`
	// State is requested, restoring, ready, failed, adopted, discarded or
	// expired.
	State string `json:"state"`
	// RestoredTo is the moment the copy holds the source as of, when one was
	// asked; absent for a restore to the latest archived point
	// (RestoredToLatest), which reaches the newest WAL archived when the
	// restore ran (from RequestedAt, within the 5-minute archive timeout).
	RestoredTo       string `json:"restored_to,omitempty"`
	RestoredToLatest bool   `json:"restored_to_latest,omitempty"`
	RequestedAt      string `json:"requested_at,omitempty"`
	ReadyAt          string `json:"ready_at,omitempty"`
	// ExpiresAt is when an unadopted copy is discarded; LatestExpiresAt the
	// latest an extension can move it to.
	ExpiresAt       string `json:"expires_at,omitempty"`
	LatestExpiresAt string `json:"latest_expires_at,omitempty"`
	AdoptedAt       string `json:"adopted_at,omitempty"`
	DiscardedAt     string `json:"discarded_at,omitempty"`
	FailureReason   string `json:"failure_reason,omitempty"`
	// AdoptCommand declares a ready copy in main.k; absent in every other
	// state.
	AdoptCommand string `json:"adopt_command,omitempty"`
}

// wireDatabaseRestoreListed is DatabaseRestore, the fields the listing reads
// beyond those --adopt reads (wireDatabaseRestore).
type wireDatabaseRestoreListed struct {
	wireDatabaseRestore
	AdoptedAt       string `json:"adoptedAt"`
	DiscardedAt     string `json:"discardedAt"`
	LatestExpiresAt string `json:"latestExpiresAt"`
}

// readRestores lists env's restored copies, those of database when it is
// set (restored from it, or named it). served is false on a control plane
// that does not serve ListDatabaseRestores.
func (r *hostedDBBackups) readRestores(ctx context.Context, database string) (restores []dbBackupsRestore, served bool, err error) {
	var list struct {
		Restores []wireDatabaseRestoreListed `json:"restores"`
	}
	if err := r.client.Call(ctx, procListDatabaseRestores, map[string]any{"project": r.project, "environment": r.env}, &list); err != nil {
		if rpcUnserved(err) {
			return nil, false, nil
		}
		return nil, true, dbBackupsCallError(err, "ListDatabaseRestores")
	}
	restores = []dbBackupsRestore{}
	for _, w := range list.Restores {
		if database != "" && w.SourceDatabase != database && w.TargetDatabase != database {
			continue
		}
		restores = append(restores, dbBackupsRestoreOf(r.env, w))
	}
	return restores, true, nil
}

func dbBackupsRestoreOf(env string, w wireDatabaseRestoreListed) dbBackupsRestore {
	out := dbBackupsRestore{
		ID: w.ID, Name: w.TargetDatabase, SourceDatabase: w.SourceDatabase, State: restoreStateWord(w.State),
		RestoredTo: utcRFC3339(w.PointInTime), RequestedAt: utcRFC3339(w.CreatedAt), ReadyAt: utcRFC3339(w.ReadyAt),
		ExpiresAt: utcRFC3339(w.ExpiresAt), LatestExpiresAt: utcRFC3339(w.LatestExpiresAt),
		AdoptedAt: utcRFC3339(w.AdoptedAt), DiscardedAt: utcRFC3339(w.DiscardedAt), FailureReason: w.FailureReason,
	}
	if out.State == "" {
		out.State = "unknown"
	}
	out.RestoredToLatest = out.RestoredTo == ""
	if w.State == restoreStateReady {
		out.AdoptCommand = fmt.Sprintf("%s db restore %s --adopt %s", Name(), env, w.ID)
	}
	return out
}

// restoreFinished reports whether a restored copy is gone from the env or
// part of the app: adopted, discarded or expired.
func restoreFinished(state string) bool {
	switch state {
	case restoreStateWord(restoreStateAdopted), restoreStateWord(restoreStateDiscarded), restoreStateWord(restoreStateExpired):
		return true
	}
	return false
}

// writeDBBackupsRestores prints the restored copies still in the env
// (requested, restoring, ready or failed), and counts the finished ones.
func writeDBBackupsRestores(out io.Writer, restores []dbBackupsRestore, readErr string, now time.Time) {
	if readErr != "" {
		fmt.Fprintf(out, "\nrestored copies: could not be read: %s\n", readErr)
		return
	}
	var live []dbBackupsRestore
	finished := 0
	for _, r := range restores {
		if restoreFinished(r.State) {
			finished++
			continue
		}
		live = append(live, r)
	}
	if len(live) == 0 && finished == 0 {
		return
	}
	fmt.Fprintln(out, "\nrestored copies")
	if len(live) > 0 {
		tw := tabwriter.NewWriter(out, 0, 0, 3, ' ', 0)
		fmt.Fprintln(tw, "  NAME\tFROM\tSTATE\tRESTORED TO\tEXPIRES")
		for _, r := range live {
			to := humanTime(r.RestoredTo)
			if r.RestoredToLatest {
				to = "latest archived (requested " + humanTime(r.RequestedAt) + ")"
			}
			state := r.State
			if r.FailureReason != "" {
				state += ": " + r.FailureReason
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n", r.Name, r.SourceDatabase, state, to, restoreExpiry(r, now))
		}
		_ = tw.Flush()
		for _, r := range live {
			if r.AdoptCommand != "" {
				fmt.Fprintf(out, "  adopt %s: %s\n", r.Name, r.AdoptCommand)
			}
		}
	}
	if finished > 0 {
		fmt.Fprintf(out, "  %d finished (adopted, discarded or expired): --json lists them\n", finished)
	}
}

// restoreExpiry is when a copy is discarded unadopted, with the time left.
func restoreExpiry(r dbBackupsRestore, now time.Time) string {
	if r.ExpiresAt == "" {
		return dbBackupsDash
	}
	s := humanTime(r.ExpiresAt)
	if t, err := time.Parse(time.RFC3339, r.ExpiresAt); err == nil && t.After(now) {
		left := t.Sub(now)
		if days := int(left / (24 * time.Hour)); days > 0 {
			s += fmt.Sprintf(" (in %dd)", days)
		} else {
			s += fmt.Sprintf(" (in %dh)", max(int(left/time.Hour), 1))
		}
	}
	return strings.TrimSpace(s)
}
