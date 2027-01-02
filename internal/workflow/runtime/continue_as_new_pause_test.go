// Copyright (c) 2027 Reliant Labs
package runtime

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A run that continues as new starts without a pause: one that was sent to its
// predecessor is not handed on. workflow.LatestPauseStanding relies on it, for
// it reads only the current execution's history and finds no signal there. A
// handoff that does carry a pause has to change that too.
func TestContinueAsNew_HandsOnNoPause(t *testing.T) {
	t.Parallel()
	seen := map[reflect.Type]bool{}
	var walk func(at string, typ reflect.Type)
	walk = func(at string, typ reflect.Type) {
		switch typ.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Map:
			walk(at, typ.Elem())
		case reflect.Struct:
			if seen[typ] {
				return
			}
			seen[typ] = true
			for i := range typ.NumField() {
				field := typ.Field(i)
				name := at + "." + field.Name
				assert.False(t, strings.Contains(strings.ToLower(field.Name), "pause"), "%s hands on a pause", name)
				walk(name, field.Type)
			}
		}
	}
	walk("WorkflowInput", reflect.TypeFor[WorkflowInput]())
	assert.True(t, seen[reflect.TypeFor[ResumeInput]()] && seen[reflect.TypeFor[SpawnHandoff]()])
}
