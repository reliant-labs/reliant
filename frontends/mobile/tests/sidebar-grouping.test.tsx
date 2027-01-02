import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { Text } from "react-native";
import type { Chat } from "../src/gen/reliant/v1/chat_pb";
import type { WorktreeSummary } from "../src/gen/reliant/v1/worktree_pb";
import { WorkspaceSidebar } from "../src/components/workspace-sidebar";

it("groups by project and known workspace, retaining unknown chats and selection", async () => {
  const main = { id: "main", projectId: "p", name: "Main workspace", branch: "main", isMain: true } as WorktreeSummary;
  const branch = { id: "branch", projectId: "p", name: "Feature", branch: "feature", isMain: false } as WorktreeSummary;
  const chats = [
    { id: "old", title: "Old", projectId: "p", createdAt: "2025-01-01", worktree: branch, worktreeId: "branch" },
    { id: "new", title: "New", projectId: "p", createdAt: "2026-01-01", worktreeId: "branch", worktree: branch },
    { id: "default", title: "Default", projectId: "p", createdAt: "2024-01-01" },
    { id: "missing", title: "Missing", projectId: "q", createdAt: "2023-01-01", worktreeId: "gone" },
  ] as Chat[];
  const open = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<WorkspaceSidebar chats={chats} mainWorktrees={[main]} projectNames={new Map([["p", "Project P"]])} selected="new" open={open} />);
  });
  const labels = tree.root.findAllByType(Text).map((node) => node.props.children);
  expect(labels.filter((value) => ["Project P", "Feature", "New", "Old", "Main workspace", "Default", "Project", "Unknown workspace", "Missing"].includes(value))).toEqual([
    "Project P", "Feature", "New", "Old", "Main workspace", "Default", "Project", "Unknown workspace", "Missing",
  ]);
  const row = tree.root.findAll((node) => !!node.props.accessibilityState?.selected && typeof node.props.onPress === "function")[0];
  act(() => row.props.onPress());
  expect(open).toHaveBeenCalledWith(chats[1]);
  act(() => tree.unmount());
});

it("shows general chats newest-first without their backing project or workspace", async () => {
  const backing = {
    id: "backing-main",
    projectId: "backing",
    name: "Backing workspace",
    branch: "main",
    isMain: true,
  } as WorktreeSummary;
  const chats = [
    {
      id: "g-old",
      title: "Older general",
      projectId: "backing",
      generalChat: true,
      createdAt: "2025-01-01",
    },
    { id: "p", title: "Project chat", projectId: "p", createdAt: "2027-01-01" },
    {
      id: "g-new",
      title: "Newer general",
      projectId: "backing",
      generalChat: true,
      createdAt: "2026-01-01",
      worktree: backing,
    },
  ] as Chat[];
  const open = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <WorkspaceSidebar
        chats={chats}
        mainWorktrees={[backing]}
        projectNames={new Map([["p", "Project P"]])}
        selected="g-new"
        open={open}
      />,
    );
  });
  const labels = tree.root.findAllByType(Text).map((node) => node.props.children);
  expect(
    labels.filter((label) => ["Newer general", "Older general", "Project chat"].includes(label)),
  ).toEqual(["Newer general", "Older general", "Project chat"]);
  expect(labels).not.toContain("Project");
  expect(labels).not.toContain("Backing workspace");
  // A chat with no workspace is not filed under an unknown one.
  expect(labels).not.toContain("Unknown workspace");
  const row = tree.root.findAll(
    (node) => node.props.accessibilityState?.selected && typeof node.props.onPress === "function",
  )[0];
  act(() => row.props.onPress());
  expect(open).toHaveBeenCalledWith(chats[2]);
  act(() => tree.unmount());
});
