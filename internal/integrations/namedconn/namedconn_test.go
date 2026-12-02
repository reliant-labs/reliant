// Copyright (c) 2025 Reliant Labs

package namedconn_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/reliant-labs/reliant/internal/integrations/namedconn"
)

func TestNamable(t *testing.T) {
	t.Parallel()
	assert.True(t, namedconn.Namable("github"))
	assert.True(t, namedconn.Namable("http"), "http__request takes a connection too, so a node may pin it")
	assert.False(t, namedconn.Namable("gitlab"))
	assert.Contains(t, namedconn.Integrations(), "github")

	tools := namedconn.Tools("github")
	assert.Contains(t, tools, "github__user_get")
	assert.Contains(t, tools, "github__pr_get")
	id, ok := namedconn.IntegrationOf("github__user_get")
	assert.True(t, ok)
	assert.Equal(t, "github", id)
	_, ok = namedconn.IntegrationOf("shell")
	assert.False(t, ok)
}

func TestFromValuesAndBindings(t *testing.T) {
	t.Parallel()
	named, err := namedconn.FromValues(map[string]*structpb.Value{
		"github": structpb.NewStringValue(" conn_org_1 "),
		"slack":  structpb.NewStringValue(""),
		"gmail":  structpb.NewNullValue(),
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"github": "conn_org_1"}, named, "empty and null name nothing")

	bound := namedconn.Bindings(named)
	for _, tool := range namedconn.Tools("github") {
		assert.Equal(t, "conn_org_1", bound[tool])
	}
	assert.Len(t, bound, len(namedconn.Tools("github")))

	_, err = namedconn.FromValues(map[string]*structpb.Value{"github": structpb.NewNumberValue(7)})
	assert.Error(t, err)
	_, err = namedconn.FromValues(map[string]*structpb.Value{"gitlab": structpb.NewStringValue("x")})
	assert.Error(t, err)
}
