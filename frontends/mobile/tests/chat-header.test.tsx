import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { Platform, TextInput } from "react-native";
import { ChatHeader } from "../src/components/chat-header";
import { ChatSheet } from "../src/components/chat-sheet";
import {
  ChatState,
  WorkflowState,
  WorkflowStopReason,
  type Chat,
} from "../src/gen/reliant/v1/chat_pb";
import { chats, type openConversation } from "../src/lib/chats";

jest.mock("../src/lib/chats", () => ({ chats: { updateChat: jest.fn() } }));
jest.mock("../src/components/agent-runs", () => ({ AgentRuns: () => null }));
let mockDismiss: (() => void) | undefined;
let mockCloseLabel: string | undefined;
jest.mock("../src/components/chat-sheet", () => ({
  ChatSheet: ({
    visible,
    children,
    onDismiss,
    closeLabel,
  }: {
    visible: boolean;
    children: React.ReactNode;
    onDismiss?: () => void;
    closeLabel?: string;
  }) => {
    mockDismiss = onDismiss;
    mockCloseLabel = closeLabel;
    return visible ? children : null;
  },
}));
jest.mock("../src/components/native-icon", () => ({
  NativeIcon: () => null,
  NativeIconButton: ({ label, onPress }: { label: string; onPress: () => void }) => {
    const { Pressable } = jest.requireActual<typeof import("react-native")>("react-native");
    return <Pressable accessibilityLabel={label} onPress={onPress} />;
  },
}));

it("shows details in a sheet and offers no archive actions it was not given", () => {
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
  expect(tree.root.findAllByProps({ accessibilityLabel: "More options" })).toHaveLength(0);
  expect(tree.root.findByProps({ accessibilityLabel: "Share chat ID" })).toBeTruthy();
  expect(JSON.stringify(tree.toJSON())).not.toContain("Archive chat");
  expect(
    tree.root.findByProps({ accessibilityLabel: "Chat details" }).props.accessibilityState.expanded,
  ).toBe(true);
});

it("keeps agent runs accessible from the single details control", () => {
  let tree!: ReturnType<typeof create>;
  const session = { chatId: "1" } as ReturnType<typeof openConversation>;
  act(() => {
    tree = create(
      <ChatHeader
        chat={{ id: "1" } as Chat}
        title="Chat"
        session={session}
        onOpenThread={jest.fn()}
      />,
    );
  });
  act(() => {
    tree.root.findByProps({ accessibilityLabel: "Chat details" }).props.onPress();
  });
  expect(tree.root.findByProps({ accessibilityLabel: "Agent runs" })).toBeTruthy();
  act(() => {
    tree.root.findByProps({ accessibilityLabel: "Agent runs" }).props.onPress();
  });
  expect(tree.root.findAllByProps({ accessibilityLabel: "Agent runs" })).toHaveLength(0);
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
    tree.root.findByProps({ accessibilityLabel: "Chat details" }).props.onPress();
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
    tree.root.findByProps({ accessibilityLabel: "Chat details" }).props.onPress();
  });
  expect(JSON.stringify(tree.toJSON())).not.toContain("Rename chat");
});

const manage = (onPress: () => void) => [
  { label: "Archive chat", icon: "archivebox" as const, onPress },
];
const openDetails = async (element: React.ReactElement) => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(element);
  });
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Chat details" }).props.onPress(),
  );
  return tree;
};
const rows = (tree: ReturnType<typeof create>, label: string) =>
  tree.root.findAllByProps({ accessibilityLabel: label });

// iOS drops a modal or an alert presented while another is still closing.
it("runs an owner action on iOS only once the sheet has gone", async () => {
  const archive = jest.fn();
  const tree = await openDetails(
    <ChatHeader chat={{ id: "1" } as Chat} title="Chat" manage={manage(archive)} />,
  );
  await act(async () => rows(tree, "Archive chat")[0].props.onPress());
  expect(rows(tree, "Archive chat")).toHaveLength(0);
  expect(archive).not.toHaveBeenCalled();
  await act(async () => mockDismiss!());
  expect(archive).toHaveBeenCalledTimes(1);
  // A later dismissal of the sheet must not run it again.
  await act(async () => mockDismiss!());
  expect(archive).toHaveBeenCalledTimes(1);
  await act(async () => tree.unmount());
});

it("runs an owner action at once on Android, which reports no dismissal", async () => {
  jest.replaceProperty(Platform, "OS", "android");
  const archive = jest.fn();
  const tree = await openDetails(
    <ChatHeader chat={{ id: "1" } as Chat} title="Chat" manage={manage(archive)} />,
  );
  await act(async () => rows(tree, "Archive chat")[0].props.onPress());
  expect(archive).toHaveBeenCalledTimes(1);
  expect(rows(tree, "Archive chat")).toHaveLength(0);
  await act(async () => mockDismiss!());
  expect(archive).toHaveBeenCalledTimes(1);
  await act(async () => tree.unmount());
  jest.restoreAllMocks();
});

it.each([
  { viewerAccess: true, readOnly: false },
  { viewerAccess: false, readOnly: true },
])(
  "hides owner actions from viewers and read-only sessions",
  async ({ viewerAccess, readOnly }) => {
    const tree = await openDetails(
      <ChatHeader
        chat={{ id: "1", viewerAccess } as Chat}
        title="Chat"
        readOnly={readOnly}
        manage={manage(jest.fn())}
      />,
    );
    expect(rows(tree, "Share chat ID")).not.toHaveLength(0);
    expect(rows(tree, "Archive chat")).toHaveLength(0);
    await act(async () => tree.unmount());
  },
);

it("offers no rename for an archived chat", async () => {
  const tree = await openDetails(
    <ChatHeader
      chat={{ id: "1", state: ChatState.ARCHIVED } as Chat}
      title="Chat"
      onRenamed={jest.fn()}
    />,
  );
  expect(rows(tree, "Rename chat")).toHaveLength(0);
  await act(async () => tree.unmount());
});

// Closing the form throws away what was typed.
it("closes the rename form with Cancel and the details with Done", async () => {
  const tree = await openDetails(
    <ChatHeader chat={{ id: "1" } as Chat} title="Chat" onRenamed={jest.fn()} />,
  );
  expect(mockCloseLabel).toBe("Done");
  await act(async () => rows(tree, "Rename chat")[0].props.onPress());
  expect(mockCloseLabel).toBe("Cancel");
  await act(async () => tree.unmount());
});

it("compacts from the context figure once the sheet has closed", () => {
  const onCompact = jest.fn();
  let tree!: ReturnType<typeof create>;
  const render = (used: number, props: object = {}) => (
    <ChatHeader
      chat={{ id: "1" } as Chat}
      title="Chat"
      contextUsage={{ used, limit: 100000 }}
      onCompact={onCompact}
      {...props}
    />
  );
  act(() => {
    tree = create(render(12000));
  });
  act(() => {
    tree.root.findByProps({ accessibilityLabel: "Chat details" }).props.onPress();
  });
  const rows = () => tree.root.findAllByProps({ accessibilityLabel: "Compact context" });
  expect(JSON.stringify(tree.toJSON())).toContain("continues from a summary");
  for (const hidden of [
    render(0),
    render(12000, { readOnly: true }),
    render(12000, { chat: { id: "1", viewerAccess: true } as Chat }),
    render(12000, { contextUsage: null }),
    render(12000, { onCompact: undefined }),
  ]) {
    act(() => tree.update(hidden));
    expect(rows()).toHaveLength(0);
  }
  act(() => tree.update(render(12000)));
  act(() => rows()[0].props.onPress());
  expect(rows()).toHaveLength(0);
  expect(onCompact).not.toHaveBeenCalled();
  act(() => tree.root.findByType(ChatSheet).props.onDismiss());
  expect(onCompact).toHaveBeenCalledTimes(1);
});
