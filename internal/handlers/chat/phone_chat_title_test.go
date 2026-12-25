package chat

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/ptr"
)

const calledAt = "Voice call · Dec 23, 9:05 AM"

// titleJobs records the title jobs started, of both kinds.
type titleJobs struct {
	inputRecordingTemporal
	mu    sync.Mutex
	phone []core.PhoneChatTitleJob
	other int
}

func (c *titleJobs) ExecuteWorkflow(ctx context.Context, options client.StartWorkflowOptions, wf interface{}, args ...interface{}) (client.WorkflowRun, error) {
	c.mu.Lock()
	switch wf {
	case core.TitlePhoneChatWorkflowName:
		c.phone = append(c.phone, args[0].(core.PhoneChatTitleJob))
	case "GenerateTitleWorkflow":
		c.other++
	}
	c.mu.Unlock()
	return c.inputRecordingTemporal.ExecuteWorkflow(ctx, options, wf, args...)
}

func (c *titleJobs) count() (phone, other int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.phone), c.other
}

func newPhoneTitleStarts(t *testing.T) (*startDaemonEnv, *titleJobs) {
	t.Helper()
	e := newStartDaemonEnv(t)
	jobs := &titleJobs{}
	e.svc.deps.Temporal = jobs
	e.svc.deps.Chats = chataccess.NewFromORM(e.repo.ORM())
	return e, jobs
}

func (e *startDaemonEnv) says(t *testing.T, chatID string, speaker pb.VoiceSpeaker) {
	t.Helper()
	_, err := e.svc.AppendVoiceTranscript(e.ctx, connect.NewRequest(&pb.AppendVoiceTranscriptRequest{
		ChatId: chatID, Turns: []*pb.VoiceTranscriptTurn{voiceTurn(speaker, "The billing test is flaky", false)},
	}))
	require.NoError(t, err)
}

// What a person says in a phone chat starts the job that names it, whichever
// app started the chat; the voice's own lines do not, and the app's fixed first
// message never names a chat.
func TestPhoneChatTitle_StartedByWhatThePersonSays(t *testing.T) {
	for name, start := range map[string]func(*pb.StartChatRequest){
		"marked":          func(r *pb.StartChatRequest) { r.PhoneChat, r.Title = true, ptr.Of(calledAt) },
		"an older app's":  func(r *pb.StartChatRequest) { opening(r); r.Title = ptr.Of(calledAt) },
		"without a title": func(r *pb.StartChatRequest) { opening(r) },
	} {
		t.Run(name, func(t *testing.T) {
			e, jobs := newPhoneTitleStarts(t)
			resp, err := e.start(t, start)
			require.NoError(t, err)
			chat := resp.Msg.GetChat()
			e.says(t, chat.GetId(), pb.VoiceSpeaker_VOICE_SPEAKER_AGENT)
			e.says(t, chat.GetId(), pb.VoiceSpeaker_VOICE_SPEAKER_PERSON)
			testkit.Eventually(t, "the job starts", func() bool { n, _ := jobs.count(); return n > 0 })
			assert.Equal(t, []core.PhoneChatTitleJob{{ChatID: chat.GetId(), Placeholder: chat.GetTitle()}}, jobs.phone)
			_, other := jobs.count()
			assert.Zero(t, other, "the app's fixed message names no chat")
		})
	}
}

// Only the title the app itself gave is up for replacement.
func TestPhoneChatTitle_NotStartedForAChatWithATitle(t *testing.T) {
	e, jobs := newPhoneTitleStarts(t)
	begin := func(start func(*pb.StartChatRequest)) string {
		resp, err := e.start(t, start)
		require.NoError(t, err)
		return resp.Msg.GetChat().GetId()
	}
	exec := func(query, id string) {
		_, err := e.repo.ORM().Bun().NewRaw(query, id).Exec(e.ctx)
		require.NoError(t, err)
	}
	call := func(r *pb.StartChatRequest) { r.PhoneChat, r.Title = true, ptr.Of(calledAt) }

	named := begin(func(r *pb.StartChatRequest) { r.PhoneChat, r.Title = true, ptr.Of("Standup") })
	renamed := begin(call)
	exec(`UPDATE chats SET title = 'Standup' WHERE id = ?`, renamed)
	renamedAlike := begin(call)
	exec(`UPDATE chats SET title = 'Voice call with Tom' WHERE id = ?`, renamedAlike)
	before := begin(call) // as one started before the title was recorded
	exec(`UPDATE trigger_events SET payload = payload - 'phone_title' WHERE chat_id = ?`, before)
	askedOut := begin(call) // the model never found a topic in it
	exec(`UPDATE trigger_events SET payload = payload || '{"phone_title_asks": 6}' WHERE chat_id = ?`, askedOut)
	for _, id := range []string{named, renamed, renamedAlike, before, askedOut} {
		// The job is started in the background: run what decides it here.
		chat, err := e.svc.chatViews().GetChat(e.ctx, id)
		require.NoError(t, err)
		require.True(t, chat.PhoneChat)
		e.svc.startPhoneChatTitle(e.ctx, chat.ID, chat.Title)
	}
	phone, _ := jobs.count()
	assert.Zero(t, phone)

	still := begin(call)
	chat, err := e.svc.chatViews().GetChat(e.ctx, still)
	require.NoError(t, err)
	e.svc.startPhoneChatTitle(e.ctx, chat.ID, chat.Title)
	phone, _ = jobs.count()
	assert.Equal(t, 1, phone)
}

// The server tells the app's title and requests by the app's own words.
func TestPhoneChatWordsAreTheApps(t *testing.T) {
	for file, line := range map[string]string{
		"voiceChat.ts":   fmt.Sprintf("export const VOICE_CHAT_TITLE_PREFIX = %q;", core.PhoneChatTitlePrefix),
		"relayAnswer.ts": fmt.Sprintf("export const RELAY_PREFIX = %q;", core.PhoneChatRequestPrefix),
	} {
		source, err := os.ReadFile("../../../frontends/web/src/components/Voice/" + file)
		require.NoError(t, err)
		assert.Contains(t, string(source), line)
	}
}
