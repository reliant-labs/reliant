// Copyright (c) 2025 Reliant Labs
package threads

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

const imageBlock = reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE

// attachmentBlocks are the block types that name a stored file.
var attachmentBlocks = []reliantv1.ContentBlockType{
	imageBlock,
	reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_DOCUMENT,
	reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_FILE_REFERENCE,
}

// chainCase builds chats and threads for one question: may a chat name a file?
type chainCase struct {
	*testHelper
	ordinals map[string]int64
}

// chainThread is a thread with its latest window.
type chainThread struct {
	chat, id, cw string
}

func (c *chainCase) chat() string { return c.createChat("") }

func (c *chainCase) thread(chat string) *chainThread {
	thread, cw := c.createThread(uuid.NewString(), chat)
	return &chainThread{chat: chat, id: thread.ID, cw: cw.ID}
}

// main is the first thread of a new chat.
func (c *chainCase) main() *chainThread { return c.thread(c.chat()) }

// fork is a thread of chat that continues parent's latest window up to at (""
// for a fork of a parent that had written nothing).
func (c *chainCase) fork(chat string, parent *chainThread, at string) *chainThread {
	return c.forkFrom(chat, parent.id, parent.cw, at)
}

func (c *chainCase) forkFrom(chat, parentThread, parentCW, at string) *chainThread {
	var atID *string
	if at != "" {
		atID = &at
	}
	thread, cw, err := c.svc.ForkThread(context.Background(), ForkThreadOpts{
		ID: uuid.NewString(), ChatID: chat, ParentThreadID: parentThread, ForkAtContextWindowID: parentCW, ForkAtMessageID: atID,
	})
	require.NoError(c.t, err)
	return &chainThread{chat: chat, id: thread.ID, cw: cw.ID}
}

// say adds a message to th's latest window that names files.
func (c *chainCase) say(th *chainThread, files ...string) string {
	c.ordinals[th.id]++
	msg := c.addMessageWithID(uuid.NewString(), th.chat, th.id, th.cw, c.ordinals[th.id], int32(reliantv1.MessageRole_MESSAGE_ROLE_USER))
	for i, file := range files {
		require.NoError(c.t, store.NewMessageContentBlockExtStore(c.repo.ORM()).InsertContentBlock(context.Background(), &db.MessageContentBlock{
			ID: uuid.NewString(), MessageID: msg.ID, Position: i, BlockType: imageBlock, Content: &file,
		}))
	}
	return msg.ID
}

// reply saves th's reply under an activity key, as the workflow does.
func (c *chainCase) reply(th *chainThread, id, key string, attempt int32, partialKey string) string {
	activity := th.id + "-" + key
	if partialKey != "" {
		partialKey = th.id + "-" + partialKey
	}
	res, err := c.svc.SaveMessage(context.Background(), SaveMessageOpts{
		ChatID: th.chat, Thread: th.id, Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), Content: "reply",
		MessageID: id, ActivityID: &activity, AttemptNumber: attempt, ReplaceOnRetry: key != "partial", PartialActivityID: partialKey,
	})
	require.NoError(c.t, err)
	return res.MessageID
}

// attach adds a stored block naming file, after the message's own.
func (c *chainCase) attach(message, file string) {
	require.NoError(c.t, store.NewMessageContentBlockExtStore(c.repo.ORM()).InsertContentBlock(context.Background(), &db.MessageContentBlock{
		ID: uuid.NewString(), MessageID: message, Position: 10, BlockType: imageBlock, Content: &file,
	}))
}

func (c *chainCase) compactThread(th *chainThread) {
	summary := c.say(th)
	th.cw = c.compact(th.id, summary).ID
}

// file is one the history has to answer for: the chats' owner's, stamped with
// an org the chats are not in.
func (c *chainCase) file() string {
	org := "org-before-the-move"
	return c.createOwnedAttachment(uuid.NewString(), "f.png", "image", testChatOwner, &org).ID
}

// ownerless is a file recorded with no owner, which a chat without a user has
// to ask its history for.
func (c *chainCase) ownerless() string {
	return c.createOwnedAttachment(uuid.NewString(), "f.png", "image", "", nil).ID
}

func (c *chainCase) exec(query string, args ...any) {
	_, err := c.repo.ORM().Bun().NewRaw(query, args...).Exec(context.Background())
	require.NoError(c.t, err)
}

func (c *chainCase) endUser() string {
	id := uuid.NewString()
	c.exec("INSERT INTO engine_end_users (id, org_id, external_id) VALUES (?, ?, ?)", id, "org-of-the-app", id)
	return id
}

func (c *chainCase) setEndUser(chat, endUser string) {
	c.exec("UPDATE chats SET end_user_id = ? WHERE id = ?", endUser, chat)
}

func (c *chainCase) setUser(chat, user string) {
	c.exec("UPDATE chats SET user_id = ? WHERE id = ?", user, chat)
}

// walk adds the files the transcript walk of thread reaches to into, and
// reports whether the walk was refused. A refused walk shows nothing.
func (c *chainCase) walk(thread string, into map[string]bool) (refused bool) {
	ctx := context.Background()
	messages, err := c.svc.LoadDisplayMessagesWithProvenance(ctx, thread)
	if errors.Is(err, store.ErrInheritedHistoryRefused) {
		return true
	}
	require.NoError(c.t, err)
	ids := make([]string, len(messages))
	for i, message := range messages {
		ids[i] = message.ID
	}
	blocks, err := rowreads.Of(c.repo).ListContentBlocksForMessages(ctx, ids)
	require.NoError(c.t, err)
	for _, b := range blocks {
		if b.Content != nil && slices.Contains(attachmentBlocks, b.BlockType) {
			into[*b.Content] = true
		}
	}
	return false
}

// walkAll is walk over every thread of chat.
func (c *chainCase) walkAll(chat string) (shown map[string]bool, refused bool) {
	var threads []string
	require.NoError(c.t, c.repo.ORM().Bun().NewRaw("SELECT id FROM threads WHERE chat_id = ?", chat).Scan(context.Background(), &threads))
	shown = map[string]bool{}
	for _, thread := range threads {
		refused = c.walk(thread, shown) || refused
	}
	return shown, refused
}

func (c *chainCase) walkShows(chat, file string) (shows, refused bool) {
	shown, refused := c.walkAll(chat)
	return shown[file], refused
}

func (c *chainCase) mayUse(chat, file string) bool {
	usable, err := store.GetAttachmentsForChat(context.Background(), c.repo.ORM(), chat, []string{file})
	require.NoError(c.t, err)
	return usable[file] != nil
}

// A chat may name a file its history holds: what its threads wrote, and what
// they continue from, as far as the message walk goes. The query that answers
// must agree with the walk.
func TestAttachments_HistoryQueryAgreesWithTheWalk(t *testing.T) {
	t.Parallel()
	testkit.Slow(t, "DB-backed: builds branched chats in pgtest's Postgres")

	const (
		allowed = "allowed"
		refused = "refused"
		// kept is allowed although the walk does not show it: the walk fails
		// or stops short, and the file is still the chat's.
		kept = "kept"
	)

	cases := []struct {
		name, want string
		build      func(c *chainCase) (chat, file string)
	}{
		{"fork/before the fork point", allowed, func(c *chainCase) (string, string) {
			parent, file := c.main(), c.file()
			c.say(parent, file)
			at := c.say(parent)
			return c.fork(c.chat(), parent, at).chat, file
		}},
		{"fork/on the fork message", allowed, func(c *chainCase) (string, string) {
			parent, file := c.main(), c.file()
			at := c.say(parent, file)
			return c.fork(c.chat(), parent, at).chat, file
		}},
		{"fork/after the fork point", refused, func(c *chainCase) (string, string) {
			parent, file := c.main(), c.file()
			at := c.say(parent)
			branch := c.fork(c.chat(), parent, at)
			c.say(parent, file)
			return branch.chat, file
		}},
		{"empty parent/what the parent wrote", refused, func(c *chainCase) (string, string) {
			parent, file := c.main(), c.file()
			branch := c.fork(c.chat(), parent, "")
			c.say(parent, file)
			return branch.chat, file
		}},
		{"empty parent/what the parent inherited", allowed, func(c *chainCase) (string, string) {
			grand, file := c.main(), c.file()
			at := c.say(grand, file)
			parent := c.fork(c.chat(), grand, at)
			return c.fork(c.chat(), parent, "").chat, file
		}},
		{"fork of a fork/grandparent before the parent's cut", allowed, func(c *chainCase) (string, string) {
			grand, file := c.main(), c.file()
			c.say(grand, file)
			at := c.say(grand)
			parent := c.fork(c.chat(), grand, at)
			return c.fork(c.chat(), parent, c.say(parent)).chat, file
		}},
		{"fork of a fork/grandparent after the parent's cut", refused, func(c *chainCase) (string, string) {
			grand, file := c.main(), c.file()
			at := c.say(grand)
			parent := c.fork(c.chat(), grand, at)
			c.say(grand, file)
			return c.fork(c.chat(), parent, c.say(parent)).chat, file
		}},
		{"fork of a fork/parent before its own cut", allowed, func(c *chainCase) (string, string) {
			grand, file := c.main(), c.file()
			parent := c.fork(c.chat(), grand, c.say(grand))
			c.say(parent, file)
			return c.fork(c.chat(), parent, c.say(parent)).chat, file
		}},
		{"fork of a fork/parent after its own cut", refused, func(c *chainCase) (string, string) {
			grand, file := c.main(), c.file()
			parent := c.fork(c.chat(), grand, c.say(grand))
			branch := c.fork(c.chat(), parent, c.say(parent))
			c.say(parent, file)
			return branch.chat, file
		}},
		{"two threads cut one parent/the later cut holds", allowed, func(c *chainCase) (string, string) {
			parent, file := c.main(), c.file()
			early := c.say(parent)
			late := c.say(parent, file)
			branch := c.fork(c.chat(), parent, early)
			c.fork(branch.chat, parent, late)
			return branch.chat, file
		}},
		{"parent compacted before the fork/from before the compaction", allowed, func(c *chainCase) (string, string) {
			parent, file := c.main(), c.file()
			c.say(parent, file)
			c.compactThread(parent)
			return c.fork(c.chat(), parent, c.say(parent)).chat, file
		}},
		{"parent compacted before the fork/after the fork point", refused, func(c *chainCase) (string, string) {
			parent, file := c.main(), c.file()
			c.say(parent)
			c.compactThread(parent)
			branch := c.fork(c.chat(), parent, c.say(parent))
			c.say(parent, file)
			return branch.chat, file
		}},
		{"branch compacted after the fork/inherited", allowed, func(c *chainCase) (string, string) {
			parent, file := c.main(), c.file()
			branch := c.fork(c.chat(), parent, c.say(parent, file))
			c.say(branch)
			c.compactThread(branch)
			c.say(branch)
			return branch.chat, file
		}},
		{"branch compacted after the fork/after the fork point", refused, func(c *chainCase) (string, string) {
			parent, file := c.main(), c.file()
			branch := c.fork(c.chat(), parent, c.say(parent))
			c.say(parent, file)
			c.compactThread(branch)
			return branch.chat, file
		}},
		{"one window reached cut and whole/the whole one holds", allowed, func(c *chainCase) (string, string) {
			parent, file := c.main(), c.file()
			early := c.say(parent)
			c.say(parent, file)
			branch := c.fork(c.chat(), parent, early)
			c.compactThread(parent)
			c.fork(branch.chat, parent, c.say(parent))
			return branch.chat, file
		}},
		{"own threads/a sub-agent thread", allowed, func(c *chainCase) (string, string) {
			root, file := c.main(), c.file()
			c.say(c.thread(root.chat), file)
			return root.chat, file
		}},
		{"own threads/written after a sub-agent forked", allowed, func(c *chainCase) (string, string) {
			root, file := c.main(), c.file()
			c.fork(root.chat, root, c.say(root))
			c.say(root, file)
			return root.chat, file
		}},
		{"own threads/before a compaction window not yet linked", kept, func(c *chainCase) (string, string) {
			root, file := c.main(), c.file()
			c.say(root, file)
			c.compactThread(root)
			c.exec("UPDATE context_windows SET compaction_summary_message_id = NULL WHERE id = ?", root.cw)
			return root.chat, file
		}},
		{"own window also reached over a fork/cut before the file", allowed, func(c *chainCase) (string, string) {
			root, file := c.main(), c.file()
			early := c.say(root)
			c.say(root, file)
			c.fork(root.chat, root, early)
			return root.chat, file
		}},
		{"own window also reached over a fork/forked while empty", allowed, func(c *chainCase) (string, string) {
			root, file := c.main(), c.file()
			child := c.fork(root.chat, root, "")
			c.fork(root.chat, child, "")
			c.say(root, file)
			return root.chat, file
		}},
		{"walk/a hidden message", allowed, func(c *chainCase) (string, string) {
			parent, file := c.main(), c.file()
			at := c.say(parent, file)
			c.exec("UPDATE messages SET display_style = ? WHERE id = ?", int32(reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN), at)
			return c.fork(c.chat(), parent, at).chat, file
		}},
		{"walk/a voice turn shown only in the transcript", allowed, func(c *chainCase) (string, string) {
			parent, file := c.main(), c.file()
			at := c.say(parent, file)
			c.exec("UPDATE messages SET display_style = ? WHERE id = ?", int32(reliantv1.DisplayStyle_DISPLAY_STYLE_TRANSCRIPT), at)
			return c.fork(c.chat(), parent, at).chat, file
		}},
		{"walk/a deleted message", refused, func(c *chainCase) (string, string) {
			root, file := c.main(), c.file()
			gone := c.say(root, file)
			require.NoError(c.t, store.RemoveMessage(context.Background(), c.repo.ORM(), gone))
			return root.chat, file
		}},
		{"walk/a reply replaced by a retry", refused, func(c *chainCase) (string, string) {
			root, file := c.main(), c.file()
			first := c.reply(root, "", "turn", 1, "")
			c.attach(first, file)
			require.Equal(c.t, first, c.reply(root, "", "turn", 2, ""))
			return root.chat, file
		}},
		{"walk/a partial reply replaced by the whole one", refused, func(c *chainCase) (string, string) {
			root, file, id := c.main(), c.file(), uuid.NewString()
			c.reply(root, id, "partial", 1, "")
			c.attach(id, file)
			require.Equal(c.t, id, c.reply(root, id, "turn", 1, "partial"))
			return root.chat, file
		}},
		{"walk/a reply a retry keeps because a branch starts there", allowed, func(c *chainCase) (string, string) {
			root, file := c.main(), c.file()
			first := c.reply(root, "", "turn", 1, "")
			c.attach(first, file)
			branch := c.fork(c.chat(), root, first)
			c.reply(root, "", "turn", 2, "")
			return branch.chat, file
		}},
		{"walk/a text block that reads as the id", refused, func(c *chainCase) (string, string) {
			root, file := c.main(), c.file()
			id := c.say(root)
			require.NoError(c.t, store.NewMessageContentBlockExtStore(c.repo.ORM()).InsertContentBlock(context.Background(), &db.MessageContentBlock{
				ID: uuid.NewString(), MessageID: id, BlockType: reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT, Content: &file,
			}))
			return root.chat, file
		}},
		{"parent chat/its sub-agent thread is not inherited", refused, func(c *chainCase) (string, string) {
			parent, file := c.main(), c.file()
			c.say(c.thread(parent.chat), file)
			return c.fork(c.chat(), parent, c.say(parent)).chat, file
		}},
		{"owner/same end user", allowed, func(c *chainCase) (string, string) {
			parent, file, user := c.main(), c.file(), c.endUser()
			branch := c.fork(c.chat(), parent, c.say(parent, file))
			c.setEndUser(parent.chat, user)
			c.setEndUser(branch.chat, user)
			return branch.chat, file
		}},
		{"owner/another end user", refused, func(c *chainCase) (string, string) {
			parent, file := c.main(), c.file()
			branch := c.fork(c.chat(), parent, c.say(parent, file))
			c.setEndUser(parent.chat, c.endUser())
			c.setEndUser(branch.chat, c.endUser())
			return branch.chat, file
		}},
		{"owner/only the parent has an end user", refused, func(c *chainCase) (string, string) {
			parent, file := c.main(), c.file()
			branch := c.fork(c.chat(), parent, c.say(parent, file))
			c.setEndUser(parent.chat, c.endUser())
			return branch.chat, file
		}},
		{"owner/only the branch has an end user", refused, func(c *chainCase) (string, string) {
			parent, file := c.main(), c.file()
			branch := c.fork(c.chat(), parent, c.say(parent, file))
			c.setEndUser(branch.chat, c.endUser())
			return branch.chat, file
		}},
		{"owner/another user", refused, func(c *chainCase) (string, string) {
			parent, file := c.main(), c.file()
			branch := c.fork(c.chat(), parent, c.say(parent, file))
			c.setUser(parent.chat, "someone-else")
			return branch.chat, file
		}},
		{"no user/inherited", refused, func(c *chainCase) (string, string) {
			parent, file := c.main(), c.ownerless()
			branch := c.fork(c.chat(), parent, c.say(parent, file))
			c.setUser(parent.chat, "")
			c.setUser(branch.chat, "")
			return branch.chat, file
		}},
		{"no user/the chat's own message", allowed, func(c *chainCase) (string, string) {
			root, file := c.main(), c.ownerless()
			c.say(root, file)
			c.setUser(root.chat, "")
			return root.chat, file
		}},
		{"window of another chat, no matching thread/same owner before the cut", allowed, func(c *chainCase) (string, string) {
			parent, file, own := c.main(), c.file(), c.main()
			at := c.say(parent, file)
			return c.forkFrom(own.chat, own.id, parent.cw, at).chat, file
		}},
		{"window of another chat, no matching thread/same owner after the cut", refused, func(c *chainCase) (string, string) {
			parent, file, own := c.main(), c.file(), c.main()
			branch := c.forkFrom(own.chat, own.id, parent.cw, c.say(parent))
			c.say(parent, file)
			return branch.chat, file
		}},
		{"window of another chat, no matching thread/another end user", refused, func(c *chainCase) (string, string) {
			parent, file, own := c.main(), c.file(), c.main()
			branch := c.forkFrom(own.chat, own.id, parent.cw, c.say(parent, file))
			c.setEndUser(parent.chat, c.endUser())
			return branch.chat, file
		}},
		{"refused link further up/the grandparent's file", refused, func(c *chainCase) (string, string) {
			grand, file := c.main(), c.file()
			parent := c.fork(c.chat(), grand, c.say(grand, file))
			branch := c.fork(c.chat(), parent, c.say(parent))
			c.setEndUser(grand.chat, c.endUser())
			return branch.chat, file
		}},
		{"refused link further up/the parent's own file", kept, func(c *chainCase) (string, string) {
			grand, file := c.main(), c.file()
			parent := c.fork(c.chat(), grand, c.say(grand))
			branch := c.fork(c.chat(), parent, c.say(parent, file))
			c.setEndUser(grand.chat, c.endUser())
			return branch.chat, file
		}},
		{"refused branch/the branch's own message", kept, func(c *chainCase) (string, string) {
			parent, file := c.main(), c.file()
			branch := c.fork(c.chat(), parent, c.say(parent))
			c.say(branch, file)
			c.setEndUser(parent.chat, c.endUser())
			return branch.chat, file
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newTestHelper(t)
			defer h.Close()
			c := &chainCase{testHelper: h, ordinals: map[string]int64{}}

			chat, file := tc.build(c)
			shows, walkRefused := c.walkShows(chat, file)
			got := c.mayUse(chat, file)
			t.Logf("want=%s walk shows=%t walk refused=%t query=%t", tc.want, shows, walkRefused, got)
			// A file no message names is refused, so an allow here comes from
			// the history.
			assert.False(t, c.mayUse(chat, c.file()), "a file no message names")
			require.Equal(t, tc.want == allowed, shows, "the walk disagrees with the rule")
			if tc.want == kept {
				assert.True(t, got, "the chat's own history is refused")
				return
			}
			assert.Equal(t, shows, got, "the query disagrees with the walk")
		})
	}
}
