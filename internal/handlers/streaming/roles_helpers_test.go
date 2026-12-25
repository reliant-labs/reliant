package streaming

import (
	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// withRoles fills the roles d leaves nil from d.Repo: the repo itself when it
// implements the role (a fake that answers the read), or the generated ext
// store over a real database handle. A role neither can fill stays nil, and the test
// factory's mock answers it.
func withRoles(d Deps) Deps {
	if d.TriggerReads == nil {
		d.TriggerReads = roleOf[TriggerReads](d.Repo, func(r orm.Context) TriggerReads { return store.NewTriggerEventExtStore(r) })
	}
	if d.Heads == nil {
		d.Heads = roleOf[Heads](d.Repo, func(r orm.Context) Heads { return store.NewChatUpdateExtStore(r) })
	}
	if d.UserLog == nil {
		d.UserLog = roleOf[UserLog](d.Repo, func(r orm.Context) UserLog { return store.NewUserUpdateExtStore(r) })
	}
	if d.OrgFeed == nil {
		d.OrgFeed = roleOf[OrgFeed](d.Repo, func(r orm.Context) OrgFeed { return store.NewOrgUpdateExtStore(r) })
	}
	if d.Siblings == nil {
		d.Siblings = roleOf[Siblings](d.Repo, func(r orm.Context) Siblings { return store.NewMessageExtStore(r) })
	}
	if d.Senders == nil {
		d.Senders = roleOf[Senders](d.Repo, func(r orm.Context) Senders { return store.NewThreadExtStore(r) })
	}
	if d.ChatRows == nil {
		d.ChatRows = roleOf[ChatRows](d.Repo, func(r orm.Context) ChatRows { return store.NewChatExtStore(r) })
	}
	if d.Projects == nil {
		d.Projects = roleOf[Projects](d.Repo, func(r orm.Context) Projects { return store.NewProjectExtStore(r) })
	}
	if d.SpawnCalls == nil {
		d.SpawnCalls = roleOf[SpawnCalls](d.Repo, func(r orm.Context) SpawnCalls { return store.NewToolCallExtStore(r) })
	}
	return d
}

func fixtureTriggerReads(repo Repository) TriggerReads {
	return roleOf[TriggerReads](repo, func(r orm.Context) TriggerReads { return store.NewTriggerEventExtStore(r) })
}

func roleOf[T any](repo Repository, fromDB func(orm.Context) T) T {
	var zero T
	if r, ok := repo.(rowreads.Repo); ok {
		return fromDB(r)
	}
	if r, ok := repo.(T); ok {
		return r
	}
	return zero
}
