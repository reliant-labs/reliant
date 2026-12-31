import { expect, it, jest } from "@jest/globals";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState } from "react";
import { act, create } from "react-test-renderer";
import { CreateWorkspace } from "../src/components/create-workspace";
import { NewChat } from "../src/components/new-chat";
import { WorktreeStatus } from "../src/gen/reliant/v1/worktree_pb";

let mockStatus: WorktreeStatus | undefined;
const mockList = jest.fn(async () => ({
  worktrees:
    mockStatus === undefined
      ? []
      : [{ id: "topic", name: "Topic", status: mockStatus, isMain: false }],
}));
jest.mock("../src/lib/chats", () => ({
  projects: { listProjects: async () => ({ projects: [{ id: "p", name: "Project" }] }) },
  worktrees: {
    listWorktrees: () => mockList(),
    createWorktree: async () => {
      const { WorktreeStatus } = jest.requireActual<
        typeof import("../src/gen/reliant/v1/worktree_pb")
      >("../src/gen/reliant/v1/worktree_pb");
      mockStatus = WorktreeStatus.CREATING;
      return { worktree: { id: "topic", status: mockStatus } };
    },
  },
  workflows: { listWorkflows: async () => ({ workflows: [] }) },
  catalog: { listModels: async () => ({ models: [] }) },
}));
jest.mock("expo-crypto", () => ({ randomUUID: () => "attempt" }));
jest.mock("react-native-safe-area-context", () => ({
  SafeAreaProvider: ({ children }: { children: React.ReactNode }) => children,
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
}));
jest.mock("expo-status-bar", () => ({ useVerticalBarEdgeIOS: () => null }));
jest.mock("../src/components/native-icon", () => ({
  NativeIcon: () => null,
  NativeIconButton: () => null,
}));
jest.mock("../src/lib/use-attachments", () => ({
  useAttachments: () => ({ attachments: [], attachmentIds: [] }),
}));
jest.mock("../src/components/attachment-controls", () => ({
  AttachmentControls: () => null,
  useAttachmentPicker: () => jest.fn(),
}));

it("makes a completed workspace available in the mounted picker after closing creation", async () => {
  jest.useFakeTimers();
  mockStatus = undefined;
  mockList.mockClear();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const keys = new Map<string, string>();
  function Screen() {
    const [creating, setCreating] = useState(true);
    return (
      <QueryClientProvider client={client}>
        <NewChat initialProjectId="p" onStart={jest.fn()} />
        {creating ? (
          <CreateWorkspace projectId="p" attemptKeys={keys} onClose={() => setCreating(false)} />
        ) : null}
      </QueryClientProvider>
    );
  }
  let tree!: ReturnType<typeof create>;
  const tick = async (ms = 1) => {
    await act(async () => {
      await jest.advanceTimersByTimeAsync(ms);
    });
  };
  try {
    await act(async () => {
      tree = create(<Screen />);
    });
    await tick();
    await tick();
    act(() =>
      tree.root.findByProps({ accessibilityLabel: "Workspace name" }).props.onChangeText("Topic"),
    );
    await act(async () => {
      await tree.root.findByProps({ accessibilityLabel: "Create workspace" }).props.onPress();
    });
    await tick();
    act(() => tree.root.findByProps({ accessibilityLabel: "Close new workspace" }).props.onPress());
    expect(tree.root.findAllByType(CreateWorkspace)).toHaveLength(0);
    expect(client.getQueryData(["chat-worktrees", "p"])).toMatchObject({
      worktrees: [{ status: WorktreeStatus.CREATING }],
    });
    act(() =>
      tree.root
        .findByProps({
          accessibilityLabel:
            "Change chat context, Project, Main workspace, Default agent, Default model",
        })
        .props.onPress(),
    );
    let workspaceSetting = tree.root.findByProps({ children: "Workspace" });
    while (!workspaceSetting.props.onPress) workspaceSetting = workspaceSetting.parent!;
    act(() => workspaceSetting.props.onPress());
    expect(tree.root.findAllByProps({ label: "Topic" })).toHaveLength(0);
    mockStatus = WorktreeStatus.ACTIVE;
    await tick(2_000);
    await tick();
    const choice = tree.root.findByProps({ label: "Topic" });
    act(() => choice.props.onPress());
    expect(tree.root.findByProps({ children: "Topic" })).toBeDefined();
    expect(client.getQueryData(["chat-worktrees", "p"])).toMatchObject({
      worktrees: [{ status: WorktreeStatus.ACTIVE }],
    });
    const calls = mockList.mock.calls.length;
    await tick(4_000);
    expect(mockList).toHaveBeenCalledTimes(calls);
  } finally {
    if (tree) act(() => tree.unmount());
    client.clear();
    jest.useRealTimers();
  }
});
