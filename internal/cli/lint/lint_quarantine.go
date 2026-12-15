package lint

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/testflakes"
)

// The quarantine list (ci/quarantine/) is the gap between finding a flaky
// test and deleting or fixing it. A quarantined test's failures stop failing
// the lane (`forge test capture` forgives them), so an entry nobody acts on
// turns the list into a graveyard of tests that run, fail and are ignored.
// Every entry names an owner and expires (48h by default); these rules report
// the entries past their expiry, and the ones with nobody to act on them.
const (
	// ruleQuarantineOverdue is an entry past its expires_at. It warns
	// first (lint_rollout_table.go), then gates.
	ruleQuarantineOverdue = "quarantine-overdue"
	// ruleQuarantineUnowned is an entry with no owner. A warning only.
	ruleQuarantineUnowned = "quarantine-unowned"
)

// quarantineLane names the lane in the verdict.
const quarantineLane = "quarantine lint"

// quarantineShouldRun runs the lane where there is a quarantine list.
func quarantineShouldRun(rc *lintRunCtx) (bool, string) {
	return rc.cwd != "" && dirExists(filepath.Join(rc.cwd, filepath.FromSlash(testflakes.QuarantineDir))), ""
}

// collectQuarantineLane is the lane's collect: the findings at the current
// time, gating when any entry is overdue (the rollout grades it).
func collectQuarantineLane(rc *lintRunCtx) ([]lintJSONFinding, bool, error) {
	fs := collectQuarantineJSON(rc.cwd, time.Now())
	gated := false
	for _, f := range fs {
		gated = gated || f.Severity == "error"
	}
	return fs, gated, nil
}

// collectQuarantineJSON judges root's quarantine entries at now. An entry
// that cannot be read is skipped here: `forge test quarantine list` names it,
// and it forgives nothing.
func collectQuarantineJSON(root string, now time.Time) []lintJSONFinding {
	entries, _ := testflakes.QuarantineList(root)
	var out []lintJSONFinding
	for _, e := range entries {
		id := e.ID().String()
		owner := e.Owner
		if owner == "" {
			owner = "nobody"
		}
		issue := e.Issue
		if issue == "" {
			issue = "no issue"
		}
		remove := fmt.Sprintf("`forge test quarantine remove %s`", id)
		if e.Overdue(now) {
			out = append(out, lintJSONFinding{
				Rule:     ruleQuarantineOverdue,
				Severity: "error",
				File:     e.Path,
				Message: fmt.Sprintf("%s has been quarantined past its expiry (%s; owner %s; %s): its failures are still forgiven, so nothing gates on it",
					id, e.ExpiresAt.UTC().Format(time.RFC3339), owner, issue),
				FixHint: "delete the test or rewrite it as a deterministic test, and remove this entry in the same change (" + remove +
					"); flaky = delete or fix, and the quarantine is the gap between finding the flake and doing that",
			})
		}
		if strings.TrimSpace(e.Owner) == "" {
			out = append(out, lintJSONFinding{
				Rule:     ruleQuarantineUnowned,
				Severity: "warning",
				File:     e.Path,
				Message:  fmt.Sprintf("%s is quarantined with no owner: nobody is named to delete or fix it (%s)", id, issue),
				FixHint:  "add an `owner: <email or handle>` line to the entry: who deletes or fixes the test",
			})
		}
	}
	return out
}
