package wfcel

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"cel.dev/cel-go/cel"
	"github.com/stretchr/testify/require"
)

func TestParserParsesAnExpressionOnce(t *testing.T) {
	t.Parallel()
	p := NewParser(parseEnv)
	first, issues, err := p.Parse("inputs.a && nodes.b.ok")
	require.NoError(t, err)
	require.Nil(t, issues)
	again, _, _ := p.Parse("inputs.a && nodes.b.ok")
	require.Same(t, first, again)
	other, _, _ := p.Parse("inputs.a || nodes.b.ok")
	require.NotSame(t, first, other)
}

// A syntax error is reported every time it is asked for, with its position.
func TestParserReportsASyntaxErrorEveryTime(t *testing.T) {
	t.Parallel()
	p := NewParser(parseEnv)
	for range 2 {
		tree, issues, err := p.Parse("inputs.a &&")
		require.NoError(t, err)
		require.Nil(t, tree)
		require.Error(t, issues.Err())
		require.NotEmpty(t, issues.Errors())
	}
	require.Zero(t, p.trees.len())
}

// Users write the expressions, so what a Parser keeps is bounded.
func TestParserKeepsABoundedNumberOfShortExpressions(t *testing.T) {
	t.Parallel()
	p := NewParser(parseEnv)
	long := "'" + strings.Repeat("x", parseCacheMaxLen) + "'"
	tree, issues, err := p.Parse(long)
	require.NoError(t, err)
	require.Nil(t, issues)
	require.NotNil(t, tree)
	require.Zero(t, p.trees.len(), "a long expression is parsed, not kept")
	for i := range parseCacheSize + 10 {
		_, _, err := p.Parse(fmt.Sprint(i))
		require.NoError(t, err)
	}
	require.Equal(t, parseCacheSize, p.trees.len())
}

func TestParserWithoutAnEnvironmentFails(t *testing.T) {
	t.Parallel()
	p := NewParser(func() (*cel.Env, error) { return nil, errors.New("no environment") })
	_, _, err := p.Parse("true")
	require.EqualError(t, err, "no environment")
}

// Trees are shared, so every question asked of one only reads it (run with
// -race).
func TestReferencesReadASharedTree(t *testing.T) {
	t.Parallel()
	const expr = "has(inputs.shared) && inputs.list.exists(x, x == nodes.a.out)"
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				refs, err := ReferencesOf([]string{expr}, CELInputs)
				if err != nil || fmt.Sprint(refs.Fields) != "[list shared]" {
					t.Errorf("ReferencesOf = %+v, %v", refs, err)
				}
				if hit, err := TemplateReferencesAny("{{"+expr+"}}", []CELNamespace{CELNodes}); err != nil || !hit {
					t.Errorf("TemplateReferencesAny = %v, %v", hit, err)
				}
			}
		}()
	}
	wg.Wait()
}
