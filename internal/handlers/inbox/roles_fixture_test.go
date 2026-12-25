package inbox_test

import (
	"github.com/reliant-labs/forge/pkg/orm"

	inbox "github.com/reliant-labs/reliant/internal/handlers/inbox"
	"github.com/reliant-labs/reliant/internal/store"
)

// withDeps is inbox.WithInboxDeps with the project read wired as the composition
// root wires it: the store over d.Repo's database when it has one, else
// d.Repo itself when it answers the read (a fixture).
func withDeps(d inbox.Deps) inbox.TestOption {
	if o, ok := d.Repo.(orm.Context); ok && d.ProjectRows == nil {
		d.ProjectRows = store.NewProjectExtStore(o)
	}
	if p, ok := d.Repo.(inbox.ProjectReader); ok && d.ProjectRows == nil {
		d.ProjectRows = p
	}
	if o, ok := d.Repo.(orm.Context); ok && d.Machines == nil {
		d.Machines = store.NewDaemonExtStore(o)
	}
	return inbox.WithInboxDeps(d)
}
