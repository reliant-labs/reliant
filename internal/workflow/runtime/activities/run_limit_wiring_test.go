// Copyright (c) 2025 Reliant Labs
package activities

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
)

// Every activity RegisterAll builds that decides by its run's limit can read
// it. An activity is found by what it holds, not by its name: one that keeps
// launch limits says whether it was given what to read them from.
func TestRegisterAllWiresWhatDecidesByTheRunsLimit(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	registry := v2.NewActivityRegistry(v2.ActivityRegistryDeps{Store: rowreads.WithRepo(repo), Workflows: store.NewWorkflowExtStore(repo.ORM())})
	RegisterAll(registry, &Activities{
		Repo: repo.ORM(), CatalogPins: catalogpintest.New(t, repo),
		ToolsFactory: tools.NewToolsFactory(&tools.ToolsOptions{Repo: repo.ORM()}), ConfigProvider: emptyConfigProvider{},
	})

	var readers []string
	for name, act := range registry.Instances() {
		reader, ok := act.(handlers.RunLimitReader)
		if !ok {
			assert.False(t, keepsLaunchLimits(reflect.TypeOf(act), map[reflect.Type]bool{}),
				"%s keeps launch limits and does not implement handlers.RunLimitReader, so its wiring is not checked", name)
			continue
		}
		readers = append(readers, name)
		assert.True(t, reader.ReadsRunLimit(), "%s was built without what its run's limit is read from", name)
	}
	require.NotEmpty(t, readers)
}

// keepsLaunchLimits reports whether a value of typ holds launch limits, in
// itself or in an activity it holds.
func keepsLaunchLimits(typ reflect.Type, seen map[reflect.Type]bool) bool {
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ.Name() == "launchLimits" {
		return true
	}
	if typ.Kind() != reflect.Struct || seen[typ] {
		return false
	}
	seen[typ] = true
	for i := range typ.NumField() {
		if keepsLaunchLimits(typ.Field(i).Type, seen) {
			return true
		}
	}
	return false
}
