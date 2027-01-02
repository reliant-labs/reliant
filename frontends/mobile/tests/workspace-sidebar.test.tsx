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
  const runs = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <WorkspaceSidebar
        chats={[chat]}
        selected="one"
        open={open}
        onInbox={inbox}
        onRuns={runs}
        unreadCount={3}
      />,
    );
  });
  expect(tree.root.findAllByProps({ accessibilityLabel: "New chat" })).toHaveLength(0);
  expect(tree.root.findAllByProps({ accessibilityLabel: "Close sidebar" })).toHaveLength(0);
  expect(tree.root.findAllByProps({ accessibilityLabel: "Settings" })).toHaveLength(0);
  act(() => tree.root.findByProps({ accessibilityLabel: "Inbox, 3 unread" }).props.onPress());
  expect(inbox).toHaveBeenCalledTimes(1);
  act(() => tree.root.findByProps({ accessibilityLabel: "Runs" }).props.onPress());
  expect(runs).toHaveBeenCalledTimes(1);
  const row = tree.root.findAll(
    (node) => !!node.props.accessibilityState?.selected && typeof node.props.onPress === "function",
  )[0];
  act(() => row.props.onPress());
  expect(open).toHaveBeenCalledWith(chat);
  act(() => tree.unmount());
});

it("offers workspace creation only when supplied by the project scope", async () => {
  const onNewWorkspace = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<WorkspaceSidebar chats={[]} open={() => {}} />);
  });
  expect(tree.root.findAllByProps({ accessibilityLabel: "New workspace" })).toHaveLength(0);
  act(() =>
    tree.update(<WorkspaceSidebar chats={[]} open={() => {}} onNewWorkspace={onNewWorkspace} />),
  );
  act(() => tree.root.findByProps({ accessibilityLabel: "New workspace" }).props.onPress());
  expect(onNewWorkspace).toHaveBeenCalledTimes(1);
  act(() => tree.unmount());
});

it("orders the sidebar by creation time with stable id ties", async () => {
  const chats = [
    { id: "z", title: "Z", createdAt: "2026-01-01T00:00:00Z" },
    { id: "old", title: "Old", createdAt: "2025-01-01T00:00:00Z" },
    { id: "a", title: "A", createdAt: "2026-01-01T00:00:00Z" },
  ] as Chat[];
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<WorkspaceSidebar chats={chats} open={() => {}} />);
  });
  const labels = tree.root.findAllByType(Text).map((node) => node.props.children);
  expect(labels.filter((value) => ["A", "Z", "Old"].includes(value))).toEqual(["A", "Z", "Old"]);
  expect(chats.map((item) => item.id)).toEqual(["z", "old", "a"]);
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

const rowsOf = (tree: ReturnType<typeof create>) =>
  tree.root.findAll(
    (node) =>
      node.props.accessibilityRole === "button" &&
      typeof node.props.onPress === "function" &&
      !!node.props.accessibilityState &&
      "selected" in node.props.accessibilityState,
  );

it("opens a row's menu by holding it or by its accessibility action; a tap still opens it", async () => {
  const open = jest.fn();
  const onMenu = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<WorkspaceSidebar chats={[chat]} open={open} onMenu={onMenu} />);
  });
  const row = rowsOf(tree)[0];
  expect(row.props.accessibilityActions).toEqual([{ name: "menu", label: "Chat actions" }]);
  act(() => row.props.onPress());
  expect(open).toHaveBeenCalledWith(chat);
  expect(onMenu).not.toHaveBeenCalled();
  act(() => row.props.onLongPress());
  act(() => row.props.onAccessibilityAction({ nativeEvent: { actionName: "menu" } }));
  expect(onMenu.mock.calls.map(([of]) => of)).toEqual([chat, chat]);
  expect(open).toHaveBeenCalledTimes(1);
  await act(async () => tree.unmount());
});

it.each([
  ["a chat shared with the person", { ...chat, viewerAccess: true } as Chat, true],
  ["a list with no menu, as when read-only", chat, false],
])("offers no menu on %s", async (_name, shown, offered) => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <WorkspaceSidebar chats={[shown]} open={() => {}} onMenu={offered ? jest.fn() : undefined} />,
    );
  });
  const row = rowsOf(tree)[0];
  expect(row.props.onLongPress).toBeUndefined();
  expect(row.props.accessibilityActions).toBeUndefined();
  expect(row.props.onAccessibilityAction).toBeUndefined();
  await act(async () => tree.unmount());
});

it("offers the menu on search results", async () => {
  const onMenu = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <ChatSearch
        query="chat"
        onChange={() => {}}
        chats={[chat]}
        open={() => {}}
        onMenu={onMenu}
      />,
    );
  });
  act(() => rowsOf(tree)[0].props.onLongPress());
  expect(onMenu.mock.calls[0][0]).toBe(chat);
  await act(async () => tree.unmount());
});
