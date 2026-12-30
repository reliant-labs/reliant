import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { ChatHeader } from "../src/components/chat-header";
import type { Chat } from "../src/gen/reliant/v1/chat_pb";

jest.mock("../src/components/native-icon", () => ({
  NativeIcon: () => null,
  NativeIconButton: ({ label, onPress }: { label: string; onPress: () => void }) => {
    const { Pressable } = jest.requireActual<typeof import("react-native")>("react-native");
    return <Pressable accessibilityLabel={label} onPress={onPress} />;
  },
}));

it("shows only supplied details and keeps the menu free of unsupported mutations", () => {
  const chat = { id: "chat-1", workflowName: "Review", worktree: { name: "feature" } } as Chat;
  let tree!: ReturnType<typeof create>;
  act(() => {
    tree = create(<ChatHeader chat={chat} title="A conversation" projectName="Reliant" />);
  });
  act(() => {
    tree.root.findByProps({ accessibilityLabel: "Chat details" }).props.onPress();
  });
  expect(JSON.stringify(tree.toJSON())).toContain("feature");
  expect(JSON.stringify(tree.toJSON())).toContain("Review");
  expect(JSON.stringify(tree.toJSON())).not.toContain("Machine");
  act(() => {
    tree.root.findByProps({ accessibilityLabel: "More options" }).props.onPress();
  });
  expect(JSON.stringify(tree.toJSON())).not.toContain("Archive chat");
  expect(
    tree.root.findByProps({ accessibilityLabel: "Chat details" }).props.accessibilityState.expanded,
  ).toBe(false);
});
