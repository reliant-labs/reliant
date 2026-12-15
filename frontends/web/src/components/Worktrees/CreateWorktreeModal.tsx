import { useState, useMemo, useEffect, type ReactNode } from "react";
import { FileText, Cloud, FolderGit2, AlertCircle, GitCommitHorizontal, ChevronDown, ChevronRight } from "lucide-react";
import { focusChatInput } from "../../hooks/useFocusManager";
import Modal from "../forge-ui/modal";
import Combobox, { type ComboboxOption } from "../forge-ui/combobox";
import { useProjectStore } from "../../store/projectStore";
import { useBranches } from "../../hooks/useBranches";
import { InitializeGitModal } from "../Git/InitializeGitModal";
import Button from "@/components/forge-ui/button";
import { cn } from "../../lib/utils";
import { WorktreeStatus } from "../../gen/reliant/v1/worktree_pb";
import { useListRepos } from "../../hooks/repo-service-hooks_gen";
import { logger } from "../../lib/logger";
import { copyPathError, DEFAULT_COPY_PATHS, parseCopyPathsInput } from "../../lib/worktreeCopyPaths";
import {
  defaultBaseBranch as currentBranchAsBase,
  normalizeWorkspaceName,
} from "../../lib/workspaceNaming";

import { createWorktree } from "../../hooks/worktree-actions";
import { demoAccountDialog } from "@/lib/demoLayer";

interface CreateWorktreeModalProps {
  isOpen: boolean;
  onClose: () => void;
  onWorktreeCreated: (worktreeId: string) => void | Promise<void>;
  projectId: string;
  title?: string; // Optional custom title
  sourceWorktreeId?: string; // Source worktree to copy files from (for branch to workspace)
  chatId?: string; // Chat the workspace is created for; the server places it on that chat's machine
  daemonId?: string; // Machine to create it on (the new-chat composer's "Runs on"); unset lets the server place it
  sourceWorktreeBranch?: string; // Branch of source worktree to use as default base branch
  additionalCopyFiles?: string[]; // Additional files to copy (e.g., modified/untracked files from source)
  lockBaseBranch?: boolean; // If true, prevent changing the base branch (used when branching to workspace)
  extraContent?: ReactNode; // Additional content to render in the form (e.g., copy files toggle)
}

/**
 * New workspace. The public demo has no machines to make one on
 * (lib/demoLayer.ts): there it is the demo's sign-up dialog instead.
 */
export function CreateWorktreeModal(props: CreateWorktreeModalProps) {
  const DemoDialog = demoAccountDialog();
  if (DemoDialog) return <DemoDialog entry="new-workspace" open={props.isOpen} onClose={props.onClose} />;
  return <WorktreeForm {...props} />;
}

function WorktreeForm({
  isOpen,
  onClose,
  onWorktreeCreated,
  projectId,
  title = "Create New Workspace", // Default title
  sourceWorktreeId,
  chatId,
  daemonId,
  sourceWorktreeBranch,
  additionalCopyFiles = [],
  lockBaseBranch = false,
  extraContent,
}: CreateWorktreeModalProps) {
  const currentProject = useProjectStore((state) => state.currentProject);
  const refreshCurrentProject = useProjectStore((state) => state.refreshCurrentProject);
  const [showInitGitModal, setShowInitGitModal] = useState(false);

  // Discovered nested repos. The new worktree always spans ALL of them;
  // there's no per-repo selection. We still load the list so we can show
  // per-repo base-branch overrides when there are 2+ repos.
  // A failed list is non-fatal: it falls back to the single-repo path.
  const reposQuery = useListRepos({ projectId }, { enabled: isOpen && !!projectId });
  const repos = useMemo(() => reposQuery.data?.repos ?? [], [reposQuery.data]);
  const reposLoaded = reposQuery.isSuccess || reposQuery.isError;
  useEffect(() => {
    if (reposQuery.error) {
      logger.warn("[CreateWorktreeModal] Failed to list repos", { err: reposQuery.error });
    }
  }, [reposQuery.error]);

  const isMultiRepo = repos.length > 1;

  // The project-level branch dropdown is only rendered in the single-repo
  // case; multi-repo uses free-text per-repo inputs instead. Fetching branches
  // without a repo id in a multi-repo project would fail with
  // "repo_id required in multi-repo projects", so scope the request to the one
  // repo we're actually offering a dropdown for. Wait for the repo list before
  // asking, otherwise the first request races and fires with no repo id.
  const branchRepoId = repos.length === 1 ? repos[0].id : undefined;
  const shouldLoadBranches = isOpen && reposLoaded && !isMultiRepo;

  // Only fetch branches when the modal is actually open to avoid duplicate RPCs
  // (multiple CreateWorktreeModal instances mount on page load with isOpen=false)
  const { branches, isLoading: isBranchesLoading, error: branchesError, refetch: refetchBranches } = useBranches(
    shouldLoadBranches ? projectId : undefined,
    branchRepoId,
  );

  // Find the default base branch:
  // 1. If sourceWorktreeBranch is provided (branching from existing workspace), use it
  // 2. Otherwise use the current branch from branches list
  //    - If current branch is in detached HEAD state, use the commit SHA
  // 3. Fallback to "main"
  const defaultBaseBranch = useMemo(() => {
    if (sourceWorktreeBranch) {
      return sourceWorktreeBranch;
    }
    return currentBranchAsBase(branches) ?? "main";
  }, [branches, sourceWorktreeBranch]);

  const [formData, setFormData] = useState({
    name: "",
    branch: "",                                  // override; empty → derived from name
    base_branch: defaultBaseBranch,              // single-repo case
    base_branches: {} as Record<string, string>, // multi-repo per-repo overrides; empty value → daemon auto-detect
    copy_files: [...DEFAULT_COPY_PATHS], // exact workspace-root paths; see lib/worktreeCopyPaths
    force: false,
  });
  const [advancedOpen, setAdvancedOpen] = useState(false);

  // Refetch branches when the modal opens, once we know the repo layout.
  // Skipped for multi-repo, which has no project-level branch dropdown.
  useEffect(() => {
    if (shouldLoadBranches) {
      refetchBranches();
    }
  }, [shouldLoadBranches, refetchBranches]);

  // Update base_branch when branches load or sourceWorktreeBranch is provided
  useEffect(() => {
    // If sourceWorktreeBranch is set (from git status), always use it as the base branch
    if (sourceWorktreeBranch) {
      setFormData(prev => ({ ...prev, base_branch: sourceWorktreeBranch }));
    } else if (branches.length > 0) {
      // Always update to the default base branch (current branch from useBranches) when branches load
      setFormData(prev => ({ ...prev, base_branch: defaultBaseBranch }));
    }
  }, [branches, defaultBaseBranch, sourceWorktreeBranch]);
  const [customFilesInput, setCustomFilesInput] = useState(DEFAULT_COPY_PATHS.join(", "));
  const [isCreating, setIsCreating] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [normalizedName, setNormalizedName] = useState<string | null>(null);
  const [normalizedBranch, setNormalizedBranch] = useState<string | null>(null);

  // Shared with the mobile create sheet so both surfaces derive the same
  // branch from the same typed name.
  const normalizeName = normalizeWorkspaceName;

  // Transform branches into dropdown options with main/current at top
  const branchOptions = useMemo<ComboboxOption[]>(() => {
    const localBranches = branches
      .filter((b) => !b.is_remote)
      .map((b) => {
        // For detached HEAD, use commit SHA as value and show commit indicator
        if (b.is_detached && b.commit_sha) {
          return {
            value: b.commit_sha, // Use full SHA for git operations
            label: b.name, // Short SHA for display
            description: "detached HEAD",
            icon: <GitCommitHorizontal className="w-3.5 h-3.5" />,
            group: "Current State",
            commitAge: b.last_commit_age || 0, // Detached HEAD is always "most recent"
          };
        }
        return {
          value: b.name,
          label: b.name,
          description: b.is_current ? "current" : undefined,
          icon: <FolderGit2 className="w-3.5 h-3.5" />,
          group: "Local Branches",
          commitAge: b.last_commit_age || Infinity,
        };
      });

    // Sort: detached HEAD first, then main, then by most recent commit
    localBranches.sort((a, b) => {
      // Detached HEAD (Current State group) always first
      if (a.group === "Current State") return -1;
      if (b.group === "Current State") return 1;
      // Main branch next
      if (a.value === "main") return -1;
      if (b.value === "main") return 1;
      // Then sort by commit age (most recent first = smaller age value)
      return a.commitAge - b.commitAge;
    });

    const remoteBranches = branches
      .filter((b) => b.is_remote)
      .map((b) => ({
        value: b.name,
        label: b.name.replace(/^origin\//, ''),
        description: "remote",
        icon: <Cloud className="w-3.5 h-3.5" />,
        group: "Remote Branches",
      }));

    return [...localBranches, ...remoteBranches];
  }, [branches]);

  const resetFormState = () => {
    setFormData({
      name: "",
      branch: "",
      base_branch: defaultBaseBranch,
      base_branches: {},
      copy_files: [...DEFAULT_COPY_PATHS],
      force: false,
    });
    setNormalizedName(null);
    setNormalizedBranch(null);
    setCustomFilesInput(DEFAULT_COPY_PATHS.join(", "));
    setAdvancedOpen(false);
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();

    if (!formData.name.trim()) {
      setError("Name is required");
      return;
    }
    for (const entry of formData.copy_files) {
      const copyError = copyPathError(entry);
      if (copyError) {
        setError(copyError);
        return;
      }
    }

    setIsCreating(true);
    setError(null);

    // Name is primary; branch override falls back to normalized name.
    const finalName = normalizeName(formData.name);
    const finalBranch = formData.branch.trim()
      ? normalizeName(formData.branch)
      : finalName;

    try {
      // The typed paths plus any the caller supplied (e.g. the source
      // workspace's uncommitted files) — all exact workspace-root paths.
      const allCopyFiles = [...new Set([...formData.copy_files, ...additionalCopyFiles])];

      // A worktree always spans every nested repo, so single- and multi-repo
      // both go through the store. Multi-repo differs only in offering
      // per-repo base-branch overrides; entries the user left blank are
      // omitted so the daemon falls back to per-repo default-branch detection.
      const baseBranchesMap: Record<string, string> = {};
      if (isMultiRepo) {
        for (const repo of repos) {
          const override = formData.base_branches[repo.id]?.trim();
          if (override) baseBranchesMap[repo.id] = override;
        }
      }

      const worktree = await createWorktree({
        name: finalName,
        branch: finalBranch,
        base_branch: isMultiRepo ? undefined : formData.base_branch,
        base_branches: isMultiRepo ? baseBranchesMap : undefined,
        project_id: projectId,
        copy_files: allCopyFiles,
        status: WorktreeStatus.ACTIVE,
        force: formData.force,
        source_worktree_id: sourceWorktreeId,
        chat_id: chatId,
        daemon_id: daemonId,
      });

      await onWorktreeCreated(worktree.id);
      onClose();
      resetFormState();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Failed to create workspace"
      );
    } finally {
      setIsCreating(false);
    }
  };

  const handleInitGitSuccess = async () => {
    // Refresh the project to update is_git_repo status
    await refreshCurrentProject();
    // Refetch branches now that git is initialized
    await refetchBranches();
    setShowInitGitModal(false);
    // The modal stays open, now showing the workspace creation form
  };

  // Check if project is not a git repo
  const isNotGitRepo = currentProject && !currentProject.is_git_repo;

  // If project is not a git repo, show prompt to initialize git
  if (isOpen && isNotGitRepo) {
    return (
      <>
        <Modal
          open={isOpen && !showInitGitModal}
          fallbackFocus={focusChatInput}
          onClose={onClose}
          title="Git repository required"
          size="md"
        >
          <div className="space-y-6">
            <div className="flex flex-col items-center justify-center py-6 text-center">
              <div className="p-4 rounded-full bg-warning/10 ring-1 ring-warning/20 mb-4">
                <AlertCircle className="w-8 h-8 text-warning-ink" />
              </div>
              <h3 className="text-sm font-semibold text-foreground mb-2">
                This project isn't a git repository yet
              </h3>
              <p className="text-sm text-muted-foreground max-w-sm">
                Each workspace is a git worktree on its own branch, so the project needs git first. Initializing git doesn't change your files.
              </p>
            </div>

            <div className="flex gap-3 pt-4 border-t border-border">
              <Button
                onClick={onClose}
                variant="secondary"
                className="flex-1"
              >
                Cancel
              </Button>
              <Button
                onClick={() => setShowInitGitModal(true)}
                leftIcon={<FolderGit2 className="w-4 h-4" />}
                variant="primary"
                className="flex-1"
              >
                Initialize Git
              </Button>
            </div>
          </div>
        </Modal>

        {currentProject && (
          <InitializeGitModal
            isOpen={showInitGitModal}
            onClose={() => setShowInitGitModal(false)}
            onSuccess={handleInitGitSuccess}
            projectId={projectId}
            projectName={currentProject.name}
          />
        )}
      </>
    );
  }

  return (
    <>
    <Modal
      open={isOpen}
      fallbackFocus={focusChatInput}
      onClose={onClose}
      title={title}
      size="lg"
    >
      <form onSubmit={handleSubmit} className="space-y-6">
        {error && (
          <div role="alert" className="flex items-start gap-2 rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-sm text-destructive-ink">
            <AlertCircle className="mt-0.5 h-4 w-4 flex-shrink-0" aria-hidden="true" />
            <span className="flex-1">{error}</span>
          </div>
        )}

        <div className="space-y-5">
          <div className="space-y-2">
            <label className="block text-sm font-semibold text-foreground">
              Name <span className="text-destructive-ink">*</span>
            </label>
            <div className="relative">
              <FolderGit2 className="absolute left-3 top-1/2 -translate-y-1/2 w-4 h-4 text-muted-foreground" />
              <input
                type="text"
                value={formData.name}
                onChange={(e) => {
                  const value = e.target.value;
                  setFormData((prev) => ({ ...prev, name: value }));

                  // Show normalized name if spaces are present
                  const normalized = normalizeName(value);
                  if (value !== normalized && value.trim() !== "") {
                    setNormalizedName(normalized);
                  } else {
                    setNormalizedName(null);
                  }
                }}
                className="w-full pl-10 pr-4 py-3 elevation-0 border border-border/60 rounded-lg text-sm font-mono focus:outline-none focus:ring-2 focus:ring-ring focus:border-transparent transition-all"
                placeholder="awesome-feature"
                required
                autoFocus
              />
            </div>
            {normalizedName && (
              <div className="p-2 bg-info/10 border border-info/20 rounded-lg">
                <p className="text-xs text-info font-mono">
                  Workspace and branch will use "{normalizedName}"
                </p>
              </div>
            )}
            <p className="text-xs text-muted-foreground">
              Used as the workspace name and the new branch name. Override the branch in Advanced.
            </p>
          </div>

          <div className="border-t border-border pt-4">
            <button
              type="button"
              onClick={() => setAdvancedOpen((v) => !v)}
              className="flex items-center gap-2 text-sm font-semibold text-muted-foreground hover:text-foreground transition-colors"
            >
              {advancedOpen ? <ChevronDown className="w-4 h-4" /> : <ChevronRight className="w-4 h-4" />}
              Advanced
            </button>

            {advancedOpen && (
              <div className="space-y-5 mt-4">
                <div className="space-y-2">
                  <label className="block text-sm font-semibold text-foreground">
                    Branch Name
                  </label>
                  <div className="relative">
                    <FolderGit2 className="absolute left-3 top-1/2 -translate-y-1/2 w-4 h-4 text-muted-foreground" />
                    <input
                      type="text"
                      value={formData.branch}
                      onChange={(e) => {
                        const value = e.target.value;
                        setFormData((prev) => ({ ...prev, branch: value }));
                        const normalized = normalizeName(value);
                        if (value !== normalized && value.trim() !== "") {
                          setNormalizedBranch(normalized);
                        } else {
                          setNormalizedBranch(null);
                        }
                      }}
                      className="w-full pl-10 pr-4 py-3 elevation-0 border border-border/60 rounded-lg text-sm font-mono placeholder:text-muted-foreground/60 placeholder:font-normal placeholder:italic focus:outline-none focus:ring-2 focus:ring-ring focus:border-transparent transition-all"
                      placeholder={formData.name ? normalizeName(formData.name) : "Defaults to name"}
                    />
                  </div>
                  {normalizedBranch && (
                    <div className="p-2 bg-info/10 border border-info/20 rounded-lg">
                      <p className="text-xs text-info font-mono">
                        Branch will be "{normalizedBranch}"
                      </p>
                    </div>
                  )}
                </div>

                {/* Multi-repo: per-repo base branch inputs. Single-repo (or no
                    repos discovered): project-level dropdown. The worktree
                    always spans every discovered repo — only the per-repo base
                    branch is user-tunable. */}
                {isMultiRepo ? (
                  <div className="space-y-2">
                    <label className="block text-sm font-semibold text-foreground">
                      Base Branch (per repo)
                    </label>
                    <div className="elevation-0 border border-border/60 rounded-lg divide-y divide-border/60">
                      {repos.map((r) => (
                        <div key={r.id} className="flex items-center gap-3 p-3">
                          <div className="w-1/3 min-w-0">
                            <div className="text-sm font-medium text-foreground truncate">{r.name}</div>
                            {r.relativePath && (
                              <div className="text-xs text-muted-foreground font-mono truncate">{r.relativePath}</div>
                            )}
                          </div>
                          <input
                            type="text"
                            value={formData.base_branches[r.id] || ""}
                            onChange={(e) => {
                              const v = e.target.value;
                              setFormData((prev) => ({
                                ...prev,
                                base_branches: { ...prev.base_branches, [r.id]: v },
                              }));
                            }}
                            className="flex-1 px-3 py-2 elevation-0 border border-border/60 rounded-lg text-sm font-mono placeholder:text-muted-foreground/60 placeholder:font-normal placeholder:italic focus:outline-none focus:ring-2 focus:ring-ring focus:border-transparent transition-all"
                            placeholder="Auto-detect (e.g. main, master, develop)"
                          />
                        </div>
                      ))}
                    </div>
                    <p className="text-xs text-muted-foreground">
                      Leave blank to auto-detect each repo's default branch. The
                      workspace is created across all repos.
                    </p>
                  </div>
                ) : (
                  <div className="space-y-2">
                    <label htmlFor="create-worktree-base-branch" className="block text-sm font-semibold text-foreground">
                      Base Branch
                    </label>
                    <Combobox
                      id="create-worktree-base-branch"
                      options={branchOptions}
                      value={formData.base_branch || null}
                      placeholder={isBranchesLoading ? "Loading branches..." : "Select base branch"}
                      searchPlaceholder="Search branches"
                      emptyMessage={branchesError ? "Failed to load branches" : "No branches found"}
                      onChange={(value) =>
                        setFormData((prev) => ({ ...prev, base_branch: value || "" }))
                      }
                      loading={isBranchesLoading}
                      disabled={isBranchesLoading || lockBaseBranch}
                      className="w-full"
                    />
                    {branchesError ? (
                      <p className="text-xs text-destructive-ink flex items-center gap-1">
                        <AlertCircle className="h-3 w-3 flex-shrink-0" aria-hidden="true" />
                        <span>{branchesError}</span>
                      </p>
                    ) : (
                      <p className="text-xs text-muted-foreground">
                        {lockBaseBranch
                          ? "New workspace will branch from the current workspace's branch"
                          : "Branch to create the new workspace from. Leave blank to auto-detect."}
                        {isBranchesLoading && " (loading branches...)"}
                      </p>
                    )}
                  </div>
                )}

                <div className="space-y-2">
                  <label className="block text-sm font-semibold text-foreground">
                    Copy Files/Directories
                  </label>
                  <div className="relative">
                    <FileText className="absolute left-3 top-1/2 -translate-y-1/2 w-4 h-4 text-muted-foreground" />
                    <input
                      type="text"
                      value={customFilesInput}
                      onChange={(e) => {
                        setCustomFilesInput(e.target.value);
                        const files = parseCopyPathsInput(e.target.value);
                        setFormData((prev) => ({ ...prev, copy_files: files }));
                      }}
                      className="w-full pl-10 pr-4 py-3 elevation-0 border border-border/60 rounded-lg text-sm font-mono placeholder:text-muted-foreground/60 placeholder:font-normal placeholder:italic focus:outline-none focus:ring-2 focus:ring-ring focus:border-transparent transition-all"
                      placeholder={isMultiRepo ? `.env, ${repos[0]?.relativePath || "repo"}/.env, ${repos[0]?.relativePath || "repo"}/node_modules` : ".env, .env.local, node_modules"}
                    />
                  </div>
                  <p className="text-xs text-muted-foreground">
                    Comma-separated paths from the workspace root, for gitignored files a fresh checkout won't have. Each path is copied exactly; directories are copied whole.
                  </p>
                </div>

                {/* Extra content slot (e.g., copy uncommitted files toggle) */}
                {extraContent}

                <div className="flex items-center gap-3 p-4 elevation-1 border border-border rounded-lg">
                  <div className="relative flex items-center justify-center">
                    <input
                      type="checkbox"
                      id="force-create"
                      checked={formData.force}
                      onChange={(e) =>
                        setFormData((prev) => ({ ...prev, force: e.target.checked }))
                      }
                      className="sr-only"
                    />
                    <div
                      className={cn(
                        "w-5 h-5 rounded border-2 transition-all flex items-center justify-center",
                        formData.force
                          ? "border-foreground bg-background"
                          : "border-border bg-background"
                      )}
                    >
                      {formData.force && (
                        <svg className="w-3 h-3 text-foreground" fill="none" viewBox="0 0 24 24" stroke="currentColor" strokeWidth={3}>
                          <path strokeLinecap="round" strokeLinejoin="round" d="M5 13l4 4L19 7" />
                        </svg>
                      )}
                    </div>
                  </div>
                  <div className="flex-1">
                    <label
                      htmlFor="force-create"
                      className="block text-sm font-semibold text-foreground cursor-pointer"
                    >
                      Force Create
                    </label>
                    <p className="text-xs text-muted-foreground mt-0.5">
                      Delete existing workspace/branch if they exist and recreate from scratch
                    </p>
                  </div>
                </div>
              </div>
            )}
          </div>
        </div>

        <div className="flex justify-end gap-2 border-t border-border pt-4">
          <button
            type="button"
            onClick={onClose}
            className="h-8 rounded-md border border-input bg-background px-3 text-sm font-medium text-foreground transition-colors hover:bg-muted focus:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50"
            disabled={isCreating}
          >
            Cancel
          </button>
          <button
            type="submit"
            className="h-8 rounded-md bg-primary px-3 text-sm font-medium text-primary-foreground shadow-sm transition-colors hover:bg-primary/90 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50"
            disabled={isCreating}
          >
            {isCreating ? "Creating…" : "Create workspace"}
          </button>
        </div>
      </form>
    </Modal>

    {/* InitializeGitModal for when user clicks Initialize Git from the prompt */}
    {currentProject && (
      <InitializeGitModal
        isOpen={showInitGitModal}
        onClose={() => setShowInitGitModal(false)}
        onSuccess={handleInitGitSuccess}
        projectId={projectId}
        projectName={currentProject.name}
      />
    )}
    </>
  );
}