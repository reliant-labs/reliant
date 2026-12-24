package light_tool

import (
	"encoding/json"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/rulefiles"
	"github.com/reliant-labs/reliant/internal/store"
)

func TestSpokenRules(t *testing.T) {
	assert.Empty(t, spokenRules(nil, false))
	assert.Empty(t, spokenRules(&store.ProjectRuleFiles{}, false))

	global, project := "Call me Sam.", rulefiles.LegacyGuideStart+"1 -->\nRun forge generate.\n"+rulefiles.LegacyGuideEnd+"\n\nWe freeze deploys on Fridays."
	repos, err := json.Marshal(map[string]string{
		"api":  rulefiles.ForgeGuideOpen + "\nRun forge generate.\n" + rulefiles.ForgeGuideClose + "\n\nThe API is in Go.",
		"huge": strings.Repeat("x", maxRuleChars),
		"web":  "The web app is in React.",
	})
	require.NoError(t, err)
	inRepos := string(repos)
	files := &store.ProjectRuleFiles{Global: &global, Project: &project, ReposJSON: &inRepos}

	got := spokenRules(files, false)
	assert.Equal(t, `<rules of="the user, everywhere">
Call me Sam.
</rules>

<rules of="this project">
We freeze deploys on Fridays.
</rules>

<rules of="the repository api">
The API is in Go.
</rules>

<rules of="the repository web">
The web app is in React.
</rules>

Rules not shown here, to read with read_file when they matter: huge/reliant.md.`, got)

	shared := spokenRules(files, true)
	assert.NotContains(t, shared, "Sam", "the person's own file is not for a chat others read")
	assert.Contains(t, shared, "Fridays")

	long := strings.Repeat("é", maxRuleChars)
	cut := spokenRules(&store.ProjectRuleFiles{Project: &long}, false)
	assert.Less(t, len(cut), maxRuleChars+200)
	assert.Contains(t, cut, "[cut: there is more in the file]")
	assert.True(t, strings.HasPrefix(cut, `<rules of="this project">`))
	assert.Contains(t, spokenRules(&store.ProjectRuleFiles{Global: &long, Project: &project}, false), "Fridays", "a long global file leaves room for the project's")
}

// A call is told what the person's own agents are: their rule files, as their
// own machine synced them, and what Reliant remembers. Nothing personal in a
// chat others see, nothing at all where the chat's agent works without it.
func TestLightTools_TellsTheCallAboutThePerson(t *testing.T) {
	e := newEnv(t)
	owner := e.f.Owner
	list := func(req *pb.ListLightToolsRequest) string {
		t.Helper()
		res, err := e.svc.ListLightTools(owner, connect.NewRequest(req))
		require.NoError(t, err)
		return res.Msg.GetContext()
	}
	inChat := &pb.ListLightToolsRequest{ChatId: e.f.ChatID}
	newChat := &pb.ListLightToolsRequest{ProjectId: e.f.ProjectID}

	e.sql(`INSERT INTO daemons (id, user_id) VALUES ('d-own', ?), ('d-other', 'someone-else')`, e.f.OwnerID)
	e.sql(`INSERT INTO project_configs (id, project_id, daemon_id, global_memory_md, project_memory_md, pushed_at, created_at, updated_at)
		VALUES ('pc', ?, 'd-other', 'GLOBAL OF ANOTHER', 'PROJECT RECORD', now(), now(), now())
		ON CONFLICT (project_id) DO UPDATE SET global_memory_md = EXCLUDED.global_memory_md, project_memory_md = EXCLUDED.project_memory_md`, e.f.ProjectID)
	e.sql(`INSERT INTO project_machine_catalogs (project_id, daemon_id, global_memory_md, project_memory_md, config_synced, pushed_at, updated_at)
		VALUES (?, 'd-other', 'GLOBAL OF ANOTHER', 'PROJECT OF ANOTHER', true, now() + interval '1 hour', now())`, e.f.ProjectID)
	e.onlyOwner()

	got := list(newChat)
	assert.Contains(t, got, "PROJECT RECORD", "no machine of their own: the project's record")
	assert.NotContains(t, got, "ANOTHER", "never another person's own file")

	e.sql(`INSERT INTO project_machine_catalogs (project_id, daemon_id, global_memory_md, project_memory_md, config_synced, pushed_at, updated_at)
		VALUES (?, 'd-own', 'MY GLOBAL', 'MY PROJECT', true, now(), now())`, e.f.ProjectID)
	e.sql(`INSERT INTO memory_items (id, scope, owner_user_id, namespace, kind, subject, body, author_kind, status, content_hash, created_at, updated_at)
		VALUES ('m-1', 'user', ?, 'general', 'preference', 'Filler', 'Never says on it', 'user', 'active', 'h-1', now() - interval '1 minute', now())`, e.f.OwnerID)
	for name, req := range map[string]*pb.ListLightToolsRequest{"a new chat": newChat, "a chat": inChat} {
		got := list(req)
		assert.Contains(t, got, contextRules, name)
		assert.Contains(t, got, "MY GLOBAL", name)
		assert.Contains(t, got, "MY PROJECT", name)
		assert.NotContains(t, got, "ANOTHER", name)
		assert.Contains(t, got, contextFacts, name)
		assert.Contains(t, got, "Filler: Never says on it", name)
	}

	e.sql(`UPDATE chats SET visibility = 'org', shared_at = now() WHERE id = ?`, e.f.ChatID)
	got = list(inChat)
	assert.Contains(t, got, "MY PROJECT")
	assert.NotContains(t, got, "MY GLOBAL")
	assert.NotContains(t, got, "Filler")
	e.onlyOwner()

	e.sql(`UPDATE threads SET exclude_ambient_memory = true WHERE id = ?`, e.f.Transcript.ThreadID)
	assert.Empty(t, list(inChat), "its agent works without them")
}
