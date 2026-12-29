package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the committed renamed tests and timings together, not just synthetic
// names: a stale timing or a nightly rename must not silently lose coverage.
func TestCommittedSelectionsPreserveShardCoverage(t *testing.T) {
	tests, err := scanTests(cliDir)
	if err != nil {
		t.Fatal(err)
	}
	timings, err := readTimings(filepath.Join("..", "..", ".github", "e2e-timings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	declared := map[string]bool{}
	for _, test := range tests {
		if test.e2eFile {
			names = append(names, test.name)
			declared[test.name] = true
		}
	}
	for name := range timings {
		if !declared[name] {
			t.Errorf("timing %s names no declared e2e test", name)
		}
	}
	for _, selection := range []string{selectPR, selectAll} {
		selected, err := selectTests(names, selection)
		if err != nil {
			t.Fatal(err)
		}
		included := map[string]bool{}
		for _, name := range selected {
			included[name] = true
		}
		for _, name := range names {
			want := selection == selectAll || !strings.HasPrefix(name, "TestE2ENightly")
			if included[name] != want {
				t.Errorf("%s: inclusion of %s = %v, want %v", selection, name, included[name], want)
			}
		}
		for shards := 1; shards <= 6; shards++ {
			p, err := plan(selected, timings, fixtureGroups(tests), shards)
			if err != nil {
				t.Fatal(err)
			}
			assertPartition(t, selected, p)
			assertGroupsTogether(t, fixtureGroups(tests), p)
		}
	}
}
