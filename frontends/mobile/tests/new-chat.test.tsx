import { expect, it, jest } from "@jest/globals";
import { createRef } from "react";
import { Alert, TextInput } from "react-native";
import { act, create } from "react-test-renderer";
import { NewChat, type NewChatHandle } from "../src/components/new-chat";

const mockUploads = {
  attachments: [] as unknown[],
  attachmentIds: [] as string[],
  discard: jest.fn(),
  retain: jest.fn(),
  clear: jest.fn(),
};
const mockStart = jest.fn<() => Promise<never>>();

jest.mock("react-native-safe-area-context", () => ({
  SafeAreaProvider: ({ children }: { children: React.ReactNode }) => children,
  useSafeAreaInsets: () => ({ top: 20, bottom: 10, left: 0, right: 0 }),
}));
jest.mock("expo-status-bar", () => ({ useVerticalBarEdgeIOS: () => null }));

jest.mock("@tanstack/react-query", () => ({
  useQuery: ({ queryKey }: { queryKey: string[] }) => ({
    data:
      queryKey[0] === "projects"
        ? {
            projects: [
              { id: "p", name: "Project", orgId: "o", noCheckout: true },
              { id: "q", name: "Other", orgId: "o", noCheckout: true },
            ],
          }
        : { workflows: [{ name: "helper", title: "Helper" }], worktrees: [], models: [] },
    isSuccess: true,
  }),
}));
jest.mock("../src/lib/chats", () => ({
  catalog: {},
  chats: { startChat: (...args: unknown[]) => mockStart(...(args as [])) },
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
  useAttachments: () => mockUploads,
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
  const sheet = tree.root.findByProps({ transparent: true });
  expect(sheet.props.visible).toBe(false);
  await act(async () => {
    tree.root.findByProps({ accessibilityLabel: "Choose a project, required" }).props.onPress();
  });
  expect(sheet.props.visible).toBe(true);
  await act(async () => {
    tree.root.findAllByProps({ accessibilityRole: "radio" })[0].props.onPress();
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

it("switches an explicit destination without losing text and clears it for All", async () => {
  const ref = createRef<NewChatHandle>();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat ref={ref} onStart={jest.fn()} initialProjectId="p" />);
  });
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("A draft"));
  await act(async () =>
    tree.root
      .findByProps({
        accessibilityLabel:
          "Change chat context, Project, No machine, Default agent, Default model",
      })
      .props.onPress(),
  );
  const agentSetting = tree.root.findAll(
    (node) =>
      node.props.accessibilityRole === "button" &&
      node.findAllByProps({ children: "Agent" }).length > 0,
  )[0];
  await act(async () => agentSetting.props.onPress());
  const helper = tree.root.findAll(
    (node) =>
      node.props.accessibilityRole === "radio" &&
      node.findAllByProps({ children: "Helper" }).length > 0,
  )[0];
  await act(async () => helper.props.onPress());
  expect(
    tree.root.findByProps({
      accessibilityLabel: "Change chat context, Project, No machine, Helper, Default model",
    }),
  ).toBeDefined();
  await act(async () => ref.current?.changeProject("q"));
  expect(tree.root.findByType(TextInput).props.value).toBe("A draft");
  expect(
    tree.root.findByProps({
      accessibilityLabel: "Change chat context, Other, No machine, Default agent, Default model",
    }),
  ).toBeDefined();
  await act(async () => ref.current?.changeProject(""));
  expect(
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.accessibilityState.disabled,
  ).toBe(true);
  expect(tree.root.findByType(TextInput).props.value).toBe("A draft");
  act(() => tree.unmount());
});

it("leaves the destination and sidebar callback unchanged when attachment discard is cancelled", async () => {
  const ref = createRef<NewChatHandle>();
  const accept = jest.fn();
  mockUploads.discard.mockClear();
  const alert = jest.spyOn(Alert, "alert").mockImplementation(() => {});
  mockUploads.attachments = [{}];
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat ref={ref} onStart={jest.fn()} initialProjectId="p" />);
  });
  await act(async () => ref.current?.changeProject("q", accept));
  expect(alert).toHaveBeenCalled();
  expect(accept).not.toHaveBeenCalled();
  expect(mockUploads.discard).not.toHaveBeenCalled();
  expect(
    tree.root.findByProps({
      accessibilityLabel: "Change chat context, Project, No machine, Default agent, Default model",
    }),
  ).toBeDefined();
  mockUploads.attachments = [];
  alert.mockRestore();
  act(() => tree.unmount());
});

it("refuses destination changes while a start is pending", async () => {
  const ref = createRef<NewChatHandle>();
  const accept = jest.fn();
  mockStart.mockImplementation(() => new Promise(() => {}));
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat ref={ref} onStart={jest.fn()} initialProjectId="p" />);
  });
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("draft"));
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.onPress(),
  );
  await act(async () => ref.current?.changeProject("q", accept));
  expect(accept).not.toHaveBeenCalled();
  expect(
    tree.root.findByProps({
      accessibilityLabel: "Change chat context, Project, No machine, Default agent, Default model",
    }),
  ).toBeDefined();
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
