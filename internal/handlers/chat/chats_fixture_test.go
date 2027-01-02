package chat

import (
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/chataccess/chataccesstest"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/chatviews"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/planning"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
)

// A fixture that builds a Service without naming Deps.Chats reads chats
// through its own repository: the real chataccess service over a *db.TestDB's
// client, or the reads a fixture bound to a mock (chataccesstest.Bind). A test
// that needs another answer names Chats itself, which always wins.
func init() {
	fixtureChats = func(repo Repository) chataccess.Service { return chataccesstest.For(repo) }
	// Locks, likewise: the real locks over a *db.TestDB's client, the generated
	// mock over a mock repository.
	fixtureLocks = func(repo Repository) Locks {
		if client := ormOf(repo); client != nil {
			return locks.NewFromORM(client)
		}
		return &MockLocks{}
	}
}

// The fixture default above is a test convenience only: a production Deps
// without Chats is refused.
func TestValidateDepsRequiresChats(t *testing.T) {
	t.Parallel()
	deps := newTestChatDeps(defaultTestConfig(t))
	require.NoError(t, deps.validateDeps(), "the harness's deps are complete")
	deps.Chats = nil
	err := deps.validateDeps()
	require.ErrorContains(t, err, "Deps.Chats is required")
}

// Plans has no production default either: a Deps without it is refused, so
// a root that forgets the planning service fails at startup rather than on
// the first ListChatPlans or BranchChat.
func TestValidateDepsRequiresPlans(t *testing.T) {
	t.Parallel()
	deps := newTestChatDeps(defaultTestConfig(t))
	require.NoError(t, deps.validateDeps(), "the harness's deps are complete")
	deps.Plans = nil
	require.ErrorContains(t, deps.validateDeps(), "Deps.Plans is required")
}

// A fixture that names neither ChatRows nor ChatViews reads them through its
// own repository: the generated stores over a *db.TestDB's client, or a repository
// with its own GetChat and GetChatRow (a hand fixture, or a MockRepository
// that programs them). A test that needs another answer names the role itself,
// which always wins.
func init() {
	fixtureStores = func(repo Repository) (ChatLists, StepExecutions) {
		if client := ormOf(repo); client != nil {
			return store.NewChatsWithActivityExtStore(client), store.NewStepExecutionExtStore(client)
		}
		return &MockChatLists{}, &MockStepExecutions{}
	}
}

func init() {
	fixtureChatReads = func(repo Repository) (ChatRows, ChatViews) {
		if client := ormOf(repo); client != nil {
			return store.NewChatExtStore(client), store.NewChatsWithActivityExtStore(client)
		}
		if v, ok := boundChatReads.Load(repo); ok {
			b := v.(*boundReads)
			return b, b
		}
		reads := &MockChatReads{}
		return reads, reads
	}
}

// A fixture that builds a Service without naming Deps.TriggerReads reads a
// chat's launch event through its own repository: the generated trigger event
// store over a *db.TestDB's client, or the repository itself when it answers the
// read (a hand fixture). A test that needs another answer names the role.
func init() {
	fixtureTriggerReads = func(repo Repository, reads TriggerReads) TriggerReads {
		if mock, ok := reads.(*MockTriggerReads); reads != nil && (!ok || mock.GetTriggerEventByChatIDFunc != nil) {
			return reads
		}
		if client := ormOf(repo); client != nil {
			return store.NewTriggerEventExtStore(client)
		}
		if r, ok := any(repo).(TriggerReads); ok {
			return r
		}
		return &MockTriggerReads{}
	}
}

// A fixture that builds a Service without naming Deps.Attendance judges a chat
// from its own repository's rows, as the binaries do. Over a mock repository it
// cannot tell. A test that needs another answer names the role.
func init() {
	fixtureAttendance = func(repo Repository, attendance ChatAttendance) ChatAttendance {
		if mock, ok := attendance.(*MockChatAttendance); attendance != nil && (!ok || mock.ChatUnattendedFunc != nil) {
			return attendance
		}
		client := ormOf(repo)
		if client == nil {
			return handlers.Attendance{}
		}
		return handlers.Attendance{Store: attendanceRows{client}, Triggers: handlers.NewTriggerReads(client)}
	}
}

// attendanceRows is what the attendance rule reads of chats, over a fixture's
// database.
type attendanceRows struct{ db orm.Context }

func (r attendanceRows) GetChat(ctx context.Context, id string) (*db.Chat, error) {
	return chatviews.Over(r.db).GetChat(ctx, id)
}

func (r attendanceRows) ChatPersonTurnAt(ctx context.Context, chatID string) (*time.Time, error) {
	return chatviews.PersonTurnAt(ctx, r.db, chatID)
}

func (r attendanceRows) LatestHumanTurnAuthor(ctx context.Context, chatID string) (string, bool, error) {
	return chatviews.LatestHumanTurnAuthor(ctx, r.db, chatID)
}

// A fixture that builds a Service without naming Deps.Plans lists and copies
// plans through its own repository: the planning service over a *db.TestDB's
// client. A test that needs another answer names the role (or programs the
// harness's mock).
func init() {
	fixturePlans = func(repo Repository, plans Plans) Plans {
		if mock, ok := plans.(*MockPlans); plans != nil && (!ok || mock.ListPlansByChatIDFunc != nil || mock.CopyChatPlansToThreadFunc != nil) {
			return plans
		}
		if client := ormOf(repo); client != nil {
			svc, err := planning.New(planning.Deps{
				Logger:       slog.New(slog.DiscardHandler),
				Config:       &config.Config{},
				Plans:        store.NewPlanExtStore(client),
				Tasks:        store.NewTaskExtStore(client),
				Dependencies: store.NewTaskDependencyExtStore(client),
			})
			if err != nil {
				panic(err)
			}
			return svc
		}
		if plans != nil {
			return plans
		}
		return &MockPlans{}
	}
}

// Body reads use the fixture's ORM unless an explicit role was programmed.
func init() {
	fixtureBodyReads = func(repo Repository, messages MessageReads, blocks ContentBlockReads) (MessageReads, ContentBlockReads) {
		messageMock, mockMessages := messages.(*MockMessageReads)
		blockMock, mockBlocks := blocks.(*MockContentBlockReads)
		if messages == nil || (mockMessages && messageMock.ListMessagesByIDsFunc == nil) {
			if client := ormOf(repo); client != nil {
				messages = store.NewMessageExtStore(client)
			} else {
				messages = &MockMessageReads{}
			}
		}
		if blocks == nil || (mockBlocks && blockMock.ListContentBlocksByIDsFunc == nil) {
			if client := ormOf(repo); client != nil {
				blocks = store.NewMessageContentBlockExtStore(client)
			} else {
				blocks = &MockContentBlockReads{}
			}
		}
		return messages, blocks
	}
}

func TestBodyReadFixtureDefaults(t *testing.T) {
	t.Parallel()
	deps := newTestChatDeps(defaultTestConfig(t))
	deps.MessageReads = nil
	deps.ContentBlockReads = nil
	svc, err := New(deps)
	require.NoError(t, err)
	require.IsType(t, &MockMessageReads{}, svc.deps.MessageReads)
	require.IsType(t, &MockContentBlockReads{}, svc.deps.ContentBlockReads)

	// Struct-literal fixtures use the same defaults without calling New.
	svc = &Service{deps: deps}
	require.IsType(t, &MockMessageReads{}, svc.messageReads())
	require.IsType(t, &MockContentBlockReads{}, svc.contentBlockReads())

	messages := &MockMessageReads{ListMessagesByIDsFunc: func(context.Context, []string) ([]*core.Message, error) {
		return nil, nil
	}}
	blocks := &MockContentBlockReads{ListContentBlocksByIDsFunc: func(context.Context, []string) ([]*core.MessageContentBlock, error) {
		return nil, nil
	}}
	deps.MessageReads, deps.ContentBlockReads = messages, blocks
	svc, err = New(deps)
	require.NoError(t, err)
	require.Same(t, messages, svc.messageReads())
	require.Same(t, blocks, svc.contentBlockReads())

	// The test fallback must not relax production dependency validation.
	deps.MessageReads = nil
	require.ErrorContains(t, deps.validateDeps(), "Deps.MessageReads is required")
	deps.MessageReads = messages
	deps.ContentBlockReads = nil
	require.ErrorContains(t, deps.validateDeps(), "Deps.ContentBlockReads is required")
}

// boundChatReads maps a mock repository to the chat reads its fixture
// programmed (the role of the old GetChatFunc / GetChatRowFunc on the mock).
var boundChatReads sync.Map

type boundReads struct {
	row  func(context.Context, string) (*db.ChatRow, error)
	view func(context.Context, string) (*db.Chat, error)
}

func (b *boundReads) SetChatPausedForMachine(context.Context, string, bool) (bool, error) {
	return false, fmt.Errorf("chat fixture: SetChatPausedForMachine not programmed")
}

func (b *boundReads) FindNoMachineBranches(context.Context, string, []string) ([]string, error) {
	return nil, fmt.Errorf("chat fixture: FindNoMachineBranches not programmed")
}

func (b *boundReads) ReleaseEndedChatHolds(context.Context, string) error {
	return fmt.Errorf("chat fixture: ReleaseEndedChatHolds not programmed")
}

func (b *boundReads) ListHeldLiveChats(context.Context, string) ([]core.HeldLiveChat, error) {
	return nil, fmt.Errorf("chat fixture: ListHeldLiveChats not programmed")
}

func (b *boundReads) UpdateChatActiveDaemon(context.Context, string, *string) error {
	return fmt.Errorf("chat fixture: UpdateChatActiveDaemon not programmed")
}

func (b *boundReads) GetChatRow(ctx context.Context, id string) (*db.ChatRow, error) {
	if b.row == nil {
		return nil, fmt.Errorf("chat fixture: GetChatRow not programmed")
	}
	return b.row(ctx, id)
}

func (b *boundReads) GetChat(ctx context.Context, id string) (*db.Chat, error) {
	if b.view == nil {
		return nil, fmt.Errorf("chat fixture: GetChat not programmed")
	}
	return b.view(ctx, id)
}

// BindChatReads programs the chat reads Deps.ChatRows and Deps.ChatViews
// answer for a fixture built over repo, and returns repo.
func BindChatReads[R any](repo R, view func(context.Context, string) (*db.Chat, error), row func(context.Context, string) (*db.ChatRow, error)) R {
	boundChatReads.Store(any(repo), &boundReads{row: row, view: view})
	return repo
}

// MockChatReads answers every read as not programmed, so an unprogrammed fixture
// is loud.
type MockChatReads struct{}

func (*MockChatReads) FindNoMachineBranches(context.Context, string, []string) ([]string, error) {
	return nil, fmt.Errorf("chat fixture: FindNoMachineBranches not programmed")
}

func (*MockChatReads) SetChatPausedForMachine(context.Context, string, bool) (bool, error) {
	return false, fmt.Errorf("chat fixture: SetChatPausedForMachine not programmed")
}

func (*MockChatReads) ReleaseEndedChatHolds(context.Context, string) error {
	return fmt.Errorf("chat fixture: ReleaseEndedChatHolds not programmed")
}

func (*MockChatReads) ListHeldLiveChats(context.Context, string) ([]core.HeldLiveChat, error) {
	return nil, fmt.Errorf("chat fixture: ListHeldLiveChats not programmed")
}

func (*MockChatReads) UpdateChatActiveDaemon(context.Context, string, *string) error {
	return fmt.Errorf("chat fixture: UpdateChatActiveDaemon not programmed")
}

func (*MockChatReads) GetChatRow(context.Context, string) (*db.ChatRow, error) {
	return nil, fmt.Errorf("chat fixture: GetChatRow not programmed")
}

func (*MockChatReads) GetChat(context.Context, string) (*db.Chat, error) {
	return nil, fmt.Errorf("chat fixture: GetChat not programmed")
}

// ormOf finds the database handle of a fixture repository: the repository
// itself when it is one (orm.Context), or the one it embeds (a wrapper that
// fails or counts one call).
func ormOf(repo any) orm.Context {
	v := reflect.ValueOf(repo)
	if !v.IsValid() || (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface) && v.IsNil() {
		return nil
	}
	if o, ok := repo.(orm.Context); ok {
		return o
	}
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return nil
	}
	for i := 0; i < v.NumField(); i++ {
		f := v.Type().Field(i)
		if !f.Anonymous || !v.Field(i).CanInterface() {
			continue
		}
		if c := ormOf(v.Field(i).Interface()); c != nil {
			return c
		}
	}
	return nil
}

// A fixture that names no ChatProjects (or the harness's unprogrammed mock)
// records attachments through its own repository.
func init() {
	fixtureChatProjects = func(repo Repository, projects ChatProjects) ChatProjects {
		if mock, ok := projects.(*MockChatProjects); projects != nil && (!ok || mock.ListChatProjectsForChatFunc != nil || mock.AttachChatProjectFunc != nil || mock.DeleteChatProjectFunc != nil || mock.CopyChatProjectsFunc != nil) {
			return projects
		}
		if client := ormOf(repo); client != nil {
			return store.NewChatProjectExtStore(client)
		}
		return &MockChatProjects{}
	}
}

// A fixture that names no QuestionResolver resolves through its own repository
// (its *orm.Client, as in production); one over a mock repository fails
// loudly instead.
func init() {
	fixtureQuestionResolver = func(repo Repository) QuestionResolver {
		if client := ormOf(repo); client != nil {
			return questions.New(store.NewQuestionExtStore(client), store.NewChatsWithActivityExtStore(client), activityOf(repo), updatesOf(repo))
		}
		return &MockQuestionResolver{}
	}
}

type noActivity struct{}

func (noActivity) EmitChatActivityIfChanged(context.Context, string) error { return nil }

// activityOf is the repository's chat-activity announcer, or none.
func activityOf(repo any) questions.ChatActivity {
	if a, ok := repo.(questions.ChatActivity); ok {
		return a
	}
	return noActivity{}
}

type noUpdates struct{}

func (noUpdates) EmitQuestionUpdate(context.Context, string, core.QuestionUpdate) error { return nil }
func (noUpdates) EmitUserRefetch(context.Context, string, core.RefetchType, core.RefetchOpts) error {
	return nil
}

// updatesOf is the repository's chat-update writer, or none.
func updatesOf(repo any) questions.Updates {
	if r, ok := repo.(chatupdates.Repository); ok {
		return chatupdates.Over(r)
	}
	return noUpdates{}
}
