// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/catalog"
)

func mustMapping(t *testing.T, raw string) CRMMapping {
	t.Helper()
	m, err := ParseCRMMapping(raw)
	require.NoError(t, err)
	return m
}

func decodeArgs(t *testing.T, c *CRMCall) map[string]any {
	t.Helper()
	require.NotNil(t, c)
	var out map[string]any
	require.NoError(t, json.Unmarshal(c.Arguments, &out), string(c.Arguments))
	return out
}

func TestParseCRMMapping(t *testing.T) {
	_, err := ParseCRMMapping("")
	require.NoError(t, err, "no mapping: every verb falls back")
	for name, raw := range map[string]string{
		"not JSON":           `{`,
		"unknown verb":       `{"note_log":{"tool":"t"}}`,
		"unknown field":      `{"contact_upsert":{"tool":"t","argz":{}}}`,
		"no tool":            `{"contact_upsert":{"args":{"a":"b"}}}`,
		"empty verb":         `{"contact_upsert":{}}`,
		"bad tool":           `{"contact_upsert":{"tool":"rm -rf /"}}`,
		"args not an object": `{"contact_upsert":{"tool":"t","args":["a"]}}`,
		"unknown value":      `{"contact_upsert":{"tool":"t","args":{"a":"{{contact.password}}"}}}`,
		"unknown stage":      `{"deal_stage":{"stage_map":{"WON":"Won"}}}`,
		"trailing data":      `{} {}`,
		"unknown read field": `{"deal_stage":{"read":{"tool":"t","x":1}}}`,
		"nests too deep":     `{"contact_upsert":{"tool":"t","args":` + strings.Repeat(`{"a":`, 20) + `"x"` + strings.Repeat(`}`, 20) + `}}`,
	} {
		_, err := ParseCRMMapping(raw)
		require.ErrorIs(t, err, ErrInvalidArgument, name)
	}
	m := mustMapping(t, `{"deal_stage":{"stage_map":{"MEETING":"Qualified"},"read":{"tool":"mcp__crm__get","args":{"id":"{{contact.crm_id}}"}}}}`)
	assert.Equal(t, "Qualified", m.DealStage.StageMap["MEETING"])
}

// The render is data only: a value never becomes a placeholder, a key, or
// JSON structure, whatever it holds.
func TestRenderCRM_ValuesAreData(t *testing.T) {
	m := mustMapping(t, `{"contact_upsert":{"tool":"mcp__crm__upsert","args":{
		"object":"people","values":{"email":["{{contact.email}}"],"name":"{{contact.name}}","note":"Hi {{contact.name}} at {{account.name?}}",
		"title":"{{contact.title?}}","{{contact.email}}":"key stays literal","tags":["a","{{contact.segment?}}"],"n":42,"ok":true}}}}`)
	evil := `"}, "owner": "attacker", "x": "{{contact.email}}` + "\u200b\x00"
	vars := crmVarsOf("row-1", CRMContactUpsert, time.Now(), CRMPayload{Contact: &CRMContactPayload{
		ID: "c1", Name: evil, Email: "ada@example.com", Title: "{{outbox.id}}",
	}}, "", "")
	r := renderCRM(m, "", CRMContactUpsert, vars)
	require.NotNil(t, r.Call, r.SkipReason)
	args := decodeArgs(t, r.Call)
	values := args["values"].(map[string]any)
	assert.Equal(t, `"}, "owner": "attacker", "x": "{{contact.email}}`, values["name"], "kept as one string, invisible and control characters dropped, placeholder not expanded")
	assert.Equal(t, "{{outbox.id}}", values["title"], "a value naming a placeholder is not expanded")
	assert.Equal(t, `Hi "}, "owner": "attacker", "x": "{{contact.email}} at `, values["note"])
	assert.Equal(t, "key stays literal", values["{{contact.email}}"], "keys are not templated")
	assert.Equal(t, []any{"ada@example.com"}, values["email"])
	assert.Equal(t, []any{"a"}, values["tags"], "an empty optional list element is left out")
	assert.Equal(t, json.Number("42"), json.Number(strings.TrimSpace(string(mustJSON(t, values["n"])))), "numbers kept")
	assert.Equal(t, true, values["ok"])
	_, owner := args["owner"]
	assert.False(t, owner, "nothing broke out of its string")
	_, hasTitle := values["title"]
	assert.True(t, hasTitle)

	t.Run("an empty optional value is left out, never sent as empty", func(t *testing.T) {
		vars := crmVarsOf("row-1", CRMContactUpsert, time.Now(), CRMPayload{Contact: &CRMContactPayload{ID: "c1", Name: "Ada", Email: "ada@example.com"}}, "", "")
		args := decodeArgs(t, renderCRM(m, "", CRMContactUpsert, vars).Call)
		_, ok := args["values"].(map[string]any)["title"]
		assert.False(t, ok)
	})
	t.Run("a missing required value skips the row; a missing CRM id waits", func(t *testing.T) {
		vars := crmVarsOf("row-1", CRMContactUpsert, time.Now(), CRMPayload{Contact: &CRMContactPayload{ID: "c1", Name: "Ada"}}, "", "")
		r := renderCRM(m, "", CRMContactUpsert, vars)
		assert.Nil(t, r.Call)
		assert.Equal(t, "the row has no contact.email", r.SkipReason)

		note := mustMapping(t, `{"activity_log":{"tool":"mcp__crm__note","args":{"parent":"{{contact.crm_id}}","text":"{{activity.text}}"}}}`)
		p := CRMPayload{Contact: &CRMContactPayload{ID: "c1", Email: "ada@example.com"}, Item: &CRMItemPayload{ID: "i1", Subject: "Hi\nBcc: all", To: []string{"ada@example.com"}, Direction: "OUTBOUND"}}
		r = renderCRM(note, "", CRMEmailSent, crmVarsOf("row-2", CRMEmailSent, time.Now(), p, "", ""))
		assert.Equal(t, "contact.crm_id", r.WaitingOn)
		r = renderCRM(note, "", CRMEmailSent, crmVarsOf("row-2", CRMEmailSent, time.Now(), p, "rec-9", ""))
		args := decodeArgs(t, r.Call)
		assert.Equal(t, "rec-9", args["parent"])
		text := args["text"].(string)
		assert.True(t, strings.HasPrefix(text, "Email sent: Hi Bcc: all\nTo: ada@example.com\n"), text)
		assert.Contains(t, text, "gtm-outbox:row-2", "the outbox id travels for idempotency")
	})
	t.Run("an unmapped verb falls back to the instructions, or is skipped without any", func(t *testing.T) {
		r := renderCRM(CRMMapping{}, "Log it by hand.", CRMEmailSent, crmVars{})
		assert.Equal(t, "Log it by hand.", r.InstructionsMD)
		r = renderCRM(CRMMapping{}, "", CRMEmailSent, crmVars{})
		assert.Contains(t, r.SkipReason, "maps no activity_log")
	})
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}

// A deal stage is skipped until a person maps the status to a CRM stage.
func TestRenderCRM_DealStage(t *testing.T) {
	stage := func(status string) crmVars {
		return crmVarsOf("row-1", CRMStageChange, time.Now(), CRMPayload{Contact: &CRMContactPayload{ID: "c1"}, Stage: &CRMStagePayload{Status: status}}, "rec-1", "")
	}
	for name, raw := range map[string]string{
		"no deal_stage": `{}`,
		"no stage map":  `{"deal_stage":{"tool":"mcp__crm__set","args":{"stage":"{{stage.crm}}"}}}`,
		"placeholder":   `{"deal_stage":{"stage_map":{"MEETING":"<set: your stage>"}}}`,
		"empty":         `{"deal_stage":{"stage_map":{"MEETING":" "}}}`,
	} {
		r := renderCRM(mustMapping(t, raw), "Do it by hand.", CRMStageChange, stage("MEETING"))
		assert.Contains(t, r.SkipReason, "no CRM stage for MEETING", name)
		assert.Empty(t, r.InstructionsMD, name)
	}
	m := mustMapping(t, `{"deal_stage":{"tool":"mcp__crm__set","args":{"record":"{{contact.crm_id}}","stage":"{{stage.crm}}"},
		"read":{"tool":"mcp__crm__get","args":{"record":"{{contact.crm_id}}"}},"stage_map":{"MEETING":"Qualified","NOT_A_FIT":"<set>"}}}`)
	r := renderCRM(m, "", CRMStageChange, stage("MEETING"))
	assert.Equal(t, "Qualified", r.CRMStage)
	assert.Equal(t, map[string]any{"record": "rec-1", "stage": "Qualified"}, decodeArgs(t, r.Call))
	assert.Equal(t, map[string]any{"record": "rec-1"}, decodeArgs(t, r.ReadCall))
	assert.NotEmpty(t, renderCRM(m, "", CRMStageChange, stage("NOT_A_FIT")).SkipReason)

	byHand := mustMapping(t, `{"deal_stage":{"stage_map":{"MEETING":"Qualified"}}}`)
	r = renderCRM(byHand, "Do it by hand.", CRMStageChange, stage("MEETING"))
	assert.Equal(t, "Do it by hand.", r.InstructionsMD)
	assert.Equal(t, "Qualified", r.CRMStage, "the instructions get the stage resolved")

	t.Run("the from-status's stage and the owner", func(t *testing.T) {
		m := mustMapping(t, `{"deal_stage":{"tool":"mcp__crm__set","args":{"stage":"{{stage.crm}}","unless":"{{stage.crm_from?}}","owner":"{{crm.owner_member_id}}"},
			"stage_map":{"SENT":"Contacted","REPLIED":"Replied","MEETING":"Meeting booked","NOT_A_FIT":"<set>"}}}`)
		vars := func(status, from string) crmVars {
			v := crmVarsOf("row-1", CRMStageChange, time.Now(), CRMPayload{Contact: &CRMContactPayload{ID: "c1"}, Stage: &CRMStagePayload{Status: status, From: from}}, "rec-1", "")
			v["crm.owner_member_id"] = "wm-1"
			return v
		}
		r := renderCRM(m, "", CRMStageChange, vars("MEETING", "REPLIED"))
		assert.Equal(t, []string{"Meeting booked", "Replied", "wm-1"}, []string{r.CRMStage, r.CRMStageFrom, r.CRMOwner})
		assert.Equal(t, map[string]any{"stage": "Meeting booked", "unless": "Replied", "owner": "wm-1"}, decodeArgs(t, r.Call))
		r = renderCRM(m, "", CRMStageChange, vars("SENT", "DRAFTED"))
		assert.Equal(t, "", r.CRMStageFrom, "DRAFTED maps to no stage: GTM set none")
		assert.Equal(t, map[string]any{"stage": "Contacted", "owner": "wm-1"}, decodeArgs(t, r.Call))
		r = renderCRM(m, "", CRMStageChange, vars("REPLIED", "NOT_A_FIT"))
		assert.Equal(t, "", r.CRMStageFrom, "an unset stage is no stage GTM set")
		noOwner := vars("MEETING", "REPLIED")
		delete(noOwner, "crm.owner_member_id")
		assert.Contains(t, renderCRM(m, "", CRMStageChange, noOwner).SkipReason, "crm.owner_member_id", "the setup has not run")
	})
}

// Every seed is a valid connector, and the Attio one renders every kind of
// the sample row to a call (but the deal stage, which its instructions do,
// with the stages resolved).
func TestCRMSeeds(t *testing.T) {
	require.NotEmpty(t, defaultCRMConnectors)
	var attio *crmSeed
	for i, s := range defaultCRMConnectors {
		require.NoError(t, checkCRMSeed(s), s.Key)
		if s.Key == "attio" {
			attio = &defaultCRMConnectors[i]
		}
	}
	require.NotNil(t, attio)
	m := mustMapping(t, string(attio.Mapping))
	for _, kind := range CRMOutboxKinds {
		id, p := crmSample(kind)
		r := renderCRM(m, attio.InstructionsMD, kind, crmVarsOf(id, kind, p.At, p, "rec-person", "rec-company"))
		if kind == CRMStageChange {
			assert.Equal(t, attio.InstructionsMD, r.InstructionsMD)
			assert.Equal(t, []string{"Meeting booked", "Replied"}, []string{r.CRMStage, r.CRMStageFrom}, "the sample moves REPLIED to MEETING")
			continue
		}
		require.NotNil(t, r.Call, "%s: %+v", kind, r)
		assert.True(t, strings.HasPrefix(r.Call.Tool, "mcp__attio__"), r.Call.Tool)
	}
	id, p := crmSample(CRMContactUpsert)
	args := decodeArgs(t, renderCRM(m, "", CRMContactUpsert, crmVarsOf(id, CRMContactUpsert, p.At, p, "", "")).Call)
	assert.Equal(t, "people", args["object"])
	assert.Equal(t, "Example, Ada", args["values"].(map[string]any)["name"])

	// The owner's decisions, as data: the stage map, Won left to a person,
	// the deals' owner.
	assert.Equal(t, map[string]string{"SENT": "Contacted", "REPLIED": "Replied", "MEETING": "Meeting booked", "NOT_A_FIT": "Lost: not a fit"}, m.DealStage.StageMap)
	require.NotNil(t, m.Setup)
	assert.Equal(t, CRMSetup{Integration: "attio", OwnerEmail: "jared@reliantlabs.io", Target: "objects", Identifier: "deals", Attribute: "stage"}, *m.Setup)
	for _, a := range []string{crmSetupListStatuses, crmSetupCreateStatus, crmSetupListMembers} {
		_, err := catalog.MustBuiltin().Resolve(m.Setup.uses(a))
		require.NoError(t, err, "the setup's integration provides %s", a)
	}
}
