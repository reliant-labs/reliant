// Copyright (c) 2026 Reliant Labs
package tools

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/gtm"
)

// pendingGTMTools are the tools the seeded GTM workflow templates name that
// another GTM PR adds. Until a tool is registered, the templates that need it
// read as not available (ListWorkflowTemplates' missing_tools). Shrink this
// list as each lands; TestGTMWorkflowTemplates_RequiredToolsExist fails on an
// entry that is registered already.
var pendingGTMTools = map[string]string{
	"get_gtm_campaign_brief":   "N3 voice, tone, angles, brief",
	"get_gtm_drafting_brief":   "N3 voice, tone, angles, brief",
	"list_gtm_prospects":       "N4 prospects",
	"save_gtm_prospect":        "N4 prospects",
	"set_gtm_prospect_status":  "N4 prospects",
	"update_gtm_campaign_step": "N5 steps, templates, direction",
	"record_gtm_reply":         "N7 reply ingest",
	"list_gtm_crm_outbox":      "N12 CRM outbox and mapping",
	"ack_gtm_crm_sync":         "N12 CRM outbox and mapping",
}

// Every tool a seeded template requires is registered, or named in
// pendingGTMTools with the PR that adds it.
func TestGTMWorkflowTemplates_RequiredToolsExist(t *testing.T) {
	registry := registryIndex()
	for _, d := range gtm.DefaultWorkflowTemplates() {
		for _, name := range d.RequiredTools {
			_, registered := registry[name]
			_, pending := pendingGTMTools[name]
			assert.True(t, registered || pending, "template %s requires %s, which is neither registered nor in pendingGTMTools", d.Key, name)
		}
	}
	for name, pr := range pendingGTMTools {
		_, registered := registry[name]
		assert.False(t, registered, "%s is registered now (%s landed): remove it from pendingGTMTools", name, pr)
	}
}
