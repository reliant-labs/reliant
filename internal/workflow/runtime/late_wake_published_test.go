package runtime

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/db"
)

// A late wake's fresh run pins the definitions anew, except a run of a
// published workflow version: the version is its definition, and no
// machine's catalog holds it to pin anew.
func TestLateWakeSuccessorKeepsAPublishedVersion(t *testing.T) {
	pin := db.PublishedCatalogPin("ver-1")
	fresh := lateWakeSuccessorInput(WorkflowInput{ExecContext: &ExecutionContext{CatalogPin: pin}})
	assert.Equal(t, pin, fresh.ExecContext.CatalogPin)

	snapshot := lateWakeSuccessorInput(WorkflowInput{ExecContext: &ExecutionContext{CatalogPin: "a-snapshot"}})
	assert.Empty(t, snapshot.ExecContext.CatalogPin)
}
