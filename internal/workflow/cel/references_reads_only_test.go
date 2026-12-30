// Copyright (c) 2026 Reliant Labs
package wfcel

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// ReadsOnly takes only what it can tell came from literals, the run's id and
// name, and the inputs it is given.
func TestReadsOnly(t *testing.T) {
	t.Parallel()

	written := func(field string) bool { return field == "repo" }
	for _, expr := range []string{
		`'acme'`,
		`['a', 'b']`,
		`inputs.repo`,
		`inputs.repo.split('/')[0]`,
		`has(inputs.repo) ? inputs.repo : 'acme/web'`,
		`workflow.id + '-' + workflow.name`,
		`['a', 'b'].map(x, x + inputs.repo)`,
		`{'owner': inputs.repo}`,
	} {
		assert.True(t, ReadsOnly([]string{expr}, written), expr)
	}
	for _, expr := range []string{
		`inputs.other`,
		`inputs`,
		`inputs['repo']`,
		`inputs[nodes.a.name]`,
		`nodes.a.output`,
		`has(nodes.a) ? 'a' : 'b'`,
		`outputs.x`,
		`iter.item`,
		`trigger.payload.repo`,
		`workflow.inputs.repo`,
		`workflow.prompt`,
		`workflow`,
		`thread.id`,
		`['a'].map(inputs, inputs)`,
		`[nodes.a.x].map(x, x)`,
		`(`,
	} {
		assert.False(t, ReadsOnly([]string{expr}, written), expr)
	}
	assert.False(t, ReadsOnly([]string{`inputs.repo`, `nodes.a.x`}, written), "every expression counts")
}
