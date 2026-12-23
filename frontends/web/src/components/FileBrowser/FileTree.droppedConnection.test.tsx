import { screen, waitFor } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";

import { renderWithQuery as render } from "../../test/renderWithQuery";
import { DAEMON_WAIT_POLL_MS } from "../../lib/daemon-wait";
import { FileTree } from "./FileTree";

// reliant-web e92e95f3, 2026-12-22: a machine reconnected with the tree read in
// flight, and the tree showed the failure until someone reloaded it.

const getFileTree = vi.hoisted(() => vi.fn());

vi.mock("../../api/fileSystem", () => ({
  getFileTree,
  createFile: vi.fn(),
  createFolder: vi.fn(),
  deleteFileOrFolder: vi.fn(),
  copyFile: vi.fn(),
  getFileContent: vi.fn(),
  getFilePreviewInfo: vi.fn(),
}));
vi.mock("../../hooks/useDaemonStatus", () => ({
  useDaemonStatus: () => ({ daemons: [], activeDaemon: undefined, loading: false, refresh: vi.fn() }),
}));
const mockProjectStore = { currentProject: { id: "proj-1", name: "app", path: "/home/me/app" } };
vi.mock("../../store/projectStore", () => ({
  useProjectStore: (selector: (state: typeof mockProjectStore) => unknown) => selector(mockProjectStore),
}));
const mockViewerStore = { openFileViewer: vi.fn(), getActiveViewer: () => null };
vi.mock("../../store/viewerStore", () => ({
  useViewerStore: (selector?: (state: typeof mockViewerStore) => unknown) =>
    selector ? selector(mockViewerStore) : mockViewerStore,
}));
vi.mock("../../store/fileDeletionStore", () => ({
  useFileDeletionStore: (selector: (state: { addDeletedFile: () => void }) => unknown) =>
    selector({ addDeletedFile: vi.fn() }),
}));
vi.mock("../../lib/toast-manager", () => ({ toast: { notify: vi.fn() } }));
vi.mock("./FileOperationsModal", () => ({ FileOperationsModal: () => null }));

it("waits for a machine whose connection dropped and reads the tree again", async () => {
  const message = "your machine's connection dropped before it answered";
  getFileTree
    .mockRejectedValueOnce(
      new ConnectError(message, Code.Unavailable, new Headers({ "x-forge-error-reason": "daemon_interrupted" })),
    )
    .mockResolvedValue([{ name: "main.go", path: "/main.go", type: "file", size: 1 }]);

  render(
    <FileTree
      searchQuery=""
      onFileSelect={vi.fn()}
      onPathChange={vi.fn()}
      selectedFile={null}
      showHidden={false}
      onRefresh={vi.fn()}
      collapseKey={0}
    />,
  );

  await waitFor(() => expect(getFileTree).toHaveBeenCalledTimes(1));
  expect(await screen.findByText("main.go", undefined, { timeout: DAEMON_WAIT_POLL_MS * 2 })).toBeInTheDocument();
  expect(screen.queryByText(new RegExp(message))).toBeNull();
});
