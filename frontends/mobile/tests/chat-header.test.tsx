import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { TextInput } from "react-native";
import { ChatHeader } from "../src/components/chat-header";
import { WorkflowState, WorkflowStopReason, type Chat } from "../src/gen/reliant/v1/chat_pb";
import { chats } from "../src/lib/chats";

jest.mock("../src/lib/chats", () => ({ chats: { updateChat: jest.fn() } }));
jest.mock("../src/components/chat-sheet", () => ({
  ChatSheet: ({ visible, children }: { visible: boolean; children: React.ReactNode }) =>
    visible ? children : null,
}));
jest.mock("../src/components/native-icon", () => ({
  NativeIcon: () => null,
  NativeIconButton: ({ label, onPress }: { label: string; onPress: () => void }) => {
    const { Pressable } = jest.requireActual<typeof import("react-native")>("react-native");
    return <Pressable accessibilityLabel={label} onPress={onPress} />;
  },
}));

it("shows details in a sheet and avoids unsupported archive actions", () => {
  const chat = { id: "chat-1", workflowName: "Review", worktree: { name: "feature" } } as Chat;
  let tree!: ReturnType<typeof create>;
  act(() => {
    tree = create(<ChatHeader chat={chat} title="A conversation" projectName="Reliant" />);
  });
  act(() => {
    tree.root.findByProps({ accessibilityLabel: "Chat details" }).props.onPress();
  });
  expect(JSON.stringify(tree.toJSON())).toContain("Workflow: ");
  expect(JSON.stringify(tree.toJSON())).toContain("Review");
  act(() => {
    tree.root.findByProps({ accessibilityLabel: "More options" }).props.onPress();
  });
  expect(JSON.stringify(tree.toJSON())).not.toContain("Archive chat");
  expect(
    tree.root.findByProps({ accessibilityLabel: "Chat details" }).props.accessibilityState.expanded,
  ).toBe(true);
});

it("shows verified workflow status and context, without invented values", () => {
  let tree!: ReturnType<typeof create>;
  const chat = {
    id: "1",
    workflowName: "Review",
    workflowState: WorkflowState.ACTIVE,
    workflowStopReason: WorkflowStopReason.UNSPECIFIED,
  } as Chat;
  act(() => {
    tree = create(
      <ChatHeader chat={chat} title="Chat" contextUsage={{ used: 12000, limit: 100000 }} />,
    );
  });
  act(() => {
    tree.root.findByProps({ accessibilityLabel: "Chat details" }).props.onPress();
  });
  const output = JSON.stringify(tree.toJSON());
  expect(output).toContain("Running");
  expect(output).toContain("12.0k / 100.0k · 12%");
  expect(output).not.toContain("Machine:");
  expect(output).not.toContain("Compact");
});

it("renames only the title and updates the selected chat", async () => {
  const chat = { id: "chat-1", title: "Old", viewerAccess: false } as Chat;
  const updated = { ...chat, title: "New" };
  jest.mocked(chats.updateChat).mockResolvedValueOnce({ chat: updated } as never);
  const onRenamed = jest.fn();
  let tree!: ReturnType<typeof create>;
  act(() => {
    tree = create(<ChatHeader chat={chat} title="Old" onRenamed={onRenamed} />);
  });
  act(() => {
    tree.root.findByProps({ accessibilityLabel: "More options" }).props.onPress();
  });
  act(() => {
    tree.root.findByProps({ accessibilityLabel: "Rename chat" }).props.onPress();
  });
  act(() => {
    tree.root.findByType(TextInput).props.onChangeText(" New ");
  });
  await act(async () => {
    tree.root.findByProps({ accessibilityLabel: "Save chat title" }).props.onPress();
  });
  expect(chats.updateChat).toHaveBeenCalledWith({ chatId: "chat-1", title: "New" });
  expect(onRenamed).toHaveBeenCalledWith(updated);
});

it.each([
  { viewerAccess: true, readOnly: false },
  { viewerAccess: false, readOnly: true },
])("hides rename from viewers and read-only sessions", ({ viewerAccess, readOnly }) => {
  let tree!: ReturnType<typeof create>;
  act(() => {
    tree = create(
      <ChatHeader
        chat={{ id: "1", viewerAccess } as Chat}
        title="Chat"
        readOnly={readOnly}
        onRenamed={jest.fn()}
      />,
    );
  });
  act(() => {
    tree.root.findByProps({ accessibilityLabel: "More options" }).props.onPress();
  });
  expect(JSON.stringify(tree.toJSON())).not.toContain("Rename chat");
});
