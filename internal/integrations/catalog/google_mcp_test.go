// Copyright (c) 2025 Reliant Labs

package catalog_test

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
)

// googleMcpMove is one REST Google integration whose agent tools moved to
// Google's hosted MCP server the way Gmail's did (design §9.1, §9.2).
type googleMcpMove struct {
	id     string
	host   string
	scopes []string
	// tools is every MCP tool exposed: the snapshot minus exclude.
	tools []string
	// exclude is mcp.exclude, in manifest order.
	exclude []string
	// writes are the exposed tools without readOnlyHint.
	writes []string
	// rest is every REST action, in manifest order; it stays for workflow
	// nodes.
	rest []string
	// replacedBy maps each deprecated REST tool to the MCP tool its
	// deprecation names. A REST tool missing here stays undeprecated.
	replacedBy map[string]string
}

var googleMcpMoves = []googleMcpMove{
	{
		id:     "google_sheets",
		host:   "sheetsmcp.googleapis.com",
		scopes: []string{"https://www.googleapis.com/auth/spreadsheets", "openid", "email"},
		tools: []string{
			"append_values", "batch_clear_values", "copy_sheet_to_another_spreadsheet", "get_spreadsheet", "get_values",
			"insert_dimension", "update_formulas", "update_spreadsheet", "update_values",
		},
		writes: []string{
			"append_values", "batch_clear_values", "copy_sheet_to_another_spreadsheet", "insert_dimension",
			"update_formulas", "update_spreadsheet", "update_values",
		},
		rest: []string{
			"spreadsheet.create", "spreadsheet.get", "values.get", "values.batch_get", "values.update", "values.append",
			"values.clear", "sheet.add",
		},
		replacedBy: map[string]string{
			"google_sheets__spreadsheet_get":  "google_sheets__get_spreadsheet",
			"google_sheets__values_get":       "google_sheets__get_values",
			"google_sheets__values_batch_get": "google_sheets__get_values",
			"google_sheets__values_update":    "google_sheets__update_values",
			"google_sheets__values_append":    "google_sheets__append_values",
			"google_sheets__values_clear":     "google_sheets__batch_clear_values",
			"google_sheets__sheet_add":        "google_sheets__update_spreadsheet",
		},
	},
	{
		id:   "google_calendar",
		host: "calendarmcp.googleapis.com",
		scopes: []string{
			"https://www.googleapis.com/auth/calendar.events",
			"https://www.googleapis.com/auth/calendar.calendarlist.readonly",
		},
		tools:  []string{"create_event", "delete_event", "get_event", "list_calendars", "list_events", "respond_to_event", "search_events", "suggest_time", "update_event"},
		writes: []string{"create_event", "delete_event", "respond_to_event", "update_event"},
		rest:   []string{"calendar.list", "event.list", "event.get", "event.create", "event.update", "event.delete"},
		replacedBy: map[string]string{
			"google_calendar__calendar_list": "google_calendar__list_calendars",
			"google_calendar__event_list":    "google_calendar__list_events",
			"google_calendar__event_get":     "google_calendar__get_event",
		},
	},
}

// Sheets' and Calendar's agent tools are Google's MCP servers', on each
// integration's existing connection (its own grant, scopes unchanged), with
// the token pinned to the MCP host too. Every REST action stays; the REST
// tools the MCP set covers are deprecated, naming their replacement.
func TestGoogleRestIntegrationsAddTheMcpTools(t *testing.T) {
	for _, tc := range googleMcpMoves {
		t.Run(tc.id, func(t *testing.T) {
			m := builtinManifest(t, tc.id)
			conn := m.GetConnection()
			assert.Nil(t, conn.GetUse(), "the existing connection, not the shared google one: a use would orphan saved connections")
			o, ok := manifest.Method(conn, manifest.AuthOAuth2)
			require.True(t, ok)
			assert.Equal(t, tc.scopes, o.GetOauth2().GetScopes(), "no new scope: every exposed tool is authorised by these")
			assert.Contains(t, conn.GetAllowedHosts(), tc.host)

			b := m.GetMcp()
			require.NotNil(t, b)
			assert.Equal(t, "https://"+tc.host+"/mcp/v1", b.GetUrl())
			assert.Equal(t, manifest.McpElicitationForm, b.GetElicitation())
			assert.Equal(t, []string{manifest.McpIncludeAll}, b.GetInclude())
			assert.Equal(t, tc.exclude, b.GetExclude())
			require.Len(t, b.GetSnapshot(), len(tc.tools)+len(tc.exclude))

			var derived, writes, rest []string
			for _, a := range m.GetActions() {
				if manifest.AgentOnly(m, a) {
					assertDerived(t, m, a)
					if tc.id == "google_calendar" && a.GetMutates() {
						assert.Equal(t, manifest.ConfirmAlways, a.GetConfirm())
						assert.NotEmpty(t, a.GetTool().GetDeprecated())
					} else {
						assert.Equal(t, manifest.ConfirmNever, a.GetConfirm(), "%s: Google confirms writes itself", a.GetId())
						assert.Empty(t, a.GetTool().GetDeprecated(), a.GetId())
					}
					assert.NotEmpty(t, a.GetDisplayName(), a.GetId())
					assert.False(t, strings.HasSuffix(a.GetDisplayName(), "."), "%s: a name, not the vendor's sentence", a.GetId())
					derived = append(derived, a.GetMcpTool())
					if a.GetMutates() {
						writes = append(writes, a.GetMcpTool())
					}
					continue
				}
				rest = append(rest, a.GetId())
			}
			slices.Sort(derived)
			slices.Sort(writes)
			assert.Equal(t, tc.tools, derived)
			assert.Equal(t, tc.writes, writes, "the writes are exactly the tools without readOnlyHint")
			assert.Equal(t, tc.rest, rest, "every REST action stays, for workflow nodes")

			for _, a := range m.GetActions() {
				if manifest.AgentOnly(m, a) {
					continue
				}
				name := manifest.ToolName(m, a)
				assert.True(t, a.GetTool().GetExpose(), "%s stays registered: saved workflows name it", name)
				want, replaced := tc.replacedBy[name]
				if !replaced {
					assert.Empty(t, a.GetTool().GetDeprecated(), "%s has no MCP equivalent", name)
					continue
				}
				assert.True(t, strings.HasPrefix(a.GetTool().GetDeprecated(), "Use "+want), "%s: %q", name, a.GetTool().GetDeprecated())
			}
			// Every deprecation names a tool that exists.
			for name, want := range tc.replacedBy {
				require.True(t, slices.Contains(tc.tools, strings.TrimPrefix(want, tc.id+"__")), "%s -> %s", name, want)
			}

			// The REST actions still resolve as workflow nodes; the MCP ones never do.
			_, err := catalog.MustBuiltin().ResolveStep(tc.id + "/" + tc.rest[0] + "@1")
			require.NoError(t, err)
			_, err = catalog.MustBuiltin().ResolveStep(tc.id + "/" + tc.tools[0] + "@1")
			var agentOnly *catalog.AgentOnlyError
			require.ErrorAs(t, err, &agentOnly)
		})
	}
}

// Calendar's MCP write tools email every guest when notificationLevel is
// omitted, and the approval shows only the agent's arguments. So agents write
// with the REST actions, whose send_updates defaults to none and is always
// sent, which makes who Google emails a visible argument of the approved call.
func TestGoogleCalendarWritesAreTheRestActions(t *testing.T) {
	m := builtinManifest(t, "google_calendar")
	for _, tool := range []string{"create_event", "update_event", "delete_event", "respond_to_event"} {
		vendor, ok := manifest.McpSnapshotTool(m, tool)
		require.True(t, ok, tool)
		props, _ := vendor.GetInputSchema().AsMap()["properties"].(map[string]any)
		assert.Contains(t, props, "notificationLevel", tool)
		a := action(t, m, tool)
		assert.NotEmpty(t, a.GetTool().GetDeprecated())
		assert.Equal(t, manifest.ConfirmAlways, a.GetConfirm())
		resolved := a.GetParams().AsMap()["properties"].(map[string]any)["notificationLevel"].(map[string]any)
		assert.Equal(t, "NONE", resolved["default"])
		assert.Equal(t, "NONE", m.GetMcp().GetTools()[tool].GetParamDefaults().AsMap()["notificationLevel"])
	}
	for _, id := range []string{"event.create", "event.update", "event.delete"} {
		a := action(t, m, id)
		assert.True(t, a.GetMutates(), id)
		assert.True(t, a.GetTool().GetExpose(), id)
		assert.Empty(t, a.GetTool().GetDeprecated(), "%s is agents' write tool", id)
		assert.Contains(t, a.GetRequest().GetQueryExpr(), `"sendUpdates": params.send_updates`, id)
		props, _ := a.GetParams().AsMap()["properties"].(map[string]any)
		su, _ := props["send_updates"].(map[string]any)
		require.NotNil(t, su, id)
		assert.Equal(t, "none", su["default"], "%s: nobody is emailed unless asked", id)
	}
}

// spreadsheet.create has no MCP equivalent, so it stays undeprecated; sheet.add
// is update_spreadsheet's addSheet request.
func TestGoogleSheetsKeepsCreateSpreadsheet(t *testing.T) {
	m := builtinManifest(t, "google_sheets")
	assert.Empty(t, action(t, m, "spreadsheet.create").GetTool().GetDeprecated())
	assert.Contains(t, action(t, m, "sheet.add").GetTool().GetDeprecated(), "addSheet")
	assert.Contains(t, action(t, m, "update_spreadsheet").GetDescription(), `"addSheet"`)
}

// update_spreadsheet's vendor description is far over the cap, so its curated
// one is used: the common requests in full, every other request by name, the
// pitfalls, and the guidance for a declined confirmation.
func TestGoogleSheetsUpdateSpreadsheetIsCurated(t *testing.T) {
	m := builtinManifest(t, "google_sheets")
	update := action(t, m, "update_spreadsheet")
	assert.True(t, update.GetMutates())
	assert.Equal(t, "Update spreadsheet", update.GetDisplayName())
	assert.NotEmpty(t, update.GetSummary())

	vendor, ok := manifest.McpSnapshotTool(m, "update_spreadsheet")
	require.True(t, ok)
	require.Greater(t, utf8.RuneCountInString(vendor.GetDescription()), manifest.MaxMcpToolDescription, "the curated override exists because of this")
	assert.LessOrEqual(t, utf8.RuneCountInString(update.GetDescription()), manifest.MaxMcpToolDescription)
	assert.True(t, strings.HasSuffix(update.GetDescription(), declineGuidance), "update_spreadsheet's description must end with the §4.2 guidance")
	for _, s := range []string{
		"addSheet", "updateSheetProperties", "repeatCell", "insertDimension", "sortRange", "findReplace",
		"setDataValidation", "addConditionalFormatRule", "get_spreadsheet", "sheetId", "highest index to the lowest",
		"requiredRevisionId", "update_values",
	} {
		assert.Contains(t, update.GetDescription(), s)
	}
}
