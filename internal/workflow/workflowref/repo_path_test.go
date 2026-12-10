package workflowref

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// One normalisation names a project workflow's file for the run identity a
// secret's access entry is matched against and for the digest a caller pins.
func TestCleanRepoPath(t *testing.T) {
	for in, want := range map[string]string{
		".reliant/workflows/a.yaml":          ".reliant/workflows/a.yaml",
		"svc//api/.reliant/workflows/a.yaml": "svc/api/.reliant/workflows/a.yaml",
		"./.reliant/workflows/a.yaml":        ".reliant/workflows/a.yaml",
		"a/./b/../c.yaml":                    "a/c.yaml",
		"a/b/":                               "a/b",
	} {
		got, ok := CleanRepoPath(in)
		assert.True(t, ok, in)
		assert.Equal(t, want, got, in)
	}
	for name, in := range map[string]string{
		"empty":              "",
		"dot":                ".",
		"rooted":             "/a/.reliant/workflows/x.yaml",
		"parent":             "../a",
		"parent after clean": "a/../../b",
		"only a parent":      "..",
		"backslash":          "a\\b",
		"newline":            "a\nb",
		"nul":                "a\x00b",
		"delete":             "a\x7fb",
		"too long":           strings.Repeat("a/", MaxRepoPathLen),
	} {
		_, ok := CleanRepoPath(in)
		assert.False(t, ok, name)
	}
}
