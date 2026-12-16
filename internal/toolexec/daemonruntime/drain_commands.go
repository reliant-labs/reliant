// Copyright (c) 2026 Reliant Labs
package daemonruntime

// What a drain does with each daemon command (upgrade_drain.go).
//
// A drain holds new WORK: a tool call, a process, a clone, a deploy — anything
// the restart would cut short, or that could hold the drain to its deadline.
// Everything else keeps flowing while the daemon drains: reading a file, a
// tree, a git status, opening a terminal, answering the UI. Those are what
// the app does just by being open, and refusing them made a planned restart
// read as a dead machine: on ovh-build-1 on 2026-12-10 an owner's 7-minute
// drain failed 22 terminal opens and every forge.project_name poll with
// "this machine is restarting", while the gateway documented that daemon
// commands and terminals still flow (handlers/tools_daemon/upgrade.go).
//
// A command admitted during a drain is counted like any other: the drain
// waits for it, and admission closes atomically when the drain completes
// (upgradeDrain.seal), so the exit never cuts off a command it admitted.
//
// Every registered command is classified here, and a test fails on one that
// is not: whether a new command starts work is decided when it is added, not
// discovered at the next restart.

// drainClass is what a drain does with a new command of one type.
type drainClass int

const (
	// drainAdmits: the command runs during a drain. Short, and nothing it
	// starts outlives it.
	drainAdmits drainClass = iota + 1
	// drainHolds: the command starts work, and is refused unrun while the
	// daemon drains; its caller retries after the restart.
	drainHolds
)

// drainCommandClass classifies every registered daemon command type.
var drainCommandClass = map[string]drainClass{
	// Work: runs a process or a tool, or is long and writes as it goes.
	"exec.prepare":              drainHolds,
	"exec.run":                  drainHolds,
	"exec.bg_start":             drainHolds,
	"mcp.call_tool":             drainHolds,
	"mcp.install_bundle":        drainHolds,
	"mcp.install_skill_bundle":  drainHolds,
	"mcp.manage_server":         drainHolds,
	"git.clone":                 drainHolds,
	"git.reclone":               drainHolds,
	"git.pull":                  drainHolds,
	"forge.deploy_start":        drainHolds,
	"forge.deploy_plan_start":   drainHolds,
	"forge.promote_apply":       drainHolds,
	"forge.env_verify":          drainHolds,
	"worktree.create":           drainHolds,
	"worktree.recreate":         drainHolds,
	"worktree.adopt_move":       drainHolds,
	"worktree.push":             drainHolds,
	"worktree.pull":             drainHolds,
	"worktree.create_pr":        drainHolds,
	"worktree.ensure":           drainHolds,
	"worktree.recovery_restore": drainHolds,
	"git.publish":               drainHolds,
	"git.publish_prepare":       drainHolds,
	"git.recovery_publish":      drainHolds,
	"disk.clear_caches":         drainHolds,
	"fs.archive_prepare":        drainHolds,
	"pipeline.gate.start":       drainHolds,
	"pipeline.job.start":        drainHolds,

	// Background processes already running: observing, touching and
	// stopping them is not new work.
	"exec.bg_kill":   drainAdmits,
	"exec.bg_list":   drainAdmits,
	"exec.bg_output": drainAdmits,
	"exec.bg_status": drainAdmits,
	"exec.bg_touch":  drainAdmits,

	// Pipeline runs already started: watching and stopping them.
	"pipeline.gate.cancel": drainAdmits,
	"pipeline.gate.status": drainAdmits,
	"pipeline.job.cancel":  drainAdmits,
	"pipeline.job.status":  drainAdmits,

	"daemon.ping":               drainAdmits,
	"machine.preflight":         drainAdmits,
	"localmodels.set_endpoints": drainAdmits,

	"auth.close_oauth_helper": drainAdmits,
	"auth.open_oauth_helper":  drainAdmits,
	"auth.start_oauth":        drainAdmits,

	"forge.deploy_plan":       drainAdmits,
	"forge.deploy_status":     drainAdmits,
	"forge.env_shape":         drainAdmits,
	"forge.env_status":        drainAdmits,
	"forge.project_name":      drainAdmits,
	"forge.promote_plan":      drainAdmits,
	"forge.render_capability": drainAdmits,
	"forge.secret_list":       drainAdmits,
	"forge.topology":          drainAdmits,

	"fs.copy":               drainAdmits,
	"fs.delete":             drainAdmits,
	"fs.find_replace":       drainAdmits,
	"fs.get_tree":           drainAdmits,
	"fs.glob":               drainAdmits,
	"fs.list_dir":           drainAdmits,
	"fs.list_files":         drainAdmits,
	"fs.mkdir":              drainAdmits,
	"fs.patch_file":         drainAdmits,
	"fs.pdf_page_count":     drainAdmits,
	"fs.preview_info":       drainAdmits,
	"fs.read_binary_file":   drainAdmits,
	"fs.read_file":          drainAdmits,
	"fs.read_pdf_pages":     drainAdmits,
	"fs.search":             drainAdmits,
	"fs.stat":               drainAdmits,
	"fs.write_binary_file":  drainAdmits,
	"fs.write_file":         drainAdmits,
	"fs.create_binary_file": drainAdmits,
	"fs.list_machine_dir":   drainAdmits,
	"fs.read_range":         drainAdmits,
	// An archive already prepared is read and released as usual.
	"fs.archive_read":    drainAdmits,
	"fs.archive_release": drainAdmits,
	"fs.archive_status":  drainAdmits,
	// Uploads: short steps the browser drives; holding one mid-upload
	// fails a file the user is dropping in.
	"fs.upload_abort":      drainAdmits,
	"fs.upload_begin":      drainAdmits,
	"fs.upload_chunk":      drainAdmits,
	"fs.upload_commit":     drainAdmits,
	"fs.upload_status":     drainAdmits,
	"fs.user_upload_begin": drainAdmits,

	"git.remove":          drainAdmits,
	"git.teardown_status": drainAdmits,
	"git.unmoved_work":    drainAdmits,
	"git.recovery_delete": drainAdmits,
	"git.recovery_verify": drainAdmits,

	"mcp.check_resource":   drainAdmits,
	"mcp.ensure_gitignore": drainAdmits,
	"mcp.ensure_loaded":    drainAdmits,
	"mcp.list_tools":       drainAdmits,
	"mcp.server_status":    drainAdmits,
	"mcp.write_config":     drainAdmits,

	"pkg.list_commands": drainAdmits,

	"project.check_git":         drainAdmits,
	"project.check_init_status": drainAdmits,
	"project.code_presence":     drainAdmits,
	"project.git_branches":      drainAdmits,
	"project.git_changes":       drainAdmits,
	"project.git_info":          drainAdmits,
	"project.init_files":        drainAdmits,
	"project.init_git_repo":     drainAdmits,

	"repo.discover": drainAdmits,

	// A group chat's folder of links: a few symlinks made or removed, nothing
	// started; held, the chat's turn would run without its folder.
	"group_workspace.ensure": drainAdmits,
	"group_workspace.remove": drainAdmits,

	"skills.delete_global":     drainAdmits,
	"skills.get_home_dir":      drainAdmits,
	"skills.read_file":         drainAdmits,
	"skills.read_skill_assets": drainAdmits,

	// A terminal opened during a drain ends at the restart like any other;
	// refusing it left the user with no terminal for the whole drain.
	"terminal.close":  drainAdmits,
	"terminal.create": drainAdmits,
	"terminal.list":   drainAdmits,
	"terminal.resize": drainAdmits,

	"worktree.adopt_restore":        drainAdmits,
	"worktree.commit":               drainAdmits,
	"worktree.copy_paths":           drainAdmits,
	"worktree.delete_branch":        drainAdmits,
	"worktree.delete_directory":     drainAdmits,
	"worktree.discover_repos":       drainAdmits,
	"worktree.force_cleanup":        drainAdmits,
	"worktree.get_default_branch":   drainAdmits,
	"worktree.get_pr":               drainAdmits,
	"worktree.git_changes":          drainAdmits,
	"worktree.git_commits":          drainAdmits,
	"worktree.git_status":           drainAdmits,
	"worktree.import_validate":      drainAdmits,
	"worktree.prune":                drainAdmits,
	"worktree.reconcile":            drainAdmits,
	"worktree.recovery_capture":     drainAdmits,
	"worktree.recovery_finalize":    drainAdmits,
	"worktree.recovery_observe":     drainAdmits,
	"worktree.remove_workspace_dir": drainAdmits,
	"worktree.revert":               drainAdmits,
	"worktree.snapshot_remove":      drainAdmits,
	"worktree.stage":                drainAdmits,
	"worktree.unstage":              drainAdmits,
	"worktree.validate_path":        drainAdmits,
	"worktree.mark_reclaim":         drainAdmits,
	"worktree.unmark_reclaim":       drainAdmits,
	"worktree.reclaim_approve":      drainAdmits,
	"worktree.reclaim_decide":       drainAdmits,
	"worktree.remove_failed_create": drainAdmits,
}

// drainHoldsCommand reports whether a drain refuses a new command of this
// type. A type the table does not know (a test's, or one a newer server asks
// for and the registry answers as unknown anyway) is held: the safe side of
// a restart is not starting something.
func drainHoldsCommand(commandType string) bool {
	return drainCommandClass[commandType] != drainAdmits
}
