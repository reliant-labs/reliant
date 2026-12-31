// Copyright (c) 2025 Reliant Labs
package threads

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/store"
)

const randomHistoryTrees = 100

type randomThread struct {
	*chainThread
	// windows are the thread's windows, oldest first, with their messages.
	windows []string
	said    map[string][]string
	depth   int
}

type randomTree struct {
	*chainCase
	rng     *rand.Rand
	chats   []string
	threads []*randomThread
	files   map[string]string // file id -> where it was written
	owned   map[string]string // file id -> the user it is recorded for
	wrote   map[string]string // file id -> the chat that wrote it
	log     []string
}

func (r *randomTree) note(format string, args ...any) {
	r.log = append(r.log, fmt.Sprintf(format, args...))
}

func (r *randomTree) name(th *randomThread) string {
	return fmt.Sprintf("t%d(c%d)", slices.Index(r.threads, th), slices.Index(r.chats, th.chat))
}

func (r *randomTree) add(th *chainThread, depth int) *randomThread {
	thread := &randomThread{chainThread: th, windows: []string{th.cw}, said: map[string][]string{}, depth: depth}
	r.threads = append(r.threads, thread)
	return thread
}

func (r *randomTree) pick() *randomThread { return r.threads[r.rng.IntN(len(r.threads))] }

func (r *randomTree) speak() {
	th := r.pick()
	var files []string
	if r.rng.IntN(5) > 0 {
		var file string
		if r.rng.IntN(2) == 0 {
			file = r.file()
			r.owned[file] = testChatOwner
		} else {
			file = r.ownerless()
		}
		files = []string{file}
		r.wrote[file] = th.chat
		r.files[file] = fmt.Sprintf("%s w%d m%d", r.name(th), len(th.windows)-1, len(th.said[th.cw]))
	}
	th.said[th.cw] = append(th.said[th.cw], r.say(th.chainThread, files...))
}

func (r *randomTree) branch() {
	from := r.pick()
	if from.depth >= 4 {
		return
	}
	window := len(from.windows) - 1
	if r.rng.IntN(3) == 0 {
		window = r.rng.IntN(len(from.windows))
	}
	cw := from.windows[window]

	at, atNote := "", "nothing"
	switch said := from.said[cw]; {
	case r.rng.IntN(20) == 0:
		// A fork message outside the window forked from.
		other := r.pick()
		if msgs := other.said[other.windows[r.rng.IntN(len(other.windows))]]; len(msgs) > 0 {
			i := r.rng.IntN(len(msgs))
			at, atNote = msgs[i], fmt.Sprintf("a message of %s", r.name(other))
		}
	case len(said) > 0 && r.rng.IntN(8) > 0:
		i := r.rng.IntN(len(said))
		at, atNote = said[i], fmt.Sprintf("m%d", i)
	}

	chat, parentThread := from.chat, from.id
	switch n := r.rng.IntN(10); {
	case n < 3: // a sub-agent of the same chat
	case n < 6 && len(r.chats) < 4:
		chat = r.chat()
		r.chats = append(r.chats, chat)
	default:
		chat = r.chats[r.rng.IntN(len(r.chats))]
	}
	if r.rng.IntN(12) == 0 {
		// A parent window linked without a matching thread.
		var own []string
		for _, th := range r.threads {
			if th.chat == chat {
				own = append(own, th.id)
			}
		}
		if len(own) > 0 {
			parentThread = own[r.rng.IntN(len(own))]
		}
	}
	to := r.add(r.forkFrom(chat, parentThread, cw, at), from.depth+1)
	r.note("%s forks %s w%d at %s (parent thread matches: %t)", r.name(to), r.name(from), window, atNote, parentThread == from.id)
}

func (r *randomTree) summarize() {
	th := r.pick()
	if len(th.said[th.cw]) == 0 || len(th.windows) >= 3 {
		return
	}
	r.compactThread(th.chainThread)
	th.windows = append(th.windows, th.cw)
	if r.rng.IntN(12) == 0 {
		r.exec("UPDATE context_windows SET compaction_summary_message_id = NULL WHERE id = ?", th.cw)
		r.note("%s compacts, not yet linked", r.name(th))
		return
	}
	r.note("%s compacts", r.name(th))
}

// owners gives the chats their end users and, rarely, another user or none.
func (r *randomTree) owners() {
	users := []string{r.endUser(), r.endUser()}
	mixed := r.rng.IntN(3) == 0
	all := ""
	if r.rng.IntN(3) == 0 {
		all = users[0]
	}
	for i, chat := range r.chats {
		endUser := all
		if mixed && r.rng.IntN(2) == 0 {
			endUser = []string{"", users[0], users[1]}[r.rng.IntN(3)]
		}
		if endUser != "" {
			r.setEndUser(chat, endUser)
			r.note("c%d has end user %d", i, slices.Index(users, endUser))
		}
		if r.rng.IntN(25) == 0 {
			user := []string{"", "someone-else"}[r.rng.IntN(2)]
			r.setUser(chat, user)
			r.note("c%d has user %q", i, user)
		}
	}
}

// sever rewrites the stored windows into what a chat may read: every link
// authz.SameChatOwner refuses is cut, so no walk meets a refusal.
func (r *randomTree) sever() {
	ctx := context.Background()
	var links []struct {
		ID         string
		Chat       string
		ParentChat string
	}
	require.NoError(r.t, r.repo.ORM().Bun().NewRaw(`
SELECT cw.id, t.chat_id AS chat, pt.chat_id AS parent_chat
FROM context_windows cw
JOIN threads t ON t.id = cw.thread_id
JOIN context_windows p ON p.id = cw.parent_context_window_id
JOIN threads pt ON pt.id = p.thread_id
WHERE t.chat_id IN (?, ?, ?, ?) AND t.chat_id <> pt.chat_id`, r.chatAt(0), r.chatAt(1), r.chatAt(2), r.chatAt(3)).Scan(ctx, &links))
	for _, link := range links {
		chat, err := r.svc.repo.GetChat(ctx, link.Chat)
		require.NoError(r.t, err)
		parent, err := r.svc.repo.GetChat(ctx, link.ParentChat)
		require.NoError(r.t, err)
		if !authz.SameChatOwner(chat, parent) {
			r.exec("UPDATE context_windows SET parent_context_window_id = NULL, fork_at_message_id = NULL WHERE id = ?", link.ID)
		}
	}
}

func (r *randomTree) chatAt(i int) string {
	if i < len(r.chats) {
		return r.chats[i]
	}
	return ""
}

func (r *randomTree) queried(chat string) map[string]bool {
	ids := make([]string, 0, len(r.files))
	for id := range r.files {
		ids = append(ids, id)
	}
	usable, err := store.GetAttachmentsForChat(context.Background(), r.repo.ORM(), chat, ids)
	require.NoError(r.t, err)
	held := map[string]bool{}
	for id := range usable {
		held[id] = true
	}
	return held
}

type randomStats struct {
	chats, equal, refused, beyondRefused, beyondUnlinked, theirs, held, notHeld int
}

// compare builds the seed's tree and, for each of its chats, compares the
// query's answer with the walk of every thread of the chat. It reports the
// files they differ on.
//
// The query is meant to answer exactly: the files of the chat's own messages,
// plus what the walk shows once every refused link is cut, less the files
// recorded for another user. That differs from the walk as stored in three
// ways, each on purpose:
//   - a refused link fails the walk whole, while the chat's own messages, and
//     those inherited before that link, are still the chat's;
//   - a compaction window whose summary is not linked yet is walked as a fork
//     at nothing, which hides the thread's own earlier windows, still the
//     chat's;
//   - the query never gives a chat a file recorded for another user.
func (r *randomTree) compare(stats *randomStats) []string {
	for range 2 + r.rng.IntN(2) {
		chat := r.chat()
		r.chats = append(r.chats, chat)
		r.add(r.thread(chat), 0)
	}
	for range 3 {
		r.speak()
	}
	for range 14 + r.rng.IntN(20) {
		switch n := r.rng.IntN(10); {
		case n < 5:
			r.speak()
		case n < 8:
			r.branch()
		default:
			r.summarize()
		}
	}
	r.owners()

	got := make([]map[string]bool, len(r.chats))
	walked := make([]map[string]bool, len(r.chats))
	refused := make([]bool, len(r.chats))
	for i, chat := range r.chats {
		got[i] = r.queried(chat)
		walked[i], refused[i] = r.walkAll(chat)
	}
	r.sever()

	var differs []string
	for i, chat := range r.chats {
		cut, stillRefused := r.walkAll(chat)
		require.False(r.t, stillRefused, "every refused link was cut")
		owner, err := r.svc.repo.GetChat(context.Background(), chat)
		require.NoError(r.t, err)

		stats.chats++
		if refused[i] {
			stats.refused++
		}
		beyond := false
		for file, where := range r.files {
			want := cut[file] || r.wrote[file] == chat
			if r.owned[file] != "" && r.owned[file] != owner.UserID {
				if want {
					stats.theirs++
				}
				want = false
			}
			g := got[i][file]
			if g {
				stats.held++
			} else {
				stats.notHeld++
			}
			switch {
			case g && !want:
				differs = append(differs, fmt.Sprintf("c%d: the query allows what it should refuse: written at %s", i, where))
			case !g && want:
				differs = append(differs, fmt.Sprintf("c%d: the query refuses what it should allow: written at %s", i, where))
			case g && !walked[i][file]:
				beyond = true
			}
		}
		switch {
		case beyond && refused[i]:
			stats.beyondRefused++
		case beyond:
			stats.beyondUnlinked++
		case !refused[i]:
			stats.equal++
		}
	}
	slices.Sort(differs)
	return differs
}

// Random small trees of forks and compactions: the query that answers which
// files a chat holds agrees with the message walk. A failure prints its seed;
// ATTACHMENT_TREE_SEED runs that one alone.
func TestAttachments_HistoryQueryAgreesWithTheWalkOverRandomTrees(t *testing.T) {
	t.Parallel()
	testkit.Slow(t, "DB-backed: builds hundreds of random chat trees in pgtest's Postgres")

	first, last := 1, randomHistoryTrees
	if v := os.Getenv("ATTACHMENT_TREE_SEED"); v != "" {
		seed, err := strconv.Atoi(v)
		require.NoError(t, err)
		first, last = seed, seed
	}

	h := newTestHelper(t)
	defer h.Close()

	var stats randomStats
	failed, smallest, smallestSeed := 0, "", 0
	for seed := first; seed <= last; seed++ {
		r := &randomTree{
			chainCase: &chainCase{testHelper: h, ordinals: map[string]int64{}},
			rng:       rand.New(rand.NewPCG(uint64(seed), 1)),
			files:     map[string]string{},
			owned:     map[string]string{},
			wrote:     map[string]string{},
		}
		differs := r.compare(&stats)
		if len(differs) == 0 {
			continue
		}
		failed++
		report := fmt.Sprintf("%s\n--\n%s", strings.Join(r.log, "\n"), strings.Join(differs, "\n"))
		if smallest == "" || len(report) < len(smallest) {
			smallest, smallestSeed = report, seed
		}
		t.Logf("seed %d differs: %s", seed, differs[0])
	}
	t.Logf("trees=%d chats=%d chats_answered_as_the_walk=%d chats_with_a_refused_walk=%d more_than_a_refused_walk=%d more_than_a_walk_over_an_unlinked_compaction=%d shown_but_another_users=%d answers_allowed=%d answers_refused=%d",
		last-first+1, stats.chats, stats.equal, stats.refused, stats.beyondRefused, stats.beyondUnlinked, stats.theirs, stats.held, stats.notHeld)
	assert.Zerof(t, failed, "%d trees differ; the smallest is seed %d:\n%s", failed, smallestSeed, smallest)
}

// The query draws the line between owners where authz.SameChatOwner draws it.
func TestAttachments_HistoryQueryDrawsOwnersAsSameChatOwner(t *testing.T) {
	t.Parallel()
	testkit.Slow(t, "DB-backed: branches a chat in pgtest's Postgres")

	h := newTestHelper(t)
	defer h.Close()
	c := &chainCase{testHelper: h, ordinals: map[string]int64{}}
	ctx := context.Background()

	parent, file := c.main(), c.ownerless()
	branch := c.fork(c.chat(), parent, c.say(parent, file))
	users := []string{testChatOwner, "someone-else", ""}
	endUsers := []string{"", c.endUser(), c.endUser()}
	set := func(chat, user, endUser string) {
		c.exec("UPDATE chats SET user_id = ?, end_user_id = NULLIF(?, '') WHERE id = ?", user, endUser, chat)
	}
	agreed, same := 0, 0
	for pu, parentUser := range users {
		for pe, parentEndUser := range endUsers {
			for bu, branchUser := range users {
				for be, branchEndUser := range endUsers {
					set(parent.chat, parentUser, parentEndUser)
					set(branch.chat, branchUser, branchEndUser)
					p, err := h.svc.repo.GetChat(ctx, parent.chat)
					require.NoError(t, err)
					b, err := h.svc.repo.GetChat(ctx, branch.chat)
					require.NoError(t, err)
					want := authz.SameChatOwner(b, p)
					if want {
						same++
					}
					where := fmt.Sprintf("parent user %d end user %d, branch user %d end user %d", pu, pe, bu, be)
					if assert.Equal(t, want, c.mayUse(branch.chat, file), where) {
						agreed++
					}
					unheld := c.ownerless()
					assert.False(t, c.mayUse(branch.chat, unheld), "a file no message names: "+where)
				}
			}
		}
	}
	t.Logf("owner pairs=81 same_owner=%d agreed=%d", same, agreed)
}
