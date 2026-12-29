// Copyright (c) 2025 Reliant Labs

// Package worktreesweep is the server half of worktree disk hygiene. It never
// touches a path: it describes the worktree rows a machine owns, asks that
// machine's daemon (the only thing that can see the disk) to settle them, and
// records what came back.
//
// Removal is two requests. The first asks the daemon to decide and, when the
// worktree is safe, to claim it by writing the archive's fence into each
// checkout's lock. The server then re-reads the row; only if it is still
// archived with the same fence does it send the second request, which the
// daemon honors only while its lock still carries that fence. Unarchiving
// re-locks the checkouts as active, so no earlier request can remove them.
//
//forge:exclude-contract: orchestration over a narrow store and a daemon command sender, both declared here; the daemon-side behavior is in worktreereclaim
package worktreesweep

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/retry"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/diskwatch"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/worktreereclaim"
)

const (
	cmdReconcile      = "worktree.reconcile"
	cmdSnapshotRemove = "worktree.snapshot_remove"

	// batchSize bounds worktrees per daemon command, so one slow worktree
	// cannot hold the rest behind it past the command timeout.
	batchSize = 10

	reconcileTimeoutMs      int32 = 120_000
	snapshotRemoveTimeoutMs int32 = 300_000
	connectedLease                = 90 * time.Second

	// sweepWorkers bounds how many daemons one pass talks to at once.
	sweepWorkers = 8
	// settleSlots bounds the goroutines archiving may start at once.
	settleSlots = 8

	// A held worktree is asked about again after holdBackoffMin, doubling up to
	// holdBackoffMax, unless it changes state first.
	holdBackoffMin = time.Hour
	holdBackoffMax = 24 * time.Hour
	// A locked live worktree is re-checked once a day.
	lockRecheck = 24 * time.Hour

	// shedQuiet is how long nothing in a kept worktree (a live one no chat is
	// running in, or an archived one held for its work) must have changed
	// before the daemon sheds its regenerable output: node_modules, build
	// output, tool caches. An install or build puts it back. On 2026-10-30
	// that output was 77 GiB of one machine's 225 GiB of worktrees.
	shedQuiet = 6 * time.Hour
	// While a machine's disk guard is acting, the floors shrink: space is
	// needed now, and every live row is re-asked at once (due).
	guardShedQuiet       = time.Hour
	guardRecoverableIdle = 2 * time.Hour
	guardLandedIdle      = time.Hour
	// While landed reclaim is on, a live worktree is asked whether its work
	// has landed this often: a merge should free its disk within the hour,
	// not the next day.
	landedRecheck = 30 * time.Minute

	// A pass that neither removed nor held a worktree (it was touched
	// recently, its claim went stale, the daemon timed out on it) is not asked
	// again for transientBackoffMin, doubling per repeat up to
	// transientBackoffMax. Without this the row stays "due" and is retried at
	// the front of every pass.
	transientBackoffMin = 15 * time.Minute
	transientBackoffMax = 6 * time.Hour
	// A worktree the daemon could not settle this many times in a row is held
	// as ReasonError, which the Inbox shows.
	transientToError = 3
	// maxFailedSends bounds the requests a group may fail (a batch and its
	// bisected halves) before the daemon is left alone until the next pass.
	maxFailedSends = 8
)

// KeepFilesSetting says whether the user chose "Keep everything" on archive.
// Nothing is removed automatically for a user who did.
type KeepFilesSetting interface {
	KeepFiles(ctx context.Context, userID string) bool
}

// Store is what the sweep needs from the database. store.WorktreeExtStore
// answers the worktree-row reads (GetWorktree, ListWorktreesForReclaim,
// ListLiveWorktreePathsForUser, AdoptWorktreeDaemon, and StorageStore's
// ListHeldWorktreesForUser and MergeUnownedWorktreeCleanupMetadata),
// store.RepoExtStore ListReposByProject; the rest
// are reads other areas make too, which the shared row reads (rowreads.Repo)
// answer.
type Store interface {
	ListWorktreesForReclaim(ctx context.Context) ([]*core.ReclaimCandidate, error)
	ListLiveWorktreePathsForUser(ctx context.Context, userID string) ([]core.WorktreePath, error)
	MergeWorktreeCleanupMetadata(ctx context.Context, id string, fn func(m *core.CleanupMetadata, archived bool) bool) error
	GetWorktree(ctx context.Context, id string) (*core.Worktree, error)
	ListReposByProject(ctx context.Context, projectID string) ([]*core.Repo, error)
	UpdateWorktreeCleanupMetadata(ctx context.Context, id string, metadata *core.CleanupMetadata) error
	AdoptWorktreeDaemon(ctx context.Context, id, daemonID string) (string, error)
	ListAttachedDaemonIDsForUser(ctx context.Context, userID string, staleThreshold time.Duration) ([]string, error)
	// ListDaemonStorageState is each of a user's daemons' stored disk
	// report (diskwatch), read for its disk-guard episode.
	ListDaemonStorageState(ctx context.Context, userID string) (map[string]string, error)
}

// LeaderLock elects the one replica that sweeps at a time: dblock.Service.
type LeaderLock interface {
	TryLock(ctx context.Context, key dblock.Key) (release func(), ok bool, err error)
}

var _ LeaderLock = dblock.Service(nil)

// Sender runs a command on ONE named daemon of a user.
type Sender interface {
	SendDaemonCommandToDaemon(ctx context.Context, userID, daemonID, commandType string, payload []byte, timeoutMs int32) ([]byte, error)
}

// AutoArchiveMode says what the sweep does with an active worktree its daemon
// reports finished (clean, merged or pushed, idle, not in use).
type AutoArchiveMode string

const (
	// AutoArchiveOff never asks the daemon and never archives.
	AutoArchiveOff AutoArchiveMode = "off"
	// AutoArchiveDryRun asks and logs the candidates, and archives nothing.
	AutoArchiveDryRun AutoArchiveMode = "dry-run"
	// AutoArchiveOn archives them; the ordinary two-phase removal follows.
	AutoArchiveOn AutoArchiveMode = "on"
)

// ParseAutoArchiveMode reads the config value; empty means the default,
// dry-run: the candidates are logged and nothing is archived until someone has
// read the count and set "on". An unrecognized value is off: a typo must not
// start archiving.
func ParseAutoArchiveMode(v string) AutoArchiveMode {
	switch AutoArchiveMode(strings.ToLower(strings.TrimSpace(v))) {
	case "", AutoArchiveDryRun, "dryrun", "dry_run":
		return AutoArchiveDryRun
	case AutoArchiveOn, "true", "1":
		return AutoArchiveOn
	}
	return AutoArchiveOff
}

// AutoArchiveStore is what archiving a finished or landed worktree needs.
// store.WorktreeExtStore and store.ChatExtStore together satisfy it.
type AutoArchiveStore interface {
	GetLiveChatIDForWorktree(ctx context.Context, worktreeID string) (string, error)
	// GetLiveBoundThreadRunForWorktree is a sub-agent thread bound to the
	// worktree whose latest run is live, nil when none.
	GetLiveBoundThreadRunForWorktree(ctx context.Context, worktreeID string) (*core.BoundThreadRun, error)
	ArchiveWorktree(ctx context.Context, id string) error
	// WorktreeRunActivities says, per worktree, whether a chat run is going
	// in it and when anything last happened in it.
	WorktreeRunActivities(ctx context.Context, ids []string) (map[string]core.WorktreeRunActivity, error)
	// ArchiveLandedWorktree archives a live worktree, leaving its chats live,
	// only if no chat run is going in it and nothing has happened in it since
	// quietSince, both checked under its row lock.
	ArchiveLandedWorktree(ctx context.Context, id string, quietSince time.Time) (bool, error)
}

type autoArchive struct {
	mode   AutoArchiveMode
	store  AutoArchiveStore
	notify func(ctx context.Context, userID, projectID, worktreeID string)
	// landedIdle is how long a landed worktree's chats must have been quiet
	// before it is archived; zero turns reclaim-on-merge off.
	landedIdle time.Duration
}

// Sweeper settles worktree directories through their daemons.
type Sweeper struct {
	store    Store
	sender   Sender
	keep     KeepFilesSetting
	auto     *autoArchive
	marks    *reclaimMarks
	shed     *liveShed
	recovery *recoveryEngine
	use      UseStore
	machines MachineSessions
	leader   LeaderLock
	// candidates and archived count this pass's finished active worktrees.
	idleDone      atomic.Int64
	blockedByChat atomic.Int64
	archiveErrors atomic.Int64
	candidates    atomic.Int64
	archived      atomic.Int64
	// landed and landedArchived count this pass's landed live worktrees and
	// those archived for it.
	landed         atomic.Int64
	landedArchived atomic.Int64
	now            func() time.Time
	slots          chan struct{}
	// inflight is the rows with a request out to a daemon.
	inflight leases
	// observes bounds the git recovery observes one pass sends each daemon.
	observes observeTurns
	// guarded is the daemons whose disk guard is acting this pass (set once
	// by Sweep before any daemon is asked, read by describe and apply).
	guarded atomic.Pointer[map[string]bool]
	// sessions is when each connected daemon's connection was made, as read
	// this pass before any daemon is asked (absent.go).
	sessions atomic.Pointer[map[string]time.Time]
	// owner names this process in a clean-up's metadata, so a flag left by a
	// process that died is recognizable as not ours and expires on its own.
	owner string
	// cleanups counts the clean-ups StartCleanup runs detached (WaitCleanups).
	cleanups sync.WaitGroup
}

// New returns a Sweeper.
func New(store Store, sender Sender) *Sweeper {
	return &Sweeper{store: store, sender: sender, now: time.Now, slots: make(chan struct{}, settleSlots), owner: uuid.NewString(),
		observes: observeTurns{perPass: observesPerPass, guardPerPass: guardObservesPerPass}}
}

// WaitCleanups returns once every clean-up StartCleanup has started so far
// has finished, its result recorded: for a process draining before exit, and
// for a test that asserts on the outcome instead of guessing how long a real
// git snapshot takes on a loaded machine.
func (s *Sweeper) WaitCleanups() {
	s.cleanups.Wait()
}

// WithKeepFiles makes the sweep honor the user's "Keep everything" setting.
func (s *Sweeper) WithKeepFiles(k KeepFilesSetting) *Sweeper {
	s.keep = k
	return s
}

// WithAutoArchive makes the sweep archive finished active worktrees, so the
// removal path (which only ever handled archived rows) reaches them. notify
// tells the user's clients the list changed; it may be nil.
func (s *Sweeper) WithAutoArchive(mode AutoArchiveMode, store AutoArchiveStore, notify func(ctx context.Context, userID, projectID, worktreeID string)) *Sweeper {
	if mode == AutoArchiveOff || store == nil {
		s.auto = nil
		return s
	}
	s.auto = &autoArchive{mode: mode, store: store, notify: notify, landedIdle: DefaultLandedIdle}
	return s
}

// RunningChatStore says which worktrees a chat is running in.
type RunningChatStore interface {
	ListWorktreeIDsWithRunningChat(ctx context.Context, worktreeIDs []string) (map[string]bool, error)
}

// IdleRetirementStore is what whole-worktree idle retirement reads and writes.
type IdleRetirementStore interface {
	RunningChatStore
	ArchiveRecoverableIdleWorktree(context.Context, string, time.Time) (bool, error)
}

type liveShed struct {
	after time.Duration
	store IdleRetirementStore
}

// WithIdleRetirement configures whole-worktree idle retirement (the configuration
// entrypoint is retained while its contract is revised). It never sheds files
// from a live checkout. Complete clean pushed/merged quiet workspaces may be
// archived under the DB admission lock; dirty/unique/uncertain ones retain all
// contents. Non-positive after disables it; auto-archive on is required.
func (s *Sweeper) WithIdleRetirement(after time.Duration, store IdleRetirementStore) *Sweeper {
	if after <= 0 || store == nil {
		s.shed = nil
		return s
	}
	s.shed = &liveShed{after: after, store: store}
	return s
}

// shedCandidates is the live rows of cands that describe may ask to shed: not
// the main checkout, and no chat running in it. A failed lookup sheds none.
func (s *Sweeper) shedCandidates(ctx context.Context, cands []*core.ReclaimCandidate, keep bool) map[string]bool {
	if s.shed == nil || keep {
		return nil
	}
	var ids []string
	for _, c := range cands {
		if wt := c.Worktree; wt.DeletedAt == nil && !wt.IsMain {
			ids = append(ids, wt.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	running, err := s.shed.store.ListWorktreeIDsWithRunningChat(ctx, ids)
	if err != nil {
		logging.WarnContext(ctx, "[WorktreeSweep] could not check for running chats; shedding nothing this pass", "error", err)
		return nil
	}
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = !running[id]
	}
	return out
}

// DefaultLandedIdle is how long a landed worktree's chats must have been
// quiet before it is archived and its checkout removed.
const DefaultLandedIdle = 3 * time.Hour

// WithLandedIdle sets how long the chats of a worktree whose work has landed
// must have been quiet before the sweep archives it (reclaim on merge); zero
// or less turns reclaim-on-merge off. It follows the auto-archive mode: off
// never asks, dry-run asks and logs, on sheds and archives. Call it after
// WithAutoArchive.
func (s *Sweeper) WithLandedIdle(d time.Duration) *Sweeper {
	if s.auto != nil {
		s.auto.landedIdle = max(d, 0)
	}
	return s
}

// reclaimsLanded reports whether live worktrees are asked whether their
// work has landed.
func (s *Sweeper) reclaimsLanded() bool {
	return s.auto != nil && s.auto.landedIdle > 0
}

// sheds reports whether the sweep asks daemons to shed regenerable output.
// Shedding deletes files, so it follows the auto-archive mode: only "on".
func (s *Sweeper) sheds() bool { return s.auto != nil && s.auto.mode == AutoArchiveOn }

// guardedFor reports whether the disk guard of the machine wt lives on is
// acting this pass.
func (s *Sweeper) guardedFor(wt *core.Worktree) bool {
	m := s.guarded.Load()
	return m != nil && wt.DaemonID != nil && (*m)[*wt.DaemonID]
}

// shedQuietFor, recoverableAfter and landedIdleFor are the floors for wt
// this pass: shorter while its machine's disk guard is acting.
func (s *Sweeper) shedQuietFor(wt *core.Worktree) time.Duration {
	if s.guardedFor(wt) {
		return guardShedQuiet
	}
	return shedQuiet
}

func (s *Sweeper) recoverableAfter(wt *core.Worktree) time.Duration {
	if s.guardedFor(wt) {
		return min(s.shed.after, guardRecoverableIdle)
	}
	return s.shed.after
}

func (s *Sweeper) landedIdleFor(wt *core.Worktree) time.Duration {
	if s.guardedFor(wt) {
		return min(s.auto.landedIdle, guardLandedIdle)
	}
	return s.auto.landedIdle
}

// Fence is the archive token for a row: its archive time in nanoseconds.
// It is read from the database clock, so a clock that steps backwards makes
// newer claims compare as older and be refused as stale. That fails safe
// (nothing is removed), and is accepted rather than guarded against.
func Fence(wt *core.Worktree) string {
	if wt.DeletedAt == nil {
		return ""
	}
	return strconv.FormatInt(wt.DeletedAt.UnixNano(), 10)
}

// Run sweeps every interval until ctx ends. Only the replica holding the
// Postgres advisory lock sweeps; the others skip the pass. The first pass waits
// a minute so a restarting server is not hammering daemons still reconnecting.
func (s *Sweeper) Run(ctx context.Context, interval time.Duration) {
	timer := time.NewTimer(time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if err := s.SweepAsLeader(ctx); err != nil {
				logging.WarnContext(ctx, "[WorktreeSweep] pass failed", "error", err)
			}
			timer.Reset(interval)
		}
	}
}

// WithLeaderLock gives the sweep the lock SweepAsLeader (and so Run) takes,
// so only one replica sweeps at a time.
func (s *Sweeper) WithLeaderLock(l LeaderLock) *Sweeper {
	s.leader = l
	return s
}

// SweepAsLeader runs one pass if this replica wins the advisory lock
// (dblock.WorktreeSweep). A sweeper built without WithLeaderLock refuses:
// sweeping unelected would race every other replica's pass.
func (s *Sweeper) SweepAsLeader(ctx context.Context) error {
	if s.leader == nil {
		return errors.New("worktreesweep: SweepAsLeader needs a leader lock (WithLeaderLock)")
	}
	release, ok, err := s.leader.TryLock(ctx, dblock.WorktreeSweep)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	defer release()
	return s.Sweep(ctx)
}

type target struct{ userID, daemonID string }

// Sweep reconciles every reclaim candidate against the daemon that owns it,
// with at most sweepWorkers daemons in flight.
func (s *Sweeper) Sweep(ctx context.Context) error {
	// The leader lock is held throughout, but nobody waits for it: a replica
	// that does not get it skips its pass.
	ctx, done := chatupdates.WithInboxPassBudget(ctx)
	defer done()
	s.idleDone.Store(0)
	s.blockedByChat.Store(0)
	s.archiveErrors.Store(0)
	s.candidates.Store(0)
	s.archived.Store(0)
	s.landed.Store(0)
	s.landedArchived.Store(0)
	s.observes.prune(s.now().Add(-observeTurnTTL))
	cands, err := s.store.ListWorktreesForReclaim(ctx)
	if err != nil {
		return err
	}
	byUser := map[string][]*core.ReclaimCandidate{}
	for _, c := range cands {
		byUser[c.OwnerUserID] = append(byUser[c.OwnerUserID], c)
	}
	groups := map[target][]*core.ReclaimCandidate{}
	liveByUser := map[string][]core.WorktreePath{}
	guardSince := map[string]time.Time{}
	sessions := map[string]time.Time{}
	notAsked := 0
	for userID, userCands := range byUser {
		s.reconcileRecoveryJournals(ctx, userID)
		live, err := s.store.ListLiveWorktreePathsForUser(ctx, userID)
		if err != nil {
			logging.WarnContext(ctx, "[WorktreeSweep] could not list live worktree paths", "userID", userID, "error", err)
			continue
		}
		liveByUser[userID] = live
		connected, err := s.store.ListAttachedDaemonIDsForUser(ctx, userID, connectedLease)
		if err != nil {
			logging.WarnContext(ctx, "[WorktreeSweep] could not list connected daemons", "userID", userID, "error", err)
			continue
		}
		isUp := map[string]bool{}
		for _, id := range connected {
			isUp[id] = true
		}
		// A machine whose disk guard is acting (its volume past the reclaim
		// threshold) has its kept workspaces re-checked now, once per
		// episode, instead of after their back-off: space is needed, and a
		// workspace held as in use or recently active may be free by now.
		if states, err := s.store.ListDaemonStorageState(ctx, userID); err != nil {
			logging.WarnContext(ctx, "[WorktreeSweep] could not read disk reports", "userID", userID, "error", err)
		} else {
			for id, raw := range states {
				if ms := diskwatch.Decode(raw).GetGuardSinceMs(); ms > 0 {
					guardSince[id] = time.UnixMilli(ms)
				}
			}
		}
		s.readSessions(ctx, userID, sessions)
		for _, c := range userCands {
			var since time.Time
			if c.Worktree.DaemonID != nil {
				since = guardSince[*c.Worktree.DaemonID]
			}
			if !s.due(c.Worktree, since) {
				continue
			}
			if c.Worktree.DaemonID != nil && *c.Worktree.DaemonID != "" {
				switch {
				case !isUp[*c.Worktree.DaemonID]:
				case s.answeredAbsent(c.Worktree, *c.Worktree.DaemonID, sessions, since):
					notAsked++
				default:
					t := target{userID, *c.Worktree.DaemonID}
					groups[t] = append(groups[t], c)
				}
				continue
			}
			// No recorded owner: ask every connected daemon. Only a daemon that
			// finds the directory on its own disk claims the row.
			for _, id := range connected {
				if s.answeredAbsent(c.Worktree, id, sessions, guardSince[id]) {
					notAsked++
					continue
				}
				t := target{userID, id}
				groups[t] = append(groups[t], c)
			}
		}
	}
	guarded := make(map[string]bool, len(guardSince))
	for id := range guardSince {
		guarded[id] = true
	}
	s.guarded.Store(&guarded)
	s.sessions.Store(&sessions)
	if notAsked > 0 {
		logging.InfoContext(ctx, "[WorktreeSweep] did not ask again about folders the machine said it does not have", "asks_saved", notAsked)
	}
	sem := make(chan struct{}, sweepWorkers)
	var wg sync.WaitGroup
	for t, group := range groups {
		sortForFairness(group)
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			s.reconcileGroup(ctx, t, group, liveByUser[t.userID])
		}()
	}
	wg.Wait()
	if s.auto != nil {
		logging.InfoContext(ctx, "[WorktreeSweep] auto-archive", "mode", string(s.auto.mode), "idle_done", s.idleDone.Load(), "blocked_by_chat", s.blockedByChat.Load(), "errors", s.archiveErrors.Load(), "finished", s.candidates.Load(), "archived", s.archived.Load(), "landed", s.landed.Load(), "landed_archived", s.landedArchived.Load())
	}
	return nil
}

// sortForFairness orders one daemon's queue: archived rows (the ones holding
// disk that is owed back) before live ones, then the row asked about longest
// ago first. The store lists by last_active, so without this a few rows at the
// front were asked about first every pass and the rest were never reached.
func sortForFairness(group []*core.ReclaimCandidate) {
	checked := func(c *core.ReclaimCandidate) time.Time {
		if m := c.Worktree.CleanupMetadata; m != nil && m.CheckedAt != nil {
			return *m.CheckedAt
		}
		return time.Time{}
	}
	sort.SliceStable(group, func(i, j int) bool {
		ai, aj := group[i].Worktree.DeletedAt != nil, group[j].Worktree.DeletedAt != nil
		if ai != aj {
			return ai
		}
		return checked(group[i]).Before(checked(group[j]))
	})
}

// due says whether a row is worth asking its daemon about now. A row that was
// locked recently, or held and re-checked recently, is skipped: its state has
// not changed, and every check costs the daemon a git status and a tree walk.
// guardSince, when set, is when its machine's disk-guard episode began: a held
// row last checked before it is due at once, whatever its back-off.
func (s *Sweeper) due(wt *core.Worktree, guardSince time.Time) bool {
	meta := wt.CleanupMetadata
	if meta == nil || meta.CheckedAt == nil || meta.RetireFence != "" {
		return true // a pending retirement is delivered at once
	}
	age := s.now().Sub(*meta.CheckedAt)
	if meta.Transient != "" && age < transientBackoff(meta) {
		return false
	}
	if askedBeforeEpisode(*meta.CheckedAt, guardSince) {
		// The machine's disk guard is acting: every row it holds, live or
		// archived, is asked again once per episode.
		return true
	}
	if wt.DeletedAt == nil {
		if s.reclaimsLanded() && age >= landedRecheck {
			return true
		}
		return meta.LockedAt == nil || s.now().Sub(*meta.LockedAt) >= lockRecheck
	}
	if meta.HeldReason == "" {
		return true
	}
	return age >= holdBackoff(meta)
}

// askedBeforeEpisode reports whether an answer given at `at` may be older than
// the disk-guard episode that began at guardSince (zero: there is none). The
// start is kept in whole milliseconds, so an answer in that same millisecond
// may have come before it.
func askedBeforeEpisode(at, guardSince time.Time) bool {
	return !guardSince.IsZero() && !at.Truncate(time.Millisecond).After(guardSince)
}

// holdBackoff grows with how long a worktree has stayed held: an hour at
// first, up to a day.
func holdBackoff(meta *core.CleanupMetadata) time.Duration {
	return retry.Backoff{Initial: holdBackoffMin, Max: holdBackoffMax}.Delay(meta.Rechecks + 1)
}

// transientBackoff grows with how many times in a row the last non-answer
// repeated.
func transientBackoff(meta *core.CleanupMetadata) time.Duration {
	return retry.Backoff{Initial: transientBackoffMin, Max: transientBackoffMax}.Delay(meta.Rechecks + 1)
}

func (s *Sweeper) reconcileGroup(ctx context.Context, t target, group []*core.ReclaimCandidate, live []core.WorktreePath) {
	keep := s.keep != nil && s.keep.KeepFiles(ctx, t.userID)
	obs := s.observeBudgetFor(t, group, keep)
	defer obs.report(ctx, t)
	failedSends := 0
	// run settles a batch. When the request fails (the daemon's command
	// timeout, a dropped connection) it is split and the halves retried, so one
	// slow worktree costs its own row and not the nine behind it; a single
	// worktree that still fails is recorded so it backs off. false means stop
	// asking this daemon this pass.
	var run func(batch []*core.ReclaimCandidate) bool
	run = func(batch []*core.ReclaimCandidate) bool {
		switch s.settleBatch(ctx, t, batch, live, keep, obs) {
		case batchDone:
			return true
		case batchStalled:
			// The daemon did not answer in time and may still be working on
			// these rows. They are leased and recorded as failed; sending
			// them again, whole or in halves, would only stack more work.
			return false
		}
		failedSends++
		if ctx.Err() != nil || failedSends >= maxFailedSends {
			return false
		}
		if len(batch) == 1 {
			s.recordFailure(ctx, batch[0].Worktree, "the machine did not answer in time")
			return true
		}
		mid := len(batch) / 2
		return run(batch[:mid]) && run(batch[mid:])
	}
	for start := 0; start < len(group); start += batchSize {
		end := min(start+batchSize, len(group))
		if !run(group[start:end]) {
			return
		}
	}
}

// recordFailure notes that the daemon could not settle a worktree this pass, so
// the row waits instead of being retried at the front of the next one. The
// third failure in a row becomes a visible hold.
func (s *Sweeper) recordFailure(ctx context.Context, seen *core.Worktree, detail string) {
	s.recordTransient(ctx, seen, "error", func(m *core.CleanupMetadata, archived bool) {
		if archived && m.Rechecks >= transientToError {
			m.HeldReason, m.HeldDetail = string(worktreereclaim.ReasonError), detail+" ("+strconv.Itoa(m.Rechecks+1)+" attempts)"
		}
	})
}

// recordTransient stores an outcome that is neither a removal nor a hold. It
// sets CheckedAt, which orders the queue, and Transient, which makes due() wait.
func (s *Sweeper) recordTransient(ctx context.Context, seen *core.Worktree, kind string, extra func(m *core.CleanupMetadata, archived bool)) {
	s.mergeMetaIf(ctx, seen, func(m *core.CleanupMetadata, archived bool) bool {
		if m.Transient == kind {
			m.Rechecks++
		} else {
			m.Rechecks = 0
		}
		m.Transient = kind
		now := s.now().UTC()
		m.CheckedAt = &now
		if extra != nil {
			extra(m, archived)
		}
		return true
	})
}

// batchResult is how asking the daemon about one batch ended.
type batchResult int

const (
	// batchDone: every row that could be asked was asked and answered.
	batchDone batchResult = iota
	// batchFailed: the request failed outright (the connection dropped, the
	// daemon refused it). Splitting the batch and asking again is safe.
	batchFailed
	// batchStalled: the request ran out of time. The daemon may still be
	// working on its rows, so they are neither split nor sent again.
	batchStalled
)

// stalled reports whether err is a deadline: the daemon was reached and did not
// answer, as opposed to an error that says it was not working on the request.
func stalled(err error) bool {
	return svcerr.IsDeadlineExceeded(err) || errors.Is(err, context.DeadlineExceeded)
}

// settleBatch runs the two phases for one batch. A row already out to this
// daemon (a request that timed out and may still be running, a settle in
// progress) is skipped: the next pass asks about it once the lease is free.
// obs bounds the git recovery observes it sends (nil: unbounded); a row past
// the budget has its reconcile answer applied as if recovery were off.
func (s *Sweeper) settleBatch(ctx context.Context, t target, batch []*core.ReclaimCandidate, live []core.WorktreePath, keep bool, obs *observeBudget) (result batchResult) {
	keys := make([]leaseKey, len(batch))
	for i, c := range batch {
		keys[i] = leaseKey{t.daemonID, c.Worktree.ID}
	}
	got := s.inflight.acquire(s.now(), keys)
	if len(got) == 0 {
		return batchDone
	}
	if len(got) < len(batch) {
		free := map[string]bool{}
		for _, k := range got {
			free[k.worktreeID] = true
		}
		kept := batch[:0:0]
		for _, c := range batch {
			if free[c.Worktree.ID] {
				kept = append(kept, c)
			}
		}
		batch = kept
	}
	defer func() {
		if result == batchStalled {
			s.inflight.holdUntil(got, s.now().Add(inFlightHold))
			return
		}
		s.inflight.release(got)
	}()

	byID := map[string]*core.ReclaimCandidate{}
	running := s.runActivity(ctx, batch)
	req, shared := s.describe(ctx, batch, live, keep, running)
	for _, h := range shared {
		s.recordHold(ctx, h.cand.Worktree, h.reason, h.detail, 0, nil)
	}
	if len(req.Worktrees) == 0 {
		return batchDone
	}
	for _, c := range batch {
		byID[c.Worktree.ID] = c
	}
	resp, err := s.send(ctx, t, cmdReconcile, reconcileTimeoutMs, req)
	if err != nil {
		logging.WarnContext(ctx, "[WorktreeSweep] reconcile failed", "daemonID", t.daemonID, "error", err)
		if stalled(err) {
			for _, w := range req.Worktrees {
				if c := byID[w.ID]; c != nil {
					s.recordFailure(ctx, c.Worktree, "the machine did not answer in time")
				}
			}
			return batchStalled
		}
		return batchFailed
	}

	logBatch(ctx, t, resp.Results, running)
	var second []worktreereclaim.Worktree
	for _, r := range resp.Results {
		c := byID[r.ID]
		if c == nil {
			continue
		}
		// A machine that just said it does not have the folder has nothing to
		// observe: its observer refuses the path, and recovery stops there.
		absent := saysAbsent(r)
		if c.Worktree.DeletedAt == nil && !absent && s.observesLive() && obs.take(r.ID) {
			for _, w := range req.Worktrees {
				if w.ID == r.ID {
					s.recoverHeld(ctx, t, c, w)
					break
				}
			}
			// Apply the lock/probe reply normally; metadata merge checks current
			// archive state so an enrollment cannot resurrect the source row.
		}
		if r.Outcome == worktreereclaim.OutcomeClaimed {
			// Commits saved before the claim are recorded whatever happens
			// next: the refs exist either way.
			if len(r.SnapshotRefs) > 0 {
				s.mergeMeta(ctx, c.Worktree, func(m *core.CleanupMetadata) { m.SnapshotRefs = union(m.SnapshotRefs, r.SnapshotRefs) })
			}
			// Re-read the row NOW. Unarchived or re-archived since the first
			// request was built, and the claim is stale: do not remove.
			cur, err := s.store.GetWorktree(ctx, r.ID)
			if err != nil || cur == nil || cur.DeletedAt == nil || Fence(cur) != fenceOf(req, r.ID) {
				continue
			}
			for _, w := range req.Worktrees {
				if w.ID == r.ID {
					w.Remove = true
					second = append(second, w)
				}
			}
			continue
		}
		handledRecovery := false
		if r.Outcome == worktreereclaim.OutcomeHeld && (r.Reason == worktreereclaim.ReasonDirty || r.Reason == worktreereclaim.ReasonUnpushed || r.Reason == worktreereclaim.ReasonUnreachable) && obs.take(r.ID) {
			for _, w := range req.Worktrees {
				if w.ID == r.ID {
					handledRecovery = s.recoverHeld(ctx, t, c, w)
					break
				}
			}
		}
		if handledRecovery {
			continue
		}
		s.apply(ctx, t.userID, t.daemonID, c.Worktree, c.ProjectPath, r, false)
		if absent {
			s.noteAbsent(ctx, t, c.Worktree, r, running)
		}
	}
	if len(second) == 0 {
		return batchDone
	}
	resp2, err := s.send(ctx, t, cmdReconcile, reconcileTimeoutMs, worktreereclaim.Request{Worktrees: second})
	if err != nil {
		logging.WarnContext(ctx, "[WorktreeSweep] removal request failed", "daemonID", t.daemonID, "error", err)
		if stalled(err) {
			return batchStalled
		}
		return batchFailed
	}
	for _, r := range resp2.Results {
		if c := byID[r.ID]; c != nil {
			s.apply(ctx, t.userID, t.daemonID, c.Worktree, c.ProjectPath, r, false)
		}
	}
	return batchDone
}

func fenceOf(req worktreereclaim.Request, id string) string {
	for _, w := range req.Worktrees {
		if w.ID == id {
			return w.Fence
		}
	}
	return ""
}

// Settle runs one pass for a worktree that was just archived. A daemon that is
// offline or slow is not an error: the periodic sweep picks it up later.
func (s *Sweeper) Settle(ctx context.Context, userID string, cand *core.ReclaimCandidate) {
	if cand.Worktree.DaemonID == nil || *cand.Worktree.DaemonID == "" || cand.Worktree.Path == "" {
		return
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		return // plenty already running; the sweep will get this one
	}
	s.settleNow(ctx, userID, cand)
}

// SettleBlocking settles a worktree and waits, for callers that must know the
// outcome (permanent delete). It returns the stored metadata afterwards.
func (s *Sweeper) SettleBlocking(ctx context.Context, userID string, cand *core.ReclaimCandidate) *core.CleanupMetadata {
	if cand.Worktree.DaemonID == nil || *cand.Worktree.DaemonID == "" || cand.Worktree.Path == "" {
		return cand.Worktree.CleanupMetadata
	}
	s.settleNow(ctx, userID, cand)
	if cur, err := s.store.GetWorktree(ctx, cand.Worktree.ID); err == nil && cur != nil {
		return cur.CleanupMetadata
	}
	return cand.Worktree.CleanupMetadata
}

func (s *Sweeper) settleNow(ctx context.Context, userID string, cand *core.ReclaimCandidate) {
	live, err := s.store.ListLiveWorktreePathsForUser(ctx, userID)
	if err != nil {
		return
	}
	keep := s.keep != nil && s.keep.KeepFiles(ctx, userID)
	s.settleBatch(ctx, target{userID, *cand.Worktree.DaemonID}, []*core.ReclaimCandidate{cand}, live, keep, nil)
}

// sharedHold is an archived row kept without asking its daemon: removing its
// directory would remove a live row's directory or checkout
// (ReasonSharedWithLive), or its machine has no checkout of the project on
// record to check it against (ReasonNoCheckout).
type sharedHold struct {
	cand   *core.ReclaimCandidate
	reason worktreereclaim.HeldReason
	detail string
}

// describe turns rows into the daemon's description of each workspace. An
// archived row is left out, and returned as a hold, when a live row's
// directory or checkout is at or under its own (see sharedWithLive); every
// other archived row is described as archived.
//
// running names the live rows a chat run is going in (runActivity): those are
// only locked, never asked whether they have landed, and never shed.
func (s *Sweeper) describe(ctx context.Context, cands []*core.ReclaimCandidate, live []core.WorktreePath, keep bool, running map[string]bool) (worktreereclaim.Request, []sharedHold) {
	req := worktreereclaim.Request{}
	var holds []sharedHold
	repoCache := map[string][]*core.Repo{}
	repoFailed := map[string]bool{}
	reposOf := func(projectID string) ([]*core.Repo, bool) {
		if repos, ok := repoCache[projectID]; ok {
			return repos, !repoFailed[projectID]
		}
		repos, err := s.store.ListReposByProject(ctx, projectID)
		if err != nil {
			logging.WarnContext(ctx, "[WorktreeSweep] could not list repos", "projectID", projectID, "error", err)
			repoFailed[projectID] = true
		}
		repoCache[projectID] = repos
		return repos, err == nil
	}
	var liveDirs []occupied // built on the first archived row
	shed := s.shedCandidates(ctx, cands, keep)
	for _, c := range cands {
		wt := c.Worktree
		state := worktreereclaim.StateActive
		if wt.DeletedAt != nil {
			if liveDirs == nil {
				liveDirs = occupiedBy(live, reposOf)
			}
			if detail, shared := sharedWithLive(wt, liveDirs); shared {
				holds = append(holds, sharedHold{cand: c, reason: worktreereclaim.ReasonSharedWithLive, detail: detail})
				continue
			}
			state = worktreereclaim.StateArchived
		}
		// No installed checkout of the project on the row's machine on record
		// (store.ownerCheckoutPath): there is no repository to check its
		// branch against, snapshot into or delete a branch from, and the
		// sweep never guesses one. An archived row is kept; a live one is
		// only locked.
		noCheckout := c.ProjectPath == ""
		if noCheckout && state == worktreereclaim.StateArchived && ptrString(wt.DaemonID) == "" {
			// No machine on record (a legacy row, or one whose machine was
			// removed): kept, and asked only whether this machine has its
			// folder, so the one that still does claims it (apply ->
			// AdoptWorktreeDaemon) and the next pass settles it through that
			// machine's checkout. Sent archived WITHOUT a fence: no daemon
			// release removes, locks or probes an archived workspace whose
			// request carries no fence (worktreereclaim: held unverified), so
			// this is a find and never a removal.
			holds = append(holds, sharedHold{cand: c, reason: worktreereclaim.ReasonNoMachine,
				detail: "no machine is on record for it, so its repositories cannot be checked; it is cleaned up once a machine that still has its folder connects, and it can be forgotten once no connected machine has it"})
			req.Worktrees = append(req.Worktrees, worktreereclaim.Worktree{ID: wt.ID, Path: wt.Path, State: worktreereclaim.StateArchived, BaseBranch: wt.BaseBranch})
			continue
		}
		if noCheckout && state == worktreereclaim.StateArchived {
			logging.InfoContext(ctx, "[WorktreeSweep] no installed checkout of the project on the workspace's machine on record; keeping it",
				"worktreeID", wt.ID, "projectID", wt.ProjectID, "daemonID", ptrString(wt.DaemonID))
			holds = append(holds, sharedHold{cand: c, reason: worktreereclaim.ReasonNoCheckout,
				detail: "its machine has no checkout of the project on record, so its repositories cannot be checked; clone the project onto that machine (or reconnect it) to let it be cleaned up"})
			continue
		}
		w := worktreereclaim.Worktree{ID: wt.ID, Path: wt.Path, State: state, BaseBranch: wt.BaseBranch, Fence: Fence(wt), KeepFiles: keep}
		if state == worktreereclaim.StateActive && wt.CleanupMetadata != nil {
			// An unarchive that could not reach the machine left a fence to retire.
			w.Retire = wt.CleanupMetadata.RetireFence
		}
		if state == worktreereclaim.StateArchived && wt.CleanupMetadata.Marked() {
			// Reclaimed under a mark: removed only while its tombstone stands.
			w.ReclaimMark = wt.CleanupMetadata.ReclaimMarkID
		}
		// A user who chose "Keep everything" keeps their workspaces visible too.
		// eligible is a live row the sweep may ask more of than a lock.
		eligible := state == worktreereclaim.StateActive && s.auto != nil && w.Retire == "" && !keep && wt.DeletedAt == nil
		// When whole-idle retirement is configured, exclusions and failed
		// lookups are terminal for this pass: never enable legacy probing.
		w.ProbeIdle = eligible && s.shed == nil
		if state == worktreereclaim.StateActive && w.Retire == "" && shed[wt.ID] {
			w.ProbeRecoverableAfterSeconds = int64(s.recoverableAfter(wt) / time.Second)
			// Do not fall back to the older directory-mtime-only idle predicate
			// if complete cache/activity/recoverability proof refuses this row.
			w.ProbeIdle = false
		}
		// Only a row whose chat runs were read (and found idle) is asked.
		_, read := running[wt.ID]
		w.ProbeLanded = eligible && s.reclaimsLanded() && !wt.IsMain && read && !running[wt.ID]
		// Shed the regenerable output of a kept row: a live one no chat is
		// running in, or an archived one (the daemon sheds only those held
		// for their work).
		if s.sheds() && !keep && w.Retire == "" && !wt.IsMain && (state == worktreereclaim.StateArchived || (read && !running[wt.ID])) {
			w.ShedAfterSeconds = int64(s.shedQuietFor(wt) / time.Second)
		}
		// Whole-worktree retirement follows row-locked archival. Never permit
		// the landed probe to delete subsets from a still-live workspace.
		w.ShedLanded = false
		if noCheckout {
			// Locked as reliant's, and nothing more: every probe can end
			// in a removal, which needs the repository.
			w.ProbeIdle, w.ProbeLanded, w.ShedAfterSeconds, w.ProbeRecoverableAfterSeconds = false, false, 0, 0
		}
		repos, _ := reposOf(wt.ProjectID)
		for _, repo := range repos {
			repoPath := ""
			if !noCheckout {
				repoPath = filepath.Join(c.ProjectPath, repo.RelativePath)
			}
			w.Checkouts = append(w.Checkouts, worktreereclaim.Checkout{
				RepoPath:   repoPath,
				Rel:        filepath.ToSlash(repo.RelativePath),
				BaseBranch: wt.BaseBranches[repo.ID],
			})
		}
		req.Worktrees = append(req.Worktrees, w)
	}
	return req, holds
}

// runActivity names the live rows of a batch a chat run is going in. A
// failed lookup names them all: a row whose chats cannot be read is treated
// as in use, so it is locked and nothing more.
func (s *Sweeper) runActivity(ctx context.Context, batch []*core.ReclaimCandidate) map[string]bool {
	if !s.reclaimsLanded() && !s.sheds() {
		return nil
	}
	var ids []string
	for _, c := range batch {
		if c.Worktree.DeletedAt == nil {
			ids = append(ids, c.Worktree.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	running := make(map[string]bool, len(ids))
	acts, err := s.auto.store.WorktreeRunActivities(ctx, ids)
	if err != nil {
		logging.WarnContext(ctx, "[WorktreeSweep] could not read chat runs; not probing landed worktrees", "error", err)
	}
	for _, id := range ids {
		running[id] = err != nil || acts[id].Running
	}
	return running
}

// occupied is what one unarchived row has on disk: its directory and the
// checkout its project puts under it for each repo. complete is false when the
// repos could not be listed, so the checkouts are unknown.
type occupied struct {
	id, path string
	dirs     []string
	complete bool
}

func occupiedBy(live []core.WorktreePath, reposOf func(projectID string) ([]*core.Repo, bool)) []occupied {
	out := make([]occupied, 0, len(live))
	for _, l := range live {
		o := occupied{id: l.ID, path: filepath.Clean(l.Path)}
		o.dirs = append(o.dirs, o.path)
		repos, ok := reposOf(l.ProjectID)
		o.complete = ok
		for _, repo := range repos {
			if d := filepath.Join(o.path, repo.RelativePath); d != o.path {
				o.dirs = append(o.dirs, d)
			}
		}
		out = append(out, o)
	}
	return out
}

// sharedWithLive reports whether removing this archived row's directory would
// remove some OTHER unarchived row's directory or checkout: one of them is at
// or under it. It says why, in words for the Inbox.
//
// A live row whose directory merely CONTAINS this one does not keep it: the
// archived worktree is its own checkout, and removing it leaves the live row's
// checkouts alone. (A project rooted at a home directory contains every
// worktree on the machine; letting it shield them kept every archived
// directory forever.) Only when a live row's repos could not be listed, so its
// checkouts are unknown, does containment count, failing closed.
func sharedWithLive(wt *core.Worktree, live []occupied) (string, bool) {
	mine := filepath.Clean(wt.Path)
	for _, l := range live {
		if l.id == wt.ID {
			continue
		}
		for _, d := range l.dirs {
			switch {
			case d == mine && d == l.path:
				return "an open workspace uses the same directory: " + l.path, true
			case d == mine:
				return "it is a checkout of the open workspace at " + l.path, true
			case pathUnder(d, mine):
				return "the open workspace at " + l.path + " has a checkout inside it: " + d, true
			}
		}
		if !l.complete && pathUnder(mine, l.path) {
			return "it is inside the open workspace at " + l.path + ", whose checkouts could not be listed", true
		}
	}
	return "", false
}

// pathUnder reports whether p lies strictly beneath dir.
func pathUnder(p, dir string) bool {
	return strings.HasPrefix(p, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}

func (s *Sweeper) send(ctx context.Context, t target, cmd string, timeoutMs int32, req worktreereclaim.Request) (*worktreereclaim.Response, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	raw, err := s.sender.SendDaemonCommandToDaemon(ctx, t.userID, t.daemonID, cmd, payload, timeoutMs)
	if err != nil {
		return nil, err
	}
	var resp worktreereclaim.Response
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("decode %s response: %w", cmd, err)
	}
	return &resp, nil
}

// apply records one worktree's outcome. It re-reads the row and merges into
// whatever metadata is stored NOW, so it never overwrites a concurrent update
// and never records an outcome against a row that is no longer archived.
func (s *Sweeper) apply(ctx context.Context, userID, daemonID string, seen *core.Worktree, projectPath string, r worktreereclaim.Result, forced bool) {
	// The find describe sends for an archived row with no machine on record,
	// told apart before anything below can record an owner.
	find := seen.DaemonID == nil && seen.DeletedAt != nil
	switch r.Outcome {
	case worktreereclaim.OutcomeForeign:
		if find {
			// Outside this machine's worktree root: it can never claim the
			// folder, which for the find is the same as not having it.
			s.recordAbsent(ctx, seen, daemonID)
		}
		return
	case worktreereclaim.OutcomeDeferred:
		// Never reached: ask again next pass. Reached and stopped by the
		// daemon's deadline: back off like any other non-answer, so one tree
		// that is too slow to check does not take the front of every pass.
		if r.Detail == worktreereclaim.DetailTimedOut {
			s.recordTransient(ctx, seen, "timeout", nil)
		}
		return
	case worktreereclaim.OutcomeError:
		if r.Error != "" {
			logging.WarnContext(ctx, "[WorktreeSweep] daemon could not settle worktree", "worktreeID", seen.ID, "error", r.Error)
		}
		// Recorded as a hold, so the Inbox shows it and it backs off; it used to
		// be dropped, which left the row due at the front of every pass.
		r = worktreereclaim.Result{ID: r.ID, Outcome: worktreereclaim.OutcomeHeld, Reason: worktreereclaim.ReasonError, Detail: r.Error, SnapshotRefs: r.SnapshotRefs}
		if seen.DeletedAt == nil {
			s.recordTransient(ctx, seen, "error", nil)
			return
		}
	}
	wt, err := s.store.GetWorktree(ctx, seen.ID)
	if err != nil || wt == nil {
		return
	}
	// The daemon found this checkout on its own disk, which is the proof of
	// ownership an unattributed row never had. Recording it also moves the
	// workspace's chats pinned elsewhere onto it (store.AdoptWorktreeDaemon),
	// so only an outcome that found the checkout counts (foundCheckout).
	if wt.DaemonID == nil && foundCheckout(r) {
		if recorded, err := s.store.AdoptWorktreeDaemon(ctx, wt.ID, daemonID); err != nil {
			logging.WarnContext(ctx, "[WorktreeSweep] could not record worktree owner", "worktreeID", wt.ID, "error", err)
		} else if recorded != "" {
			// The persisted owner, which another resolver may have set first.
			wt.DaemonID = &recorded
		}
	}
	if find {
		// Its answer is only whether this machine has the folder.
		// Never recorded as the row's outcome. A row this machine just
		// claimed is due again at once, to be settled through its checkout.
		if wt.DaemonID != nil {
			s.mergeMetaIf(ctx, wt, func(m *core.CleanupMetadata, archived bool) bool {
				if !archived || m.HeldReason != string(worktreereclaim.ReasonNoMachine) {
					return false
				}
				m.HeldReason, m.HeldDetail, m.CheckedAt, m.Rechecks, m.Transient = "", "", nil, 0, ""
				m.AbsentOn = nil
				return true
			})
		} else if r.Outcome == worktreereclaim.OutcomeGone {
			s.recordAbsent(ctx, wt, daemonID)
		}
		return
	}
	if wt.DeletedAt == nil {
		if foundCheckout(r) {
			s.forgetAbsent(ctx, wt)
		}
		// Before anything decides on the row's quiet: the daemon saw it used.
		useRecorded := s.noteUse(ctx, wt, r.LastUse)
		if r.Outcome == worktreereclaim.OutcomeProbeInconclusive {
			// Locked, but whether it is finished is unknown. LockedAt is not
			// stamped (that is a 24h silence) and the row is not marked
			// checked-and-found-busy: it waits the short transient back-off.
			s.recordTransient(ctx, wt, "probe_inconclusive", nil)
			return
		}
		if r.Outcome == worktreereclaim.OutcomeLocked || r.Outcome == worktreereclaim.OutcomeIdleDone {
			s.noteNotReclaimable(ctx, wt, r.NotReclaimable)
			s.mergeMeta(ctx, wt, func(m *core.CleanupMetadata) {
				now := s.now().UTC()
				m.LockedAt, m.CheckedAt, m.RetireFence = &now, &now, ""
				m.Transient, m.Rechecks = "", 0
				m.NotReclaimable = r.NotReclaimable
				switch {
				case r.Landed && m.LandedAt == nil:
					m.LandedAt = &now
				case !r.Landed && r.Outcome == worktreereclaim.OutcomeLocked && s.reclaimsLanded():
					m.LandedAt = nil // asked, and there is work that has not landed
				}
				if r.StrippedBytes > 0 || len(r.Stripped) > 0 {
					m.StrippedBytes += r.StrippedBytes
					m.StrippedPaths = union(m.StrippedPaths, r.Stripped)
					if len(m.StrippedPaths) > maxStrippedPaths {
						m.StrippedPaths = m.StrippedPaths[:maxStrippedPaths]
					}
				}
			})
		}
		if r.StrippedBytes > 0 || len(r.Stripped) > 0 {
			logging.InfoContext(ctx, "[WorktreeSweep] shed regenerable files from a live worktree",
				"worktreeID", wt.ID, "bytes", r.StrippedBytes, "paths", r.Stripped)
		}
		switch {
		case !useRecorded:
			// Use the row does not show yet: never archive on a quiet that
			// the daemon just contradicted.
		case s.marks != nil && (r.Landed || r.RecoverableIdle || wt.CleanupMetadata.Marked()):
			// Every automatic reclaim goes through a mark (mark.go).
			s.advanceMark(ctx, userID, daemonID, wt, projectPath, r)
		case r.Landed:
			s.reclaimLanded(ctx, userID, wt)
		case r.RecoverableIdle:
			s.archiveRecoverableIdle(ctx, userID, wt)
		case r.Outcome == worktreereclaim.OutcomeIdleDone && s.shed == nil:
			s.archiveFinished(ctx, userID, wt)
		}
		return // an unarchived row never records a removal
	}
	switch r.Outcome {
	case worktreereclaim.OutcomeRemoved, worktreereclaim.OutcomeGone:
		if r.Outcome == worktreereclaim.OutcomeGone && wt.DaemonID == nil {
			return
		}
		s.mergeMetaIf(ctx, wt, func(m *core.CleanupMetadata, archived bool) bool {
			if !archived {
				return false // restored while the answer was in flight: never record a removal
			}
			m.DirectoryDeleted = true
			m.Cleaning, m.CleaningBy, m.CleaningUntil = false, "", nil
			m.HeldReason, m.HeldDetail, m.SizeBytes, m.Rechecks, m.Transient = "", "", 0, 0, ""
			m.SnapshotRefs = union(m.SnapshotRefs, r.SnapshotRefs)
			return true
		})
		s.deleteBranchIfAsked(ctx, userID, daemonID, wt, projectPath)
	case worktreereclaim.OutcomeHeld:
		if r.Reason == worktreereclaim.ReasonRecentlyActive || r.Reason == worktreereclaim.ReasonStale {
			// Not a held worktree, so nothing for the Inbox, but the row waits
			// before it is asked again rather than staying due.
			s.recordTransient(ctx, wt, string(r.Reason), nil)
			return
		}
		s.recordHold(ctx, wt, r.Reason, r.Detail, r.SizeBytes, r.SnapshotRefs)
		s.recordStripped(ctx, wt, r)
	}
}

// noteNotReclaimable logs why the daemon found a live worktree it was asked
// to prove reclaimable neither landed nor recoverable, when that reason is
// new for the row (the stored one is wt's CleanupMetadata.NotReclaimable):
// one line per change, not one per pass. The server only asks a row no run
// is going in, so this is what holds a finished workspace on disk. Before it,
// every such answer was "locked" and nothing said why (2026-11-22: 37
// finished workspaces on one machine, blamed on their orchestrator chat).
func (s *Sweeper) noteNotReclaimable(ctx context.Context, wt *core.Worktree, why string) {
	prev := ""
	if wt.CleanupMetadata != nil {
		prev = wt.CleanupMetadata.NotReclaimable
	}
	if why == "" || why == prev {
		return
	}
	logging.InfoContext(ctx, "[WorktreeSweep] live worktree not reclaimable", "worktreeID", wt.ID, "name", wt.Name,
		"daemonID", ptrString(wt.DaemonID), "why", why)
}

// UseStore records the use a daemon saw of a live worktree.
// store.WorktreeExtStore satisfies it.
type UseStore interface {
	// NoteWorktreeUse raises the row's last_active to at (never past the
	// database's now, never lower).
	NoteWorktreeUse(ctx context.Context, id string, at time.Time) error
}

// WithUseStore makes the sweep record the use a daemon reports of a live
// worktree. Without it the use is not recorded.
func (s *Sweeper) WithUseStore(use UseStore) *Sweeper {
	s.use = use
	return s
}

// noteUse records the last use the daemon saw of a live worktree
// (Result.LastUse) as the row's last_active, which every quiet check reads
// (WorktreeRunActivities, ArchiveLandedWorktree): an agent working in it by
// path, with its chat bound elsewhere, is activity no row shows. A failure
// to record it fails closed: the row is not archived this pass.
func (s *Sweeper) noteUse(ctx context.Context, wt *core.Worktree, at *time.Time) bool {
	if at == nil || !at.After(wt.LastActive) {
		return true
	}
	if m := wt.CleanupMetadata; m.Marked() && m.ReclaimMarkUse != nil && !at.After(*m.ReclaimMarkUse) {
		// The stamp of the tombstone's own writes (mark.go): not use.
		return true
	}
	if s.use == nil {
		return true
	}
	if err := s.use.NoteWorktreeUse(ctx, wt.ID, *at); err != nil {
		logging.WarnContext(ctx, "[WorktreeSweep] could not record worktree use", "worktreeID", wt.ID, "error", err)
		return false
	}
	return true
}

// recordAbsent records that daemonID, asked about an archived row with no
// machine on record, does not have its folder. Once every connected machine
// has said so, the Storage view offers to forget the row (Forget): a hold
// nothing connected can ever settle otherwise stays forever. Nothing else
// about the row changes, its back-off included.
func (s *Sweeper) recordAbsent(ctx context.Context, wt *core.Worktree, daemonID string) {
	if daemonID == "" {
		return
	}
	err := s.store.MergeWorktreeCleanupMetadata(ctx, wt.ID, func(m *core.CleanupMetadata, archived bool) bool {
		if !archived || slices.Contains(m.AbsentOn, daemonID) {
			return false
		}
		m.AbsentOn = append(m.AbsentOn, daemonID)
		return true
	})
	if err != nil {
		logging.WarnContext(ctx, "[WorktreeSweep] could not record a machine without the folder", "worktreeID", wt.ID, "error", err)
	}
}

// recordHold records why an archived row's directory was kept, and backs off
// re-checking it while the reason stays the same.
func (s *Sweeper) recordHold(ctx context.Context, wt *core.Worktree, reason worktreereclaim.HeldReason, detail string, size int64, refs []string) {
	s.mergeMetaIf(ctx, wt, func(m *core.CleanupMetadata, archived bool) bool {
		if !archived {
			return false
		}
		if m.HeldReason == string(reason) && m.HeldDetail == detail {
			m.Rechecks++
		} else {
			m.Rechecks = 0
		}
		m.HeldReason, m.HeldDetail, m.Transient = string(reason), detail, ""
		m.Cleaning, m.CleaningBy, m.CleaningUntil = false, "", nil
		if size > 0 {
			m.SizeBytes = size
		}
		m.SnapshotRefs = union(m.SnapshotRefs, refs)
		now := s.now().UTC()
		m.CheckedAt = &now
		return true
	})
}

// archiveFinished archives an active worktree its daemon reports finished, so
// the same fenced two-phase removal that handles every archived row reaches
// it. The daemon has already checked the files; the server checks that no
// chat still uses it. In dry-run mode it only counts and logs.
func (s *Sweeper) archiveFinished(ctx context.Context, userID string, wt *core.Worktree) {
	if s.shed != nil {
		return
	} // whole-idle mode has only its row-locked provenance path
	s.idleDone.Add(1)
	a := s.auto
	reason := ""
	switch {
	case a == nil:
		reason = "auto-archive disabled"
	case wt.IsMain:
		reason = "main checkout"
	case wt.DeletedAt != nil:
		reason = "already archived"
	case s.keep != nil && s.keep.KeepFiles(ctx, userID):
		reason = "keep files enabled"
	}
	if reason != "" {
		logging.DebugContext(ctx, "[WorktreeSweep] skipped auto-archive", "worktreeID", wt.ID, "reason", reason)
		return
	}
	chatID, err := a.store.GetLiveChatIDForWorktree(ctx, wt.ID)
	if err != nil {
		s.archiveErrors.Add(1)
		logging.WarnContext(ctx, "[WorktreeSweep] could not check bound chat", "worktreeID", wt.ID, "error", err)
		return
	}
	if chatID != "" {
		s.blockedByChat.Add(1)
		logging.DebugContext(ctx, "[WorktreeSweep] skipped auto-archive", "worktreeID", wt.ID, "reason", "bound to live chat", "chatID", chatID)
		return
	}
	// A sub-agent spawned into the worktree binds its thread, not a chat:
	// while its run is live it is still working there (owner, 2026-11-27).
	run, err := a.store.GetLiveBoundThreadRunForWorktree(ctx, wt.ID)
	if err != nil {
		s.archiveErrors.Add(1)
		logging.WarnContext(ctx, "[WorktreeSweep] could not check bound sub-agents", "worktreeID", wt.ID, "error", err)
		return
	}
	if run != nil {
		s.blockedByChat.Add(1)
		logging.DebugContext(ctx, "[WorktreeSweep] skipped auto-archive", "worktreeID", wt.ID, "reason", "bound to live sub-agent run", "threadID", run.ThreadID, "workflowID", run.WorkflowID)
		return
	}
	s.candidates.Add(1)
	if a.mode != AutoArchiveOn {
		logging.InfoContext(ctx, "[WorktreeSweep] would auto-archive finished worktree", "worktreeID", wt.ID, "name", wt.Name, "path", wt.Path)
		return
	}
	if err := a.store.ArchiveWorktree(ctx, wt.ID); err != nil {
		s.archiveErrors.Add(1)
		logging.WarnContext(ctx, "[WorktreeSweep] could not auto-archive worktree", "worktreeID", wt.ID, "error", err)
		return
	}
	s.archived.Add(1)
	logging.InfoContext(ctx, "[WorktreeSweep] auto-archived finished worktree", "worktreeID", wt.ID, "name", wt.Name)
	if a.notify != nil {
		a.notify(ctx, userID, wt.ProjectID, wt.ID)
	}
}

// archiveRecoverableIdle rechecks activity under the worktree row lock. The
// daemon proof is read-only: archival authorizes the existing fenced, bounded
// whole-worktree remover, and tools positively retire that fence on revival.
func (s *Sweeper) archiveRecoverableIdle(ctx context.Context, userID string, wt *core.Worktree) {
	if s.shed == nil || wt.IsMain || wt.DeletedAt != nil || s.keep != nil && s.keep.KeepFiles(ctx, userID) {
		return
	}
	if s.auto == nil || s.auto.mode != AutoArchiveOn {
		return
	}
	archived, err := s.shed.store.ArchiveRecoverableIdleWorktree(ctx, wt.ID, s.now().Add(-s.recoverableAfter(wt)))
	if err != nil {
		logging.WarnContext(ctx, "[WorktreeSweep] could not retire idle recoverable worktree", "worktreeID", wt.ID, "error", err)
		return
	}
	if archived && s.auto.notify != nil {
		s.auto.notify(ctx, userID, wt.ProjectID, wt.ID)
	}
}

// reclaimLanded archives a live worktree whose daemon reports its work
// landed, once its chats have been quiet for landedIdle, so the fenced
// two-phase removal frees its checkout. Unlike archiveFinished it does not
// wait for every chat bound to it to be archived (an agent's chat never is):
// the chats stay live, and the first tool batch one of them runs revives the
// worktree from its branch (ReviveArchivedWorktree, worktree.ensure). The
// quiet and no-run checks are made under the row's lock, against the lock
// chat and run admission take. In dry-run mode it only counts and logs.
func (s *Sweeper) reclaimLanded(ctx context.Context, userID string, wt *core.Worktree) {
	a := s.auto
	if !s.reclaimsLanded() || wt.IsMain || wt.DeletedAt != nil || (s.keep != nil && s.keep.KeepFiles(ctx, userID)) {
		return
	}
	s.landed.Add(1)
	if a.mode != AutoArchiveOn {
		logging.InfoContext(ctx, "[WorktreeSweep] would reclaim landed worktree", "worktreeID", wt.ID, "name", wt.Name, "path", wt.Path)
		return
	}
	archived, err := a.store.ArchiveLandedWorktree(ctx, wt.ID, s.now().Add(-s.landedIdleFor(wt)))
	if err != nil {
		s.archiveErrors.Add(1)
		logging.WarnContext(ctx, "[WorktreeSweep] could not archive landed worktree", "worktreeID", wt.ID, "error", err)
		return
	}
	if !archived {
		logging.DebugContext(ctx, "[WorktreeSweep] landed worktree not quiet yet", "worktreeID", wt.ID)
		return
	}
	s.landedArchived.Add(1)
	logging.InfoContext(ctx, "[WorktreeSweep] archived landed worktree", "worktreeID", wt.ID, "name", wt.Name, "idle", a.landedIdle.String())
	if a.notify != nil {
		a.notify(ctx, userID, wt.ProjectID, wt.ID)
	}
}

// maxStrippedPaths bounds the stripped paths a row remembers.
const maxStrippedPaths = 20

// recordStripped adds what the daemon shed from a held directory to the row.
func (s *Sweeper) recordStripped(ctx context.Context, wt *core.Worktree, r worktreereclaim.Result) {
	if r.StrippedBytes == 0 && len(r.Stripped) == 0 {
		return
	}
	s.mergeMetaIf(ctx, wt, func(m *core.CleanupMetadata, archived bool) bool {
		if !archived {
			return false
		}
		m.StrippedBytes += r.StrippedBytes
		m.StrippedPaths = union(m.StrippedPaths, r.Stripped)
		if len(m.StrippedPaths) > maxStrippedPaths {
			m.StrippedPaths = m.StrippedPaths[:maxStrippedPaths]
		}
		return true
	})
}

// deleteBranchIfAsked deletes the worktree's branch once its directory is gone,
// when the user asked for that. It runs here, after removal, because git
// refuses to delete a branch that is still checked out.
func (s *Sweeper) deleteBranchIfAsked(ctx context.Context, userID, daemonID string, wt *core.Worktree, projectPath string) {
	cur, err := s.store.GetWorktree(ctx, wt.ID)
	if err != nil || cur == nil || cur.CleanupMetadata == nil || !cur.CleanupMetadata.DeleteBranch || cur.CleanupMetadata.BranchDeleted || cur.Branch == "" || projectPath == "" {
		return
	}
	payload, _ := json.Marshal(map[string]string{"project_path": projectPath, "branch": cur.Branch})
	raw, err := s.sender.SendDaemonCommandToDaemon(ctx, userID, daemonID, "worktree.delete_branch", payload, reconcileTimeoutMs)
	if err != nil {
		logging.WarnContext(ctx, "[WorktreeSweep] could not delete branch", "worktreeID", wt.ID, "error", err)
		return
	}
	var resp struct {
		Deleted bool `json:"deleted"`
	}
	if json.Unmarshal(raw, &resp) == nil && resp.Deleted {
		s.mergeMeta(ctx, wt, func(m *core.CleanupMetadata) { m.BranchDeleted, m.DeleteBranch = true, false })
	}
}

// mergeMeta applies fn to the CURRENT stored metadata under a row lock, so
// settle, sweep and clean-up running on different replicas never lose each
// other's updates.
func (s *Sweeper) mergeMeta(ctx context.Context, wt *core.Worktree, fn func(*core.CleanupMetadata)) {
	s.mergeMetaIf(ctx, wt, func(m *core.CleanupMetadata, _ bool) bool { fn(m); return true })
}

func (s *Sweeper) mergeMetaIf(ctx context.Context, wt *core.Worktree, fn func(*core.CleanupMetadata, bool) bool) {
	err := s.store.MergeWorktreeCleanupMetadata(ctx, wt.ID, func(m *core.CleanupMetadata, archived bool) bool {
		if !fn(m, archived) {
			return false
		}
		if m.CheckedAt == nil {
			now := s.now().UTC()
			m.CheckedAt = &now
		}
		return true
	})
	if err != nil {
		logging.WarnContext(ctx, "[WorktreeSweep] could not record cleanup state", "worktreeID", wt.ID, "error", err)
	}
}

func union(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range append(append([]string(nil), a...), b...) {
		if x != "" && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// foundCheckout reports whether a reclaim result proves the daemon found the
// worktree's checkout on its disk. "gone" (no directory), "foreign" (not under
// this machine's worktree root; the server must conclude nothing), "deferred"
// (never reached) and a failed pass prove nothing.
func foundCheckout(r worktreereclaim.Result) bool {
	switch r.Outcome {
	case worktreereclaim.OutcomeGone, worktreereclaim.OutcomeForeign, worktreereclaim.OutcomeDeferred, worktreereclaim.OutcomeError:
		return false
	case worktreereclaim.OutcomeHeld:
		return r.Reason != worktreereclaim.ReasonError
	}
	return true
}

// logBatch logs one line per reconcile batch: how many rows came back with
// each outcome and held reason, how many were landed or recoverable, and
// what was shed. Without it a sweep that settled nothing looked the same as
// one that settled everything (2026-10-30: 291 reconciles, no outcomes).
// Of the live rows, in_run counts those a run is going in (only locked, never
// asked whether they are reclaimable) and not_reclaimable those the daemon
// was asked about and refused, which noteNotReclaimable names one by one.
func logBatch(ctx context.Context, t target, results []worktreereclaim.Result, running map[string]bool) {
	outcomes := map[string]int{}
	held := map[string]int{}
	var landed, recoverable, shed, inRun, notReclaimable int
	for _, r := range running {
		if r {
			inRun++
		}
	}
	var shedBytes, keptBytes int64
	for _, r := range results {
		outcomes[string(r.Outcome)]++
		if r.Outcome == worktreereclaim.OutcomeHeld {
			held[string(r.Reason)]++
			if r.Reason == worktreereclaim.ReasonKept {
				keptBytes += r.SizeBytes
			}
		}
		if r.Landed {
			landed++
		}
		if r.RecoverableIdle {
			recoverable++
		}
		if r.NotReclaimable != "" {
			notReclaimable++
		}
		if r.StrippedBytes > 0 {
			shed++
			shedBytes += r.StrippedBytes
		}
	}
	logging.InfoContext(ctx, "[WorktreeSweep] reconcile batch", "daemonID", t.daemonID, "rows", len(results),
		"outcomes", outcomes, "held", held, "landed", landed, "recoverable_idle", recoverable,
		"in_run", inRun, "not_reclaimable", notReclaimable,
		"shed_rows", shed, "shed_bytes", shedBytes)
	if keptBytes > 0 {
		// Safe to remove, and held only by the user's archive setting: on
		// 2026-11-13 ~104 GiB of a 629 GB machine sat in such rows and
		// nothing named the setting as the cause (reliant#2762).
		logging.InfoContext(ctx, "[WorktreeSweep] archived worktrees kept by archive setting", "daemonID", t.daemonID,
			"setting", "worktree.archive_cleanup_mode=always_keep", "rows", held[string(worktreereclaim.ReasonKept)], "bytes", keptBytes,
			"fix", `set "When you archive a workspace" to "Clean up automatically" in Settings → Workspaces → Cleanup settings`)
	}
}

// ptrString is *p, or "" for nil.
func ptrString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// sharedRows is the sweep's reads that only the shared row reads answer, and
// the database handle NewStores builds the repos role over.
type sharedRows interface {
	orm.Context
	ListAttachedDaemonIDsForUser(ctx context.Context, userID string, staleThreshold time.Duration) ([]string, error)
	ListDaemonStorageState(ctx context.Context, userID string) (map[string]string, error)
}

// Stores is the sweep's Store (and StorageStore): the worktree rows through
// store.WorktreeExtStore, a project's repos through store.RepoExtStore, and
// the reads other areas share through rowreads.
type Stores struct {
	sharedRows
	store.WorktreeExtStore
	repos store.RepoExtStore
}

// NewStores joins the shared row reads with the worktree rows and the repos
// role over the shared reads' database handle.
func NewStores(shared sharedRows, rows store.WorktreeExtStore) Stores {
	return Stores{sharedRows: shared, WorktreeExtStore: rows, repos: store.NewRepoExtStore(shared)}
}

// UpdateWorktreeCleanupMetadata replaces a worktree's cleanup metadata (nil
// clears it; store.SetWorktreeCleanupMetadata).
func (s Stores) UpdateWorktreeCleanupMetadata(ctx context.Context, id string, metadata *core.CleanupMetadata) error {
	if id == "" {
		return fmt.Errorf("worktree ID cannot be empty")
	}
	return store.SetWorktreeCleanupMetadata(ctx, s.sharedRows, id, metadata)
}

// ListReposByProject is the project's nested repos (store.RepoExtStore).
func (s Stores) ListReposByProject(ctx context.Context, projectID string) ([]*core.Repo, error) {
	return s.repos.ListReposByProject(ctx, projectID)
}
