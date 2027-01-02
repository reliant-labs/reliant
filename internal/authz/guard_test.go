// Copyright (c) 2025 Reliant Labs

package authz

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// rawComparisonAllowed names the comparisons of a `UserID` field that are not
// a caller-may-act-on-resource decision, keyed "<file>:<func>". Anything else
// that compares a UserID field must ask this package, so the rule (and, from
// phase 4, the org) lives in one place.
var rawComparisonAllowed = map[string]string{
	"internal/handlers/sharing/rpc_list_chat_members.go:ListChatMembers":               "display metadata: identifies the caller's own grant in the already-authorized member list, without deciding access or exposing other members",
	"internal/triggers/origin.go:fromWrite":                                            "matches two rows' owners (an integration write and its trigger), no caller",
	"internal/triggers/workflowevent/dispatch.go:candidate":                            "matches a run event to the triggers of the same user, no caller",
	"internal/rowreads/daemons.go:UpsertDaemon":                                        "re-registration consistency: the same user re-registering the same daemon",
	"internal/workflow/runtime/activities/handlers/personal_funding.go:fundingPlanFor": "binds a stored funding answer to the (user, org) of the run it was given for; no caller",
	"internal/handlers/chat/rpc_update_chat_provider_policy.go:personPickContext":      "consent, not access: only the owner's own pick may spend their own account; the write was already authorized",
	"internal/launch/launcher.go:recordStartSelection":                                 "consent, not access: only the owner's own start picks the model that may spend their own account; the launch was already authorized",
	"internal/handlers/chat/rpc_send_message.go:recordPersonTurn":                      "attendance, not access: only the owner's own turn makes their launched chat spend as an attended run; the send was already authorized",
	"internal/secretrequests/declared.go:FileDeclared":                                 "consent, not access: a workflow's declared asks are filed on the person's behalf only for their own saved workflow, whose runs are theirs; control-plane decides the access",
	"internal/triggerowner/service.go:AdoptTrigger":                                    "compare-and-swap: the locked row still has the owner the adoption decided on, no caller",
	"internal/triggerowner/service.go:CreateTriggerOffer":                              "compare-and-swap: the locked row still has the owner the offer was made for, no caller",
	"internal/handlers/automation_takeover/takeover.go:offerState":                     "matches a trigger to the owner its offer was made for (adopted or not since), no caller",
	"internal/handlers/inbox/attention.go:attentionInboxItems":                         "a defensive re-check of rows failingAutomations already passed through authz.Visible, and matching a trigger to an incident of the same owner for display metadata; not an access decision",
	"internal/handlers/org_usage/rpc_get_org_llm_usage.go:GetOrgLLMUsage":              "a request filter (only this member's calls) over the org rollup the caller was already authorized to read whole (billing:read); not an access decision",
	"internal/handlers/chat_trace/rpc_get_chat_trace.go:modelCalls":                    "spend, not access: a call's cost is shown only when the chat's owner made it, so another person's spend is never disclosed; the read was already authorized (ReadChatAccess)",
	"internal/handlers/streaming/rpc_stream_org_updates.go:sendOrgUpdates":             "leaves the caller's own rows out of the org feed they may already read in full; not an access decision",
	"internal/gtm/threads.go:refreshesAsSender":                                        "whose mailbox, not access: a refresh reads the caller's OWN Gmail (connauth ForUser), which holds the thread only for the email's sender; every member GTM admits already reads the stored thread",
	"internal/gtm/reviewer.go:isActor":                                                 "a domain rule on top of access, not ownership: which member of the org reviews an email, and so approves it and sends it from their own mailbox; the item is the org's, and every member GTM admits already reads and edits it",
	"internal/work/claims.go:holds":                                                    "a domain rule on top of access, not ownership: which holder a claim is, so only they renew or finish it (any person may give one back); the task is the org's, and the gate and org scope already admitted the caller",
	"internal/llm/tools/work_tools.go:person":                                          "display only: words the user a work tool acts for as \"me\" in its own output; what they may read, work.Service already decided",
	"internal/tokenauthority/localstore.go:MintForUser":                                "self-hosted orgs: the only org a user has is their own id",
	"internal/tokenauthority/memory.go:MintForUser":                                    "self-hosted orgs: the only org a user has is their own id",
	"internal/workflow/workflowlisttest/workflowlisttest.go:GetProjectWithUserCheck":   "test fake of the store's owner-filtered read",
	"internal/workflow/workflowlisttest/workflowlisttest.go:ListWorkflowDraftsByUser":  "test fake of the store's owner-filtered list",
	"internal/workflow/workflowlisttest/workflowlisttest.go:draftBySlug":               "test fake of the store's owner-filtered read",
}

// rawComparisonAllowedDirs are whole layers below the decision: the store's
// owner-filtered queries are visibility predicates (`user_id = ?` in SQL, or
// its Go equivalent on a row it just read), which internal/db confirms
// through this package.
var rawComparisonAllowedDirs = map[string]string{
	"internal/store/":          "owner-filtered queries (visibility predicates), confirmed by internal/db through authz",
	"internal/connectorgrant/": "the grant store's owner-filtered read",
	"internal/authz/":          "the rule itself",
}

// TestNoRawOwnershipComparisons fails on a new `x.UserID != y` (or ==)
// outside this package. Ask CanReadChat / CanWriteProject / ... instead, or,
// for a comparison that is not an access decision, add it to
// rawComparisonAllowed with the reason.
//
// It reads every file itself (os.ReadFile), so Go's test cache sees each one.
func TestNoRawOwnershipComparisons(t *testing.T) {
	root := filepath.Join("..", "..")
	var found []string
	used := map[string]bool{}
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if !bytes.Contains(src, []byte("UserID")) {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			for prefix := range rawComparisonAllowedDirs {
				if strings.HasPrefix(rel, prefix) {
					return nil
				}
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					be, ok := n.(*ast.BinaryExpr)
					if !ok || (be.Op != token.EQL && be.Op != token.NEQ) {
						return true
					}
					if !isUserIDField(be.X) && !isUserIDField(be.Y) {
						return true
					}
					if isZeroLiteral(be.X) || isZeroLiteral(be.Y) {
						return true
					}
					key := rel + ":" + fn.Name.Name
					if _, ok := rawComparisonAllowed[key]; ok {
						used[key] = true
						return true
					}
					found = append(found, fset.Position(be.Pos()).String()+" in "+fn.Name.Name)
					return true
				})
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	sort.Strings(found)
	for _, f := range found {
		t.Errorf("raw ownership comparison at %s: ask internal/authz instead", f)
	}
	for key := range rawComparisonAllowed {
		if !used[key] {
			t.Errorf("rawComparisonAllowed[%q] matches nothing any more: remove it", key)
		}
	}
}

func isUserIDField(e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)
	return ok && (sel.Sel.Name == "UserID" || sel.Sel.Name == "OwnerUserID")
}

// isZeroLiteral is `""` or nil: a presence test, not a comparison of owners.
func isZeroLiteral(e ast.Expr) bool {
	switch v := e.(type) {
	case *ast.BasicLit:
		return v.Value == `""`
	case *ast.Ident:
		return v.Name == "nil"
	}
	return false
}

// visibilityReadAllowedDirs may read a row's Visibility: the store that maps
// the column, and the rule itself.
var visibilityReadAllowedDirs = []string{"internal/store/", "internal/authz/"}

// rowPackages are the imports a file needs to hold a row type that carries
// Visibility (core.Chat, core.Project, ...), directly or through internal/db's
// aliases.
var rowPackages = []string{
	`"github.com/reliant-labs/reliant/internal/db/core"`,
	`"github.com/reliant-labs/reliant/internal/db"`,
}

// TestNoVisibilityReadsOutsideAuthz keeps the sharing rule in one place
// (control-plane docs/design/org-sharing.md §3.2): no code outside
// internal/authz and internal/store reads a row's `.Visibility`. Decide with
// CanReadChat / IsViewer; show it with ChatVisibility / ProjectVisibility.
//
// A file is inspected when it imports a package that holds the row types, so
// an unrelated Visibility field (an LLM model's) in a file that never imports
// them is not flagged. It reads every file itself (os.ReadFile), so Go's test
// cache sees each one.
func TestNoVisibilityReadsOutsideAuthz(t *testing.T) {
	root := filepath.Join("..", "..")
	var found []string
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			for _, prefix := range visibilityReadAllowedDirs {
				if strings.HasPrefix(rel, prefix) {
					return nil
				}
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if !bytes.Contains(src, []byte("Visibility")) {
				return nil
			}
			holdsRows := false
			for _, imp := range rowPackages {
				holdsRows = holdsRows || bytes.Contains(src, []byte(imp))
			}
			if !holdsRows {
				return nil
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			// A package-qualified name (core.Visibility, the type; a
			// converter's chatproto.Visibility) is not a row, and the left of
			// an assignment (a wire message's Visibility field being set) is
			// not a read.
			pkgs := map[string]bool{}
			for _, imp := range file.Imports {
				name := strings.Trim(imp.Path.Value, `"`)
				name = name[strings.LastIndex(name, "/")+1:]
				if imp.Name != nil {
					name = imp.Name.Name
				}
				pkgs[name] = true
			}
			written := map[ast.Expr]bool{}
			ast.Inspect(file, func(n ast.Node) bool {
				if as, ok := n.(*ast.AssignStmt); ok {
					for _, lhs := range as.Lhs {
						written[lhs] = true
					}
				}
				sel, ok := n.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Visibility" || written[sel] {
					return true
				}
				if id, ok := sel.X.(*ast.Ident); ok && pkgs[id.Name] {
					return true
				}
				found = append(found, fset.Position(sel.Pos()).String())
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	sort.Strings(found)
	for _, f := range found {
		t.Errorf("a row's Visibility read at %s: ask internal/authz (CanReadChat, IsViewer, ChatVisibility) instead", f)
	}
}

// followingVisibility names the files that may name a chat's "same as its
// project" value. An entry that writes it is a deliberate change: a chat is
// stored with it only while every project of it is shared with its org
// (EveryProjectShared), under a lock on those projects.
var followingVisibility = map[string]string{
	"internal/db/core/visibility.go":              "declares it",
	"internal/authz/authz.go":                     "reads it: who sees a following chat",
	"internal/store/project_schedule.go":          "reads it: which listed chats need their project's sharing",
	"internal/authz/follow.go":                    "decides a new chat is stored with it (NewChatVisibility), for the launcher",
	"internal/store/share_event_repo_ext.go":      "the resets that store a following chat private",
	"internal/store/chat_repo_ext.go":             "a moved chat stops following (moveChatToProjectSQL)",
	"internal/store/project_org_move_repo_ext.go": "reads it: the move preview counts the following chats that attach the project",
}

// TestOnlyReadsNameTheFollowingVisibility fails on a new use of
// core.VisibilityProject, or of the stored value assigned in SQL, outside
// followingVisibility.
//
// It reads every file itself (os.ReadFile), so Go's test cache sees each one.
func TestOnlyReadsNameTheFollowingVisibility(t *testing.T) {
	root := filepath.Join("..", "..")
	named := regexp.MustCompile(`\bVisibilityProject\b|visibility\s*=\s*'project'`)
	used := map[string]bool{}
	for _, dir := range []string{"internal", "cmd", "pkg"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if !named.Match(src) {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			// viewertest seeds the row for tests; only _test.go files import it.
			if rel == "internal/viewertest/viewertest.go" {
				return nil
			}
			if _, ok := followingVisibility[rel]; !ok {
				t.Errorf("%s names the following visibility: a new writer needs the checks followingVisibility names", rel)
			}
			used[rel] = true
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for file := range followingVisibility {
		if !used[file] {
			t.Errorf("followingVisibility[%q] matches nothing any more: remove it", file)
		}
	}
}

// shareGuard is what this head allows of sharing, pinned so a later change
// to it is deliberate (org-sharing S3 widens each list as it adds the rpcs).
var shareGuard = struct {
	// visibilityWriters may write a visibility column (SQL or ORM field).
	visibilityWriters map[string]string
	// applyCallers may call ApplyShareChange.
	applyCallers []string
	// viewerReadSites serve viewers (WithViewerReads): each shapes its answer
	// for a viewer and has a row in its package's viewer matrix.
	viewerReadSites map[string]string
	// shareRPCs are the share rpcs that exist.
	shareRPCs []string
}{
	visibilityWriters: map[string]string{
		"internal/store/share_event_repo_ext.go":  "ApplyShareChange, the one writer, and the shared lists' read predicates",
		"internal/store/gtm_workflow_links.go":    "ListGTMWorkflowDrafts' read predicate; it writes nothing",
		"internal/store/app_audience_repo_ext.go": "ReadAppAudience' read of whether a project is shared, to tell the control plane; it writes nothing",
		"internal/store/chat_repo_ext.go":         "moveChatToProjectSQL stores a following chat private as it moves; it never shares",
		"internal/viewertest/viewertest.go":       "the viewer-matrix fixture seeds a shared row; imported by _test.go files only",
		// control-plane docs/design/org-project-move.md §1.2, D7.
		"internal/store/project_org_move_repo_ext.go": "MoveProjectOrg clears every share of a project moving to another org, with a share_events row (moved) each; it never shares",
		// ProjectGroupService: project_groups.visibility is who sees the GROUP.
		"internal/store/project_group_repo_ext.go": "a project group's own visibility (who sees the group); it shares no row, and a group's members are resolved per viewer, never widening access (internal/projectgroups)",
	},
	// ProjectGroupService's share.go shares a group's members with the org in
	// the group's own transaction (owner, 2026-12-22): each change decided by
	// ProjectShareChange, exactly as SetProjectVisibility decides it.
	applyCallers: []string{"internal/db/", "internal/store/", "internal/handlers/sharing/", "internal/handlers/project_group/share.go"},
	viewerReadSites: map[string]string{
		"internal/work/views.go":                                       "a task's links, claims and projects, each decided per chat and project: what the caller may not read carries no id, title or URL; matrix: internal/work TestWork_SharingShowsWhatAMemberMayRead",
		"internal/store/memory_repo_ext.go":                            "source chats are authorized separately; inaccessible provenance and provenance on non-personal surfaces is redacted; matrix: internal/memory TestSharedFactRedactsPrivateSource",
		"internal/handlers/chat/rpc_get_chat.go":                       "GetChat (chatproto.ForViewer)",
		"internal/handlers/chat/rpc_list_chat_plans.go":                "ListChatPlans",
		"internal/handlers/chat/rpc_list_messages.go":                  "ListMessages (messageproto.ElideForViewer)",
		"internal/handlers/chat/rpc_get_content_block_bodies.go":       "GetContentBlockBodies: input and thinking bodies only, never a tool result",
		"internal/handlers/chat/rpc_list_step_executions.go":           "ListStepExecutions (chatproto.ElideStepsForViewer)",
		"internal/handlers/chat/rpc_get_workflow_executions.go":        "GetWorkflowExecutions (chatproto.ElideWorkflowsForViewer)",
		"internal/handlers/chat_trace/rpc_get_chat_trace.go":           "GetChatTrace: stubbed spans (viewerSpan), model calls with no cost or ids (modelCalls)",
		"internal/handlers/message/rpc_get_message.go":                 "GetMessage (messageproto.ElideForViewer)",
		"internal/handlers/connection/rpc_list_connection_events.go":   "ListConnectionEvents: the chat each use of an organization's connection came from, decided once per chat and page; its id and title for a reader, only chat_hidden for anyone else; matrix: internal/handlers/connection TestListConnectionEvents_ChatsAreShownOnlyToWhoMayOpenThem",
		"internal/handlers/plan/rpc_get_plan_by_chat_id.go":            "GetPlanByChatId: the agent's plan",
		"internal/handlers/task/handlers_crud.go":                      "ListTasks: the plan's tasks",
		"internal/handlers/question/rpc_list_pending_questions.go":     "ListPendingQuestions for one chat: read-only cards",
		"internal/handlers/question/rpc_list_async_questions.go":       "ListAsyncQuestions: read-only cards",
		"internal/handlers/wait/access.go":                             "ListWaits / GetWait: read-only cards without evidence or errors (waitToProto); decides who may cancel a wait (cancelAccess)",
		"internal/handlers/project/rpc_get_project.go":                 "GetProject (projectproto.ForViewer, no git check)",
		"internal/handlers/project/rpc_set_app_project.go":             "SetAppProject: refuses only, PermissionDenied for a project the caller may read and NotFound otherwise; returns nothing of it; matrix: TestSetAppProject_RefusesAnAppInSomeoneElsesProject",
		"internal/handlers/project/rpc_list_projects_with_apps.go":     "ListProjectsWithApps: shared projects in the viewer's shape (projectproto.ForViewer), repos without remotes, no checkouts",
		"internal/projectgroups/projectgroups.go":                      "a project group's members and an org's tag counts: each project decided once (ReadProjectAccess); its callers answer a viewer's member with projectproto.ForViewer and never work in it",
		"internal/handlers/sharing/rpc_set_chat_visibility.go":         "decides who may change a shared chat; answers it in the shape its caller reads it (chatAsRead)",
		"internal/handlers/sharing/rpc_set_chat_access.go":             "decides who may change each chat; answers each through chatAsRead; matrix: TestSetChatAccess",
		"internal/handlers/sharing/rpc_set_project_visibility.go":      "decides who may change a shared project",
		"internal/handlers/sharing/rpc_list_shared_chats.go":           "the shared list, in the viewer's shape",
		"internal/handlers/sharing/rpc_list_chats_granted_to_me.go":    "the chats the caller was invited to, each decided once, in the viewer's shape",
		"internal/handlers/sharing/rpc_list_shared_projects.go":        "the shared list, in the viewer's shape",
		"internal/handlers/sharing/rpc_set_workflow_draft_sharing.go":  "decides who may change a shared saved workflow",
		"internal/handlers/sharing/rpc_list_shared_workflow_drafts.go": "the shared list of saved workflows (pb.SharedWorkflowDraft: no source path, origin or version)",
		"internal/handlers/streaming/rpc_stream_chat_updates.go":       "StreamChatUpdates (messageproto.ViewerChatUpdate; re-reads the row every tick)",
		"internal/memory/scope.go":                                     "memory.ScopeFor: a viewer of a shared chat or project reads its team memory (person-written, promoted or org-shared learned facts) and never another person's personal facts or any transcript; each chat and project decided once; matrix: internal/memory TestLeakAndIsolationMatrix",
		"internal/handlers/memories/caller.go":                         "RecallMemories: whether the caller may read the chat, before it says that a named thread is the chat's; returns no content; matrix: internal/handlers/memories TestMemoryServiceViewerMatrix, TestNamedThreadIsTheChatsOwn",
		"internal/memory/service.go":                                   "Recall's episodes (thread digests, never a transcript) each decided once through their chat (ReadChatAccess), and promotion of a project fact (ReadProjectAccess); matrix: internal/memory TestLeakAndIsolationMatrix rows 7 and 15",
		"internal/connectiongrants/readgate.go":                        "workflow/project reads gate the reviewed closure, never chat content; private definitions require their owner's request on this connection; matrix: TestAnAdminReadsAPrivateOrgWorkflowOnlyWhileItIsRequested, TestAWorkflowOfAnotherOrganizationIsNotFound, TestASharedParentDoesNotShowAPrivateChild",
		"internal/connectiongrants/requests.go":                        "RequestAccess reads only the requested workflow's principal and digest; no definition or transcript is returned; matrix: TestRequestAccessIsForMembersOfTheConnectionsOrg",
		"internal/connectiongrants/preview.go":                         "preview returns only the gated workflow closure; preset YAML is withheld without catalog read access or owner consent; matrix: TestAnAdminReadsASharedWorkflowWithoutARequest, TestPreviewWithholdsPresetYAMLFromAnAdminWhoCannotReadTheProject",
		// GTM linking a teammate's workflow shared with the org.
		"internal/app/providers_gtm_workflows.go": "gtmWorkflowCatalog.Get: decided once (ReadWorkflowAccess); a viewer gets gtm.WorkflowInfo only (name, slug, owner, org; never the definition) with CallerOwns false, so its link never stamps the org; gtmWorkflowCatalog.ListGTM: each row decided once, the definition kept for a reader (GTM shows its description, declared triggers and campaign), and one they may not read only when a campaign links it, without its definition; gtmWorkflowCatalog.CanOpenChat: decided once (ReadChatAccess), answers only yes or no, for a link to the run that drafted an item; matrix: TestGtmWorkflowAdapters (owner, viewer, outsider)",
		// control-plane docs/design/chat-collaboration.md §2.2, §3.2.
		"internal/handlers/sharing/rpc_list_chat_members.go": "ListChatMembers: the member list shaped for the caller's level, ids only",
		"internal/handlers/sharing/members.go":               "decides who may change a chat's members (authz.ChatMemberChange)",
	},
	shareRPCs: []string{
		"sharing.proto:ListChatMembers",
		"sharing.proto:ListChatsGrantedToMe",
		"sharing.proto:ListSharedChats",
		"sharing.proto:ListSharedProjects",
		"sharing.proto:ListSharedWorkflowDrafts",
		"sharing.proto:RemoveChatMember",
		"sharing.proto:SetChatAccess",
		"sharing.proto:SetChatMember",
		"sharing.proto:SetChatVisibility",
		"sharing.proto:SetProjectVisibility",
		"sharing.proto:SetWorkflowDraftSharing",
		"streaming.proto:StreamOrgUpdates",
	},
}

// visibilityWrite matches a write of a visibility column: SQL that assigns
// it, or an ORM field constant naming it (generated constants live in
// *_gen.go, which is not scanned).
var visibilityWrite = regexp.MustCompile(`(?i)\bvisibility\s*=\s*('|\?|NULL|\$)|Set\(\s*"visibility|FieldVisibility\b`)

// goSources walks the non-test, non-generated Go files of internal/ and cmd/,
// reading each itself so Go's test cache sees it.
func goSources(t *testing.T, fn func(rel string, src []byte)) {
	t.Helper()
	root := filepath.Join("..", "..")
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, "_gen.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			fn(filepath.ToSlash(rel), src)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// TestSharingReachesOnlyWhatIsListed pins where sharing reaches: the one
// writer of a visibility column is store.ApplyShareChange, only SharingService
// calls it, the share rpcs are SharingService's ten and StreamOrgUpdates, and the read sites that
// serve viewers are exactly shareGuard.viewerReadSites. A new one is a
// deliberate change here, with its redaction and its viewer-matrix row.
func TestSharingReachesOnlyWhatIsListed(t *testing.T) {
	seenSites := map[string]bool{}
	goSources(t, func(rel string, src []byte) {
		if bytes.Contains(bytes.ToLower(src), []byte("visibility")) && visibilityWrite.Match(src) {
			if _, ok := shareGuard.visibilityWriters[rel]; !ok {
				t.Errorf("%s writes a visibility column: only store.ApplyShareChange may (shareGuard.visibilityWriters)", rel)
			}
		}
		if bytes.Contains(src, []byte("ApplyShareChange(")) {
			allowed := false
			for _, prefix := range shareGuard.applyCallers {
				allowed = allowed || strings.HasPrefix(rel, prefix)
			}
			if !allowed {
				t.Errorf("%s calls ApplyShareChange: only the callers in shareGuard.applyCallers may (SharingService, and ProjectGroupService's share.go)", rel)
			}
		}
		if !strings.HasPrefix(rel, "internal/authz/") && bytes.Contains(src, []byte("WithViewerReads(")) {
			seenSites[rel] = true
			if _, ok := shareGuard.viewerReadSites[rel]; !ok {
				t.Errorf("%s serves viewers: add it to shareGuard.viewerReadSites with its redaction and a viewer-matrix row", rel)
			}
		}
		if bytes.Contains(src, []byte(`"github.com/reliant-labs/reliant/internal/viewertest"`)) {
			t.Errorf("%s imports internal/viewertest outside a test", rel)
		}
	})

	for site := range shareGuard.viewerReadSites {
		if !seenSites[site] {
			t.Errorf("shareGuard.viewerReadSites[%q] serves no viewers any more: remove it", site)
		}
	}

	root := filepath.Join("..", "..")
	protos, err := filepath.Glob(filepath.Join(root, "proto", "reliant", "v1", "*.proto"))
	if err != nil {
		t.Fatal(err)
	}
	rpc := regexp.MustCompile(`(?m)^\s*rpc\s+(Set\w*Visibility|SetChatAccess|SetWorkflowDraftSharing|ListShared\w*|ListChatsGrantedToMe|StreamOrgUpdates|\w+ChatMembers?)\s*\(`)
	var found []string
	for _, p := range protos {
		src, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range rpc.FindAllSubmatch(src, -1) {
			// SetWorkflowVisibility is the saved-workflow hidden flag, not sharing.
			if name := string(m[1]); name != "SetWorkflowVisibility" {
				found = append(found, filepath.Base(p)+":"+name)
			}
		}
	}
	sort.Strings(found)
	if strings.Join(found, ",") != strings.Join(shareGuard.shareRPCs, ",") {
		t.Errorf("share rpcs declared: %v, want %v (shareGuard.shareRPCs)", found, shareGuard.shareRPCs)
	}
	catalog, err := os.ReadFile(filepath.Join(root, "gen", "forge_service_catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(shareGuard.shareRPCs) == 0 && bytes.Contains(catalog, []byte("SharingService")) {
		t.Error("gen/forge_service_catalog.json names SharingService")
	}
}

// TestViewerReadSitesDecideOnce pins how a read site that serves viewers
// (calls WithViewerReads) decides: with one ReadChatAccess / ReadProjectAccess
// call, whose Access shapes the whole answer, and never with CanReadChat /
// CanReadProject, whose boolean says nothing about the shape. A second
// decision can disagree with the first (a membership answer expiring, an
// outage) and must never be what turns a viewer's answer into the owner's.
func TestViewerReadSitesDecideOnce(t *testing.T) {
	forbidden := map[string]bool{"CanReadChat": true, "CanReadProject": true, "CanReadWorkflow": true}
	decisions := map[string]bool{"ReadChatAccess": true, "ReadProjectAccess": true, "ReadWorkflowAccess": true}
	sites := 0
	goSources(t, func(rel string, src []byte) {
		if strings.HasPrefix(rel, "internal/authz/") || !bytes.Contains(src, []byte("WithViewerReads(")) {
			return
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, rel, src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			serves, decided := false, 0
			var bad []string
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				switch name := sel.Sel.Name; {
				case name == "WithViewerReads":
					serves = true
				case forbidden[name]:
					bad = append(bad, fset.Position(sel.Pos()).String()+" "+name)
				case decisions[name]:
					decided++
				}
				return true
			})
			if !serves {
				continue
			}
			sites++
			for _, b := range bad {
				t.Errorf("%s in %s, which serves viewers: decide once with authz.ReadChatAccess / ReadProjectAccess and shape from its Access", b, fn.Name.Name)
			}
			if decided > 1 {
				t.Errorf("%s:%s decides access %d times: decide once and shape every part of the answer from that Access", rel, fn.Name.Name, decided)
			}
		}
	})
	if sites == 0 {
		t.Fatal("found no read site that serves viewers: the guard is reading the wrong tree")
	}
}

// TestCanWriteChatStaysGone pins the split of chat-collaboration.md §4.1:
// CanWriteChat answered four different questions, so it was removed and
// every site asks CanOwnChat, CanReplyChat or CanManageChat. A
// reintroduced CanWriteChat would hide which one a site means. It parses
// every Go file of internal/ and cmd/, tests included, and reads each itself
// so Go's test cache sees it.
func TestCanWriteChatStaysGone(t *testing.T) {
	root := filepath.Join("..", "..")
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if !bytes.Contains(src, []byte("CanWriteChat")) {
				return nil
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok && id.Name == "CanWriteChat" {
					t.Errorf("%s: CanWriteChat is gone: ask CanOwnChat (the owner), CanReplyChat or CanManageChat, and say which in the PR that moves the site", fset.Position(id.Pos()))
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// chatMemberReadersAllowed may read or write a chat_members row: the store
// that maps it, the rule itself, and the few that only move rows the rule
// decided about.
var chatMemberReadersAllowed = map[string]string{
	"internal/store/":                 "the one reader and writer of chat_members",
	"internal/authz/":                 "the rule itself (Grants)",
	"internal/handlers/sharing/":      "SetChatMember / RemoveChatMember / ListChatMembers: decided by authz.ChatMemberChange and authz.ReadChatAccess",
	"internal/db/core/chat_member.go": "the row's domain types (core.ChatMember, ChatMemberChange)",
	"internal/accountpurge/":          "deletes a purged user's grants",
	"internal/app/":                   "wires the store into authz (SetProcessGrants) and SharingService",
	"internal/viewertest/":            "the viewer-matrix fixture's Grants; imported by _test.go files only",
}

// chatMemberAccess matches a use of chat_members: SQL naming the table, or the
// store's API over it.
var chatMemberAccess = regexp.MustCompile(`\bchat_members\b|\b(New)?ChatMemberExtStore\b|\bstore\.(NewGrants|ChatMember\w*|ListChatMembers|GetChatMember|ApplyChatMemberChange)\b`)

// TestChatMembersReadOnlyInAuthzAndStore keeps the member rule in one place
// (chat-collaboration.md §4.4), as TestNoVisibilityReadsOutsideAuthz does for
// visibility: no code outside chatMemberReadersAllowed reads a chat_members
// row. Decide with CanReplyChat / CanManageChat / ReadChatAccess instead.
func TestChatMembersReadOnlyInAuthzAndStore(t *testing.T) {
	seen := map[string]bool{}
	goSources(t, func(rel string, src []byte) {
		if !chatMemberAccess.Match(src) {
			return
		}
		for prefix := range chatMemberReadersAllowed {
			if strings.HasPrefix(rel, prefix) {
				seen[prefix] = true
				return
			}
		}
		t.Errorf("%s reads chat_members: ask internal/authz (CanReplyChat, CanManageChat, ReadChatAccess) instead, or add it to chatMemberReadersAllowed with the reason", rel)
	})
	for prefix := range chatMemberReadersAllowed {
		if !seen[prefix] {
			t.Errorf("chatMemberReadersAllowed[%q] reads chat_members no more: remove it", prefix)
		}
	}
}

// projectMemberReadersAllowed may read or write a project_members row: the
// store that maps it, the rule itself, and the few that only remove rows or
// wire the reader.
var projectMemberReadersAllowed = map[string]string{
	"internal/store/":                    "the one reader of project_members, and the merge, move and list queries",
	"internal/authz/":                    "the rule itself (Grants)",
	"internal/db/core/project_member.go": "the row's domain types (core.MaxProjectMembers, core.ProjectRole)",
	"internal/accountpurge/":             "deletes a purged user's rows",
	"internal/memory/scope.go":           "candidate projects for the Memory page, each then decided by ReadProjectAccess",
	"internal/app/":                      "wires the store into authz (SetProcessGrants)",
	"internal/viewertest/":               "the viewer-matrix fixture; imported by _test.go files only",
}

// projectMemberAccess matches a use of project_members: SQL naming the table,
// or the store's API over it, the one list of a project's owners included
// (store.ProjectOwners, reached through authz.Grants).
var projectMemberAccess = regexp.MustCompile(`\bproject_members\b|\b(New)?ProjectMember(Ext)?Store\b|\bstore\.(NewGrants|ProjectGrants|ProjectOwners|ProjectMember\w*|\w+ProjectMember\w*)\b`)

// TestProjectMembersReadOnlyInAuthzAndStore keeps the rule for people named on
// a project in one place, as TestChatMembersReadOnlyInAuthzAndStore does for
// chat members. Decide with ReadProjectAccess / ReadChatAccess instead.
func TestProjectMembersReadOnlyInAuthzAndStore(t *testing.T) {
	seen := map[string]bool{}
	goSources(t, func(rel string, src []byte) {
		if !projectMemberAccess.Match(src) {
			return
		}
		for prefix := range projectMemberReadersAllowed {
			if strings.HasPrefix(rel, prefix) {
				seen[prefix] = true
				return
			}
		}
		t.Errorf("%s reads project_members: ask internal/authz (ReadProjectAccess, ReadChatAccess, ChatReadsProject) instead, or add it to projectMemberReadersAllowed with the reason", rel)
	})
	for prefix := range projectMemberReadersAllowed {
		if !seen[prefix] {
			t.Errorf("projectMemberReadersAllowed[%q] reads project_members no more: remove it", prefix)
		}
	}
}
