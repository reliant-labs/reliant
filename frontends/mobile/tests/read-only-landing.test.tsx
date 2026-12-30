import { expect, it, jest } from "@jest/globals";
import { Text } from "react-native";
import { act, create } from "react-test-renderer";
import { ReadOnlyLanding } from "../src/components/read-only-landing";

let mockProjects: { id: string; name: string; systemGeneralChat?: boolean }[] = [];
jest.mock("@tanstack/react-query", () => ({
  useQuery: () => ({ data: { projects: mockProjects }, isPending: false, isError: false }),
}));
jest.mock("../src/lib/chats", () => ({ projects: {} }));
jest.mock("../src/lib/theme", () => ({
  usePalette: () => ({ ink: "black", quiet: "gray", border: "gray" }),
}));

it("shows projects and read-only guidance without starting a chat", async () => {
  mockProjects = [{ id: "one", name: "Project one" }];
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<ReadOnlyLanding />);
  });
  const text = tree.root.findAllByType(Text).map((node) => node.props.children);
  expect(text).toContain("Project one");
  expect(text).toContain("Read-only access");
  expect(tree.root.findAllByProps({ accessibilityLabel: "New chat" })).toHaveLength(0);
  act(() => tree.unmount());
});

it("shows the empty projects state when only the general-chat backing project exists", async () => {
  mockProjects = [{ id: "backing", name: "General chats", systemGeneralChat: true }];
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<ReadOnlyLanding />);
  });
  expect(tree.root.findAllByType(Text).map((node) => node.props.children)).toContain(
    "No projects available.",
  );
  act(() => tree.unmount());
});
