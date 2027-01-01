import { expect, it, jest } from "@jest/globals";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, create } from "react-test-renderer";
import { CreateWorkspace } from "../src/components/create-workspace";
import { worktrees } from "../src/lib/chats";
import { WorktreeStatus } from "../src/gen/reliant/v1/worktree_pb";

jest.mock("../src/lib/chats", () => ({ worktrees: { createWorktree: jest.fn() } }));
jest.mock("expo-crypto", () => ({ randomUUID: () => "stable-key" }));
jest.mock("react-native-safe-area-context", () => ({
  SafeAreaProvider: ({ children }: { children: React.ReactNode }) => children,
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
}));

it("does not close another scope after a late completion", async () => {
  let resolve!: (value: never) => void;
  const request = jest.mocked(worktrees.createWorktree);
  request.mockImplementationOnce(
    () =>
      new Promise((done) => {
        resolve = done;
      }),
  );
  const close = jest.fn();
  const client = new QueryClient();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <QueryClientProvider client={client}>
        <CreateWorkspace projectId="a" attemptKeys={new Map()} onClose={close} />
      </QueryClientProvider>,
    );
  });
  act(() =>
    tree.root.findByProps({ accessibilityLabel: "Workspace name" }).props.onChangeText("topic"),
  );
  act(() => tree.root.findByProps({ accessibilityLabel: "Create workspace" }).props.onPress());
  expect(request.mock.calls[0][0].baseBranch).toBeUndefined();
  act(() => tree.unmount());
  await act(async () => {
    resolve({ worktree: { status: WorktreeStatus.ACTIVE } } as never);
  });
  expect(close).not.toHaveBeenCalled();
});
