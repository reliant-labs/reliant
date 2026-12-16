package main

import (
	"os/exec"
	"strings"
	"testing"
)

func TestMergeGateDeprecatedQueueCompatibility(t *testing.T) {
	gate := string(readRepo(t, "scripts/merge-gate.sh"))
	// Run the real argument parser without launching the gate or reading a checkout.
	start := strings.Index(gate, "base=\"\" amend=0")
	end := strings.Index(gate, "export GOFLAGS=")
	if start < 0 || end < start {
		t.Fatal("cannot locate gate argument parser")
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--queue"}, "queue=1 golangci=1 lint=0 vet="},
		{[]string{"--queue", "--skip-lint"}, "queue=1 golangci=1 lint=1 vet="},
		{nil, "queue=0 golangci=0 lint=0 vet=-vet=off"},
	} {
		cmd := exec.CommandContext(t.Context(), "bash", append([]string{"-c", gate[start:end] + `printf 'queue=%s golangci=%s lint=%s vet=%s\n' "$queue" "$skip_golangci" "$skip_lint" "$test_vet"`, "gate"}, tc.args...)...)
		cmd.Env = []string{"PATH=/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), tc.want) {
			t.Fatalf("args %v: %v\n%s", tc.args, err, out)
		}
		if len(tc.args) > 0 && !strings.Contains(string(out), "--queue is deprecated") {
			t.Fatalf("missing deprecation warning: %s", out)
		}
	}
	for _, want := range []string{
		`$([ "$queue" = 1 ] && echo --queue)`,
		`elif [ "$queue" = 1 ]; then echo queue >"$L/tier"`,
		`if [ "$queue" != 1 ] || echo "$files" | grep -qE '^proto/|^proto-vendor/|(^|/)buf[^/]*\.yaml$'; then`,
		`phase proto env CI_BASE="$base" CI_QUEUE_ENTRY="$queue"`,
		`phase migsafety env CI_BASE="$base" CI_QUEUE_ENTRY="$queue"`,
		`also=(); [ "$queue" = 1 ] && also=(-also HEAD^)`,
		`migration-order ${also[@]+"${also[@]}"}`,
	} {
		if !strings.Contains(gate, want) {
			t.Errorf("queue compatibility missing %q", want)
		}
	}
	if strings.Contains(gate[:start], "[--queue]") {
		t.Error("deprecated flag is recommended in usage")
	}
}
