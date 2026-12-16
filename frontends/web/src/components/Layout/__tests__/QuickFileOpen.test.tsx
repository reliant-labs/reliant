/**
 * The Cmd+P picker must never ask for an unbounded file tree.
 *
 * It used to call `getFileTree("/", false, worktreeId)` and lean on that
 * function's old default depth of 0, which the backend then read as "recurse
 * forever". Opening the picker on a ~100k-file project therefore made the
 * daemon walk and stat the entire repo for one keystroke, exhausting the host's
 * file table (ENFILE) and taking the app down with it.
 *
 * Depth 0 no longer means unlimited, and no depth value does: the server bounds
 * every walk with gitignore exclusion, a canonical skip set, and a 50k node
 * budget. So the picker now asks for the MAX sentinel rather than a fixed depth
 * (a fixed depth just makes deep source files unfindable). These tests pin the
 * explicit sentinel, the renderer-side candidate cap, and the UI notice that
 * keeps a partial index from looking like a bug.
 *
 * The tree is now only the fallback for a machine whose Reliant predates
 * ListFilePaths, the flat file list the picker reads first ("flat file list").
 */
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { FileNode } from "../../FileBrowser";
import { QuickFileOpen, collectFiles, interpretQuickOpenQuery } from "../QuickFileOpen";

const apiMocks = vi.hoisted(() => ({ getFileTree: vi.fn(), listFilePaths: vi.fn() }));
const openMocks = vi.hoisted(() => ({ openFileViewer: vi.fn(), openParsedPath: vi.fn() }));

vi.mock("../../../api/fileSystem", () => ({
  getFileTree: apiMocks.getFileTree,
  listFilePaths: apiMocks.listFilePaths,
  FILE_TREE_DEPTH_MAX: -1,
  FILE_TREE_DEPTH_SERVER_DEFAULT: 0,
  FILE_TREE_DEPTH_DEFAULT: 1,
}));

const mockProjectStore = { currentProject: { id: "proj-1", name: "Reliant", path: "/workspace" } };
vi.mock("../../../store/projectStore", () => ({
  useProjectStore: (selector: (state: typeof mockProjectStore) => unknown) => selector(mockProjectStore),
}));
vi.mock("../../../hooks/worktree-queries", () => ({
  useActiveWorktreeId: () => "wt-1",
  useWorktreeById: () => ({ id: "wt-1", path: "/workspace" }),
}));
vi.mock("../../../store/viewerStore", () => ({
  useViewerStore: { getState: () => ({ openFileViewer: openMocks.openFileViewer }) },
}));
vi.mock("../../../lib/fileOpener", () => ({ useFileOpener: () => openMocks.openParsedPath }));
vi.mock("../../../hooks/useFocusManager", () => ({ focusChatInput: vi.fn() }));

function file(path: string): FileNode {
  return { name: path.split("/").pop()!, path, type: "file" };
}

function dir(path: string, children?: FileNode[], hasChildren?: boolean): FileNode {
  return { name: path.split("/").pop()!, path, type: "directory", children, hasChildren };
}

// A machine whose Reliant predates ListFilePaths: the picker falls back to
// the tree it used before, with the same bounds.
describe("QuickFileOpen bounded fetch (tree fallback)", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    apiMocks.listFilePaths.mockRejectedValue(new Error("file_list_unsupported"));
  });

  it("requests an explicit, bounded depth instead of the whole project", async () => {
    apiMocks.getFileTree.mockResolvedValue([file("README.md")]);

    render(<QuickFileOpen isOpen />);

    await waitFor(() => expect(apiMocks.getFileTree).toHaveBeenCalled());
    // Depth is the 4th argument and must be passed explicitly. It is the
    // budget-bounded MAX sentinel (-1), never omitted. A fixed positive depth
    // would silently make deep source files unfindable; the real bound lives on
    // the server (gitignore + skip set + node budget).
    const [path, showHidden, worktreeId, depth] = apiMocks.getFileTree.mock.calls[0];
    expect(path).toBe("/");
    expect(showHidden).toBe(false);
    expect(worktreeId).toBe("wt-1");
    expect(depth).toBe(-1);
  });

  it("caps the candidate set and tells the user the index is partial", async () => {
    apiMocks.getFileTree.mockResolvedValue(
      Array.from({ length: 20001 }, (_, i) => file(`src/file-${i}.ts`))
    );

    render(<QuickFileOpen isOpen />);

    const notice = await screen.findByTestId("quick-open-truncated");
    expect(notice).toHaveTextContent("20,000 files");
    // Only the first page of matches is rendered regardless.
    expect(screen.getAllByText(/^file-\d+\.ts$/)).toHaveLength(20);
  });

  it("tells the user when the walk stopped at the depth boundary", async () => {
    apiMocks.getFileTree.mockResolvedValue([
      file("README.md"),
      // A directory the depth-limited request never descended into: the backend
      // sets has_children but sends no children.
      dir("assets", undefined, true),
    ]);

    render(<QuickFileOpen isOpen />);

    expect(await screen.findByTestId("quick-open-truncated")).toBeInTheDocument();
  });

  it("shows no notice when the whole tree came back", async () => {
    apiMocks.getFileTree.mockResolvedValue([
      file("README.md"),
      dir("src", [file("src/main.ts")], true),
      dir("empty", [], false),
    ]);

    render(<QuickFileOpen isOpen />);

    await screen.findByText("main.ts");
    expect(screen.queryByTestId("quick-open-truncated")).not.toBeInTheDocument();
  });
});

describe("QuickFileOpen flat file list", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  // The candidates are the machine's flat list, not a tree walk: a file at
  // any depth is a candidate, and a list that holds every file says nothing
  // about missing ones (the tree said "some are not listed" for 11k files).
  it("takes its candidates from ListFilePaths and finds a deep file", async () => {
    const deep = "a/b/c/d/e/f/g/h/i/j/needle.ts";
    apiMocks.listFilePaths.mockResolvedValue({ paths: ["README.md", deep], truncated: false });
    const user = userEvent.setup();
    render(<QuickFileOpen isOpen />);

    await screen.findAllByText("README.md");
    expect(apiMocks.listFilePaths).toHaveBeenCalledWith("wt-1", { limit: 100_000 });
    expect(apiMocks.getFileTree).not.toHaveBeenCalled();

    await user.type(screen.getByRole("textbox"), "needle");
    expect(await screen.findByText(deep)).toBeInTheDocument();
    expect(screen.queryByTestId("quick-open-truncated")).not.toBeInTheDocument();
  });

  // A project with more files than one list holds: the query is searched on
  // the machine too, so a file a user names is found.
  it("searches the machine when the list is not every file", async () => {
    apiMocks.listFilePaths.mockImplementation(async (_wt: string, options: { query?: string }) =>
      options.query
        ? { paths: ["vendor-free/deep/needle.go"], truncated: false }
        : { paths: ["README.md"], truncated: true },
    );
    const user = userEvent.setup();
    render(<QuickFileOpen isOpen />);

    expect(await screen.findByTestId("quick-open-truncated")).toHaveTextContent(
      "Listing 1 files of a larger project — a search looks through all of it.",
    );
    await user.type(screen.getByRole("textbox"), "needle");

    expect(await screen.findByText("vendor-free/deep/needle.go")).toBeInTheDocument();
    expect(apiMocks.listFilePaths).toHaveBeenCalledWith("wt-1", { query: "needle", limit: 20 });
  });

  it("falls back to the file tree when the machine predates ListFilePaths", async () => {
    apiMocks.listFilePaths.mockRejectedValue(new Error("file_list_unsupported"));
    apiMocks.getFileTree.mockResolvedValue([dir("src", [file("src/main.ts")], true)]);
    render(<QuickFileOpen isOpen />);

    expect(await screen.findByText("main.ts")).toBeInTheDocument();
    expect(apiMocks.getFileTree).toHaveBeenCalled();
  });
});

describe("QuickFileOpen click-outside listener", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  // The listener is attached on a 100ms delay, so the click that opened the
  // picker does not immediately close it. A picker that closed (or unmounted)
  // inside that window used to attach it anyway, after cleanup had already
  // run: a document listener nothing would ever remove. In tests the same
  // timer fired after jsdom was torn down — "ReferenceError: document is not
  // defined", reported as an unhandled error against whichever file was
  // finishing.
  it("does not attach the listener after the picker is gone", () => {
    vi.useFakeTimers();
    apiMocks.listFilePaths.mockResolvedValue({ paths: [], truncated: false });
    const addListener = vi.spyOn(document, "addEventListener");

    const { unmount } = render(<QuickFileOpen isOpen />);
    unmount();
    vi.advanceTimersByTime(100);

    expect(addListener.mock.calls.filter(([type]) => type === "mousedown")).toEqual([]);
  });
});

describe("collectFiles", () => {
  it("flattens files in order and skips directory nodes", () => {
    const { files, truncated } = collectFiles([
      dir("src", [file("src/a.ts"), dir("src/deep", [file("src/deep/b.ts")], true)], true),
      file("z.md"),
    ]);

    expect(files.map((f) => f.path)).toEqual(["src/a.ts", "src/deep/b.ts", "z.md"]);
    expect(truncated).toBe(false);
  });

  it("stops at the limit and reports truncation", () => {
    const { files, truncated } = collectFiles(
      Array.from({ length: 10 }, (_, i) => file(`f${i}.ts`)),
      3
    );

    expect(files.map((f) => f.path)).toEqual(["f0.ts", "f1.ts", "f2.ts"]);
    expect(truncated).toBe(true);
  });

  it("reports truncation for an unexplored directory even under the limit", () => {
    const { files, truncated } = collectFiles([dir("assets", undefined, true)], 100);

    expect(files).toEqual([]);
    expect(truncated).toBe(true);
  });

  it("treats a loaded-but-empty directory as fully explored", () => {
    const { truncated } = collectFiles([dir("empty", [], false)], 100);

    expect(truncated).toBe(false);
  });

  it("walks a pathologically deep tree without blowing the stack", () => {
    // A recursive flatten dies here; the iterative one must not.
    let node = file("deep/leaf.ts");
    for (let i = 0; i < 50000; i++) {
      node = dir(`d${i}`, [node], true);
    }

    const { files, truncated } = collectFiles([node], 100);

    expect(files.map((f) => f.path)).toEqual(["deep/leaf.ts"]);
    expect(truncated).toBe(false);
  });
});

const SCRATCH = "/home/workspace/.reliant/scratch/e0032190-5df1-5643-917c-4e000c1dca28/assistant/DECISIONS.md";

describe("interpretQuickOpenQuery", () => {
  it("matches an absolute path inside the workspace as the relative path it names", () => {
    expect(interpretQuickOpenQuery("/workspace/src/app.tsx:12", "/workspace")).toMatchObject({
      search: "src/app.tsx",
      relativePath: "src/app.tsx",
      line: 12,
      directPath: { path: "/workspace/src/app.tsx" },
    });
  });

  it("opens an absolute path outside the workspace directly", () => {
    const interpreted = interpretQuickOpenQuery(SCRATCH, "/workspace");
    expect(interpreted).toMatchObject({ search: "", directPath: { path: SCRATCH, isAbsolute: true } });
    expect(interpreted.relativePath).toBeUndefined();
  });

  it("opens a ~ path directly, with its line", () => {
    expect(interpretQuickOpenQuery("~/.reliant/scratch/c1/notes.md:9", "/workspace")).toMatchObject({
      search: "",
      line: 9,
      directPath: { path: "~/.reliant/scratch/c1/notes.md" },
    });
  });

  it("searches a relative query, taking a trailing :line as the line", () => {
    expect(interpretQuickOpenQuery("app.tsx:30:4", "/workspace")).toMatchObject({
      search: "app.tsx",
      line: 30,
      column: 4,
      directPath: null,
    });
    expect(interpretQuickOpenQuery("./src/app", "/workspace")).toMatchObject({ search: "src/app", directPath: null });
  });

  it("does not take a sibling of the root for a path inside it", () => {
    expect(interpretQuickOpenQuery("/workspace2/a.ts", "/workspace").relativePath).toBeUndefined();
  });
});

describe("QuickFileOpen typed paths", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    apiMocks.listFilePaths.mockRejectedValue(new Error("file_list_unsupported"));
    apiMocks.getFileTree.mockResolvedValue([
      file("README.md"),
      dir("src", [file("src/app.tsx"), file("src/main.ts")], true),
    ]);
  });

  it("opens a pasted absolute path inside the project as its candidate, at the line", async () => {
    const user = userEvent.setup();
    render(<QuickFileOpen isOpen />);
    await screen.findByText("main.ts");

    await user.type(screen.getByRole("textbox"), "/workspace/src/app.tsx:12");
    expect(screen.queryByTestId("quick-open-path")).toBeNull();
    await user.keyboard("{Enter}");

    expect(openMocks.openFileViewer).toHaveBeenCalledWith(
      expect.objectContaining({ path: "src/app.tsx", line: 12 }),
      "proj-1",
      "wt-1",
      false,
    );
  });

  it("opens a pasted path outside the project through the chat's file opener", async () => {
    const user = userEvent.setup();
    render(<QuickFileOpen isOpen />);
    await screen.findByText("main.ts");

    await user.click(screen.getByRole("textbox"));
    await user.paste(`${SCRATCH}:5`);
    expect(await screen.findByTestId("quick-open-path")).toHaveTextContent("Open DECISIONS.md");
    await user.keyboard("{Enter}");

    expect(openMocks.openParsedPath).toHaveBeenCalledWith(
      expect.objectContaining({ path: SCRATCH, line: 5, isAbsolute: true }),
      "wt-1",
    );
    expect(openMocks.openFileViewer).not.toHaveBeenCalled();
  });

  it("opens a ~ path through the chat's file opener", async () => {
    const user = userEvent.setup();
    render(<QuickFileOpen isOpen />);
    await screen.findByText("main.ts");

    await user.click(screen.getByRole("textbox"));
    await user.paste("~/notes/todo.md");
    await user.click(await screen.findByTestId("quick-open-path"));

    expect(openMocks.openParsedPath).toHaveBeenCalledWith(
      expect.objectContaining({ path: "~/notes/todo.md" }),
      "wt-1",
    );
  });

  it("still opens an absolute path inside the project that no candidate holds", async () => {
    const user = userEvent.setup();
    render(<QuickFileOpen isOpen />);
    await screen.findByText("main.ts");

    await user.click(screen.getByRole("textbox"));
    await user.paste("/workspace/.forge/logs/dev/api.log:3");
    await user.click(await screen.findByTestId("quick-open-path"));

    expect(openMocks.openFileViewer).toHaveBeenCalledWith(
      expect.objectContaining({ path: ".forge/logs/dev/api.log", line: 3 }),
      "proj-1",
      "wt-1",
      false,
    );
  });
});
