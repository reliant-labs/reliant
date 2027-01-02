import { expect, it, jest } from "@jest/globals";
import { useState } from "react";
import { act, create } from "react-test-renderer";
import { ChatSheet } from "../src/components/chat-sheet";
import { ChatListOptions } from "../src/components/chat-list-options";
import type { RecentMachineMenu } from "../src/components/recent-machine-filter";
import type { DaemonInfo } from "../src/gen/reliant/v1/daemon_registry_pb";
import { WorkspaceSidebar } from "../src/components/workspace-sidebar";
import { Text } from "react-native";

jest.mock("../src/components/chat-sheet", () => ({
  ChatSheet: ({ visible, children }: { visible: boolean; children: React.ReactNode }) =>
    visible ? children : null,
}));

const controls = {
  view: { show: "all" as const, sort: "newest_first" as const, folded: [] },
  setShow: jest.fn(),
  setSort: jest.fn(),
  toggleFolded: jest.fn(),
};
const machines = [
  { daemonId: "a", name: "Laptop", hostname: "", daemonType: "" },
  { daemonId: "b", name: "Server", hostname: "", daemonType: "" },
] as DaemonInfo[];

it("selects, locks the last machine, offers only and restores all", async () => {
  function Fixture() {
    const [filter, setFilter] = useState<RecentMachineMenu["filter"]>(null);
    return (
      <ChatListOptions
        controls={controls}
        machineMenu={{ machines, filter, setFilter, includeNoMachine: true }}
      />
    );
  }
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Fixture />);
  });
  const press = (label: string) =>
    act(() => tree.root.findByProps({ accessibilityLabel: label }).props.onPress());
  press("Filter and sort chats. Showing all chats");
  expect(tree.root.findByType(ChatSheet).props.visible).toBe(true);
  press("Show only Laptop");
  expect(tree.root.findByProps({ accessibilityLabel: "Laptop" }).props.accessibilityState).toEqual({
    checked: true,
    disabled: true,
  });
  expect(
    tree.root.findByProps({ accessibilityLabel: "Server" }).props.accessibilityState.checked,
  ).toBe(false);
  press("Server");
  expect(
    tree.root.findByProps({
      accessibilityLabel: "Filter and sort chats. Showing 2 machines",
    }),
  ).toBeTruthy();
  press("No machine");
  expect(
    tree.root.findByProps({
      accessibilityLabel: "Filter and sort chats. Showing all chats",
    }),
  ).toBeTruthy();
  press("Show only No machine");
  press("All machines");
  act(() => tree.root.findByType(ChatSheet).props.onClose());
  expect(tree.root.findByType(ChatSheet).props.visible).toBe(false);
  act(() => tree.unmount());
});

it("distinguishes an empty filtered recent list", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <WorkspaceSidebar
        chats={[]}
        open={() => {}}
        machineMenu={{ machines, filter: ["a"], setFilter: jest.fn() }}
      />,
    );
  });
  expect(
    tree.root
      .findAllByType(Text)
      .some((node) => node.props.children === "No recent chats match this filter"),
  ).toBe(true);
  act(() => tree.unmount());
});

it("does not reopen the sheet when its safe menu is removed and restored", async () => {
  const menu: RecentMachineMenu = { machines, filter: null, setFilter: jest.fn() };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<ChatListOptions controls={controls} machineMenu={menu} />);
  });
  act(() =>
    tree.root
      .findByProps({ accessibilityLabel: "Filter and sort chats. Showing all chats" })
      .props.onPress(),
  );
  act(() => tree.update(<></>));
  act(() => tree.update(<ChatListOptions controls={controls} machineMenu={menu} />));
  expect(tree.root.findByType(ChatSheet).props.visible).toBe(false);
  act(() => tree.unmount());
});
