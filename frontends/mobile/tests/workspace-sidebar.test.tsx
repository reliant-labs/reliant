import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { Text, TextInput } from "react-native";
import type { Chat } from "../src/gen/reliant/v1/chat_pb";
import { WorkspaceSidebar } from "../src/components/workspace-sidebar";
import { ChatSearch } from "../src/components/chat-search";

const chat = { id: "one", title: "A chat" } as Chat;
const text = (tree: ReturnType<typeof create>, value: string) =>
  tree.root.findAllByType(Text).filter((node) => node.props.children === value);

it("exposes only permitted sidebar actions and opens a selected chat", async () => {
  const open = jest.fn();
  const inbox = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <WorkspaceSidebar
        chats={[chat]}
        selected="one"
        open={open}
        onInbox={inbox}
        unreadCount={3}
      />,
    );
  });
  expect(tree.root.findAllByProps({ accessibilityLabel: "New chat" })).toHaveLength(0);
  expect(tree.root.findAllByProps({ accessibilityLabel: "Close sidebar" })).toHaveLength(0);
  expect(tree.root.findAllByProps({ accessibilityLabel: "Settings" })).toHaveLength(0);
  act(() => tree.root.findByProps({ accessibilityLabel: "Inbox, 3 unread" }).props.onPress());
  expect(inbox).toHaveBeenCalledTimes(1);
  const row = tree.root.findAll(
    (node) => !!node.props.accessibilityState?.selected && typeof node.props.onPress === "function",
  )[0];
  act(() => row.props.onPress());
  expect(open).toHaveBeenCalledWith(chat);
  act(() => tree.unmount());
});

it("search uses parent results and reports loading, errors and empty states", async () => {
  const change = jest.fn();
  const cancel = jest.fn();
  const retry = jest.fn();
  const open = jest.fn();
  let tree!: ReturnType<typeof create>;
  const render = (props: { loading?: boolean; failed?: boolean; chats: Chat[]; query: string }) => (
    <ChatSearch {...props} onChange={change} onCancel={cancel} onRetry={retry} open={open} />
  );
  await act(async () => {
    tree = create(render({ chats: [chat], query: "server query" }));
  });
  const input = tree.root.findByType(TextInput);
  expect(input.props.autoFocus).toBe(true);
  act(() => input.props.onChangeText("next"));
  expect(change).toHaveBeenCalledWith("next");
  expect(text(tree, "A chat")).toHaveLength(1);
  act(() => tree.update(render({ chats: [], query: "x", loading: true })));
  expect(text(tree, "Searching chats…")).toHaveLength(1);
  act(() => tree.update(render({ chats: [], query: "x", failed: true })));
  expect(text(tree, "Search unavailable")).toHaveLength(1);
  act(() =>
    tree.root
      .findAll(
        (node) =>
          typeof node.props.onPress === "function" &&
          node.findAllByType(Text).some((child) => child.props.children === "Retry"),
      )[0]
      .props.onPress(),
  );
  expect(retry).toHaveBeenCalledTimes(1);
  act(() => tree.update(render({ chats: [], query: "x" })));
  expect(text(tree, "No matching chats")).toHaveLength(1);
  act(() =>
    tree.root
      .findAll(
        (node) =>
          typeof node.props.onPress === "function" &&
          node.findAllByType(Text).some((child) => child.props.children === "Cancel"),
      )[0]
      .props.onPress(),
  );
  expect(cancel).toHaveBeenCalledTimes(1);
  act(() => tree.unmount());
});
