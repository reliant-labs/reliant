import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { Text } from "react-native";

import { WorkActivityDetails, WorkActivityRow, workIsLive } from "../src/components/work-activity";

const work = {
  id: "turn",
  tools: [{ id: "tool", name: "Search", status: "Running" }],
  agents: [{ id: "agent", name: "Researcher", status: "Completed" }],
};
const text = (tree: ReturnType<typeof create>, value: string) =>
  tree.root.findAllByType(Text).filter((node) => node.props.children === value);

it("opens the quiet transcript trigger with an accessible summary", async () => {
  const open = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<WorkActivityRow work={work} onPress={open} />);
  });
  const button = tree.root.findByProps({
    accessibilityLabel: "View work, 1 tool · 1 sub-agent, Running",
  });
  expect(button.props.accessibilityRole).toBe("button");
  act(() => button.props.onPress());
  expect(open).toHaveBeenCalledTimes(1);
  act(() => tree.unmount());
});

it("derives live state only from live work statuses", () => {
  expect(workIsLive(work)).toBe(true);
  expect(workIsLive({ ...work, tools: [{ ...work.tools[0], status: "failed" }] })).toBe(false);
  expect(workIsLive({ ...work, tools: [{ ...work.tools[0], status: "unknown" }] })).toBe(false);
});

it("reflects failure and selection, without claiming unknown work completed", async () => {
  let tree!: ReturnType<typeof create>;
  const failed = { ...work, tools: [{ ...work.tools[0], status: "failed" }] };
  await act(async () => {
    tree = create(<WorkActivityRow work={failed} onPress={() => {}} selected />);
  });
  expect(
    tree.root.findByProps({ accessibilityLabel: "View work, 1 tool · 1 sub-agent, Failed" }).props
      .accessibilityState.expanded,
  ).toBe(true);
  act(() =>
    tree.update(
      <WorkActivityRow
        work={{ ...failed, tools: [{ ...failed.tools[0], status: "unknown" }] }}
        onPress={() => {}}
      />,
    ),
  );
  expect(
    tree.root.findByProps({ accessibilityLabel: "View work, 1 tool · 1 sub-agent" }),
  ).toBeTruthy();
  act(() => tree.unmount());
});

it("shows actual names and statuses, updates them, and closes", async () => {
  const close = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<WorkActivityDetails work={work} onClose={close} />);
  });
  for (const value of ["Tools", "Sub-agents", "Search", "Running", "Researcher", "Completed"]) {
    expect(text(tree, value)).toHaveLength(1);
  }
  act(() =>
    tree.update(
      <WorkActivityDetails
        work={{ ...work, tools: [{ ...work.tools[0], status: "Failed" }] }}
        onClose={close}
      />,
    ),
  );
  expect(text(tree, "Running")).toHaveLength(0);
  expect(text(tree, "Failed")).toHaveLength(1);
  act(() => tree.root.findByProps({ accessibilityLabel: "Close work activity" }).props.onPress());
  expect(close).toHaveBeenCalledTimes(1);
  act(() => tree.unmount());
});

it("reports empty sections and unavailable status without inventing data", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <WorkActivityDetails
        work={{ id: "turn", tools: [], agents: [{ id: "a", name: "", status: "" }] }}
        onClose={() => {}}
      />,
    );
  });
  expect(text(tree, "None")).toHaveLength(1);
  expect(text(tree, "Unnamed")).toHaveLength(1);
  expect(text(tree, "Status unavailable")).toHaveLength(1);
  act(() => tree.unmount());
});
