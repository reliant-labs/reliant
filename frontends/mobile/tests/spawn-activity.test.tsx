import { afterEach, expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { Text } from "react-native";
import { SpawnActivityRow } from "../src/components/spawn-activity";

afterEach(() => {
  jest.useRealTimers();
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
  expect(tree.root.findAllByType(Text).map((node) => [node.props.children].flat().join(""))).toContain(
    "Running · 1:10",
  );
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
  expect(tree.root.findAllByType(Text).map((node) => [node.props.children].flat().join(""))).toContain(
    "completed · 0:45",
  );
  act(() => tree.unmount());
});
