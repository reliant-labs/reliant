package plan

import (
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
)

// RealDeps is the Deps the composition root builds, over repo's database:
// the generated stores, with repo itself telling clients to refetch.
func RealDeps(repo *db.TestDB) Deps {
	o := repo.ORM()
	return Deps{
		Plans:   store.NewPlanExtStore(o),
		Tasks:   store.NewTaskExtStore(o),
		Threads: store.NewThreadExtStore(o),
		Chats:   store.NewChatExtStore(o),
		Refetch: chatupdates.Over(repo),
		DB:      o,
	}
}
