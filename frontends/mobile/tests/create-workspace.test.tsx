import { expect, it, jest } from "@jest/globals";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, create } from "react-test-renderer";
import { CreateWorkspace } from "../src/components/create-workspace";
import { worktrees } from "../src/lib/chats";
import { WorktreeStatus } from "../src/gen/reliant/v1/worktree_pb";

jest.mock("../src/lib/chats", () => ({ worktrees: { createWorktree: jest.fn() } }));
jest.mock("expo-crypto", () => ({ randomUUID: () => "attempt-key" }));
jest.mock("react-native-safe-area-context", () => ({
  SafeAreaProvider: ({ children }: { children: React.ReactNode }) => children,
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
}));

it("keeps one idempotency key and request across double taps and uncertain retry", async () => {
  let reject!: (e: Error) => void;
  const request = jest.mocked(worktrees.createWorktree);
  request.mockImplementationOnce(
    () =>
      new Promise((_, fail) => {
        reject = fail;
      }),
  );
  request.mockResolvedValueOnce({ worktree: { status: WorktreeStatus.CREATING } } as never);
  const close = jest.fn();
  const keys = new Map<string, string>();
  const client = new QueryClient();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <QueryClientProvider client={client}>
        <CreateWorkspace projectId="project" attemptKeys={keys} onClose={close} />
      </QueryClientProvider>,
    );
  });
  act(() =>
    tree.root
      .findByProps({ accessibilityLabel: "Workspace name" })
      .props.onChangeText(" fix  login "),
  );
  act(() =>
    tree.root.findByProps({ accessibilityLabel: "Base branch" }).props.onChangeText("develop"),
  );
  const submit = tree.root.findByProps({ accessibilityLabel: "Create workspace" });
  act(() => {
    submit.props.onPress();
    submit.props.onPress();
  });
  expect(request).toHaveBeenCalledTimes(1);
  expect(request.mock.calls[0][0]).toMatchObject({
    projectId: "project",
    name: "fix-login",
    branch: "fix-login",
    baseBranch: "develop",
    idempotencyKey: "attempt-key",
    copyFiles: [".env", ".env.local"],
    force: false,
  });
  await act(async () => {
    reject(new Error("network unavailable"));
  });
  expect(tree.root.findByProps({ accessibilityRole: "alert" })).toBeTruthy();
  await act(async () => {
    tree.root.findByProps({ accessibilityLabel: "Retry creating workspace" }).props.onPress();
  });
  expect(request.mock.calls[1][0]).toEqual(request.mock.calls[0][0]);
  expect(tree.root.findByProps({ accessibilityLiveRegion: "polite" }).props.children).toContain(
    "continues in the background",
  );
  expect(close).not.toHaveBeenCalled();
  act(() => tree.unmount());
});
