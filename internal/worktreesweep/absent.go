// Copyright (c) 2026 Reliant Labs
package worktreesweep

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/worktreereclaim"
)

// REMEMBERING THAT A MACHINE DOES NOT HAVE A LIVE WORKTREE'S FOLDER.
//
// "Not here" settles nothing about a live row: it never archives it or records
// a removal, and it leaves the row due. So a live row whose folder is gone was
// asked about on every pass, and one with no machine on record was asked of
// every connected machine: on 2026-12-22 that was 25,582 of 28,970 reconcile
// batches in a day.
//
// The answer is kept on the row, per machine (CleanupMetadata.LiveAbsent), and
// that machine is not asked again for absentRecheck. A folder can come back
// sooner, and an answer that no longer holds is dropped rather than waited
// out: see answeredAbsent. Only the periodic pass reads it: a Settle, a
// confirmed clean-up and a restore always ask.

// absentRecheck is how long a machine's answer that it does not have a live
// worktree's folder is taken as still true.
const absentRecheck = 24 * time.Hour

// MachineSessions reads when each of a user's connected machines made the
// connection it holds. rowreads.Reads satisfies it.
type MachineSessions interface {
	ListFreshDaemonAttachmentsForUser(ctx context.Context, userID string, staleThreshold time.Duration) ([]*core.DaemonAttachment, error)
}

// WithMachineSessions lets the sweep remember a machine's answer that it does
// not have a live worktree's folder, for as long as that machine stays
// connected. Without it every such row is asked about on every pass.
func (s *Sweeper) WithMachineSessions(m MachineSessions) *Sweeper {
	s.machines = m
	return s
}

// readSessions adds the user's connected machines to sessions. A failed read
// adds none: every machine is then asked, and no answer is remembered.
func (s *Sweeper) readSessions(ctx context.Context, userID string, sessions map[string]time.Time) {
	if s.machines == nil {
		return
	}
	attached, err := s.machines.ListFreshDaemonAttachmentsForUser(ctx, userID, connectedLease)
	if err != nil {
		logging.WarnContext(ctx, "[WorktreeSweep] could not read machine connections; asking about every folder", "userID", userID, "error", err)
		return
	}
	for _, a := range attached {
		if !a.AttachedAt.IsZero() {
			sessions[a.DaemonID] = a.AttachedAt
		}
	}
}

// saysAbsent reports whether the daemon answered that it does not have the
// worktree's folder. An error, a deferral or a failed request is no answer.
func saysAbsent(r worktreereclaim.Result) bool {
	return r.Outcome == worktreereclaim.OutcomeGone || r.Outcome == worktreereclaim.OutcomeForeign
}

// answeredAbsent reports whether daemonID need not be asked about a live row
// because it answered that it does not have the folder, and that still holds.
// It is asked again when
//   - the answer is absentRecheck old;
//   - it reconnected since: a disk may have been mounted or restored;
//   - a run started in the worktree or a chat was bound to it: a run puts a
//     missing folder back (worktree.ensure);
//   - the row's machine on record changed;
//   - its disk guard began acting since (guardSince), as every row is;
//   - the row waits for a retired fence to be delivered, or carries a reclaim
//     mark, which only an answer cancels.
func (s *Sweeper) answeredAbsent(wt *core.Worktree, daemonID string, sessions map[string]time.Time, guardSince time.Time) bool {
	meta := wt.CleanupMetadata
	if wt.DeletedAt != nil || meta == nil || meta.RetireFence != "" || meta.Marked() {
		return false
	}
	a, ok := meta.LiveAbsent[daemonID]
	if !ok || s.now().Sub(a.At) >= absentRecheck {
		return false
	}
	session, connected := sessions[daemonID]
	return connected && session.Equal(a.Session) &&
		a.Generation == wt.ActivityGeneration &&
		a.Owner == ptrString(wt.DaemonID) &&
		!askedBeforeEpisode(a.At, guardSince)
}

// noteAbsent remembers that t's daemon, asked about the live row seen,
// answered that it does not have the folder. It is remembered against the row
// and the connection as they were read BEFORE the daemon was asked, so a run, a
// chat bound to it, a new owner or a reconnect while it answered drops the
// answer. A folder put back in those seconds by none of these is found a day
// later.
//
// Not remembered: a worktree root that is not available, which says nothing
// about the folder (nor does the wording of a daemon that did not tell the two
// apart), and a row a run is going in or whose runs were not read, since that
// run can put the folder back without moving the row's generation again.
func (s *Sweeper) noteAbsent(ctx context.Context, t target, seen *core.Worktree, r worktreereclaim.Result, running map[string]bool) {
	if r.Outcome == worktreereclaim.OutcomeForeign && r.Detail != worktreereclaim.DetailOutsideRoot {
		return
	}
	if inRun, read := running[seen.ID]; !read || inRun {
		return
	}
	var session time.Time
	if m := s.sessions.Load(); m != nil {
		session = (*m)[t.daemonID]
	}
	if session.IsZero() {
		return
	}
	now := s.now().UTC()
	// Not mergeMetaIf: that stamps CheckedAt, and nothing was checked.
	err := s.store.MergeWorktreeCleanupMetadata(ctx, seen.ID, func(m *core.CleanupMetadata, archived bool) bool {
		if archived {
			return false
		}
		kept := map[string]core.AbsentAnswer{}
		for id, a := range m.LiveAbsent {
			if now.Sub(a.At) < absentRecheck {
				kept[id] = a
			}
		}
		kept[t.daemonID] = core.AbsentAnswer{At: now, Session: session, Generation: seen.ActivityGeneration, Owner: ptrString(seen.DaemonID)}
		m.LiveAbsent = kept
		return true
	})
	if err != nil {
		logging.WarnContext(ctx, "[WorktreeSweep] could not record a machine without the folder", "worktreeID", seen.ID, "error", err)
	}
}

// forgetAbsent drops every remembered answer about a live row whose folder a
// daemon just found.
func (s *Sweeper) forgetAbsent(ctx context.Context, wt *core.Worktree) {
	if wt.CleanupMetadata == nil || len(wt.CleanupMetadata.LiveAbsent) == 0 {
		return
	}
	err := s.store.MergeWorktreeCleanupMetadata(ctx, wt.ID, func(m *core.CleanupMetadata, _ bool) bool {
		m.LiveAbsent = nil
		return true
	})
	if err != nil {
		logging.WarnContext(ctx, "[WorktreeSweep] could not forget the machines without the folder", "worktreeID", wt.ID, "error", err)
	}
}
