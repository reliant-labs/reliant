import { expect, it, jest } from "@jest/globals";
import { TextInput } from "react-native";
import { act, create } from "react-test-renderer";
import { NewChat } from "../src/components/new-chat";

jest.mock("@tanstack/react-query", () => ({
  useQuery: ({ queryKey }: { queryKey: string[] }) => ({
    data:
      queryKey[0] === "projects"
        ? { projects: [{ id: "p", name: "Project", orgId: "o", noCheckout: true }] }
        : { workflows: [], worktrees: [], models: [] },
    isSuccess: true,
  }),
}));
jest.mock("../src/lib/chats", () => ({
  catalog: {},
  chats: {},
  projects: {},
  workflows: {},
  worktrees: {},
}));
jest.mock("../src/lib/theme", () => ({
  usePalette: () => ({
    ink: "black",
    quiet: "gray",
    border: "gray",
    background: "white",
    surface: "white",
    action: "blue",
  }),
}));
jest.mock("../src/lib/use-attachments", () => ({
  useAttachments: () => ({ attachments: [], attachmentIds: [], discard: jest.fn() }),
}));
jest.mock("../src/components/attachment-controls", () => ({
  AttachmentControls: () => null,
  useAttachmentPicker: () => jest.fn(),
}));
jest.mock("../src/components/native-icon", () => {
  const { Pressable } = jest.requireActual<typeof import("react-native")>("react-native");
  return {
    NativeIcon: () => null,
    NativeIconButton: ({
      label,
      onPress,
      disabled,
    }: {
      label: string;
      onPress: () => void;
      disabled: boolean;
    }) => (
      <Pressable accessibilityLabel={label} accessibilityState={{ disabled }} onPress={onPress} />
    ),
  };
});

it("requires a project and edits context in a sheet", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat onStart={jest.fn()} />);
  });
  expect(
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.accessibilityState.disabled,
  ).toBe(true);
  const sheet = tree.root.findByProps({ presentationStyle: "pageSheet" });
  expect(sheet.props.visible).toBe(false);
  await act(async () => {
    tree.root.findByProps({ accessibilityLabel: "Choose a project, required" }).props.onPress();
  });
  expect(sheet.props.visible).toBe(true);
  await act(async () => {
    tree.root.findByProps({ accessibilityRole: "radio" }).props.onPress();
  });
  expect(
    tree.root.findAll(
      (node) =>
        typeof node.props.accessibilityLabel === "string" &&
        node.props.accessibilityLabel.startsWith("Change chat context, Project"),
    ).length,
  ).toBeGreaterThan(0);
  await act(async () => {
    tree.root.findByProps({ accessibilityLabel: "Done" }).props.onPress();
  });
  expect(sheet.props.visible).toBe(false);
  act(() => tree.unmount());
});

it("keeps the draft and initial project when context is opened and the prop changes", async () => {
  let tree!: ReturnType<typeof create>;
  const onStart = jest.fn();
  await act(async () => {
    tree = create(<NewChat onStart={onStart} initialProjectId="p" />);
  });
  const input = tree.root.findByType(TextInput);
  await act(async () => input.props.onChangeText("A draft"));
  const context = () =>
    tree.root.findByProps({
      accessibilityLabel: "Change chat context, Project, No machine, Default agent, Default model",
    });
  await act(async () => context().props.onPress());
  await act(async () => tree.root.findByProps({ accessibilityLabel: "Done" }).props.onPress());
  await act(async () => tree.update(<NewChat onStart={onStart} initialProjectId="other" />));
  expect(tree.root.findByType(TextInput).props.value).toBe("A draft");
  expect(context()).toBeDefined();
  expect(
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.accessibilityState.disabled,
  ).toBe(false);
  act(() => tree.unmount());
});
