// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"

	forgecli "github.com/reliant-labs/forge/cli"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countEmbeddedRenders counts how often the embedded forge renders a guide.
// before, when set, runs at the start of each render.
func countEmbeddedRenders(t *testing.T, before func()) *atomic.Int64 {
	t.Helper()
	var n atomic.Int64
	prev := renderEmbeddedGuide
	t.Cleanup(func() { renderEmbeddedGuide = prev })
	renderEmbeddedGuide = func(root string) ([]byte, error) {
		n.Add(1)
		if before != nil {
			before()
		}
		return prev(root)
	}
	return &n
}

// A project on the embedded forge had its guide rendered on every read of its
// config: every MCP load and every config watch poll. They share one render.
func TestForgeMemory_TheEmbeddedGuideIsRenderedOnce(t *testing.T) {
	useFakePinnedForges(t)
	renders := countEmbeddedRenders(t, nil)
	dir := forgeDir(t, "plain", "")
	writeRepoFile(t, dir, "reliant.md", "user notes")
	want, err := forgecli.RenderProjectMemory(dir)
	require.NoError(t, err)

	for range 3 {
		record, err := (&filesystemConfigStore{}).GetProjectConfigRecord(context.Background(), dir) // an MCP load
		require.NoError(t, err)
		require.NotNil(t, record.ProjectMemoryMD)
		require.Equal(t, string(want)+"\n\nuser notes", *record.ProjectMemoryMD)
		_, err = buildProjectSnapshot(dir) // a watch poll
		require.NoError(t, err)
	}
	require.EqualValues(t, 1, renders.Load(), "the guide of an unchanged project was rendered again")
}

func TestForgeMemory_LoadsAtOnceShareOneEmbeddedRender(t *testing.T) {
	useFakePinnedForges(t)
	dir := forgeDir(t, "plain", "")
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		renders := countEmbeddedRenders(t, func() { <-release })
		const loads = 8
		guides := make(chan string, loads)
		for range loads {
			go func() {
				guide, _ := forgeFrameworkMemory(dir)
				guides <- string(guide)
			}()
		}
		synctest.Wait() // every load is in the render or waits for it
		assert.EqualValues(t, 1, renders.Load(), "loads at once rendered the guide more than once")
		close(release)
		first := <-guides
		assert.NotEmpty(t, first)
		for range loads - 1 {
			assert.Equal(t, first, <-guides)
		}
	})
}

// The guide describes the project's own files, so an edit to any it is
// rendered from shows on the next load. Each step compares the served guide
// with a fresh render, and checks that the edit moved the guide at all.
func TestForgeMemory_AnEditShowsInTheEmbeddedGuideAtOnce(t *testing.T) {
	useFakePinnedForges(t)
	type step struct {
		what, dir, file, body string
	}
	run := func(t *testing.T, root string, steps []step) {
		t.Helper()
		served, ok := forgeFrameworkMemory(root)
		require.True(t, ok)
		for _, s := range steps {
			writeRepoFile(t, filepath.Join(root, s.dir), s.file, s.body)
			fresh, err := forgecli.RenderProjectMemory(root)
			require.NoError(t, err, s.what)
			require.NotEqual(t, string(served), string(fresh), "%s: the guide does not depend on it, so this step proves nothing", s.what)
			served, ok = forgeFrameworkMemory(root)
			require.True(t, ok, s.what)
			require.Equal(t, string(fresh), string(served), "%s: a stale guide was served", s.what)
		}
	}

	t.Run("an adopted app", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "app")
		writeRepoFile(t, root, "forge.yaml", "name: app\n")
		writeRepoFile(t, filepath.Join(root, "db", "migrations"), "0001_init.sql", "create table t(id int);\n")
		run(t, root, []step{
			{"a migration that names its tool", "db/migrations", "0001_init.sql", "-- +goose Up\ncreate table t(id int);\n"},
			{"the project's test command", ".", "Taskfile.yml", "version: '3'\ntasks:\n  test: {cmds: [go test ./...]}\n"},
			{"monitoring in forge.yaml", ".", "forge.yaml", "name: app\nmonitoring: true\n"},
			{"a frontend", "frontends/web", "vite.config.ts", ""},
			{"a deploy env", "deploy/kcl/staging", "main.k", ""},
			{"the project's name", ".", "forge.yaml", "name: renamed\nmonitoring: true\n"},
		})
	})

	t.Run("migrations in a directory of their own", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "app")
		writeRepoFile(t, root, "forge.yaml", "name: app\ndatabase:\n  migrations_dir: sql/changes\n")
		writeRepoFile(t, filepath.Join(root, "sql", "changes"), "0001_init.sql", "create table t(id int);\n")
		run(t, root, []step{
			{"a migration that names its tool", "sql/changes", "0001_init.sql", "-- migrate:up\ncreate table t(id int);\n"},
		})
	})

	// The marker's place decides which service it marks.
	t.Run("a service forge does not manage", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "svc")
		writeRepoFile(t, root, "forge.yaml", "name: svc\nmodule_path: example.com/svc\n")
		writeRepoFile(t, root, "go.mod", "module example.com/svc\n")
		const protos, file = "proto/services/billing/v1", "billing.proto"
		proto := func(header, above string) string {
			return "syntax = \"proto3\";\n\npackage billing.v1;\n" + header + "\n" + above + "service BillingService {}\n"
		}
		writeRepoFile(t, filepath.Join(root, protos), file, proto("", ""))
		run(t, root, []step{
			{"named in the header", protos, file, proto("// forge:unmanaged BillingService: kept as it is\n", "")},
			{"no marker", protos, file, proto("", "")},
			{"above a blank line", protos, file, proto("", "// forge:unmanaged\n\n")},
			{"a message takes the marker", protos, file, proto("", "// forge:unmanaged\n\nmessage Charge {}\n\n")},
			{"directly above", protos, file, proto("", "message Charge {}\n\n// forge:unmanaged\n")},
		})
	})
}

func TestForgeMemory_AnEditTheGuideDoesNotReadKeepsIt(t *testing.T) {
	useFakePinnedForges(t)
	renders := countEmbeddedRenders(t, nil)
	dir := forgeDir(t, "plain", "")
	// A first internal/ would change the root's listing, which is in the key.
	writeRepoFile(t, filepath.Join(dir, "internal", "billing"), "charge.go", "package billing\n")
	_, _ = forgeFrameworkMemory(dir)
	writeRepoFile(t, filepath.Join(dir, "internal", "refunds"), "refund.go", "package refunds\n")
	_, _ = forgeFrameworkMemory(dir)
	assert.EqualValues(t, 1, renders.Load())
}

// A guide rendered while the files moved is of neither state. A branch
// switched during a render and switched back must not bring it back.
func TestForgeMemory_AGuideRenderedWhileTheFilesMovedIsNotKept(t *testing.T) {
	useFakePinnedForges(t)
	dir := filepath.Join(t.TempDir(), "app")
	write := func(name string) { writeRepoFile(t, dir, "forge.yaml", "name: "+name+"\n") }
	write("before")
	switched := false
	countEmbeddedRenders(t, func() {
		if !switched {
			switched = true
			write("after")
		}
	})
	_, ok := forgeFrameworkMemory(dir)
	require.True(t, ok)
	require.True(t, switched)

	write("before")
	guide, ok := forgeFrameworkMemory(dir)
	require.True(t, ok)
	want, err := forgecli.RenderProjectMemory(dir)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(guide), "the guide of the other branch was served")
}

// The caller may append to what it gets.
func TestForgeMemory_TheKeptGuideIsNotTheCallers(t *testing.T) {
	useFakePinnedForges(t)
	dir := forgeDir(t, "plain", "")
	first, ok := forgeFrameworkMemory(dir)
	require.True(t, ok)
	want := string(first)
	for i := range first {
		first[i] = 'x'
	}
	again, ok := forgeFrameworkMemory(dir)
	require.True(t, ok)
	assert.Equal(t, want, string(again))
}
