// Copyright (c) 2026 Reliant Labs

package adcall

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

type stubRunner struct{ res *httpaction.Result }

func (r stubRunner) RunAuthenticated(context.Context, *reliantv1.IntegrationManifest, *reliantv1.ActionSpec, map[string]any, httpaction.CredentialSource, httpaction.CallSite) (*httpaction.Result, error) {
	return r.res, nil
}

// A tool error that does not say whether the call reached the platform (a
// 5xx, a timeout) is uncertain; a refusal or a rate limit is not.
func TestCallMarksUncertainAnswers(t *testing.T) {
	for _, tc := range []struct {
		name      string
		res       httpaction.Result
		uncertain bool
	}{
		{"a 502", httpaction.Result{IsError: true, Retryable: true, StatusCode: http.StatusBadGateway}, true},
		{"a timeout", httpaction.Result{IsError: true, Retryable: true}, true},
		{"a rate limit", httpaction.Result{IsError: true, Retryable: true, StatusCode: http.StatusTooManyRequests}, false},
		{"a refusal", httpaction.Result{IsError: true, StatusCode: http.StatusForbidden}, false},
		{"a success", httpaction.Result{Content: `{"id":"c-1"}`}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := tc.res
			c, err := New(Deps{Runner: stubRunner{res: &res}, Members: func(string, string) httpaction.CredentialSource { return nil }})
			require.NoError(t, err)
			out, err := c.Call(context.Background(), gtm.Actor{UserID: "u", OrgID: "o", Kind: gtm.ActorPerson},
				gtm.AdCallInput{ConnectionID: "conn", Action: "cogny/meta_ads_create_campaign@1", Args: map[string]any{}})
			require.NoError(t, err)
			assert.Equal(t, tc.res.IsError, out.IsError)
			assert.Equal(t, tc.uncertain, out.Uncertain)
		})
	}
}
