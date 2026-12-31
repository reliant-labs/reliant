import { expect, it } from "@jest/globals";
import type { ChatState } from "@reliantlabs/sdk/client";
import { act, create } from "react-test-renderer";
import { Text } from "react-native";
import { ActiveSpawnRoster } from "../src/components/spawn-activity";
import { activeSpawns } from "../src/lib/spawn-activity";

it.each([
  ["V2_CallLLM", "Thinking"],
  ["V2_ExecuteTools", "Running tools"],
  ["V2_Compact", "Summarizing conversation"],
  ["NewActivity", "Thinking"],
  ["constructor", "Thinking"],
  [undefined, "Running"],
  ["", "Running"],
])("renders thread activity %s as %s in the roster", (activity, label) => {
  const threads = [
    {
      chat_id: "chat",
      thread: "child",
      origin: "spawn",
      title: "Research",
      status: "running",
      current_activity: activity,
    },
  ] as ChatState["threads"];
  const agents = activeSpawns({ chatId: "chat", threads, workflowStatus: {} });
  expect(agents[0].activity).toBe(label);
  let tree!: ReturnType<typeof create>;
  act(() => {
    tree = create(<ActiveSpawnRoster agents={agents} active />);
  });
  act(() => tree.root.findByProps({ accessibilityLabel: "Active agents" }).props.onPress());
  expect(tree.root.findByProps({ accessibilityLabel: `Research, ${label}` })).toBeTruthy();
  expect(
    tree.root.findAllByType(Text).map((node) => [node.props.children].flat().join("")),
  ).toContain(label);
  act(() => tree.unmount());
});
