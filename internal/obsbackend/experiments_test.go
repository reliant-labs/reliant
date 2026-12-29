package obsbackend

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

// pagedChanges answers ListChanges in two pages and every readout with one
// whose doubles protojson wrote as strings.
type pagedChanges struct{ tokens []string }

func (p *pagedChanges) Call(_ context.Context, procedure string, req, out any) error {
	b, _ := json.Marshal(req)
	switch procedure {
	case procListChanges:
		var m struct {
			PageToken string `json:"pageToken"`
		}
		_ = json.Unmarshal(b, &m)
		p.tokens = append(p.tokens, m.PageToken)
		if m.PageToken == "" {
			return json.Unmarshal([]byte(`{"changes":[{"id":"a","key":"a","mode":"CHANGE_MODE_OFF"}],"nextPageToken":"p2"}`), out)
		}
		return json.Unmarshal([]byte(`{"changes":[{"id":"b","key":"b","mode":"CHANGE_MODE_EXPERIMENT","currentRun":{"id":"r_b","kind":"experiment"}}]}`), out)
	case procGetChangeReadout:
		return json.Unmarshal([]byte(`{"changeId":"x","key":"x","readoutEndReason":"now","verdict":"CHANGE_READOUT_VERDICT_NO_DATA",
"srm":{"pValue":"NaN","chiSquare":"Infinity","skipped":true},"arms":[{"variant":"control","rate":"0","assigned":"0"}]}`), out)
	}
	return nil
}

func TestCloudExperimentsPagesAndReadsNonFiniteDoublesAsZero(t *testing.T) {
	p := &pagedChanges{}
	res, err := Cloud{Env: "prod", EnvID: "env-1", OrgID: "org-1", Caller: p}.Experiments(context.Background(), ExperimentsRequest{Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := json.Marshal(res.Experiments); err != nil {
		t.Errorf("the experiments do not encode: %v", err)
	}
	if len(p.tokens) != 2 || p.tokens[1] != "p2" {
		t.Errorf("page tokens = %v, want the second page read", p.tokens)
	}
	if res.Changes != 2 || len(res.Experiments) != 2 {
		t.Fatalf("res = %+v", res)
	}
	e := res.Experiments[0]
	// JSON has no NaN or Infinity: they read as 0, so the document encodes.
	if e.Verdict != "no_data" || e.SRM.PValue != 0 || e.SRM.ChiSquare != 0 || len(e.Arms) != 1 {
		t.Errorf("experiment = %+v", e)
	}
}

func TestCloudExperimentsNeedsAnEnvironment(t *testing.T) {
	_, err := Cloud{Env: "prod", Caller: &pagedChanges{}}.Experiments(context.Background(), ExperimentsRequest{Limit: 5})
	var be *Error
	if !errors.As(err, &be) || be.Code != ExitUndetermined {
		t.Errorf("err = %v, want could-not-look", err)
	}
}
