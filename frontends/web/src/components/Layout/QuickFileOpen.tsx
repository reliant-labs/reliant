// QuickFileOpen - Fuzzy file name search (Cmd+P)
import { useState, useRef, useEffect, useMemo, useDeferredValue, forwardRef, useImperativeHandle, useCallback } from "react";
import { createPortal } from "react-dom";
import { Search, FileText, Loader2 } from "lucide-react";
import { cn } from "../../lib/utils";
import { useProjectStore } from "../../store/projectStore";
import { useViewerStore } from "../../store/viewerStore";
import { getFileTree, listFilePaths, FILE_TREE_DEPTH_MAX } from "../../api/fileSystem";
import type { FileNode } from "../FileBrowser";
import { focusChatInput } from "../../hooks/useFocusManager";
import { useActiveWorktreeId, useWorktreeById } from "../../hooks/worktree-queries";
import { parseTypedPath, splitPathLocation, type ParsedFilePath } from "../../lib/filePath";
import { useFileOpener } from "../../lib/fileOpener";

export interface QuickFileOpenRef {
  open: () => void;
  close: () => void;
  isOpen: () => boolean;
}

/**
 * The picker's candidates come from ListFilePaths (api/fileSystem
 * listFilePaths): every file of the workspace as one flat list, walked on its
 * machine with .gitignore and the canonical skip set, up to this many paths
 * (the server's own cap).
 *
 * It replaced a tree walk (GetFileTree) serving a flat-list need. A tree is
 * bounded for a person expanding folders: a node budget, a deadline, and
 * symlinked folders as permanent boundaries. Each folder it left unexpanded
 * had to be counted as missing files, so "some are not listed" showed for
 * projects with 11k files under a 20k cap. Candidates are scored per keystroke
 * on strings lower-cased once at load (prepareCandidates), which is what keeps
 * a list this long cheap to search.
 */
const QUICK_OPEN_MAX_CANDIDATES = 100_000;

/**
 * The tree the picker falls back to when the machine's Reliant predates
 * ListFilePaths: the deepest walk the server will give, held to a smaller cap
 * since a tree is the slower and partial source.
 */
const QUICK_OPEN_TREE_DEPTH = FILE_TREE_DEPTH_MAX;
const QUICK_OPEN_TREE_MAX_CANDIDATES = 20000;

/** How many matches the dropdown renders at once. */
const QUICK_OPEN_MAX_RESULTS = 20;

/**
 * How long typing must pause before a partial list asks the machine to search
 * the whole project for the query.
 */
const QUICK_OPEN_SERVER_SEARCH_DELAY_MS = 200;

/** A candidate file with the lower-cased strings its score reads. */
export interface QuickOpenCandidate {
  file: FileNode;
  lowerName: string;
  lowerPath: string;
}

export function prepareCandidates(files: FileNode[]): QuickOpenCandidate[] {
  return files.map((file) => ({ file, lowerName: file.name.toLowerCase(), lowerPath: file.path.toLowerCase() }));
}

function fileNodeOfPath(path: string): FileNode {
  return { name: path.slice(path.lastIndexOf("/") + 1), path, type: "file" };
}

/**
 * Score a lower-cased string against a lower-cased query: a substring scores
 * 1000 less its position, the query's letters in order score their count, no
 * match is null. The machine scores a server-side search the same way
 * (daemonruntime matchFilePath), so its matches rank where these would.
 */
function fuzzyScore(str: string, query: string): number | null {
  const index = str.indexOf(query);
  if (index >= 0) return 1000 - index;
  let q = 0;
  for (let i = 0; i < str.length && q < query.length; i++) {
    if (str.charCodeAt(i) === query.charCodeAt(q)) q++;
  }
  return q === query.length ? query.length : null;
}

/**
 * The best `max` candidates for a search: a match in the file name beats one
 * in the folders, and `exactPath` (the file an absolute path named) beats
 * everything.
 */
export function rankCandidates(
  candidates: QuickOpenCandidate[],
  search: string,
  max: number,
  exactPath?: string,
): FileNode[] {
  const query = search.toLowerCase();
  const scored: Array<{ file: FileNode; score: number }> = [];
  for (const candidate of candidates) {
    let score: number | null;
    if (exactPath && candidate.file.path === exactPath) {
      score = Number.MAX_SAFE_INTEGER;
    } else {
      const name = fuzzyScore(candidate.lowerName, query);
      score = name !== null ? name + 1000 : fuzzyScore(candidate.lowerPath, query);
    }
    if (score !== null) scored.push({ file: candidate.file, score });
  }
  scored.sort((a, b) => b.score - a.score || a.file.path.length - b.file.path.length);
  return scored.slice(0, max).map(({ file }) => file);
}

/** Where the candidates came from, and whether they are all of the files. */
interface CandidateSet {
  candidates: QuickOpenCandidate[];
  /** Not every file: a query is searched on the machine too (list source). */
  truncated: boolean;
  /** "list": ListFilePaths; "tree": the GetFileTree fallback. */
  source: "list" | "tree";
}

/**
 * Load the picker's candidates: ListFilePaths, else (a machine whose Reliant
 * predates it, or any failure of it) the tree the picker used before.
 */
export async function loadQuickOpenCandidates(worktreeId?: string): Promise<CandidateSet> {
  try {
    const { paths, truncated } = await listFilePaths(worktreeId, { limit: QUICK_OPEN_MAX_CANDIDATES });
    return { candidates: prepareCandidates(paths.map(fileNodeOfPath)), truncated, source: "list" };
  } catch (error) {
    console.warn("ListFilePaths failed; the quick file open falls back to the file tree:", error);
  }
  const tree = await getFileTree("/", false, worktreeId, QUICK_OPEN_TREE_DEPTH);
  const { files, truncated } = collectFiles(tree, QUICK_OPEN_TREE_MAX_CANDIDATES);
  return { candidates: prepareCandidates(files), truncated, source: "tree" };
}

/**
 * Collects files out of a (possibly depth-limited) tree into a flat, bounded
 * list.
 *
 * Iterative on purpose: this walks whatever the API hands back, and a recursive
 * version can blow the stack on a pathologically deep tree. Stops as soon as
 * `limit` files have been collected.
 *
 * `truncated` is derived purely from what we received — no backend flag — and is
 * true when either the cap was hit or the walk ran into a directory the
 * depth-limited request never descended into (`hasChildren` with no `children`).
 */
export function collectFiles(
  nodes: FileNode[],
  limit: number = QUICK_OPEN_TREE_MAX_CANDIDATES
): { files: FileNode[]; truncated: boolean } {
  const files: FileNode[] = [];
  let truncated = false;

  // Reverse-push so popping yields the original (already sorted) order.
  const stack: FileNode[] = [];
  for (let i = nodes.length - 1; i >= 0; i--) stack.push(nodes[i]);

  while (stack.length > 0) {
    const node = stack.pop()!;

    if (node.type === "file") {
      if (files.length >= limit) {
        truncated = true;
        break;
      }
      files.push(node);
      continue;
    }

    if (node.children && node.children.length > 0) {
      for (let i = node.children.length - 1; i >= 0; i--) stack.push(node.children[i]);
    } else if (node.hasChildren) {
      // A directory at the depth boundary: its contents are not candidates.
      truncated = true;
    }
  }

  return { files, truncated };
}

/** What the picker makes of what was typed into it. */
export interface QuickOpenQuery {
  /** The text candidates are fuzzy-matched against ("" matches nothing). */
  search: string;
  /** The location typed after the path (`:12`, `:12:4`, `:10:40`). */
  line?: number;
  lineEnd?: number;
  column?: number;
  /**
   * An absolute or home path, opened as typed when no candidate is that
   * file: a file outside the project (a chat's scratch directory, /tmp), or
   * one the candidate list does not hold.
   */
  directPath: ParsedFilePath | null;
  /** The root-relative path an absolute path inside the workspace names. */
  relativePath?: string;
}

/**
 * Interpret a quick-open query.
 *
 * A pasted absolute path used to be fuzzy-matched as text against
 * root-relative candidates, which never contain the root, so the full path
 * of a file found nothing — and a file outside the project was never a
 * candidate at all. An absolute or `~/` path is a path (parseTypedPath, the
 * chat's own parser): inside `rootPath` it is matched as the relative path it
 * names, and it can always be opened directly. Any query may end in `:line`.
 */
export function interpretQuickOpenQuery(query: string, rootPath?: string): QuickOpenQuery {
  const typed = parseTypedPath(query);
  if (typed) {
    const location = { line: typed.line, lineEnd: typed.lineEnd, column: typed.column };
    const root = rootPath?.replace(/\/+$/, "");
    if (root && typed.path.startsWith(root + "/")) {
      const relativePath = typed.path.slice(root.length + 1);
      return { search: relativePath, relativePath, directPath: typed, ...location };
    }
    return { search: "", directPath: typed, ...location };
  }

  const trimmed = query.trim();
  if (/^[^:]+:\d+(?::\d+)?$/.test(trimmed)) {
    const { path, line, lineEnd, column } = splitPathLocation(trimmed);
    return { search: path.replace(/^\.\//, ""), line, lineEnd, column, directPath: null };
  }
  return { search: trimmed.replace(/^\.\//, ""), directPath: null };
}

/** One line of the dropdown: a candidate file, or a typed path opened as is. */
type QuickOpenRow =
  | { kind: "file"; file: FileNode }
  | { kind: "path"; parsed: ParsedFilePath };

interface QuickFileOpenProps {
  isOpen?: boolean;
  onClose?: () => void;
}

export const QuickFileOpen = forwardRef<QuickFileOpenRef, QuickFileOpenProps>(({ isOpen: externalIsOpen, onClose }, ref) => {
  const [internalIsOpen, setInternalIsOpen] = useState(false);
  
  // Use external control if provided, otherwise use internal state
  const isOpen = externalIsOpen ?? internalIsOpen;
  const setIsOpen = useCallback((value: boolean) => {
    setInternalIsOpen(value);
    if (!value && onClose) {
      onClose();
    }
  }, [onClose]);
  const [query, setQuery] = useState("");
  const [results, setResults] = useState<FileNode[]>([]);
  const [highlightedIndex, setHighlightedIndex] = useState(0);
  const [isLoading, setIsLoading] = useState(false);
  const [candidateSet, setCandidateSet] = useState<CandidateSet>({ candidates: [], truncated: false, source: "list" });
  const { candidates, truncated: isTruncated, source: candidateSource } = candidateSet;
  // The machine's own matches for the current search, when the candidate list
  // is not every file (CandidateSet.truncated).
  const [serverMatches, setServerMatches] = useState<{ search: string; files: FileNode[] } | null>(null);

  const inputRef = useRef<HTMLInputElement>(null);
  const dropdownRef = useRef<HTMLDivElement>(null);

  const currentProject = useProjectStore((state) => state.currentProject);
  
  // Use the global active worktree (from worktreeStore) as the single source of truth
  const effectiveWorktreeId = useActiveWorktreeId();
  // Candidate paths are relative to this root: the worktree's, else the project's.
  const activeWorktree = useWorktreeById(effectiveWorktreeId);
  const rootPath = activeWorktree?.path ?? currentProject?.path;
  const openParsedPath = useFileOpener();

  const interpreted = useMemo(() => interpretQuickOpenQuery(query, rootPath), [query, rootPath]);

  // Load the candidates when opened. The previous list stays up meanwhile.
  const loadCandidates = useCallback(async () => {
    if (!currentProject) return;

    setIsLoading(true);
    try {
      const loaded = await loadQuickOpenCandidates(effectiveWorktreeId);
      setCandidateSet(loaded);
      setServerMatches(null);
      setResults(loaded.candidates.slice(0, QUICK_OPEN_MAX_RESULTS).map((c) => c.file));
    } catch (error) {
      console.error("Failed to load the quick file open's candidates:", error);
      setCandidateSet((prev) => ({ ...prev, truncated: false }));
    } finally {
      setIsLoading(false);
    }
  }, [currentProject, effectiveWorktreeId]);

  // Expose methods via ref
  useImperativeHandle(ref, () => ({
    open: () => {
      setIsOpen(true);
      setQuery("");
      setHighlightedIndex(0);
      loadCandidates();
      setTimeout(() => inputRef.current?.focus(), 50);
    },
    close: () => {
      setIsOpen(false);
      setQuery("");
      setResults([]);
    },
    isOpen: () => isOpen,
  }), [isOpen, loadCandidates, setIsOpen]);
  
  // Sync with external isOpen state
  useEffect(() => {
    if (externalIsOpen) {
      setQuery("");
      setHighlightedIndex(0);
      loadCandidates();
      setTimeout(() => inputRef.current?.focus(), 50);
    } else if (externalIsOpen === false) {
      setQuery("");
      setResults([]);
    }
  }, [externalIsOpen, loadCandidates]);

  // Scoring the whole list runs on a deferred copy of the query, so typing
  // into a 100k-file project stays responsive.
  const deferred = useDeferredValue(interpreted);

  // Filter and sort files based on query
  useEffect(() => {
    const { search, directPath, relativePath } = deferred;
    if (!search) {
      // A path outside the workspace is its own one row; an empty box lists
      // the first files.
      setResults(directPath ? [] : candidates.slice(0, QUICK_OPEN_MAX_RESULTS).map((c) => c.file));
      setHighlightedIndex(0);
      return;
    }

    let pool = candidates;
    if (serverMatches?.search === search) {
      const known = new Set(candidates.map((c) => c.file.path));
      pool = candidates.concat(prepareCandidates(serverMatches.files.filter((f) => !known.has(f.path))));
    }
    setResults(rankCandidates(pool, search, QUICK_OPEN_MAX_RESULTS, relativePath));
    setHighlightedIndex(0);
  }, [deferred, candidates, serverMatches]);

  // A list that is not every file searches the rest on the machine: the
  // query, debounced, through ListFilePaths' server-side match.
  useEffect(() => {
    const { search } = deferred;
    if (!isOpen || !isTruncated || candidateSource !== "list" || !search) return;
    let cancelled = false;
    const timer = setTimeout(() => {
      listFilePaths(effectiveWorktreeId, { query: search, limit: QUICK_OPEN_MAX_RESULTS })
        .then(({ paths }) => {
          if (!cancelled) setServerMatches({ search, files: paths.map(fileNodeOfPath) });
        })
        .catch((error) => console.warn("Quick file open: the machine's search failed:", error));
    }, QUICK_OPEN_SERVER_SEARCH_DELAY_MS);
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [deferred, isOpen, isTruncated, candidateSource, effectiveWorktreeId]);

  // A typed absolute path opens as typed unless a candidate is that file:
  // outside the workspace there is none, and inside it the candidate list
  // may not hold it (a gitignored file, a partial index).
  const directPath =
    interpreted.directPath && !(interpreted.relativePath && results[0]?.path === interpreted.relativePath)
      ? interpreted.directPath
      : null;
  const rows: QuickOpenRow[] = useMemo(
    () => [
      ...(directPath ? [{ kind: "path" as const, parsed: directPath }] : []),
      ...results.map((file) => ({ kind: "file" as const, file })),
    ],
    [directPath, results],
  );

  // Close on click outside
  useEffect(() => {
    if (!isOpen) return;

    const handleClickOutside = (e: MouseEvent) => {
      if (dropdownRef.current && !dropdownRef.current.contains(e.target as Node)) {
        setIsOpen(false);
        setQuery("");
        focusChatInput();
      }
    };

    // Delayed so the click that opened the picker does not close it. Cleared on
    // cleanup: a picker gone within the delay must not attach a listener after
    // the removal below has already run.
    const attachTimer = setTimeout(() => {
      document.addEventListener("mousedown", handleClickOutside);
    }, 100);

    return () => {
      clearTimeout(attachTimer);
      document.removeEventListener("mousedown", handleClickOutside);
    };
  }, [isOpen, setIsOpen]);

  // Handle keyboard navigation
  const handleKeyDown = (e: React.KeyboardEvent) => {
    switch (e.key) {
      case "ArrowDown":
        e.preventDefault();
        setHighlightedIndex((prev) => 
          prev < rows.length - 1 ? prev + 1 : 0
        );
        break;
      case "ArrowUp":
        e.preventDefault();
        setHighlightedIndex((prev) => 
          prev > 0 ? prev - 1 : rows.length - 1
        );
        break;
      case "Enter":
        e.preventDefault();
        if (rows[highlightedIndex]) {
          openRow(rows[highlightedIndex], false); // Don't auto-focus on Enter
        }
        break;
      case "Escape":
        e.preventDefault();
        setIsOpen(false);
        setQuery("");
        focusChatInput();
        break;
    }
  };

  // Open file in viewer, at the line the query named
  const openFile = (file: FileNode, shouldFocus: boolean = false) => {
    if (currentProject?.id) {
      const { line, lineEnd, column } = interpreted;
      useViewerStore.getState().openFileViewer({ ...file, line, lineEnd, column }, currentProject.id, effectiveWorktreeId, shouldFocus);
    }
    setIsOpen(false);
    setQuery("");
  };

  const openRow = (row: QuickOpenRow, shouldFocus: boolean = false) => {
    if (row.kind === "file") {
      openFile(row.file, shouldFocus);
      return;
    }
    const { relativePath } = interpreted;
    if (relativePath) {
      // Inside the workspace: the same root-relative path a candidate opens
      // with, so it is the same viewer tab.
      openFile({ name: relativePath.split("/").pop() || relativePath, path: relativePath, type: "file" }, shouldFocus);
      return;
    }
    // Anywhere else on the chat's machine: the chat's FileLink opener.
    openParsedPath(row.parsed, effectiveWorktreeId);
    setIsOpen(false);
    setQuery("");
  };

  // Auto-scroll highlighted item into view
  useEffect(() => {
    if (highlightedIndex >= 0 && dropdownRef.current) {
      const element = dropdownRef.current.querySelector(`[data-index="${highlightedIndex}"]`);
      element?.scrollIntoView({ block: "nearest", behavior: "smooth" });
    }
  }, [highlightedIndex]);

  if (!isOpen) return null;

  return createPortal(
    <div 
      className="fixed inset-0 z-50 flex items-start justify-center pt-[10vh]"
      data-modal-open="true"
      onClick={(e) => {
        if (e.target === e.currentTarget) {
          setIsOpen(false);
          setQuery("");
          focusChatInput();
        }
      }}
    >
      {/* Backdrop */}
      <div className="absolute inset-0 bg-black/50" />
      
      {/* Modal */}
      <div 
        ref={dropdownRef}
        className="relative w-full max-w-2xl bg-background border border-border rounded-lg shadow-2xl overflow-hidden"
      >
        {/* Search input */}
        <div className="flex items-center gap-2 px-4 py-3 border-b border-border">
          <Search className="w-4 h-4 text-muted-foreground flex-shrink-0" />
          <input
            ref={inputRef}
            type="text"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={handleKeyDown}
            placeholder="Search files by name, or paste a path..."
            className="flex-1 bg-transparent text-sm font-mono outline-none placeholder:text-muted-foreground"
            autoFocus
          />
          {isLoading && <Loader2 className="w-4 h-4 animate-spin text-muted-foreground" />}
        </div>

        {/* Results */}
        <div className="max-h-[60vh] overflow-y-auto">
          {rows.length === 0 ? (
            <div className="px-4 py-8 text-center">
              <p className="text-sm text-muted-foreground font-mono">
                {query ? "No files found" : "Type to search files..."}
              </p>
            </div>
          ) : (
            <div className="py-1">
              {rows.map((row, index) => {
                const highlighted = highlightedIndex === index;
                const name = row.kind === "file" ? row.file.name : row.parsed.path.split("/").pop() || row.parsed.path;
                const detail = row.kind === "file" ? row.file.path : row.parsed.fullPath;
                return (
                  <button
                    key={row.kind === "file" ? row.file.path : `path:${row.parsed.fullPath}`}
                    data-index={index}
                    data-testid={row.kind === "path" ? "quick-open-path" : undefined}
                    onClick={() => openRow(row, false)} // Don't auto-focus on click
                    onMouseEnter={() => setHighlightedIndex(index)}
                    className={cn(
                      "w-full flex items-center gap-3 px-4 py-2 text-left transition-colors",
                      highlighted
                        ? "bg-accent border-2 border-primary rounded-md text-foreground"
                        : "hover:bg-muted/50 border-2 border-transparent rounded-md"
                    )}
                  >
                    <FileText className={cn(
                      "w-4 h-4 flex-shrink-0",
                      highlighted ? "text-primary-ink" : "text-muted-foreground"
                    )} />
                    <div className="flex-1 min-w-0">
                      <div className={cn(
                        "text-sm font-mono truncate",
                        highlighted ? "text-foreground font-semibold" : ""
                      )}>{row.kind === "path" ? `Open ${name}` : name}</div>
                      <div className={cn(
                        "text-xs truncate",
                        highlighted ? "text-foreground/70" : "text-muted-foreground"
                      )}>{detail}</div>
                    </div>
                  </button>
                );
              })}
            </div>
          )}

          {/* Partial-index notice. Without this a file that exists but sits
              outside the bounded walk reads as a bug in the picker. */}
          {isTruncated && !isLoading && (
            <div className="px-4 py-2 border-t border-border/50">
              <p className="text-xs text-muted-foreground font-mono" data-testid="quick-open-truncated">
                {candidateSource === "list"
                  ? `Listing ${candidates.length.toLocaleString()} files of a larger project — a search looks through all of it.`
                  : `Searching ${candidates.length.toLocaleString()} files — this project is large enough that some are not listed.`}
              </p>
            </div>
          )}
        </div>

        {/* Footer */}
        <div className="px-4 py-2 border-t border-border bg-muted/30 flex items-center gap-3 text-xs text-muted-foreground">
          <span><kbd className="px-1 py-0.5 bg-muted rounded border border-border/50">↑↓</kbd> Navigate</span>
          <span><kbd className="px-1 py-0.5 bg-muted rounded border border-border/50">Enter</kbd> Open</span>
          <span><kbd className="px-1 py-0.5 bg-muted rounded border border-border/50">Esc</kbd> Close</span>
        </div>
      </div>
    </div>,
    document.body
  );
});

QuickFileOpen.displayName = "QuickFileOpen";