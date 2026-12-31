package releasehealth

import "testing"

func TestNotEvaluatedCode(t *testing.T) {
	for e, want := range map[string]string{
		"regressed_issue": "regressed_issue",
		"new_issue: not evaluated (the prometheus source holds no logs)": "new_issue",
		"service:api": "",
		"inference: opt below inference_min_requests": "",
		"bogus: not evaluated (x)":                    "",
	} {
		if got := NotEvaluatedCode(e); got != want {
			t.Errorf("NotEvaluatedCode(%q) = %q, want %q", e, got, want)
		}
	}
	// An issue alert is judged as its issue unless the issue was not
	// evaluated, in either spelling.
	a := Alert{Rule: "NewIssue", Labels: map[string]string{LabelIssueID: "sfp1-x"}}
	if a.IssueCode() == "" {
		t.Skip("NewIssue is not an issue alert here")
	}
	if !mirrorsJudgedIssue(a, nil) || mirrorsJudgedIssue(a, []string{a.IssueCode() + ": not evaluated (no logs)"}) || mirrorsJudgedIssue(a, []string{a.IssueCode()}) {
		t.Error("mirrorsJudgedIssue ignores a not-evaluated issue")
	}
}
