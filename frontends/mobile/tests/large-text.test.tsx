import { beforeEach, expect, it, jest } from "@jest/globals";
import { useEffect, useState } from "react";
import { ScrollView, StyleSheet, Text, TextInput, View } from "react-native";
import { act, create } from "react-test-renderer";
import { ChatHeader } from "../src/components/chat-header";
import { ChatNoticeBar } from "../src/components/chat-notice-bar";
import { ChatSheet } from "../src/components/chat-sheet";
import { ComposerOptions } from "../src/components/composer-options";
import type { Chat } from "../src/gen/reliant/v1/chat_pb";

// The Duo's folded cover.
let mockFontScale = 1;
jest.mock("react-native/Libraries/Utilities/useWindowDimensions", () => ({
  __esModule: true,
  default: () => ({ width: 466, height: 678, scale: 3, fontScale: mockFontScale }),
}));
jest.mock("react-native-safe-area-context", () => ({
  SafeAreaProvider: ({ children }: { children: React.ReactNode }) => children,
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
}));
jest.mock("@tanstack/react-query", () => ({ useQuery: () => ({}) }));
jest.mock("../src/lib/chats", () => ({ chats: {}, workflows: {}, catalog: {}, presets: {} }));
jest.mock("../src/components/agent-runs", () => ({ AgentRuns: () => null }));
jest.mock("../src/components/native-icon", () => ({
  NativeIcon: () => null,
  NativeIconButton: () => null,
}));

beforeEach(() => {
  mockFontScale = 1;
});

// Android's "Largest" is a float just under 1.3; iOS's largest standard is 1.353.
const LARGE = [1.2999999523162842, 1.353, 3.1];
const DEFAULTISH = [0.85, 1, 1.15, 1.235];

it("wraps the chat title to two lines only at large text sizes", async () => {
  const header = <ChatHeader chat={{ id: "1" } as Chat} title="A long conversation title" />;
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(header);
  });
  const lines = () =>
    tree.root.findAllByType(Text).find((node) => node.props.accessibilityRole === "header")!.props
      .numberOfLines;
  for (const [scales, expected] of [
    [DEFAULTISH, 1],
    [LARGE, 2],
  ] as const) {
    for (const scale of scales) {
      mockFontScale = scale;
      // A new element, so the memoized tree reads the scale again.
      await act(async () =>
        tree.update(<ChatHeader chat={{ id: "1" } as Chat} title="A long conversation title" />),
      );
      expect([scale, lines()]).toEqual([scale, expected]);
    }
  }
  await act(async () => tree.unmount());
});

const mounted = jest.fn();
function Field() {
  const [draft, setDraft] = useState("");
  useEffect(() => {
    mounted();
  }, []);
  return <TextInput value={draft} onChangeText={setDraft} />;
}
const composer = () => (
  <ComposerOptions
    chat={{ id: "1" } as Chat}
    disabled={false}
    selected={null}
    params={{}}
    selectedPresets={{}}
    onOptionsChange={() => {}}
    onSelect={() => {}}
    onAddPhotos={() => {}}
  >
    <Field />
  </ComposerOptions>
);

it("gives the message field its own line at large text, without remounting it", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(composer());
  });
  const options = () =>
    tree.root.findAll((node) => node.props.accessibilityLabel === "Chat options")[0]!;
  const row = () =>
    StyleSheet.flatten(
      tree.root.findAll(
        (node) => node.type === View && node.findAllByType(TextInput).length > 0,
      )[0]!.props.style,
    );
  const plus = () => StyleSheet.flatten(options().props.style);
  const usualRow = { flexDirection: "row", alignItems: "flex-end", gap: 2 };
  const usualPlus = {
    minWidth: 44,
    minHeight: 44,
    alignItems: "center",
    justifyContent: "center",
  };
  expect(row()).toEqual(usualRow);
  expect(plus()).toEqual(usualPlus);
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("unsent draft"));

  mockFontScale = 3.1;
  await act(async () => tree.update(composer()));
  expect(row()).toEqual({ ...usualRow, flexWrap: "wrap", justifyContent: "flex-end" });
  // Out of the field's line and onto the buttons', still a full touch target.
  expect(plus()).toEqual({ ...usualPlus, position: "absolute", start: 0, bottom: 0 });
  expect(tree.root.findByType(TextInput).props.value).toBe("unsent draft");

  mockFontScale = 1;
  await act(async () => tree.update(composer()));
  expect(row()).toEqual(usualRow);
  expect(tree.root.findByType(TextInput).props.value).toBe("unsent draft");
  expect(mounted).toHaveBeenCalledTimes(1);
  await act(async () => tree.unmount());
});

it("puts the notice's button under its message at large text, beside it otherwise", async () => {
  const notice = { message: "Chat archived", action: { label: "Undo", onPress: () => {} } };
  const bar = () => <ChatNoticeBar notice={notice} onDismiss={() => {}} />;
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(bar());
  });
  const direction = () =>
    StyleSheet.flatten(tree.root.findAllByType(View)[0].props.style).flexDirection;
  // A message that shares a row takes the width left over, and wraps in it.
  const takesRow = () =>
    StyleSheet.flatten(
      tree.root.findAllByType(Text).find((node) => node.props.children === "Chat archived")!.props
        .style,
    ).flex === 1;
  for (const [scales, expected] of [
    [DEFAULTISH, ["row", true]],
    [LARGE, ["column", false]],
  ] as const) {
    for (const scale of scales) {
      mockFontScale = scale;
      await act(async () => tree.update(bar()));
      expect([scale, direction(), takesRow()]).toEqual([scale, ...expected]);
    }
  }
  await act(async () => tree.unmount());
});

it.each([true, false])(
  "moves a sheet's title out of the button row at large text (scrolling content: %s)",
  async (scroll) => {
    const sheet = () => (
      <ChatSheet visible onClose={() => {}} title="A very long chat title" scroll={scroll}>
        <Text>Content</Text>
      </ChatSheet>
    );
    let tree!: ReturnType<typeof create>;
    await act(async () => {
      tree = create(sheet());
    });
    const headings = () =>
      tree.root.findAllByType(Text).filter((node) => node.props.accessibilityRole === "header");
    const inScroll = () =>
      tree.root
        .findAllByType(ScrollView)
        .flatMap((node) => node.findAllByType(Text))
        .filter((node) => node.props.accessibilityRole === "header").length;
    // Whether the title shares its row with the close button.
    const besideDone = () =>
      headings()[0].parent!.parent!.findAllByProps({ accessibilityLabel: "Done" }).length > 0;
    expect([headings().length, inScroll(), besideDone()]).toEqual([1, 0, true]);
    expect(headings()[0].props.numberOfLines).toBeUndefined();
    mockFontScale = 2;
    await act(async () => tree.update(sheet()));
    // Pinned where nothing scrolls, so there it is held to two lines.
    expect([headings().length, inScroll()]).toEqual([1, scroll ? 1 : 0]);
    expect(headings()[0].props.numberOfLines).toBe(scroll ? undefined : 2);
    expect(headings()[0].props.children).toBe("A very long chat title");
    await act(async () => tree.unmount());
  },
);
