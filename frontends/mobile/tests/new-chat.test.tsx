import { beforeEach, expect, it, jest } from "@jest/globals";
import { createRef } from "react";
import { Alert, Image, Modal, TextInput } from "react-native";
import { act, create } from "react-test-renderer";
import { NewChat, type NewChatHandle } from "../src/components/new-chat";
import { MessageRole } from "../src/gen/reliant/v1/chat_pb";

const mockProjects = [
  { id: "p", name: "Project", orgId: "o", noCheckout: true },
  { id: "q", name: "Other", orgId: "o", noCheckout: true },
  { id: "backing", name: "General chats", orgId: "o", systemGeneralChat: true },
];
let mockProjectRows = mockProjects;
const mockQuery = jest.fn<(key: unknown[], enabled?: boolean) => void>();
const mockUploadOrg = jest.fn<(orgId?: string) => void>();
const mockUploads = {
  attachments: [] as unknown[],
  attachmentIds: [] as string[],
  discard: jest.fn(),
  retain: jest.fn(),
  clear: jest.fn(),
};
const mockStart =
  jest.fn<(...args: unknown[]) => Promise<{ chat: { id: string; generalChat: boolean } }>>();
const mockUUID = jest.fn<() => string>();

beforeEach(() => {
  mockProjectRows = mockProjects;
  mockUploads.attachments = [];
  mockUploads.attachmentIds = [];
  mockStart.mockReset();
  mockQuery.mockClear();
  mockUUID.mockReset().mockReturnValueOnce("general-attempt").mockReturnValue("new-attempt");
});

jest.mock("expo-crypto", () => ({ randomUUID: () => mockUUID() }));
jest.mock("react-native-safe-area-context", () => ({
  SafeAreaProvider: ({ children }: { children: React.ReactNode }) => children,
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
}));
jest.mock("expo-status-bar", () => ({ useVerticalBarEdgeIOS: () => null }));

jest.mock("@tanstack/react-query", () => ({
  useQuery: ({ queryKey, enabled }: { queryKey: unknown[]; enabled?: boolean }) => {
    mockQuery(queryKey, enabled);
    return {
      data:
        queryKey[0] === "projects"
          ? { projects: mockProjectRows }
          : { workflows: [{ name: "helper", title: "Helper" }], worktrees: [], models: [] },
      isSuccess: true,
    };
  },
}));
jest.mock("../src/lib/chats", () => ({
  catalog: {},
  chats: { startChat: (...args: unknown[]) => mockStart(...args) },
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
  useAttachments: (orgId?: string) => {
    mockUploadOrg(orgId);
    return mockUploads;
  },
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

it("keeps the new-chat screen free of a logo and headline in either destination state", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat onStart={jest.fn()} />);
  });
  const assertNoHero = () => {
    expect(tree.root.findAllByType(Image)).toHaveLength(0);
    expect(tree.root.findAllByProps({ accessibilityRole: "header" })).toHaveLength(0);
  };
  assertNoHero();
  await act(async () => {
    tree.root.findByProps({ label: "Chat without a project" }).props.onPress();
  });
  assertNoHero();
  act(() => tree.unmount());
});

it("lets you choose a project and hides general chats' backing project", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat onStart={jest.fn()} />);
  });
  expect(
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.accessibilityState.disabled,
  ).toBe(true);
  const sheet = tree.root.findByType(Modal);
  expect(sheet.props.visible).toBe(false);
  await act(async () => {
    tree.root.findByProps({ accessibilityLabel: "Choose a project" }).props.onPress();
  });
  expect(sheet.props.visible).toBe(true);
  expect(tree.root.findAllByProps({ children: "General chats" })).toHaveLength(0);
  await act(async () => pressContext(tree, "radio", "Project"));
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

function pressContext(tree: ReturnType<typeof create>, role: "radio" | "button", label: string) {
  const [control] = tree.root.findAll(
    (node) =>
      node.props.accessibilityRole === role && node.findAllByProps({ children: label }).length > 0,
  );
  control.props.onPress();
}

it("starts a general chat without any available projects and reuses the retry ID", async () => {
  mockProjectRows = [];
  const chat = { id: "general-chat", generalChat: true };
  mockStart.mockRejectedValueOnce(new Error("Lost response")).mockResolvedValueOnce({ chat });
  const onStart = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat onStart={onStart} />);
  });
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("  Hello  "));
  await act(async () => {
    tree.root.findByProps({ label: "Chat without a project" }).props.onPress();
  });
  const send = () => tree.root.findByProps({ accessibilityLabel: "Start chat" });
  expect(send().props.accessibilityState.disabled).toBe(false);
  expect(mockQuery).toHaveBeenLastCalledWith(["chat-models", undefined], false);
  expect(mockQuery).toHaveBeenCalledWith(["chat-agents", null, "", undefined], false);
  await act(async () => send().props.onPress());
  expect(tree.root.findByType(TextInput).props.value).toBe("  Hello  ");
  expect(onStart).not.toHaveBeenCalled();
  await act(async () => send().props.onPress());
  const request = mockStart.mock.calls[0][0];
  expect(request).toEqual({
    generalChat: true,
    messages: [{ role: MessageRole.USER, content: "Hello" }],
    attachments: [],
    clientMessageId: expect.any(String),
  });
  expect(mockStart.mock.calls[1][0]).toEqual(request);
  expect(mockUUID).toHaveBeenCalledTimes(1);
  expect(onStart).toHaveBeenCalledWith(chat);
  act(() => tree.unmount());
});

it("starts a general chat and uploads in the selected organization", async () => {
  mockStart.mockResolvedValueOnce({ chat: { id: "general", generalChat: true } });
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat orgId="other-org" onStart={jest.fn()} />);
  });
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("Hello"));
  await act(async () => tree.root.findByProps({ label: "Chat without a project" }).props.onPress());
  expect(mockUploadOrg).toHaveBeenLastCalledWith("other-org");
  expect(mockQuery).toHaveBeenCalledWith(["chat-models", "other-org"], false);
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.onPress(),
  );
  expect(mockStart).toHaveBeenCalledWith(
    expect.objectContaining({ generalChat: true, orgId: "other-org" }),
    expect.anything(),
  );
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
  await act(async () => pressContext(tree, "button", "Agent"));
  await act(async () => pressContext(tree, "radio", "Helper"));
  expect(
    tree.root.findByProps({
      accessibilityLabel: "Change chat context, Project, No machine, Helper, Default model",
    }),
  ).toBeDefined();
  await act(async () => pressContext(tree, "button", "Project"));
  await act(async () => pressContext(tree, "radio", "Chat without a project"));
  expect(tree.root.findByType(TextInput).props.value).toBe("A draft");
  expect(
    tree.root.findByProps({ accessibilityLabel: "Change chat context, No project" }),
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
