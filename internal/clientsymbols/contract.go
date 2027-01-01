package clientsymbols

import "github.com/reliant-labs/forge/pkg/symbolicate"

// Service files and reads one env's client debug builds.
//
//forge:contract
type Service interface {
	Put(app, build string, inputs []string, opts symbolicate.AssembleOptions) (BuildInfo, error)
	Open(app, build string) (*symbolicate.Build, bool, error)
	Apps() []string
	Builds(app string) ([]BuildInfo, error)
}

// Deps locates the env's debug files on disk.
type Deps struct {
	Root string
}

// New opens the store rooted at deps.Root.
func New(deps Deps) Service { return Store(deps) }

var _ Service = Store{}
