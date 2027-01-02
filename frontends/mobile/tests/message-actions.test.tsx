import { afterEach, beforeEach, describe, expect, it, jest } from "@jest/globals";
import * as Clipboard from "expo-clipboard";
import { AccessibilityInfo, ActionSheetIOS, Modal, Platform, Text } from "react-native";
import { act, create, type ReactTestRenderer } from "react-test-renderer";

import { useActionMenu, type MenuItem } from "../src/components/action-menu";
import { MessageActions } from "../src/components/message-actions";

jest.mock("expo-clipboard", () => ({ setStringAsync: jest.fn() }));
jest.mock("react-native-safe-area-context", () => ({
  SafeAreaProvider: ({ children }: { children: React.ReactNode }) => children,
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
}));

const copyString = jest.mocked(Clipboard.setStringAsync);
let sheet: jest.SpiedFunction<typeof ActionSheetIOS.showActionSheetWithOptions>;
let announce: jest.SpiedFunction<typeof AccessibilityInfo.announceForAccessibility>;
let tree: ReactTestRenderer;

const render = (element: React.ReactElement) =>
  act(async () => {
    tree = create(element);
  });
const said = () => tree.root.findAllByType(Text).map((node) => node.props.children);
const more = () => tree.root.findAllByProps({ accessibilityLabel: "Message actions" })[0];
const openMenu = async () => {
  await act(async () => more().props.onPress());
  return sheet.mock.calls.at(-1)![0];
};
const pick = async (label: string) => {
  const [options, choose] = sheet.mock.calls.at(-1)!;
  await act(async () => choose(options.options.indexOf(label)));
};

beforeEach(() => {
  copyString.mockResolvedValue(true);
  sheet = jest.spyOn(ActionSheetIOS, "showActionSheetWithOptions").mockImplementation(() => {});
  announce = jest.spyOn(AccessibilityInfo, "announceForAccessibility").mockImplementation(() => {});
});

afterEach(async () => {
  await act(async () => tree.unmount());
  jest.useRealTimers();
  jest.restoreAllMocks();
  copyString.mockReset();
});

describe("the line under a message", () => {
  it("copies the whole message, says so, and stops saying so", async () => {
    jest.useFakeTimers();
    await render(<MessageActions time="9:41" text={"First part\n\nSecond part"} />);
    expect(said()).toContain("9:41");
    expect((await openMenu()).options).toEqual(["Copy message", "Cancel"]);
    expect(copyString).not.toHaveBeenCalled();
    await pick("Copy message");
    expect(copyString).toHaveBeenCalledWith("First part\n\nSecond part");
    expect(said()).toContain("Copied");
    expect(announce).toHaveBeenCalledWith("Copied");
    await act(async () => void jest.advanceTimersByTime(2000));
    expect(said()).not.toContain("Copied");
  });

  it.each([
    ["refuses", () => copyString.mockResolvedValueOnce(false)],
    ["fails", () => copyString.mockRejectedValueOnce(new Error("no clipboard"))],
  ])("does not claim a copy when the clipboard %s", async (_name, arrange) => {
    arrange();
    await render(<MessageActions text="Words" />);
    await openMenu();
    await pick("Copy message");
    expect(said()).toContain("Couldn’t copy");
    expect(said()).not.toContain("Copied");
    expect(announce).toHaveBeenCalledWith("Couldn’t copy");
  });

  it("branches only when it may, and offers no copy without words", async () => {
    const branch = jest.fn();
    await render(<MessageActions text="" onBranch={branch} />);
    expect((await openMenu()).options).toEqual(["Branch from here", "Cancel"]);
    await pick("Branch from here");
    expect(branch).toHaveBeenCalledTimes(1);
  });

  it("shows a time alone with no button, and nothing with neither", async () => {
    await render(<MessageActions time="9:41" text="" />);
    expect(said()).toEqual(["9:41"]);
    expect(more()).toBeUndefined();
    await act(async () => tree.update(<MessageActions text="" />));
    expect(tree.toJSON()).toBeNull();
  });

  it("has a target of at least 44 points", async () => {
    await render(<MessageActions text="Words" />);
    const button = tree.root.find(
      (node) => node.props.accessibilityLabel === "Message actions" && !!node.props.hitSlop,
    );
    const style = button.props.style({ pressed: false });
    const size = Object.assign({}, ...[style].flat(2));
    expect(size.width + 2 * button.props.hitSlop).toBeGreaterThanOrEqual(44);
    expect(size.height + 2 * button.props.hitSlop).toBeGreaterThanOrEqual(44);
  });
});

describe("the action menu", () => {
  const run = jest.fn<(label: string) => void>();
  const items: MenuItem[] = [
    { label: "Keep", icon: "archivebox", onPress: () => run("Keep") },
    { label: "Delete", icon: "trash", danger: true, onPress: () => run("Delete") },
  ];
  let menu: ReturnType<typeof useActionMenu>;
  const report = (next: ReturnType<typeof useActionMenu>) => (menu = next);
  function Host() {
    const next = useActionMenu();
    report(next);
    return next.element;
  }
  afterEach(() => {
    run.mockReset();
  });

  it("uses the system's action sheet on iOS, with Cancel doing nothing", async () => {
    await render(<Host />);
    await act(async () => menu.show({ title: "A chat", items, anchor: 7 }));
    const [options, choose] = sheet.mock.calls.at(-1)!;
    expect(options).toMatchObject({
      title: "A chat",
      options: ["Keep", "Delete", "Cancel"],
      cancelButtonIndex: 2,
      destructiveButtonIndex: 1,
      anchor: 7,
    });
    await act(async () => choose(2));
    expect(run).not.toHaveBeenCalled();
    await act(async () => choose(1));
    expect(run.mock.calls).toEqual([["Delete"]]);
  });

  it("draws its own sheet elsewhere, which closes before the action runs", async () => {
    jest.replaceProperty(Platform, "OS", "android");
    await render(<Host />);
    await act(async () => menu.show({ items }));
    expect(sheet).not.toHaveBeenCalled();
    expect(tree.root.findAllByType(Modal)).toHaveLength(1);
    expect(said()).toEqual(expect.arrayContaining(["Actions", "Keep", "Delete"]));
    const row = tree.root.find(
      (node) =>
        node.props.accessibilityRole === "button" &&
        typeof node.props.onPress === "function" &&
        node.findAllByType(Text).some((text) => text.props.children === "Delete"),
    );
    await act(async () => row.props.onPress());
    expect(run.mock.calls).toEqual([["Delete"]]);
    expect(tree.root.findAllByType(Modal)).toHaveLength(0);
  });

  it("opens nothing for an empty menu", async () => {
    await render(<Host />);
    await act(async () => menu.show({ items: [] }));
    expect(sheet).not.toHaveBeenCalled();
    expect(tree.toJSON()).toBeNull();
  });
});
