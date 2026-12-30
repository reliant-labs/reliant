import { expect, it } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { Text } from "react-native";
import { WorkActivityFold, WorkActivityRow, workIsLive } from "../src/components/work-activity";

const work = {
  id: "turn",
  tools: [
    { id: "tool", name: "shell", status: "running" },
    { id: "read", name: "view", status: "completed" },
  ],
  agents: [{ id: "agent", name: "Researcher", status: "completed" }],
};

it("renders semantic counts, a safe live step, and expands inline", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<WorkActivityFold work={work} />);
  });
  const button = tree.root.findByProps({
    accessibilityLabel: "Running a command, 1 file read · 1 command",
  });
  expect(button.props.accessibilityState.expanded).toBe(false);
  expect(tree.root.findAllByType(Text).some((node) => node.props.children === "Researcher")).toBe(
    false,
  );
  act(() => button.props.onPress());
  expect(
    tree.root.findByProps({ accessibilityLabel: "Running a command, 1 file read · 1 command" })
      .props.accessibilityState.expanded,
  ).toBe(true);
  expect(tree.root.findAllByType(Text).some((node) => node.props.children === "Researcher")).toBe(
    true,
  );
  act(() => tree.unmount());
});

it("shows completed timing and failure without inventing a duration", async () => {
  let tree!: ReturnType<typeof create>;
  const failed = {
    ...work,
    tools: [{ id: "x", name: "edit", status: "failed" }],
    agents: [],
    startedAt: "2026-01-01T00:00:00Z",
    completedAt: "2026-01-01T00:01:05Z",
  };
  await act(async () => {
    tree = create(<WorkActivityRow work={failed} isLive={false} onPress={() => {}} />);
  });
  expect(
    tree.root.findByProps({
      accessibilityLabel: "Activity, 1 file edited, 1 failed step, elapsed 1:05",
    }),
  ).toBeTruthy();
  act(() =>
    tree.update(
      <WorkActivityRow
        work={{ ...failed, completedAt: undefined }}
        isLive={false}
        onPress={() => {}}
      />,
    ),
  );
  expect(
    tree.root.findByProps({ accessibilityLabel: "Activity, 1 file edited, 1 failed step" }),
  ).toBeTruthy();
  act(() => tree.unmount());
});

it("derives live state only from active statuses", () => {
  expect(workIsLive(work)).toBe(true);
  expect(workIsLive({ ...work, tools: [{ ...work.tools[0], status: "unknown" }] })).toBe(false);
});
