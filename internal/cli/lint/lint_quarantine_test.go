package lint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeQuarantineEntry(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// An entry past its expires_at is a quarantine-overdue error naming the
// test, its owner and issue, and the fix; one with no owner is a
// quarantine-unowned warning; an owned entry in date is clean.
func TestQuarantineLint(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeQuarantineEntry(t, root, "ci/quarantine/go/internal/billing/TestRefund.yaml",
		"lang: go\npackage: example.com/m/internal/billing\ntest: TestRefund\nowner: ana@example.com\nissue: https://example.com/i/12\nexpires_at: 2026-12-11T01:34:39Z\n")
	writeQuarantineEntry(t, root, "ci/quarantine/go/internal/cart/TestCart.yaml",
		"lang: go\npackage: example.com/m/internal/cart\ntest: TestCart\nexpires_at: 2027-01-01T00:00:00Z\n")
	writeQuarantineEntry(t, root, "ci/quarantine/go/_root/TestFine.yaml",
		"lang: go\npackage: example.com/m\ntest: TestFine\nowner: bo\nexpires_at: 2027-01-01T00:00:00Z\n")

	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	fs := collectQuarantineJSON(root, now)
	if len(fs) != 2 {
		t.Fatalf("findings = %+v, want one overdue and one unowned", fs)
	}
	byRule := map[string]lintJSONFinding{}
	for _, f := range fs {
		byRule[f.Rule] = f
	}
	over := byRule[ruleQuarantineOverdue]
	if over.Severity != "error" || over.File != "ci/quarantine/go/internal/billing/TestRefund.yaml" ||
		!strings.Contains(over.Message, "go:example.com/m/internal/billing:TestRefund") ||
		!strings.Contains(over.Message, "owner ana@example.com") || !strings.Contains(over.Message, "https://example.com/i/12") ||
		!strings.Contains(over.FixHint, "delete the test or rewrite it") || !strings.Contains(over.FixHint, "forge test quarantine remove go:example.com/m/internal/billing:TestRefund") {
		t.Errorf("overdue finding = %+v", over)
	}
	unowned := byRule[ruleQuarantineUnowned]
	if unowned.Severity != "warning" || unowned.File != "ci/quarantine/go/internal/cart/TestCart.yaml" || !strings.Contains(unowned.Message, "no owner") {
		t.Errorf("unowned finding = %+v", unowned)
	}

	// Only the overdue error gates; the rollout table softens it before
	// its GatesFrom.
	if _, gated, _ := collectQuarantineLane(&lintRunCtx{cwd: root}); !gated {
		t.Error("an overdue entry must make the lane gate")
	}
	if ro, ok := lintRollouts[ruleQuarantineOverdue]; !ok || ro.GatesFrom == "" {
		t.Errorf("quarantine-overdue rollout = %+v, %v; want a warn-first window", ro, ok)
	}
}

// The lane runs only where there is a quarantine list, and an in-date, owned
// list is clean and does not gate.
func TestQuarantineLintLane(t *testing.T) {
	t.Parallel()
	step := findStep(t, quarantineLane)
	if !step.gates {
		t.Fatal("the quarantine lane must gate (through the rollout)")
	}
	empty := t.TempDir()
	if run, _ := step.shouldRun(&lintRunCtx{cwd: empty}); run {
		t.Error("the lane ran in a project with no ci/quarantine/")
	}
	root := t.TempDir()
	writeQuarantineEntry(t, root, "ci/quarantine/go/x/TestX.yaml", "lang: go\npackage: example.com/m/x\ntest: TestX\nowner: bo\nexpires_at: 2999-01-01T00:00:00Z\n")
	if run, _ := step.shouldRun(&lintRunCtx{cwd: root}); !run {
		t.Fatal("the lane did not run beside ci/quarantine/")
	}
	if fs, gated, err := step.collect(&lintRunCtx{cwd: root}); len(fs) != 0 || gated || err != nil {
		t.Errorf("clean list = %+v, gated %v, %v", fs, gated, err)
	}
}
