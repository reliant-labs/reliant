import { afterEach, expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { ScrollView, Text } from "react-native";
import { ActiveSpawnRoster, SpawnActivityRow } from "../src/components/spawn-activity";

afterEach(() => {
  jest.useRealTimers();
});

it("keeps a large roster collapsed and bounds its expanded list", () => {
  const agents = Array.from({ length: 40 }, (_, i) => ({
    id: `${i}`,
    name: `Agent ${i}`,
    status: "running",
  }));
  let tree!: ReturnType<typeof create>;
  act(() => {
    tree = create(<ActiveSpawnRoster agents={agents} active />);
  });
  expect(tree.root.findAllByType(SpawnActivityRow)).toHaveLength(0);
  const button = tree.root.findByProps({ accessibilityLabel: "Active agents" });
  expect(button.props.accessibilityState.expanded).toBe(false);
  act(() => button.props.onPress());
  expect(button.props.accessibilityState.expanded).toBe(true);
  expect(tree.root.findByType(ScrollView).props.style.maxHeight).toBe(144);
  expect(tree.root.findAllByType(SpawnActivityRow)).toHaveLength(40);
  act(() => button.props.onPress());
  expect(tree.root.findAllByType(SpawnActivityRow)).toHaveLength(0);
  act(() => tree.unmount());
});

it("shows a running child with elapsed time and freezes on terminal replay", () => {
  jest.useFakeTimers().setSystemTime(new Date("2026-01-01T00:01:10Z"));
  let tree!: ReturnType<typeof create>;
  act(() => {
    tree = create(
      <SpawnActivityRow
        active
        spawn={{ name: "Research", status: "running", startedAt: "2026-01-01T00:00:00Z" }}
      />,
    );
  });
  expect(
    tree.root.findAllByType(Text).map((node) => [node.props.children].flat().join("")),
  ).toContain("Running · 1:10");
  act(() =>
    tree.update(
      <SpawnActivityRow
        active
        spawn={{
          name: "Research",
          status: "completed",
          startedAt: "2026-01-01T00:00:00Z",
          completedAt: "2026-01-01T00:00:45Z",
        }}
      />,
    ),
  );
  expect(
    tree.root.findAllByType(Text).map((node) => [node.props.children].flat().join("")),
  ).toContain("completed · 0:45");
  act(() => tree.unmount());
});
