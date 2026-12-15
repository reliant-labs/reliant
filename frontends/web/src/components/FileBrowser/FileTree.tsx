import { useEffect, useState, useRef, useCallback, forwardRef, useImperativeHandle } from "react";
import { FileTreeItem } from "./FileTreeItem";
import type { FileOperationType } from "./FileTreeItem";
import { FileOperationsModal } from "./FileOperationsModal";
import { Loader2, AlertCircle, CloudOff, FilePlus, FolderPlus } from "lucide-react";
import type { FileNode } from "./index";
import { getFileTree, createFile, createFolder, deleteFileOrFolder, copyFile, getFileContent, getFilePreviewInfo, captureFileScope } from "../../api/fileSystem";
import { useFileUploadStore } from "../../store/fileUploadStore";
import { dragHasFiles, filesFromDrop, unreadableMessage, uploadGroups } from "./fileUploadDrop";
import { downloadWorkspaceFolder } from "./downloadWorkspaceFile";
import { cn } from "../../lib/utils";
import { isDaemonConnectingError, isNoMachineError, projectCheckoutMissing } from "../../lib/daemon-errors";
import { ProjectCheckoutState, type ProjectCheckoutMissing } from "../../gen/reliant/v1/filesystem_pb";
import { ProjectCheckoutMissingPanel } from "./ProjectCheckoutMissingPanel";
import { withAncestorsExpanded } from "./treePaths";
import { fileNodeUnavailableReason } from "./symlinks";
import { DaemonWaitState } from "../DaemonWaitState";
import { useDaemonWait } from "../../hooks/useDaemonWait";
import { useProjectStore } from "../../store/projectStore";
import { useViewerStore } from "../../store/viewerStore";
import { useFileDeletionStore } from "../../store/fileDeletionStore";
import { toast } from "../../lib/toast-manager";

/** How often the tree re-reads the root while a clone onto its machine lands. */
const CHECKOUT_CLONING_RETRY_MS = 3_000;

interface FileTreeProps {
  searchQuery: string;
  onFileSelect: (file: FileNode) => void;
  onPathChange: (path: string) => void;
  selectedFile: FileNode | null;
  showHidden: boolean;
  onRefresh: () => void;
  collapseKey: number;
  creatingType?: "file" | "folder" | null;
  onCreatingComplete?: () => void;
  worktreeId?: string;
  // Controlled state for persistence across tab switches
  focusedPath?: string | null;
  onFocusedPathChange?: (path: string | null) => void;
  expandedPaths?: Set<string>;
  onExpandedPathsChange?: (paths: Set<string>) => void;
  // Auto-focus when the tree loads
  autoFocus?: boolean;
  /**
   * Offer uploads: "Upload Files Here…" on folders and dropping OS files on
   * the tree. Off where no upload panel is shown to follow them (mobile).
   */
  enableUploads?: boolean;
}

export interface FileTreeHandle {
  focus: () => void;
  syncToActiveFile: () => void;
  refresh: () => Promise<void>;
  /**
   * Uploads `files` into the folder the tree has focused: a focused folder,
   * else the focused file's folder, else the workspace root.
   */
  uploadFiles: (files: File[]) => void;
}

// Helper to sort nodes: directories first (alphabetically), then files (alphabetically)
function sortFileNodes(nodes: FileNode[]): FileNode[] {
  return [...nodes].sort((a, b) => {
    if (a.type === "directory" && b.type === "file") return -1;
    if (a.type === "file" && b.type === "directory") return 1;
    return a.name.toLowerCase().localeCompare(b.name.toLowerCase());
  });
}

// Build a flat list of visible paths for keyboard navigation
function buildVisiblePaths(
  nodes: FileNode[],
  expandedPaths: Set<string>,
  searchQuery: string
): string[] {
  const result: string[] = [];
  
  function traverse(nodeList: FileNode[]) {
    const sorted = sortFileNodes(nodeList);
    for (const node of sorted) {
      // Skip nodes that don't match search
      if (searchQuery && !nodeMatchesSearch(node, searchQuery)) {
        continue;
      }
      
      result.push(node.path);
      
      if (node.type === "directory" && node.children) {
        // Check if expanded or auto-expanded due to search
        const shouldAutoExpand = searchQuery && node.children.some(c => nodeMatchesSearch(c, searchQuery));
        if (expandedPaths.has(node.path) || shouldAutoExpand) {
          traverse(node.children);
        }
      }
    }
  }
  
  traverse(nodes);
  return result;
}

// Check if node matches search query
function nodeMatchesSearch(node: FileNode, query: string): boolean {
  if (!query) return true;
  const lowerQuery = query.toLowerCase();
  if (node.name.toLowerCase().includes(lowerQuery) || node.path.toLowerCase().includes(lowerQuery)) {
    return true;
  }
  if (node.children) {
    return node.children.some(child => nodeMatchesSearch(child, query));
  }
  return false;
}

// Find a node by path in the tree
function findNodeByPath(nodes: FileNode[], path: string): FileNode | null {
  for (const node of nodes) {
    if (node.path === path) return node;
    if (node.children) {
      const found = findNodeByPath(node.children, path);
      if (found) return found;
    }
  }
  return null;
}

// reconcileChildren merges a freshly-fetched child list against the previous one
// so that still-expanded subdirectories keep their already-loaded grandchildren
// (avoids a collapse-flash while those subtrees refetch). A directory that is no
// longer expanded drops back to "not loaded" (undefined) so re-expanding it
// fetches fresh data instead of showing a stale subtree.
function reconcileChildren(
  next: FileNode[],
  prev: FileNode[] | undefined,
  expanded: Set<string>
): FileNode[] {
  if (!prev || prev.length === 0) return next;
  const prevByPath = new Map(prev.map((c) => [c.path, c] as const));
  return next.map((child) => {
    if (child.type === "directory" && child.children === undefined && expanded.has(child.path)) {
      const old = prevByPath.get(child.path);
      if (old && old.children !== undefined) {
        return { ...child, children: old.children };
      }
    }
    return child;
  });
}

// setChildrenAtPath immutably replaces the children of the node at `path` (or the
// whole tree when `path` is the root), reconciling against the existing subtree.
function setChildrenAtPath(
  tree: FileNode[],
  path: string,
  newChildren: FileNode[],
  expanded: Set<string>
): FileNode[] {
  if (path === "/" || path === "") {
    return reconcileChildren(newChildren, tree, expanded);
  }
  return tree.map((node) => {
    if (node.path === path) {
      return { ...node, children: reconcileChildren(newChildren, node.children, expanded) };
    }
    // Only descend into the subtree that contains `path`.
    if (node.children && node.children.length > 0 && path.startsWith(node.path + "/")) {
      return { ...node, children: setChildrenAtPath(node.children, path, newChildren, expanded) };
    }
    return node;
  });
}

// Get parent path from a path
function getParentPath(path: string): string | null {
  const lastSlash = path.lastIndexOf('/');
  if (lastSlash <= 0) return null;
  return path.substring(0, lastSlash);
}

export const FileTree = forwardRef<FileTreeHandle, FileTreeProps>(function FileTree({
  searchQuery,
  onFileSelect,
  onPathChange,
  selectedFile,
  showHidden,
  onRefresh,
  collapseKey,
  creatingType = null,
  onCreatingComplete,
  worktreeId,
  focusedPath: controlledFocusedPath,
  onFocusedPathChange,
  expandedPaths: controlledExpandedPaths,
  onExpandedPathsChange,
  autoFocus = false,
  enableUploads = false,
}, ref) {
  const [tree, setTree] = useState<FileNode[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  // "The machine isn't there yet" — distinct from a real error. useDaemonWait
  // owns the stopwatch, the status poll, and the retry cadence; we only record
  // that we're blocked on it.
  const [waitingOnDaemon, setWaitingOnDaemon] = useState(false);
  // The user has no machine at all: nothing to wait for, and not an error.
  const [noMachine, setNoMachine] = useState(false);
  // The project's directory is not on this machine — a clone still landing,
  // or a project that lives elsewhere. A state with its own panel, never the
  // raw "no such file or directory" error. See ProjectCheckoutMissingPanel.
  const [checkoutMissing, setCheckoutMissing] = useState<ProjectCheckoutMissing | null>(null);
  // Lazy directory loading: which directories are currently fetching children
  // (for per-node spinners), and an in-flight guard to dedupe concurrent loads.
  const [loadingPaths, setLoadingPaths] = useState<Set<string>>(new Set());
  const inflightRef = useRef<Set<string>>(new Set());
  // What the tree is currently showing. RightSidebar swaps worktreeId without
  // remounting us, so a response for the previous workspace (or showHidden
  // value) can land after the new one and must be dropped, not merged.
  const scope = `${worktreeId ?? ""}|${showHidden ? 1 : 0}`;
  const scopeRef = useRef(scope);
  const [renderedWorktreeId, setRenderedWorktreeId] = useState(worktreeId);
  const [renderedShowHidden, setRenderedShowHidden] = useState(showHidden);
  // Mirror of expandedPaths readable from callbacks/refresh without stale closures.
  const expandedPathsRef = useRef<Set<string>>(new Set());
  const [newItemName, setNewItemName] = useState("");
  const [isCreating, setIsCreating] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);
  const containerRef = useRef<HTMLDivElement>(null);
  const currentProject = useProjectStore((state) => state.currentProject);
  const openFileViewer = useViewerStore((state) => state.openFileViewer);
  const getActiveViewer = useViewerStore((state) => state.getActiveViewer);
  const addDeletedFile = useFileDeletionStore((state) => state.addDeletedFile);

  // Hoisted FileOperationsModal state
  const [modalState, setModalState] = useState<{
    isOpen: boolean;
    operation: FileOperationType | null;
    node: FileNode | null;
  }>({ isOpen: false, operation: null, node: null });

  // Internal state (used when not controlled)
  const [internalFocusedPath, setInternalFocusedPath] = useState<string | null>(null);
  const [internalExpandedPaths, setInternalExpandedPaths] = useState<Set<string>>(new Set());

  // Use controlled or internal state
  const focusedPath = controlledFocusedPath !== undefined ? controlledFocusedPath : internalFocusedPath;
  const expandedPaths = controlledExpandedPaths !== undefined ? controlledExpandedPaths : internalExpandedPaths;
  // Keep a ref mirror so loadChildren/refresh read the latest expansion without
  // being re-created on every expand.
  expandedPathsRef.current = expandedPaths;
  // Likewise the loaded tree, which refresh reads to skip paths it does not list.
  const treeRef = useRef<FileNode[]>(tree);
  treeRef.current = tree;

  // Reset during render (not in an effect) so no frame — and no effect — ever
  // sees the old workspace's nodes under the new worktreeId.
  if (renderedWorktreeId !== worktreeId || renderedShowHidden !== showHidden) {
    const worktreeChanged = renderedWorktreeId !== worktreeId;
    setRenderedWorktreeId(worktreeId);
    setRenderedShowHidden(showHidden);
    inflightRef.current.clear();
    setLoadingPaths(new Set());
    if (worktreeChanged) {
      // A different workspace shares no nodes with the old one, so don't let
      // reconcileChildren merge the new root against them.
      treeRef.current = [];
      setTree([]);
      setLoading(true);
      setError(null);
      setWaitingOnDaemon(false);
      setNoMachine(false);
      setCheckoutMissing(null);
    }
  }
  scopeRef.current = scope;

  const setFocusedPath = useCallback((path: string | null) => {
    if (onFocusedPathChange) {
      onFocusedPathChange(path);
    } else {
      setInternalFocusedPath(path);
    }
  }, [onFocusedPathChange]);

  const setExpandedPaths = useCallback((paths: Set<string>) => {
    if (onExpandedPathsChange) {
      onExpandedPathsChange(paths);
    } else {
      setInternalExpandedPaths(paths);
    }
  }, [onExpandedPathsChange]);

  // Fetch a single directory's immediate children (depth-limited) and merge them
  // into the tree. Used for lazy expansion (depth 1) and, from refresh, to
  // re-read the currently-visible directories. Deduped per-path via inflightRef.
  // Resolves to the fetched children, or null when nothing was fetched.
  const loadChildren = useCallback(async (path: string, depth: number): Promise<FileNode[] | null> => {
    if (inflightRef.current.has(path)) return null;
    inflightRef.current.add(path);
    setLoadingPaths((prev) => {
      const next = new Set(prev);
      next.add(path);
      return next;
    });
    try {
      const children = await getFileTree(path, showHidden, worktreeId, depth);
      if (scopeRef.current !== scope) return null;
      setTree((prev) => setChildrenAtPath(prev, path, children, expandedPathsRef.current));
      return children;
    } catch (err) {
      // A directory removed between expand and fetch: its parent refetch already
      // drops it from the tree, so swallow the error here.
      console.debug("[FileTree] failed to load children for", path, err);
      return null;
    } finally {
      // The scope change already cleared these; a stale call must not clear the
      // new scope's entry for the same path.
      if (scopeRef.current === scope) {
        inflightRef.current.delete(path);
        setLoadingPaths((prev) => {
          const next = new Set(prev);
          next.delete(path);
          return next;
        });
      }
    }
  }, [showHidden, worktreeId, scope]);

  // Define loadFileTree early so it can be used in useImperativeHandle
  const loadFileTree = useCallback(async (showLoading = true) => {
    if (showLoading) {
      setLoading(true);
    }
    setError(null);

    try {
      // Initial/root load fetches two levels (VS Code style): the top level plus
      // one level of preloaded children so the first expand is instant. Deeper
      // directories load lazily on expand. Reconcile against the existing tree so
      // a refresh doesn't collapse already-expanded subtrees.
      const rootChildren = await getFileTree("/", showHidden, worktreeId, 2);
      if (scopeRef.current !== scope) return;
      setTree((prev) => reconcileChildren(rootChildren, prev, expandedPathsRef.current));
      setWaitingOnDaemon(false);
      setCheckoutMissing(null);
      setNoMachine(false);
    } catch (err) {
      if (scopeRef.current !== scope) return;
      const missing = projectCheckoutMissing(err);
      setNoMachine(false);
      if (missing) {
        setWaitingOnDaemon(false);
        setCheckoutMissing(missing);
      } else if (isDaemonConnectingError(err)) {
        // The machine isn't serving yet. We no longer convert this into an
        // error after 60s: that deadline was the frontend's invention, and it
        // reported "couldn't connect" for machines that were still legitimately
        // pulling an image or cloning a repo. The wait state escalates its copy
        // instead, and only reports failure when the control plane says so.
        setWaitingOnDaemon(true);
      } else if (isNoMachineError(err)) {
        setWaitingOnDaemon(false);
        setCheckoutMissing(null);
        setNoMachine(true);
      } else {
        setWaitingOnDaemon(false);
        setCheckoutMissing(null);
        setError(err instanceof Error ? err.message : "Failed to load file tree");
      }
    } finally {
      if (showLoading && scopeRef.current === scope) {
        setLoading(false);
      }
    }
  }, [showHidden, worktreeId, scope]);

  // The retry cadence now lives in useDaemonWait, so the tree reloads on the
  // same schedule as every other daemon-backed surface.
  const daemonWait = useDaemonWait({
    waiting: waitingOnDaemon,
    onRetry: useCallback(() => {
      void loadFileTree(false);
    }, [loadFileTree]),
  });

  // While a clone onto this machine is landing, re-read the root until the
  // directory exists. A queued clone is drained within seconds of being
  // queued, so a short fixed cadence is enough; nothing here gives up.
  const cloning = checkoutMissing?.state === ProjectCheckoutState.CLONING;
  useEffect(() => {
    if (!cloning) return;
    const timer = setInterval(() => {
      void loadFileTree(false);
    }, CHECKOUT_CLONING_RETRY_MS);
    return () => clearInterval(timer);
  }, [cloning, loadFileTree]);

  // Lazily fetch children for any expanded directory that hasn't loaded them yet
  // (children === undefined). Covers every expansion path — click, keyboard,
  // context menu, restored-across-tab-switch — with one uniform trigger.
  useEffect(() => {
    for (const path of expandedPaths) {
      const node = findNodeByPath(tree, path);
      if (
        node &&
        node.type === "directory" &&
        node.children === undefined &&
        (node.hasChildren ?? true) &&
        !inflightRef.current.has(path)
      ) {
        void loadChildren(path, 1);
      }
    }
  }, [expandedPaths, tree, loadChildren]);

  // Refresh only the currently-visible directories (root + expanded), not the
  // whole recursive tree. Each directory is refetched so files removed on disk
  // disappear; expanded subtrees are preserved (and themselves refreshed) so the
  // tree doesn't collapse under the user.
  //
  // Only expanded paths that are directories of the tree are re-read. An
  // expanded path with no node — one the server refused, one deleted from disk,
  // one outside the checkout — shows nothing, and re-reading it on every pushed
  // change event is how one tab sent ~50 refused GetFileTree a minute
  // (treePaths.ts). It is fetched again only once a listing shows it. The check
  // runs against the tree as the root re-read leaves it, so a directory deleted
  // since the last refresh is not re-read either.
  const refresh = useCallback(async () => {
    const rootChildren = await loadChildren("/", 2);
    const listed = rootChildren
      ? setChildrenAtPath(treeRef.current, "/", rootChildren, expandedPathsRef.current)
      : treeRef.current;
    const expanded = Array.from(expandedPathsRef.current).filter(
      (p) => findNodeByPath(listed, p)?.type === "directory",
    );
    await Promise.all(expanded.map((p) => loadChildren(p, 1)));
  }, [loadChildren]);

  // ── Uploads ────────────────────────────────────────────────────────
  // Three ways in — the toolbar's Upload button (through the handle), a
  // folder's "Upload Files Here…", and dropping OS files on the tree — all
  // end in enqueueUploads, which pins the request scope and hands the files
  // to the upload queue (store/fileUploadStore.ts).
  const enqueueToUploadStore = useFileUploadStore((state) => state.enqueue);
  const lastCommitted = useFileUploadStore((state) => state.lastCommitted);
  const uploadInputRef = useRef<HTMLInputElement>(null);
  const uploadDirRef = useRef("");
  // The folder an OS-file drag is over: a directory path, "" for the root.
  const [dropTarget, setDropTarget] = useState<string | null>(null);

  // `groups` (a dropped folder's files, folder by folder) all go out under
  // one scope; `directory` is the folder the tree opens to show them.
  const enqueueUploadGroups = useCallback(async (groups: { directory: string; files: File[] }[], directory: string, capturedScope?: Awaited<ReturnType<typeof captureFileScope>>) => {
    if (groups.every((group) => group.files.length === 0)) return;
    const dir = directory === "/" ? "" : directory;
    try {
      const scope = capturedScope ?? await captureFileScope(worktreeId);
      for (const group of groups) enqueueToUploadStore(group.files, group.directory === "/" ? "" : group.directory, scope);
    } catch (err) {
      toast.notify("Couldn't upload", { description: err instanceof Error ? err.message : String(err) });
      return;
    }
    // Open the destination so the file shows up where it lands.
    if (dir && !expandedPathsRef.current.has(dir)) {
      const next = new Set(withAncestorsExpanded(expandedPathsRef.current, dir));
      next.add(dir);
      setExpandedPaths(next);
    }
  }, [worktreeId, enqueueToUploadStore, setExpandedPaths]);

  const enqueueUploads = useCallback(
    (files: File[], directory: string) => enqueueUploadGroups([{ directory, files }], directory),
    [enqueueUploadGroups],
  );

  // Dropped OS files and folders: each file into its folder under `dir`
  // (the machine makes missing parents when a file lands), and the empty
  // folders created on their own, since no file brings them along.
  const uploadDropped = useCallback(async (dataTransfer: DataTransfer, dir: string) => {
    const scopeChoice = captureFileScope(worktreeId);
    const [{ files, emptyFolders, unreadable }, scope] = await Promise.all([filesFromDrop(dataTransfer), scopeChoice]);
    const notice = unreadableMessage(unreadable);
    if (notice) toast.notify(notice.title, { description: notice.description });
    await enqueueUploadGroups(uploadGroups(dir, files), dir, scope);
    if (emptyFolders.length === 0) return;
    const created = await Promise.allSettled(
      emptyFolders.map((folder) => createFolder(dir ? `${dir}/${folder}` : folder, worktreeId, scope)),
    );
    for (const result of created) {
      if (result.status === "rejected") console.debug("[upload] creating a dropped empty folder failed", result.reason);
    }
    const node = dir ? findNodeByPath(treeRef.current, dir) : null;
    if (!dir) void loadChildren("/", 2);
    else if (node?.type === "directory" && node.children !== undefined) void loadChildren(dir, 1);
  }, [enqueueUploadGroups, worktreeId, loadChildren]);

  const handleDownloadFolder = useCallback((node: FileNode) => {
    void downloadWorkspaceFolder(node.path, node.name, worktreeId);
  }, [worktreeId]);

  // The folder an upload "at" `path` goes into: the folder itself, or a
  // file's folder. "" is the workspace root.
  const uploadDirFor = useCallback((path: string | null | undefined): string => {
    if (!path || path === "/") return "";
    const node = findNodeByPath(treeRef.current, path);
    if (node?.type === "directory") return node.path;
    return getParentPath(path) ?? "";
  }, []);

  const handleUploadHere = useCallback((node: FileNode) => {
    uploadDirRef.current = uploadDirFor(node.path);
    uploadInputRef.current?.click();
  }, [uploadDirFor]);

  const handleUploadInputChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const files = Array.from(e.target.files ?? []);
    // Clear it, so picking the same file again still fires a change.
    e.target.value = "";
    void enqueueUploads(files, uploadDirRef.current);
  };

  // Re-read the folder an upload landed in (git status refreshes the rest).
  // Only for this tree's workspace, and only a folder whose listing is shown:
  // one not loaded yet is read fresh when it is expanded.
  const handledCommitSeqRef = useRef(lastCommitted?.seq ?? 0);
  useEffect(() => {
    if (!lastCommitted || lastCommitted.seq <= handledCommitSeqRef.current) return;
    handledCommitSeqRef.current = lastCommitted.seq;
    if (lastCommitted.worktreeId !== worktreeId || lastCommitted.projectId !== currentProject?.id) return;
    const dir = lastCommitted.directory;
    if (dir === "") {
      void loadChildren("/", 2);
      return;
    }
    const node = findNodeByPath(treeRef.current, dir);
    if (node?.type === "directory" && node.children !== undefined) {
      void loadChildren(dir, 1);
    }
  }, [lastCommitted, worktreeId, currentProject?.id, loadChildren]);

  // OS files dragged over the tree: a folder row takes them, a file row
  // sends them to its folder, anywhere else is the root. Drags that carry no
  // files are ignored, so nothing else about the tree changes.
  const dropDirForTarget = useCallback((target: EventTarget | null): string => {
    const row = target instanceof Element ? target.closest("[data-path]") : null;
    return uploadDirFor(row?.getAttribute("data-path"));
  }, [uploadDirFor]);

  const dropZoneProps = !enableUploads ? {} : {
    onDragEnter: (e: React.DragEvent) => {
      if (!dragHasFiles(e.dataTransfer)) return;
      e.preventDefault();
      setDropTarget(dropDirForTarget(e.target));
    },
    onDragOver: (e: React.DragEvent) => {
      if (!dragHasFiles(e.dataTransfer)) return;
      e.preventDefault();
      e.dataTransfer.dropEffect = "copy";
      const dir = dropDirForTarget(e.target);
      setDropTarget((prev) => (prev === dir ? prev : dir));
    },
    onDragLeave: (e: React.DragEvent) => {
      if (!dragHasFiles(e.dataTransfer)) return;
      const next = e.relatedTarget;
      if (next instanceof Node && e.currentTarget.contains(next)) return;
      setDropTarget(null);
    },
    onDrop: (e: React.DragEvent) => {
      if (!dragHasFiles(e.dataTransfer)) return;
      e.preventDefault();
      e.stopPropagation();
      setDropTarget(null);
      const dir = dropDirForTarget(e.target);
      // Synchronously first: the drop's items are gone once this returns.
      void uploadDropped(e.dataTransfer, dir);
    },
  };

  // Build visible paths for navigation
  const visiblePaths = buildVisiblePaths(tree, expandedPaths, searchQuery);

  // Sync focus to currently active file viewer
  const syncToActiveFile = useCallback(() => {
    const activeViewer = getActiveViewer();
    if (activeViewer?.type === "file") {
      const filePath = activeViewer.file.path;
      // Expand path to make sure file is visible
      const newExpanded = withAncestorsExpanded(expandedPaths, filePath);
      if (newExpanded !== expandedPaths) setExpandedPaths(newExpanded);
      setFocusedPath(filePath);
      return true;
    }
    return false;
  }, [getActiveViewer, expandedPaths, setExpandedPaths, setFocusedPath]);

  // Helper to set focus and scroll into view (only for keyboard nav)
  const setFocusedPathAndScroll = useCallback((path: string) => {
    setFocusedPath(path);
    // Scroll after React renders the focused item
    setTimeout(() => {
      const element = containerRef.current?.querySelector(`[data-path="${CSS.escape(path)}"]`);
      element?.scrollIntoView({ block: "nearest", behavior: "smooth" });
    }, 0);
  }, [setFocusedPath]);

  // Expose methods via ref
  useImperativeHandle(ref, () => ({
    refresh: async () => {
      // Silent refresh — refetch only the visible/expanded directories.
      await refresh();
    },
    focus: () => {
      containerRef.current?.focus();
    },
    syncToActiveFile,
    uploadFiles: (files: File[]) => {
      void enqueueUploads(files, uploadDirFor(focusedPath));
    },
  }), [syncToActiveFile, refresh, enqueueUploads, uploadDirFor, focusedPath]);

  // Handle PageUp/PageDown globally when file tree is visible
  // This catches Fn+Up/Down even when container doesn't have focus
  useEffect(() => {
    const handleGlobalPageKeys = (e: KeyboardEvent) => {
      // Only handle if file tree container exists and we're not in an input/textarea
      if (!containerRef.current) return;
      const target = e.target as HTMLElement;
      if (target instanceof HTMLInputElement || 
          target instanceof HTMLTextAreaElement ||
          target.closest('.monaco-editor') !== null) {
        return;
      }
      
      const isPageUp = e.key === "PageUp" || e.keyCode === 33;
      const isPageDown = e.key === "PageDown" || e.keyCode === 34;
      
      if (isPageUp || isPageDown) {
        const container = containerRef.current;
        // Check if container is visible (not hidden by CSS)
        const rect = container.getBoundingClientRect();
        if (rect.width === 0 || rect.height === 0) return;
        
        // Find the scrollable parent (the one with overflow-y-auto)
        const scrollableParent = container.closest('.overflow-y-auto') as HTMLElement;
        if (!scrollableParent) return;
        
        e.preventDefault();
        e.stopPropagation();
        
        // Ensure container has focus
        container.focus();
        
        const viewportHeight = scrollableParent.clientHeight;
        const currentScrollTop = scrollableParent.scrollTop;
        
        if (isPageDown) {
          const maxScrollTop = scrollableParent.scrollHeight - viewportHeight;
          const newScrollTop = Math.min(maxScrollTop, currentScrollTop + viewportHeight);
          
          // Only scroll if we can actually scroll
          if (maxScrollTop > 0 && newScrollTop > currentScrollTop) {
            scrollableParent.scrollTop = newScrollTop;
          } else {
            return;
          }
        } else {
          const newScrollTop = Math.max(0, currentScrollTop - viewportHeight);
          
          // Only scroll if we can actually scroll
          if (currentScrollTop > 0 && newScrollTop < currentScrollTop) {
            scrollableParent.scrollTop = newScrollTop;
          } else {
            return;
          }
        }
        
        // Find the item that's now visible at the top of the viewport after scrolling
        setTimeout(() => {
          const elements = Array.from(container.querySelectorAll('[data-path]'));
          const containerRect = scrollableParent.getBoundingClientRect();
          
          // Find all elements that are visible in the viewport and calculate their Y position
          const visibleElements = elements
            .map(el => {
              const elRect = el.getBoundingClientRect();
              if (elRect.bottom < containerRect.top || elRect.top > containerRect.bottom) {
                return null;
              }
              const topY = elRect.top - containerRect.top;
              const bottomY = elRect.bottom - containerRect.top;
              return { el, topY, bottomY };
            })
            .filter((item): item is { el: Element; topY: number; bottomY: number } => item !== null);
          
          if (visibleElements.length === 0) return;
          
          // For PageDown, find element toward the bottom of the viewport
          const viewportHeight = scrollableParent.clientHeight;
          const targetY = viewportHeight * 0.75; // Target 75% down the viewport
          
          // Find the element closest to the target position (toward bottom)
          visibleElements.sort((a, b) => {
            const aDistance = Math.abs(a.topY - targetY);
            const bDistance = Math.abs(b.topY - targetY);
            return aDistance - bDistance;
          });
          
          // Get the element closest to the target position
          const targetElement = visibleElements[0]?.el;
          if (targetElement) {
            const path = targetElement.getAttribute('data-path');
            if (path) {
              setFocusedPath(path);
            }
          }
        }, 10);
      }
    };
    
    // Capture phase, deliberately outside the central shortcut dispatcher.
    //
    // This handler claims ONLY PageUp/PageDown, which no shortcut in
    // config/shortcuts.yaml binds, so there is nothing for it to race. It stays
    // a direct listener because it needs to work when the tree is visible but
    // unfocused (Fn+Up/Down with focus elsewhere), which is a weaker condition
    // than any focus context the dispatcher can express.
    window.addEventListener('keydown', handleGlobalPageKeys, true);
    return () => {
      window.removeEventListener('keydown', handleGlobalPageKeys, true);
    };
  }, [visiblePaths, setFocusedPath]);

  // Handle keyboard navigation from file viewer (arrow keys when Monaco is focused)
  useEffect(() => {
    const handleKeyboardNavigate = (event: CustomEvent<{ direction: 'up' | 'down'; currentPath: string }>) => {
      const { direction, currentPath } = event.detail;
      
      // Find current index in visible paths
      const currentIndex = currentPath ? visiblePaths.indexOf(currentPath) : -1;
      
      if (currentIndex === -1) {
        // If current path not found, try to find the file in the tree
        const fileNode = findNodeByPath(tree, currentPath);
        if (fileNode) {
          // Expand parents and set focus
          const newExpanded = new Set(expandedPaths);
          let parentPath = currentPath.substring(0, currentPath.lastIndexOf('/'));
          while (parentPath) {
            newExpanded.add(parentPath);
            const lastSlash = parentPath.lastIndexOf('/');
            parentPath = lastSlash > 0 ? parentPath.substring(0, lastSlash) : '';
          }
          setExpandedPaths(newExpanded);
          // Rebuild visible paths and find new index
          const newVisiblePaths = buildVisiblePaths(tree, newExpanded, searchQuery);
          const newIndex = newVisiblePaths.indexOf(currentPath);
          if (newIndex !== -1) {
            const targetIndex = direction === 'up' ? Math.max(0, newIndex - 1) : Math.min(newVisiblePaths.length - 1, newIndex + 1);
            const targetPath = newVisiblePaths[targetIndex];
            setFocusedPath(targetPath);
            // Scroll after React renders
            setTimeout(() => {
              const element = containerRef.current?.querySelector(`[data-path="${CSS.escape(targetPath)}"]`);
              element?.scrollIntoView({ block: "nearest", behavior: "smooth" });
            }, 0);
          }
        }
        return;
      }

      // Navigate up or down
      if (direction === 'up' && currentIndex > 0) {
        const targetPath = visiblePaths[currentIndex - 1];
        setFocusedPath(targetPath);
        setTimeout(() => {
          const element = containerRef.current?.querySelector(`[data-path="${CSS.escape(targetPath)}"]`);
          element?.scrollIntoView({ block: "nearest", behavior: "smooth" });
        }, 0);
      } else if (direction === 'down' && currentIndex < visiblePaths.length - 1) {
        const targetPath = visiblePaths[currentIndex + 1];
        setFocusedPath(targetPath);
        setTimeout(() => {
          const element = containerRef.current?.querySelector(`[data-path="${CSS.escape(targetPath)}"]`);
          element?.scrollIntoView({ block: "nearest", behavior: "smooth" });
        }, 0);
      }
    };

    window.addEventListener('file-tree-keyboard-navigate', handleKeyboardNavigate as EventListener);
    return () => {
      window.removeEventListener('file-tree-keyboard-navigate', handleKeyboardNavigate as EventListener);
    };
  }, [visiblePaths, tree, expandedPaths, searchQuery, setExpandedPaths, setFocusedPath]);

  useEffect(() => {
    loadFileTree();
  }, [showHidden, worktreeId, loadFileTree]);

  // Auto-focus and sync to active file when tree loads
  useEffect(() => {
    if (!loading && tree.length > 0 && autoFocus) {
      // Try to sync to active file first
      const synced = syncToActiveFile();
      if (!synced && visiblePaths.length > 0 && !focusedPath) {
        // If no active file, focus first item
        setFocusedPath(visiblePaths[0]);
      }
      // Focus the container
      setTimeout(() => containerRef.current?.focus(), 0);
    }
  }, [loading, tree.length, autoFocus, focusedPath, setFocusedPath, syncToActiveFile, visiblePaths]);

  // Focus input when creating mode starts
  useEffect(() => {
    if (creatingType && !isCreating) {
      setIsCreating(true);
      setNewItemName("");
      setTimeout(() => inputRef.current?.focus(), 0);
    }
  }, [creatingType, isCreating]);

  // Handle collapse all
  useEffect(() => {
    if (collapseKey > 0) {
      setExpandedPaths(new Set());
    }
  }, [collapseKey, setExpandedPaths]);

  const handleCreateSubmit = async () => {
    if (!newItemName.trim() || !creatingType) return;

    try {
      // The root listing uses "/" as a sentinel, but child paths are relative
      // to the selected workspace. A leading slash would target the host root.
      const fullPath = newItemName.trim();
      const fileName = newItemName.trim();
      
      if (creatingType === "file") {
        await createFile(fullPath, "", worktreeId);
        
        if (currentProject?.id) {
          const newFileNode: FileNode = {
            name: fileName,
            path: fullPath,
            type: "file",
          };
          openFileViewer(newFileNode, currentProject.id, worktreeId, true); // New file - auto-focus
        }
      } else {
        await createFolder(fullPath, worktreeId);
      }
      
      setNewItemName("");
      setIsCreating(false);
      onCreatingComplete?.();
      
      await loadFileTree();
    } catch (error) {
      console.error("Failed to create:", error);
      alert(`Failed to create: ${error instanceof Error ? error.message : "Unknown error"}`);
    }
  };

  const handleCreateCancel = () => {
    setNewItemName("");
    setIsCreating(false);
    onCreatingComplete?.();
  };

  const handleInputKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === "Enter") {
      e.preventDefault();
      handleCreateSubmit();
    } else if (e.key === "Escape") {
      e.preventDefault();
      handleCreateCancel();
    }
  };

  // Handle keyboard navigation
  const handleKeyDown = useCallback((e: React.KeyboardEvent) => {
    // Don't handle if target is the input
    if (e.target instanceof HTMLInputElement) return;

    const currentIndex = focusedPath ? visiblePaths.indexOf(focusedPath) : -1;
    const currentNode = focusedPath ? findNodeByPath(tree, focusedPath) : null;
    const isCmd = e.metaKey || e.ctrlKey;
    
    // On Mac, Fn+Up/Down maps to PageUp/PageDown keys
    const isPageUp = e.key === "PageUp" || 
                     e.keyCode === 33 || 
                     (e.key === "ArrowUp" && e.getModifierState("Fn"));
    const isPageDown = e.key === "PageDown" || 
                       e.keyCode === 34 || 
                       (e.key === "ArrowDown" && e.getModifierState("Fn"));

    // Handle PageUp/PageDown (Fn+Up/Down) - scroll by viewport height
    if (isPageDown) {
      e.preventDefault();
      e.stopPropagation();
      if (containerRef.current) {
        const container = containerRef.current;
        // Find the scrollable parent (the one with overflow-y-auto)
        const scrollableParent = container.closest('.overflow-y-auto') as HTMLElement;
        if (!scrollableParent) return;
        
        const viewportHeight = scrollableParent.clientHeight;
        const currentScrollTop = scrollableParent.scrollTop;
        const maxScrollTop = scrollableParent.scrollHeight - viewportHeight;
        const newScrollTop = Math.min(maxScrollTop, currentScrollTop + viewportHeight);
        
        // Only scroll if we can actually scroll
        if (maxScrollTop > 0 && newScrollTop > currentScrollTop) {
          scrollableParent.scrollTop = newScrollTop;
          
          // Find the item that's now visible toward the bottom of the viewport after scrolling
          setTimeout(() => {
            const elements = Array.from(container.querySelectorAll('[data-path]'));
            const containerRect = scrollableParent.getBoundingClientRect();
            
            // Find all elements that are visible in the viewport and calculate their Y position
            const visibleElements = elements
              .map(el => {
                const elRect = el.getBoundingClientRect();
                if (elRect.bottom < containerRect.top || elRect.top > containerRect.bottom) {
                  return null;
                }
                const topY = elRect.top - containerRect.top;
                const bottomY = elRect.bottom - containerRect.top;
                return { el, topY, bottomY };
              })
              .filter((item): item is { el: Element; topY: number; bottomY: number } => item !== null);
            
            if (visibleElements.length === 0) return;
            
            // For PageDown, find element toward the bottom of the viewport
            const targetY = viewportHeight * 0.75; // Target 75% down the viewport
            
            // Find the element closest to the target position (toward bottom)
            visibleElements.sort((a, b) => {
              const aDistance = Math.abs(a.topY - targetY);
              const bDistance = Math.abs(b.topY - targetY);
              return aDistance - bDistance;
            });
            
            // Get the element closest to the target position
            const targetElement = visibleElements[0]?.el;
            if (targetElement) {
              const path = targetElement.getAttribute('data-path');
              if (path) {
                setFocusedPath(path);
              }
            }
          }, 10);
        }
      }
      return;
    }
    
    if (isPageUp) {
      e.preventDefault();
      e.stopPropagation();
      if (containerRef.current) {
        const container = containerRef.current;
        // Find the scrollable parent (the one with overflow-y-auto)
        const scrollableParent = container.closest('.overflow-y-auto') as HTMLElement;
        if (!scrollableParent) return;
        
        const viewportHeight = scrollableParent.clientHeight;
        const currentScrollTop = scrollableParent.scrollTop;
        const newScrollTop = Math.max(0, currentScrollTop - viewportHeight);
        
        // Only scroll if we can actually scroll
        if (currentScrollTop > 0 && newScrollTop < currentScrollTop) {
          scrollableParent.scrollTop = newScrollTop;
          
          // Find the item that's now visible at the top of the viewport after scrolling
          setTimeout(() => {
            const elements = Array.from(container.querySelectorAll('[data-path]'));
            const containerRect = scrollableParent.getBoundingClientRect();
            
            // Find all elements that are visible in the viewport and calculate their Y position
            const visibleElements = elements
              .map(el => {
                const elRect = el.getBoundingClientRect();
                if (elRect.bottom < containerRect.top || elRect.top > containerRect.bottom) {
                  return null;
                }
                const topY = elRect.top - containerRect.top;
                return { el, topY };
              })
              .filter((item): item is { el: Element; topY: number } => item !== null);
            
            if (visibleElements.length === 0) return;
            
            // Sort by Y position (smallest = closest to top)
            visibleElements.sort((a, b) => a.topY - b.topY);
            
            // Get the element closest to the top
            const targetElement = visibleElements[0]?.el;
            if (targetElement) {
              const path = targetElement.getAttribute('data-path');
              if (path) {
                setFocusedPath(path);
              }
            }
          }, 10);
        }
      }
      return;
    }

    switch (e.key) {
      case "ArrowDown": {
        e.preventDefault();
        if (isCmd) {
          // Cmd+Down: Jump to bottom
          if (visiblePaths.length > 0) {
            setFocusedPathAndScroll(visiblePaths[visiblePaths.length - 1]);
          }
        } else {
          // Regular Down: Move to next item
          if (currentIndex < visiblePaths.length - 1) {
            setFocusedPathAndScroll(visiblePaths[currentIndex + 1]);
          }
        }
        break;
      }
      case "ArrowUp": {
        e.preventDefault();
        if (isCmd) {
          // Cmd+Up: Jump to top
          if (visiblePaths.length > 0) {
            setFocusedPathAndScroll(visiblePaths[0]);
          }
        } else {
          // Regular Up: Move to previous item
          if (currentIndex > 0) {
            setFocusedPathAndScroll(visiblePaths[currentIndex - 1]);
          }
        }
        break;
      }
      case "ArrowRight": {
        e.preventDefault();
        if (currentNode?.type === "directory") {
          if (!expandedPaths.has(currentNode.path)) {
            // Expand the directory
            const newExpanded = new Set(expandedPaths);
            newExpanded.add(currentNode.path);
            setExpandedPaths(newExpanded);
            // Scroll into view when expanding
            setTimeout(() => {
              const element = containerRef.current?.querySelector(`[data-path="${CSS.escape(currentNode.path)}"]`);
              if (element) {
                const rect = element.getBoundingClientRect();
                const containerRect = containerRef.current?.getBoundingClientRect();
                if (containerRect) {
                  // Check if element is out of view
                  if (rect.top < containerRect.top || rect.bottom > containerRect.bottom) {
                    element.scrollIntoView({ block: "nearest", behavior: "smooth" });
                  }
                }
              }
            }, 0);
          } else if (currentNode.children?.length) {
            // Already expanded, move to first child
            const nextIndex = currentIndex + 1;
            if (nextIndex < visiblePaths.length) {
              setFocusedPathAndScroll(visiblePaths[nextIndex]);
            }
          }
        }
        break;
      }
      case "ArrowLeft": {
        e.preventDefault();
        if (currentNode?.type === "directory" && expandedPaths.has(currentNode.path)) {
          // Collapse the directory
          const newExpanded = new Set(expandedPaths);
          newExpanded.delete(currentNode.path);
          setExpandedPaths(newExpanded);
        } else {
          // Move to parent directory
          const parentPath = getParentPath(focusedPath || "");
          if (parentPath && visiblePaths.includes(parentPath)) {
            setFocusedPathAndScroll(parentPath);
          }
        }
        break;
      }
      case "Enter":
      case " ": {
        e.preventDefault();
        if (currentNode) {
          if (currentNode.type === "directory") {
            // Toggle expand/collapse
            const newExpanded = new Set(expandedPaths);
            const wasExpanded = expandedPaths.has(currentNode.path);
            if (wasExpanded) {
              newExpanded.delete(currentNode.path);
            } else {
              newExpanded.add(currentNode.path);
              // Scroll into view when expanding
              setTimeout(() => {
                const element = containerRef.current?.querySelector(`[data-path="${CSS.escape(currentNode.path)}"]`);
                if (element) {
                  const rect = element.getBoundingClientRect();
                  const containerRect = containerRef.current?.getBoundingClientRect();
                  if (containerRect) {
                    // Check if element is out of view
                    if (rect.top < containerRect.top || rect.bottom > containerRect.bottom) {
                      element.scrollIntoView({ block: "nearest", behavior: "smooth" });
                    }
                  }
                }
              }, 0);
            }
            setExpandedPaths(newExpanded);
          } else {
            // Open the file (Enter key - don't auto-focus)
            onFileSelect(currentNode);
          }
        }
        break;
      }
      case "Tab": {
        // Let tab navigation work naturally - search input is the only other focusable element
        break;
      }
    }
  }, [focusedPath, visiblePaths, tree, expandedPaths, setFocusedPath, setExpandedPaths, onFileSelect, setFocusedPathAndScroll]);

  // Handle expand/collapse from FileTreeItem
  const handleExpand = useCallback((path: string) => {
    const newExpanded = new Set(expandedPaths);
    newExpanded.add(path);
    setExpandedPaths(newExpanded);
    onPathChange(path);

    // A directory a parent listing reported empty is re-read when the user
    // opens it: files can land in it after that listing (an agent writing
    // .reliant.local/mcp.json into the folder it just created), and a
    // gitignored change sends no push refresh to correct the stale "empty".
    // One depth-1 read; a directory with an unknown listing loads through
    // the lazy effect below instead.
    const node = findNodeByPath(treeRef.current, path);
    if (node?.type === "directory" && node.children?.length === 0 && fileNodeUnavailableReason(node) === null) {
      void loadChildren(path, 1);
    }
    
    // Scroll the expanded directory into view if it's out of frame
    setTimeout(() => {
      const element = containerRef.current?.querySelector(`[data-path="${CSS.escape(path)}"]`);
      if (element) {
        const rect = element.getBoundingClientRect();
        const containerRect = containerRef.current?.getBoundingClientRect();
        if (containerRect) {
          // Check if element is out of view
          if (rect.top < containerRect.top || rect.bottom > containerRect.bottom) {
            element.scrollIntoView({ block: "nearest", behavior: "smooth" });
          }
        }
      }
    }, 0);
  }, [expandedPaths, setExpandedPaths, onPathChange, loadChildren]);

  const handleCollapse = useCallback((path: string) => {
    const newExpanded = new Set(expandedPaths);
    newExpanded.delete(path);
    setExpandedPaths(newExpanded);
  }, [expandedPaths, setExpandedPaths]);

  // Handle item click - also sets focus
  const handleItemClick = useCallback((node: FileNode) => {
    setFocusedPath(node.path);
    if (node.type === "file") {
      onFileSelect(node); // Click - don't auto-focus
    } else {
      // Toggle directory
      if (expandedPaths.has(node.path)) {
        handleCollapse(node.path);
      } else {
        handleExpand(node.path);
      }
    }
  }, [setFocusedPath, onFileSelect, expandedPaths, handleExpand, handleCollapse]);

  // Execute the actual file operation (called by modal onConfirm or directly for skip-modal deletes)
  const executeFileOperation = useCallback(async (operation: FileOperationType, value: string, targetNode: FileNode) => {
    const isDir = targetNode.type === "directory";
    try {
      switch (operation) {
        case "copy":
          await copyFile(targetNode.path, value, worktreeId);
          break;
        case "delete": {
          let fileContent: string | undefined;
          let canUndo = true;
          let undoReason: string | undefined;

          if (!isDir && currentProject?.id) {
            try {
              const previewInfo = await getFilePreviewInfo(targetNode.path, worktreeId);
              if (previewInfo.viewerKind === "text") {
                fileContent = await getFileContent(targetNode.path, worktreeId);
              } else {
                canUndo = false;
                undoReason = `Undo is unavailable for ${previewInfo.viewerKind} files.`;
              }
            } catch (error) {
              canUndo = false;
              undoReason = "Undo is unavailable because Reliant could not read the file before deletion.";
              console.warn("Failed to read file content before deletion:", error);
            }
          }
          
          if (currentProject?.id) {
            addDeletedFile({
              path: targetNode.path,
              type: isDir ? "directory" : "file",
              content: fileContent,
              canUndo: isDir ? true : canUndo,
              undoReason,
              worktreeId,
              projectId: currentProject.id,
              deletedAt: Date.now(),
            });
          }
          
          await deleteFileOrFolder(targetNode.path, worktreeId);
          
          if (typeof window !== 'undefined') {
            window.focus();
            const focusTarget = document.querySelector('main, [role="main"], #root') as HTMLElement;
            if (focusTarget) {
              focusTarget.setAttribute('tabindex', '-1');
              focusTarget.focus();
              focusTarget.removeAttribute('tabindex');
            }
          }
          
          toast.notify(
            `${isDir ? "Folder" : "File"} deleted`,
            {
              description: canUndo || isDir
                ? targetNode.name
                : `${targetNode.name} • ${undoReason || "Undo unavailable"}`,
              duration: 5000,
              action: canUndo || isDir
                ? {
                    label: "Undo (Cmd+Z)",
                    onClick: () => {
                      window.dispatchEvent(new CustomEvent("file-deletion-undo"));
                    },
                  }
                : undefined,
            }
          );
          break;
        }
      }
      onRefresh();
    } catch (error) {
      console.error(`Failed to ${operation}:`, error);
      alert(`Failed to ${operation}: ${error instanceof Error ? error.message : "Unknown error"}`);
    }
  }, [worktreeId, currentProject?.id, addDeletedFile, onRefresh]);
  // Hoisted file operation handler - called by FileTreeItem context menus
  const handleFileOperation = useCallback((operation: FileOperationType, node: FileNode, skipModal?: boolean) => {
    if (operation === "delete" && skipModal) {
      // Execute delete directly without modal
      executeFileOperation("delete", "", node);
    } else {
      // Open modal for confirmation/input
      setModalState({ isOpen: true, operation, node });
    }
  }, [executeFileOperation]);


  if (loading) {
    return (
      <div className="flex items-center justify-center h-full">
        <div className="text-center space-y-2">
          <Loader2 className="w-8 h-8 animate-spin text-muted-foreground mx-auto" />
          <p className="text-sm text-muted-foreground">Loading files...</p>
        </div>
      </div>
    );
  }

  if (waitingOnDaemon && daemonWait.state) {
    return (
      <DaemonWaitState
        state={daemonWait.state}
        variant="panel"
        secondary
        onRetry={daemonWait.retryNow}
      />
    );
  }

  if (checkoutMissing) {
    return (
      <ProjectCheckoutMissingPanel
        missing={checkoutMissing}
        projectName={currentProject?.name ?? "This project"}
        onCloneQueued={() => void loadFileTree(false)}
      />
    );
  }

  if (noMachine) {
    return (
      <div className="flex items-center justify-center h-full p-4" data-testid="file-tree-no-machine">
        <div className="text-center space-y-2 max-w-xs">
          <CloudOff className="w-8 h-8 text-muted-foreground mx-auto" aria-hidden="true" />
          <p className="text-sm font-medium text-foreground">No machine</p>
          <p className="text-xs text-muted-foreground">
            This project&apos;s files live on a machine. Connect one to browse them here.
          </p>
          <button onClick={() => loadFileTree()} className="text-xs text-primary-ink hover:underline">
            Check again
          </button>
        </div>
      </div>
    );
  }

  if (error) {
    return (
      <div className="flex items-center justify-center h-full p-4">
        <div className="text-center space-y-2">
          <AlertCircle className="w-8 h-8 text-destructive-ink mx-auto" />
          <p className="text-sm text-destructive-ink">{error}</p>
          <button
            onClick={() => loadFileTree()}
            className="text-xs text-primary-ink hover:underline"
          >
            Try again
          </button>
        </div>
      </div>
    );
  }

  if (tree.length === 0) {
    return (
      <div
        className={cn(
          "flex items-center justify-center h-full rounded-md",
          dropTarget === "" && "bg-primary/10 ring-1 ring-inset ring-ring",
        )}
        data-testid="file-tree-empty"
        {...dropZoneProps}
      >
        <p className="text-sm text-muted-foreground">No files found</p>
      </div>
    );
  }

  return (
    <div 
      ref={containerRef}
      className={cn(
        "py-2 px-2 pb-12 min-h-full rounded-md file-tree-container",
        dropTarget === "" && "bg-primary/10 ring-1 ring-inset ring-ring",
      )}
      tabIndex={0}
      onKeyDown={handleKeyDown}
      data-testid="file-tree"
      {...dropZoneProps}
    >
      <input
        ref={uploadInputRef}
        type="file"
        multiple
        hidden
        aria-hidden="true"
        tabIndex={-1}
        data-testid="file-tree-upload-input"
        onChange={handleUploadInputChange}
      />
      {/* Inline creation UI */}
      {isCreating && creatingType && (
        <div className="flex items-center gap-2 px-2 py-1.5 mb-1 bg-muted/30 rounded">
          <span className="w-4 h-4 flex items-center justify-center flex-shrink-0 text-muted-foreground">
            {creatingType === "file" ? (
              <FilePlus className="w-4 h-4" />
            ) : (
              <FolderPlus className="w-4 h-4" />
            )}
          </span>
          <input
            ref={inputRef}
            type="text"
            value={newItemName}
            onChange={(e) => setNewItemName(e.target.value)}
            onKeyDown={handleInputKeyDown}
            onBlur={handleCreateCancel}
            placeholder={creatingType === "file" ? "filename.ext" : "folder-name"}
            className={cn(
              "flex-1 bg-transparent border-b border-primary",
              "text-sm text-foreground",
              "outline-none focus:border-primary",
              "placeholder:text-muted-foreground/50"
            )}
          />
        </div>
      )}
      
      {sortFileNodes(tree).map((node) => (
        <FileTreeItem
          key={node.path}
          node={node}
          level={0}
          onSelect={handleItemClick}
          onPathChange={onPathChange}
          selectedFile={selectedFile}
          searchQuery={searchQuery}
          onRefresh={onRefresh}
          collapseKey={collapseKey}
          worktreeId={worktreeId}
          focusedPath={focusedPath}
          expandedPaths={expandedPaths}
          loadingPaths={loadingPaths}
          onExpand={handleExpand}
          onCollapse={handleCollapse}
          onFileOperation={handleFileOperation}
          onUploadHere={enableUploads ? handleUploadHere : undefined}
          onDownloadFolder={enableUploads ? handleDownloadFolder : undefined}
          dropTargetPath={dropTarget}
        />
      ))}

      {/* Single hoisted FileOperationsModal */}
      <FileOperationsModal
        isOpen={modalState.isOpen}
        onClose={() => setModalState({ isOpen: false, operation: null, node: null })}
        operation={modalState.operation}
        currentPath={
          modalState.node
            ? modalState.node.type === "directory"
              ? modalState.node.path
              : modalState.node.path.substring(0, modalState.node.path.lastIndexOf("/"))
            : ""
        }
        fileName={modalState.node?.name}
        onConfirm={(value) => {
          if (modalState.operation && modalState.node) {
            executeFileOperation(modalState.operation, value, modalState.node);
          }
        }}
      />
    </div>
  );
});
