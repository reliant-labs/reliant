package kclrender

import (
	"context"
	"reflect"
	"testing"
)

func TestReleaseDArgs(t *testing.T) {
	if got := ReleaseDArgs(context.Background()); got != nil {
		t.Fatalf("unbound render must emit no release binding, got %v", got)
	}
	if got := ReleaseDArgs(WithRelease(context.Background(), "")); got != nil {
		t.Fatalf("an empty release must stay unbound, got %v", got)
	}
	// Quoted, so an all-digit version stays a KCL str (cf. image_tag).
	want := []string{`release_version="20261010"`}
	if got := ReleaseDArgs(WithRelease(context.Background(), "20261010")); !reflect.DeepEqual(got, want) {
		t.Fatalf("ReleaseDArgs = %v, want %v", got, want)
	}
}

// TestReleaseSeqsDArgs pins the release order binding render.k decodes: a
// quoted JSON string after release_version, keys sorted, merged across
// bindings, and absent when nothing is known.
func TestReleaseSeqsDArgs(t *testing.T) {
	ctx := WithReleaseSeqs(context.Background(), nil)
	if got := ReleaseDArgs(ctx); got != nil {
		t.Fatalf("an empty order must stay unbound, got %v", got)
	}
	ctx = WithReleaseSeqs(WithRelease(context.Background(), "r30"), map[string]int64{"r30": 300})
	ctx = WithReleaseSeqs(ctx, map[string]int64{"r20": 200})
	want := []string{`release_version="r30"`, `release_seqs="{\"r20\":200,\"r30\":300}"`}
	if got := ReleaseDArgs(ctx); !reflect.DeepEqual(got, want) {
		t.Fatalf("ReleaseDArgs = %v, want %v", got, want)
	}
	if got := ReleaseSeqs(ctx); !reflect.DeepEqual(got, map[string]int64{"r20": 200, "r30": 300}) {
		t.Fatalf("ReleaseSeqs = %v", got)
	}
	// A later binding of the same id replaces it, and never writes through
	// to the order an outer ctx holds.
	outer := ctx
	_ = WithReleaseSeqs(outer, map[string]int64{"r30": 301})
	if got := ReleaseSeqs(outer)["r30"]; got != 300 {
		t.Fatalf("an inner binding changed the outer order: r30 = %d", got)
	}
}

// TestRelease pins the getter the frontend build reads FORGE_RELEASE from: the
// same value ReleaseDArgs binds into the render, so a frontend and the
// workloads beside it can never report different releases.
func TestRelease(t *testing.T) {
	if got := Release(context.Background()); got != "" {
		t.Fatalf("unbound ctx must report no release, got %q", got)
	}
	if got := Release(WithRelease(context.Background(), "20261011.184732-0b1d2c3e4f5a")); got != "20261011.184732-0b1d2c3e4f5a" {
		t.Fatalf("Release = %q, want the bound version", got)
	}
}
