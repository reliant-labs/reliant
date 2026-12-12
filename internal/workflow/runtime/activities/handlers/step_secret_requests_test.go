package handlers

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/stepsecrets"
)

type recordingFiler struct {
	calls []string
	err   error
}

func (f *recordingFiler) FileRefusedSecret(_ context.Context, runID string, ref stepsecrets.Ref, host string) (string, error) {
	f.calls = append(f.calls, runID+" "+ref.Environment+"/"+ref.Name+" "+host)
	return "cr-1", f.err
}

// Only a not-listed refusal, with a host to pin, files a request; the step's
// error then says so. Every other refusal files nothing and says nothing more.
func TestRequestRefusedSecretFilesOnlyANotListedRefusal(t *testing.T) {
	ref := &stepsecrets.Ref{Environment: "reliant/prod", Name: "ATTIO_SECRET"}
	notListed := &stepsecrets.DeniedError{Reason: "not listed", NotListed: ref}
	for name, tc := range map[string]struct {
		err      error
		host     string
		filerErr error
		filed    bool
	}{
		"not listed":           {err: notListed, host: "api.attio.com", filed: true},
		"another refusal":      {err: &stepsecrets.DeniedError{Reason: "host"}, host: "api.attio.com"},
		"not a refusal":        {err: errors.New("unavailable"), host: "api.attio.com"},
		"no host":              {err: notListed},
		"filing fails quietly": {err: notListed, host: "api.attio.com", filerErr: errors.New("down")},
	} {
		t.Run(name, func(t *testing.T) {
			f := &recordingFiler{err: tc.filerErr}
			a := (&ActionActivity{}).WithSecretRequests(f)
			got := a.requestRefusedSecret(context.Background(), "run-1", tc.err, tc.host)
			if tc.filed {
				assert.Equal(t, []string{"run-1 reliant/prod/ATTIO_SECRET api.attio.com"}, f.calls)
				assert.Contains(t, got, "owners and admins")
				return
			}
			if tc.filerErr == nil {
				assert.Empty(t, f.calls)
			}
			assert.Empty(t, got)
		})
	}
	assert.Empty(t, (&ActionActivity{}).requestRefusedSecret(context.Background(), "run-1", notListed, "api.attio.com"), "no filer")
}

func TestStepHost(t *testing.T) {
	for raw, want := range map[string]string{
		"https://API.Attio.com/v2/records": "api.attio.com",
		"https://api.attio.com:443/x":      "api.attio.com",
		"https://api.attio.com:8443/x":     "",
		"http://api.attio.com/x":           "",
		"{{ inputs.url }}":                 "",
		"":                                 "",
	} {
		assert.Equal(t, want, stepHost(map[string]any{"url": raw}), raw)
	}
	assert.Empty(t, stepHost(map[string]any{}))
}
