package lint

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestSlowLintTimingsNameTheSlowLanesSlowestFirst(t *testing.T) {
	outcomes := []lintStepOutcome{
		{name: "golangci-lint", ran: true, elapsed: 6*time.Minute + 11*time.Second},
		{name: "buf lint", ran: true, elapsed: time.Second},
		{name: "contract linter", ran: true, elapsed: 10 * time.Second},
		{name: "graph lint", unscoped: true},
	}
	var b strings.Builder
	printSlowLintTimings(&b, outcomes, 6*time.Minute+43*time.Second, 2*time.Minute)
	want := "⏱  lint took 8m43s: waited 2m0s for a heavy slot, golangci-lint 6m11s, contract linter 10s\n"
	if b.String() != want {
		t.Errorf("timing line\n got: %q\nwant: %q", b.String(), want)
	}
}

func TestFastLintRunPrintsNoTimings(t *testing.T) {
	var b strings.Builder
	printSlowLintTimings(&b, []lintStepOutcome{{name: "golangci-lint", ran: true, elapsed: 40 * time.Second}}, 50*time.Second, 0)
	if b.Len() != 0 {
		t.Errorf("a run under a minute printed timings: %q", b.String())
	}
}

func TestSlotWaitRidesTheContext(t *testing.T) {
	if got := slotWaitFrom(withSlotWait(context.Background(), 3*time.Second)); got != 3*time.Second {
		t.Errorf("slot wait = %v, want 3s", got)
	}
	if got := slotWaitFrom(context.Background()); got != 0 {
		t.Errorf("no slot wait recorded = %v, want 0", got)
	}
}
