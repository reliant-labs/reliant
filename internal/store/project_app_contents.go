package store

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectconfig"
)

// What DeleteProjectCreatedForApp looks at before it deletes the project a
// deploy made for an app: a project is kept if it holds anything a person or
// their agent made. A deploy makes the project, its main worktree, the app's
// link and at most one repository (createProjectForApp), and nothing else.
//
// appProjectColumns names every column that holds a project id and says
// whether its rows keep the project. A row keeps it unless the code shows that
// it is made automatically, only repeats what another column of the list
// decides, or is a log. TestAppProjectNamesEveryProjectColumn fails when the
// migrated schema has a column the list does not name, so a new table is
// decided here before it ships.
//
// The rows are read after the project's row lock. A table with a foreign key
// to projects waits for that lock, so a row being added is seen or refused. One
// without (settings, presets, command_favorites, connection_grants,
// connection_grant_requests, worktree_recoveries) can gain a row in the same
// instant that the check misses.

// appProjectColumn is one column holding a project id and what its rows mean
// for the project of a deleted app.
type appProjectColumn struct {
	table, column string
	// keeps is the AppProjectKept* reason a row gives, "" when rows never
	// keep the project.
	keeps string
	// where narrows the rows that keep it to those a person or an agent made,
	// over the row aliased x; "" for every row.
	where string
	// inRule: deleteProjectCreatedForApp's own query decides this one, not
	// appProjectContent.
	inRule bool
	// why is what tells a person's row from an automatic one, or why the rows
	// do not count.
	why string
}

// automaticTriggerSQL is a trigger x that was turned on for the person by
// default and that nobody has changed since: the notice that says so is
// written only by that (trigger.Service.noticeDefaultOn), and every later
// write of the trigger stamps updated_at.
const automaticTriggerSQL = `(x.updated_at = x.created_at AND EXISTS (SELECT 1 FROM inbox_notices n
	WHERE n.user_id = x.user_id AND n.link = '` + core.AutomationPathPrefix + `' || x.id
	  AND starts_with(n.dedupe_key, '` + core.DefaultTriggerOnPrefix + `')))`

var appProjectColumns = []appProjectColumn{
	{table: "project_hosted_apps", column: "project_id", keeps: AppProjectKeptHoldsOtherApps, inRule: true,
		why: "The app's own link is the deploy's; another app's keeps the project."},
	{table: "project_hosted_apps", column: "kept_from_project_id",
		why: "Where a kept app came from; the link's own project_id is what holds it."},
	{table: "repos", column: "project_id", keeps: AppProjectKeptHasRepository, inRule: true,
		why: "The one repository that records the app is the deploy's; any other is a person's."},
	{table: "project_daemons", column: "project_id", keeps: AppProjectKeptCheckedOut, inRule: true,
		why: "A deploy makes no checkout."},
	{table: "project_daemon_detachments", column: "project_id", keeps: AppProjectKeptCheckedOut, inRule: true,
		why: "A checkout there was; its folder may still be on the machine."},

	{table: "chats", column: "project_id", keeps: AppProjectKeptHasChats, why: "A deploy starts no chat. Archived chats count."},
	{table: "chat_projects", column: "project_id", keeps: AppProjectKeptHasChats, why: "A chat that has it as a further project."},

	{table: "triggers", column: "project_id", keeps: AppProjectKeptHasContent, where: "NOT " + automaticTriggerSQL,
		why: "An automation. Only one turned on by default and never changed is automatic."},
	{table: "plans", column: "project_id", keeps: AppProjectKeptHasContent,
		why: "Written in a chat, which may have moved or gone since."},
	{table: "memory_items", column: "project_id", keeps: AppProjectKeptHasContent,
		why: "Written by a person or an agent, or imported from a person's machine."},
	{table: "settings", column: "project_id", keeps: AppProjectKeptHasContent,
		why: "Only a person's calls write a project's setting (saved prompts included). No index leads with the project; the table is small."},
	{table: "presets", column: "project_id", keeps: AppProjectKeptHasContent,
		why: "Only a person's calls write one. No index leads with the project; the table is small."},
	{table: "command_favorites", column: "project_id", keeps: AppProjectKeptHasContent,
		why: "Only a person's calls write one. No index leads with the project; the table is small."},
	{table: "project_members", column: "project_id", keeps: AppProjectKeptHasContent,
		why: "Its owner named a person to read it. A deploy names nobody."},
	{table: "project_group_members", column: "project_id", keeps: AppProjectKeptHasContent,
		why: "Somebody put the project into a group."},
	{table: "work_task_projects", column: "project_id", keeps: AppProjectKeptHasContent,
		why: "A person or an agent linked a task to the project. A deploy makes no task."},
	{table: "worktrees", column: "project_id", keeps: AppProjectKeptHasContent, where: "NOT x.is_main",
		why: "The main worktree is made with the project; any other is a branch workspace. Archived ones count."},
	{table: "worktree_recoveries", column: "project_id", keeps: AppProjectKeptHasContent,
		why: "The saved work of a removed workspace. No index leads with the project; the table is small."},
	{table: "background_processes", column: "project_id", keeps: AppProjectKeptHasContent,
		why: "Started by a person or an agent. No index leads with the project; the table is small."},
	{table: "connection_grants", column: "project_id", keeps: AppProjectKeptHasContent,
		why: "A person's approval for a workflow of the project. No index leads with the project; the table is small."},
	{table: "connection_grant_requests", column: "project_id", keeps: AppProjectKeptHasContent,
		why: "A workflow of the project asked for such an approval. No index leads with the project; the table is small."},
	{table: "connection_grant_requests", column: "context_project_id", keeps: AppProjectKeptHasContent,
		why: "The same, for a workflow read through the project's catalog."},
	{table: "pipeline_repos", column: "project_id", keeps: AppProjectKeptHasContent,
		why: "A person enrolled a repository in the pull request pipeline."},
	{table: "pipeline_project_settings", column: "project_id", keeps: AppProjectKeptHasContent,
		why: "The row names the person who changed the settings."},
	{table: "releases", column: "project_id", keeps: AppProjectKeptHasContent,
		why: "Nothing writes one yet, so it counts until its writer says what it is."},
	{table: "incidents", column: "project_id", keeps: AppProjectKeptHasContent,
		why: "Nothing writes one yet, so it counts until its writer says what it is."},
	{table: "project_configs", column: "project_id", keeps: AppProjectKeptHasContent, where: "x.daemon_id <> '" + projectconfig.SeedDaemonID + "'",
		why: "Read from a machine that had the project; the placeholder made with a project is not."},
	{table: "project_machine_catalogs", column: "project_id", keeps: AppProjectKeptHasContent,
		why: "Workflows and presets read from a machine that had the project."},

	{table: "memory_episodes", column: "project_id", why: "A chat's summary, deleted with it: chats decides."},
	{table: "chat_pr_links", column: "project_id", why: "Belongs to a chat: chats decides."},
	{table: "workflow_catalog_snapshots", column: "project_id", why: "A copy of the workflows a run used; runs belong to chats."},
	{table: "hosted_http_action_tickets", column: "project_id", why: "Belongs to a run."},
	{table: "machine_pool_waiters", column: "project_id", why: "A run or a trigger waiting for a machine: chats and triggers decide."},
	{table: "trigger_events", column: "capacity_project_id", why: "A trigger's history: triggers decides."},
	{table: "attention_incidents", column: "project_id", why: "Internal marks of runs."},
	{table: "attention_actors", column: "project_id", why: "Internal marks of runs."},
	{table: "project_daemon_repos", column: "project_id", why: "Part of a checkout: project_daemons decides."},
	{table: "checkout_teardowns", column: "project_id", why: "The record that a checkout was removed at the person's request."},
	{table: "pipeline_setting_changes", column: "project_id", why: "An enrolled repository's history: pipeline_repos decides."},
	{table: "pipeline_decisions", column: "project_id", why: "An enrolled repository's history: pipeline_repos decides."},
	{table: "pipeline_attempts", column: "project_id", why: "An enrolled repository's history: pipeline_repos decides."},
	{table: "pr_pipeline", column: "project_id", why: "An enrolled repository's state: pipeline_repos decides."},
	{table: "pr_head_verdicts", column: "project_id", why: "An enrolled repository's state: pipeline_repos decides."},
	{table: "queue_batches", column: "project_id", why: "An enrolled repository's state: pipeline_repos decides."},
	{table: "queue_entries", column: "project_id", why: "An enrolled repository's state: pipeline_repos decides."},
	{table: "main_health", column: "project_id", why: "An enrolled repository's state: pipeline_repos decides."},
	{table: "flaky_tests", column: "project_id", why: "An enrolled repository's state: pipeline_repos decides."},
	{table: "release_artifacts", column: "project_id", why: "Part of a release: releases decides."},
	{table: "release_env_steps", column: "project_id", why: "Part of a release: releases decides."},
	{table: "pr_records", column: "project_id", why: "A copy of what the provider reported; the row outlives the project."},
	{table: "pr_record_heads", column: "project_id", why: "A copy of what the provider reported; the row outlives the project."},
	{table: "pr_record_checks", column: "project_id", why: "A copy of what the provider reported; the row outlives the project."},
	{table: "pr_record_reviews", column: "project_id", why: "A copy of what the provider reported; the row outlives the project."},
	{table: "pr_record_deliveries", column: "project_id", why: "A copy of what the provider reported; the row outlives the project."},
	{table: "user_updates", column: "project_id", why: "A log of updates already delivered."},
	{table: "org_updates", column: "project_id", why: "A log of updates already delivered."},
	{table: "inbox_notices", column: "project_id", why: "A message already sent; the row outlives the project."},
	{table: "llm_call_usage", column: "project_id", why: "A usage record; the row outlives the project."},
	{table: "tool_call_usage", column: "project_id", why: "A usage record; the row outlives the project."},
	{table: "insights_model_calls_daily", column: "project_id", why: "Usage totals."},
	{table: "insights_model_calls_member_daily", column: "project_id", why: "Usage totals."},
	{table: "insights_tool_calls_daily", column: "project_id", why: "Usage totals."},
	{table: "insights_tool_calls_member_daily", column: "project_id", why: "Usage totals."},
	{table: "project_app_deletions", column: "project_id", why: "The queue of a project deletion's own calls."},
	{table: "project_org_moves", column: "project_id", why: "A log of the project's moves between organizations."},
	{table: "project_daemon_org_cleanups", column: "project_id", why: "A log of past clean-ups."},
}

// appProjectOwnContent is what a person sets on the project's own row, which
// a deploy leaves unset: its description, its tags, and sharing it.
const appProjectOwnContent = `COALESCE(x.description, '') <> '' OR cardinality(x.tags) > 0 OR x.shared_at IS NOT NULL`

// appProjectContentSQL answers the first of appProjectColumns that keeps the
// project ?0, as its reason and its table. No row: nothing does.
var appProjectContentSQL = func() string {
	exists := func(i int, reason, table, column, where string) string {
		if where != "" {
			where = " AND (" + where + ")"
		}
		return "SELECT " + strconv.Itoa(i) + " AS ord, '" + reason + "' AS reason, '" + table + "' AS kept_by WHERE EXISTS (SELECT 1 FROM " +
			table + " x WHERE x." + column + " = ?0" + where + ")"
	}
	var parts []string
	for i, c := range appProjectColumns {
		if c.keeps != "" && !c.inRule {
			parts = append(parts, exists(i, c.keeps, c.table, c.column, c.where))
		}
	}
	parts = append(parts, exists(len(appProjectColumns), AppProjectKeptHasContent, "projects", "id", appProjectOwnContent))
	return "SELECT reason, kept_by FROM (" + strings.Join(parts, "\nUNION ALL ") + ") found ORDER BY ord LIMIT 1"
}()

// appProjectContent is why the project holds something a person or their agent
// made (an AppProjectKept* reason) and the table that says so; "" when it
// holds nothing. Call it after the project's row lock, in READ COMMITTED.
func appProjectContent(ctx context.Context, db orm.Context, projectID string) (reason, table string, err error) {
	var found []struct {
		Reason string `bun:"reason"`
		KeptBy string `bun:"kept_by"`
	}
	if err := db.Bun().NewRaw(appProjectContentSQL, projectID).Scan(ctx, &found); err != nil {
		return "", "", fmt.Errorf("read what the app's project holds: %w", err)
	}
	if len(found) == 0 {
		return "", "", nil
	}
	return found[0].Reason, found[0].KeptBy, nil
}
