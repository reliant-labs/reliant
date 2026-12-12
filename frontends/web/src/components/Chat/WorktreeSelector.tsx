import { useState, useEffect, useRef } from "react";
import { ChevronDown, Plus, Check, FolderGit2 } from "lucide-react";
import { cn } from "../../lib/utils";
import { useWorktreeStore } from "../../store/worktreeStore";
import { useProjectStore } from "../../store/projectStore";
import { CreateWorktreeModal } from "../Worktrees/CreateWorktreeModal";
import Tooltip from "../forge-ui/tooltip";
import { LoadMoreWorktreesRow } from "../Worktrees/LoadMoreWorktreesRow";
import { useCurrentWorktree, useWorktreeList, getCachedWorktree } from "../../hooks/worktree-queries";

interface WorktreeSelectorProps {
  selectedWorktreeId?: string;
  onWorktreeSelect?: (worktreeId: string | null) => void;
  isNewChat?: boolean;
  compact?: boolean;
  className?: string;
}

export function WorktreeSelector({
  selectedWorktreeId,
  onWorktreeSelect,
  isNewChat = false,
  compact = false,
  className = "",
}: WorktreeSelectorProps) {
  const [isOpen, setIsOpen] = useState(false);
  const [showCreateModal, setShowCreateModal] = useState(false);
  const containerRef = useRef<HTMLDivElement>(null);
  const currentProject = useProjectStore((state) => state.currentProject);
  // Loads the first page when mounted or the project changes.
  const { worktrees: allWorktrees } = useWorktreeList(currentProject?.id);
  // Filter out archived worktrees (only show active ones)
  const activeWorktrees = allWorktrees.filter(w => !w.deleted_at);
  // Find the main worktree
  const mainWorktree = activeWorktrees.find(w => w.is_main === true);
  // Filter out the main worktree from the list (it's shown separately at the top)
  const nonMainWorktrees = activeWorktrees.filter(w => !w.is_main);
  const currentWorktree = useCurrentWorktree();
  const switchWorktreeContext = useWorktreeStore((state) => state.switchWorktreeContext);

  const selectedWorktree = selectedWorktreeId
    ? activeWorktrees.find((w) => w.id === selectedWorktreeId)
    : currentWorktree;

  const handleWorktreeSelect = async (worktreeId: string | null) => {
    // When null is passed ("main" option), use the main worktree's ID
    const effectiveWorktreeId = worktreeId || mainWorktree?.id || null;
    onWorktreeSelect?.(effectiveWorktreeId);

    // Also update the global current worktree in the store. Look it up in the
    // cache rather than this render's list, which won't yet contain a
    // just-created workspace.
    if (currentProject && effectiveWorktreeId) {
      const worktree = getCachedWorktree(effectiveWorktreeId);
      if (worktree && !worktree.deleted_at) {
        await switchWorktreeContext(currentProject.id, worktree);
      }
    } else if (currentProject) {
      // Switch to main context
      await switchWorktreeContext(currentProject.id, null);
    }

    setIsOpen(false);
  };

  const handleWorktreeCreated = async (worktreeId: string) => {
    setShowCreateModal(false);
    // createWorktree cached the new row and refreshes the list.
    handleWorktreeSelect(worktreeId);
  };

  // Close dropdown when clicking outside - STANDARD PATTERN
  useEffect(() => {
    const handleClickOutside = (event: MouseEvent) => {
      if (containerRef.current && !containerRef.current.contains(event.target as Node)) {
        setIsOpen(false);
      }
    };

    if (isOpen) {
      document.addEventListener("mousedown", handleClickOutside);
      return () => document.removeEventListener("mousedown", handleClickOutside);
    }
  }, [isOpen]);

  // A project with no checkout has no workspaces to pick or create.
  if (!currentProject || currentProject.no_checkout) {
    return null;
  }

  const canSelectWorktree = isNewChat && onWorktreeSelect;

  return (
    <div className={`relative ${className}`} ref={containerRef} data-dropdown-open={isOpen}>
      <Tooltip
        content={
          canSelectWorktree
            ? "Select a git workspace for this chat"
            : "Workspace can only be set on new chats"
        }
        side="top"
      >
        <button
        onClick={() => canSelectWorktree && setIsOpen(!isOpen)}
        disabled={!canSelectWorktree}
        aria-label="Workspace"
        className={cn(
          "flex items-center gap-1.5 rounded transition-colors text-2xs font-medium h-6 touch:h-[44px] touch:min-w-[44px] touch:justify-center touch:px-3",
          canSelectWorktree
            ? "cursor-pointer hover:bg-[var(--chat-button-hover)]"
            : "cursor-default opacity-60",
          "bg-[var(--chat-button-bg)] text-[var(--chat-button-text)]",
          compact ? "px-1.5 gap-0.5" : "px-2 gap-1"
        )}
      >
        <FolderGit2 className={compact ? "w-2.5 h-2.5" : "w-3 h-3"} />
        {!compact && (
          <span className="truncate max-w-24">
            {selectedWorktree ? selectedWorktree.branch : (currentProject?.default_branch || 'main')}
          </span>
        )}
        {canSelectWorktree && (
          <ChevronDown className={cn("opacity-50", compact ? "w-2.5 h-2.5" : "w-3 h-3")} />
        )}
      </button>
      </Tooltip>

      {isOpen && canSelectWorktree && (
        <div
          className="absolute bottom-full left-0 mb-1 border border-border/50 rounded-md elevation-4 z-[1000] min-w-80 bg-[var(--chat-dropdown-bg)] overflow-hidden"
        >
          <div className="overflow-y-auto max-h-80">
            {/* Main workspace option */}
            <button
              onClick={() => handleWorktreeSelect(null)}
              className={cn(
                "w-full px-3 py-2 text-left text-xs transition-colors border-b hover:bg-[var(--chat-button-hover)]",
                selectedWorktreeId === mainWorktree?.id && "bg-[var(--chat-button-hover)]"
              )}
              style={{
                borderColor: "hsl(var(--border) / 0.2)",
                color: "var(--chat-button-text)",
              }}
            >
              <div className="flex items-start justify-between gap-2">
                <div className="flex-1">
                  <div className="font-semibold mb-1">{mainWorktree?.branch || currentProject?.default_branch || 'main'}</div>
                  <div className="leading-snug text-xs opacity-80">Main workspace</div>
                </div>
                {selectedWorktreeId === mainWorktree?.id && (
                  <Check className="w-3 h-3 text-primary-ink flex-shrink-0 mt-0.5" />
                )}
              </div>
            </button>

            {/* Other workspaces (excludes main) */}
            {nonMainWorktrees.length === 0 ? (
              <div className="px-3 py-2 text-xs opacity-80 border-b" style={{ borderColor: "hsl(var(--border) / 0.2)" }}>
                No additional workspaces
              </div>
            ) : (
              nonMainWorktrees.map((worktree) => (
                <button
                  key={worktree.id}
                  onClick={() => handleWorktreeSelect(worktree.id)}
                  className={cn(
                    "w-full px-3 py-2 text-left text-xs transition-colors border-b hover:bg-[var(--chat-button-hover)]",
                    selectedWorktreeId === worktree.id && "bg-[var(--chat-button-hover)]"
                  )}
                  style={{
                    borderColor: "hsl(var(--border) / 0.2)",
                    color: "var(--chat-button-text)",
                  }}
                >
                  <div className="flex items-start justify-between gap-2">
                    <div className="flex-1">
                      <div className="font-semibold mb-1">{worktree.branch || worktree.name}</div>

                    </div>
                    {selectedWorktreeId === worktree.id && (
                      <Check className="w-3 h-3 text-primary-ink flex-shrink-0 mt-0.5" />
                    )}
                  </div>
                </button>
              ))
            )}
            <LoadMoreWorktreesRow projectId={currentProject.id} />

            {/* Create new workspace option */}
            <button
              onClick={() => {
                setShowCreateModal(true);
                setIsOpen(false);
              }}
              className="w-full px-3 py-2 text-left text-xs transition-colors hover:bg-[var(--chat-button-hover)] border-t"
              style={{
                borderColor: "hsl(var(--border) / 0.2)",
                color: "var(--chat-button-text)",
              }}
            >
              <div className="flex items-center gap-2">
                <Plus className="w-3 h-3" />
                <span className="font-semibold">Create new workspace</span>
              </div>
            </button>
          </div>
        </div>
      )}



      {/* Create Workspace Modal */}
      {currentProject && (
        <CreateWorktreeModal
          isOpen={showCreateModal}
          onClose={() => setShowCreateModal(false)}
          onWorktreeCreated={handleWorktreeCreated}
          projectId={currentProject.id}
        />
      )}
    </div>
  );
}