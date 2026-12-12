// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCRMOptionalListsDoNotClearCompany(t *testing.T) {
	f := newFixture(t)
	conn := f.enableAttio(t)
	m := mustMapping(t, conn.MappingJSON)
	for _, domain := range []string{"", "example.com"} {
		for _, verb := range []*CRMHTTPMapping{m.ContactUpsert.HTTP, m.DealStage.HTTP.Create} {
			vars := crmVars{"contact.email": "ada@example.com", "contact.name_last_first": "Example, Ada", "contact.crm_id": "rec-person", "deal.name": "Ada", "stage.crm": "Contacted", "crm.owner_member_id": "wm-owner", "account.domain": domain}
			call, err := renderCRMHTTP(*verb, vars)
			require.NoError(t, err)
			var body struct {
				Data struct {
					Values map[string]any `json:"values"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(call.Body, &body))
			attribute := "company"
			if verb == m.DealStage.HTTP.Create {
				attribute = "associated_company"
			}
			if domain == "" {
				assert.NotContains(t, body.Data.Values, attribute)
				// Model the CRM's partial update of a person already at a company.
				existing := map[string]any{attribute: []any{"existing-company"}}
				for k, v := range body.Data.Values {
					existing[k] = v
				}
				assert.Equal(t, []any{"existing-company"}, existing[attribute])
			} else {
				assert.Equal(t, []any{domain}, body.Data.Values[attribute])
			}
		}
	}
	raw, err := renderCRMArgs(json.RawMessage(`{"literal":[],"optional":["{{account.domain?}}"]}`), crmVars{})
	require.NoError(t, err)
	assert.JSONEq(t, `{"literal":[]}`, string(raw))
}

func TestCRMReadySerializesUpsertSnapshots(t *testing.T) {
	f := newFixture(t)
	f.enableCRM(t, testCRMMapping)
	c := f.prospectCampaign(t)
	p := f.prospect(t, agent, c.ID, "Old Name", "ann@acme.example", "acme.example")
	svc := f.svc.(*service)
	contact, err := f.store.GetContact(ctx(), orgA, p.ContactID)
	require.NoError(t, err)
	account, err := f.store.GetAccount(ctx(), orgA, *contact.AccountID)
	require.NoError(t, err)
	f.advance(time.Second)
	contact.Name, account.Name = "New Name", "New Company"
	require.NoError(t, svc.crmContactChanged(ctx(), contact))
	require.NoError(t, svc.crmAccountChanged(ctx(), account))
	ready := func() ListCrmOutboxResult {
		res, err := f.svc.ListCrmOutbox(ctx(), agent, ListCrmOutboxInput{ReadyOnly: true})
		require.NoError(t, err)
		return res
	}
	first := ready()
	require.Len(t, first.Rows, 2)
	assert.True(t, first.More)
	// A retrying older write continues to block the newer snapshot.
	_, err = f.svc.AckCrmSync(ctx(), agent, AckCrmSyncInput{ID: first.Rows[0].ID, Status: CRMFailed, Error: "timeout"})
	require.NoError(t, err)
	again := ready()
	require.Len(t, again.Rows, 2)
	for i, row := range first.Rows {
		assert.Equal(t, row.ID, again.Rows[i].ID)
		_, err := f.svc.AckCrmSync(ctx(), agent, AckCrmSyncInput{ID: row.ID, Status: CRMDone, CRMRef: "rec-" + string(row.Kind)})
		require.NoError(t, err)
	}
	second := ready()
	require.Len(t, second.Rows, 2)
	for _, row := range second.Rows {
		assert.NotEqual(t, first.Rows[0].ID, row.ID)
		assert.NotEqual(t, first.Rows[1].ID, row.ID)
		assert.Contains(t, string(row.Payload), "New ")
	}
}

func TestAckCRMNullResponseReachesAttemptCap(t *testing.T) {
	for _, response := range []json.RawMessage{nil, json.RawMessage(`null`), json.RawMessage(`not JSON`)} {
		t.Run(string(response), func(t *testing.T) {
			f := newFixture(t)
			f.enableAttio(t)
			c := f.prospectCampaign(t)
			f.prospect(t, agent, c.ID, "Ann Lee", "ann@acme.example", "acme.example")
			row := f.outbox(t, CRMPending)[0]
			for attempt := 1; attempt <= MaxCRMAttempts; attempt++ {
				result, err := f.svc.AckCrmSync(ctx(), agent, AckCrmSyncInput{ID: row.ID, Status: CRMDone, Response: response})
				require.NoError(t, err)
				assert.Equal(t, int32(attempt), result.Row.Attempts)
				assert.NotEmpty(t, result.Row.LastError)
				want := CRMPending
				if attempt == MaxCRMAttempts {
					want = CRMFailed
				}
				assert.Equal(t, want, result.Row.Status)
			}
		})
	}
}

func TestCRMWorkflowRequiresJSONResponses(t *testing.T) {
	for _, tmpl := range DefaultWorkflowTemplates() {
		if tmpl.Purpose != WorkflowCRMSync {
			continue
		}
		// attio/request@1 reads every response as JSON: a 2xx that is not
		// JSON fails the step (internal/integrations/catalog/attio).
		require.Positive(t, strings.Count(tmpl.Definition, "uses: attio/request@1"))
		assert.NotContains(t, tmpl.Definition, "uses: http/request@1")
	}
}
