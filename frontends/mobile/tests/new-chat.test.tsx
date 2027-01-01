import { beforeEach, expect, it, jest } from "@jest/globals";
import { create as createMessage, fromJson, toJson } from "@bufbuild/protobuf";
import { ValueSchema, type Value } from "@bufbuild/protobuf/wkt";
import { InputSchema } from "../src/gen/reliant/v1/workflow_v2_pb";
import { createRef } from "react";
import { Alert, Image, Modal, StyleSheet, Text, TextInput } from "react-native";
import { act, create } from "react-test-renderer";
import { NewChat, type NewChatHandle } from "../src/components/new-chat";
import { MessageRole } from "../src/gen/reliant/v1/chat_pb";
import { WorktreeStatus } from "../src/gen/reliant/v1/worktree_pb";

const mockProjects = [
  { id: "p", name: "Project", orgId: "o", noCheckout: true },
  { id: "q", name: "Other", orgId: "o", noCheckout: true },
  { id: "backing", name: "General chats", orgId: "o", systemGeneralChat: true },
];
let mockProjectRows = mockProjects;
let mockDefinition: unknown;
let mockDefinitionError: boolean;
const mockRefetch = jest.fn<(key: unknown[]) => void>();
let mockModels: { models: unknown[]; unavailableModels: unknown[] };
let mockModelsError: boolean;
let mockPreferences: { defaultWorkflow: string } | undefined;
let mockPreferencesError: boolean;
let mockWorkspacePages: { worktrees: unknown[] }[];
let mockHasNextPage: boolean;
let mockReadiness: { worktree?: unknown } | undefined;
let mockPageOptions: {
  queryFn: (args: { signal: AbortSignal; pageParam: string }) => Promise<unknown>;
  getNextPageParam: (page: { nextPageToken?: string }) => string | undefined;
};
const mockListWorktrees = jest.fn<(...args: unknown[]) => Promise<unknown>>();
const mockFetchNextPage = jest.fn();
const mockCreateWorkspace = jest.fn<() => Promise<{ worktree: unknown }>>();
const modeDefinition = () => ({
  workflow: {
    inputs: {
      execution: createMessage(InputSchema, {
        type: "enum",
        config: {
          case: "enumInput",
          value: {
            base: { ui: "toolbar" },
            enumValues: ["manual", "auto", "plan"],
            default: fromJson(ValueSchema, "auto"),
          },
        },
      }),
    },
  },
});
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
  mockDefinition = modeDefinition();
  mockDefinitionError = false;
  mockRefetch.mockReset();
  mockModels = { models: [], unavailableModels: [] };
  mockModelsError = false;
  mockPreferences = { defaultWorkflow: "" };
  mockPreferencesError = false;
  mockWorkspacePages = [{ worktrees: [] }];
  mockHasNextPage = false;
  mockReadiness = undefined;
  mockFetchNextPage.mockReset();
  mockCreateWorkspace.mockReset();
  mockListWorktrees.mockReset();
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
  useQueryClient: () => ({ invalidateQueries: jest.fn() }),
  useInfiniteQuery: (options: typeof mockPageOptions & { queryKey: unknown[] }) => {
    const { queryKey } = options;
    mockPageOptions = options;
    mockQuery(queryKey);
    return {
      data: { pages: mockWorkspacePages },
      isPending: false,
      isError: false,
      hasNextPage: mockHasNextPage,
      fetchNextPage: mockFetchNextPage,
    };
  },
  useQuery: ({ queryKey, enabled }: { queryKey: unknown[]; enabled?: boolean }) => {
    mockQuery(queryKey, enabled);
    return {
      data:
        queryKey[0] === "new-chat-workspace-ready"
          ? mockReadiness
          : queryKey[0] === "new-chat-preferences"
            ? mockPreferences
            : queryKey[0] === "projects"
              ? { projects: mockProjectRows }
              : queryKey[0] === "chat-models"
                ? mockModels
                : queryKey[0] === "new-chat-workflow"
                  ? enabled
                    ? mockDefinition
                    : undefined
                  : { workflows: [{ name: "helper", title: "Helper" }], worktrees: [], models: [] },
      isSuccess:
        queryKey[0] === "new-chat-workspace-ready"
          ? !!mockReadiness
          : queryKey[0] !== "chat-models" || !mockModelsError,
      isPending:
        queryKey[0] === "new-chat-preferences" && !mockPreferences && !mockPreferencesError,
      isError:
        (queryKey[0] === "chat-models" && mockModelsError) ||
        (queryKey[0] === "new-chat-preferences" && mockPreferencesError) ||
        (queryKey[0] === "new-chat-workflow" && enabled && mockDefinitionError),
      refetch: () => mockRefetch(queryKey),
    };
  },
}));
jest.mock("../src/lib/connect", () => ({ connectClient: () => ({ getPreferences: jest.fn() }) }));
jest.mock("../src/lib/chats", () => ({
  catalog: {},
  chats: { startChat: (...args: unknown[]) => mockStart(...args) },
  projects: {},
  workflows: {},
  worktrees: {
    createWorktree: () => mockCreateWorkspace(),
    listWorktrees: (...args: unknown[]) => mockListWorktrees(...args),
  },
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

async function openContext(tree: ReturnType<typeof create>) {
  await act(async () =>
    tree.root
      .findAllByProps({ accessibilityRole: "button" })
      .find(
        (node) =>
          typeof node.props.accessibilityLabel === "string" &&
          node.props.accessibilityLabel.startsWith("Change chat context"),
      )!
      .props.onPress(),
  );
}

it("retires a removed schema field and its stale callback without leaving a blank sheet", async () => {
  mockDefinition = {
    workflow: {
      inputs: {
        enabled: createMessage(InputSchema, {
          type: "boolean",
          config: { case: "booleanInput", value: {} },
        }),
      },
    },
  };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat initialProjectId="p" onStart={jest.fn()} />);
  });
  await openContext(tree);
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Workflow settings" }).props.onPress(),
  );
  const stale = tree.root.findByProps({ accessibilityLabel: "enabled: Off" }).props.onPress;
  await act(async () => stale());
  mockDefinition = { workflow: { inputs: {} } };
  await act(async () => tree.update(<NewChat initialProjectId="p" onStart={jest.fn()} />));
  expect(tree.root.findAllByProps({ accessibilityLabel: "Workflow settings" })).toHaveLength(0);
  expect(tree.root.findAllByProps({ children: "Chat context" }).length).toBeGreaterThan(0);
  await act(async () => stale());
  mockDefinition = {
    workflow: {
      inputs: {
        enabled: createMessage(InputSchema, {
          type: "boolean",
          config: { case: "booleanInput", value: {} },
        }),
      },
    },
  };
  await act(async () => tree.update(<NewChat initialProjectId="p" onStart={jest.fn()} />));
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "First message" }).props.onChangeText("draft"),
  );
  mockStart.mockResolvedValueOnce({ chat: { id: "c", generalChat: false } });
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.onPress(),
  );
  expect(mockStart.mock.calls[0][0]).toEqual(
    expect.objectContaining({ workflowParams: undefined }),
  );
  act(() => tree.unmount());
});

it("reopens editable surviving settings after a partial schema refresh", async () => {
  mockDefinition = scalarDefinition();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat initialProjectId="p" onStart={jest.fn()} />);
  });
  await openContext(tree);
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Workflow settings" }).props.onPress(),
  );
  const stale = tree.root.findByProps({ accessibilityLabel: "note" }).props.onChangeText;
  mockDefinition = {
    workflow: {
      inputs: {
        note: createMessage(InputSchema, {
          type: "string",
          config: { case: "stringInput", value: {} },
        }),
      },
    },
  };
  await act(async () => tree.update(<NewChat initialProjectId="p" onStart={jest.fn()} />));
  expect(tree.root.findAllByProps({ children: "Chat context" }).length).toBeGreaterThan(0);
  await act(async () => stale("stale"));
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Workflow settings" }).props.onPress(),
  );
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "note" }).props.onChangeText("fresh"),
  );
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Apply note" }).props.onPress(),
  );
  await act(async () => tree.root.findByProps({ accessibilityLabel: "Done" }).props.onPress());
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "First message" }).props.onChangeText("draft"),
  );
  mockStart.mockResolvedValueOnce({ chat: { id: "c", generalChat: false } });
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.onPress(),
  );
  const request = mockStart.mock.calls[0][0] as { workflowParams: Record<string, Value> };
  expect(toJson(ValueSchema, request.workflowParams.note)).toBe("fresh");
  act(() => tree.unmount());
});

it("sends a root scalar and pins the effective workflow on the first turn", async () => {
  mockPreferences = { defaultWorkflow: "custom-agent" };
  mockDefinition = {
    workflow: {
      inputs: {
        enabled: createMessage(InputSchema, {
          type: "boolean",
          config: { case: "booleanInput", value: {} },
        }),
        chat_id: createMessage(InputSchema, {
          type: "boolean",
          config: { case: "booleanInput", value: {} },
        }),
      },
    },
  };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat initialProjectId="p" onStart={jest.fn()} />);
  });
  await openContext(tree);
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Workflow settings" }).props.onPress(),
  );
  expect(tree.root.findAllByProps({ accessibilityLabel: "chat_id: On" })).toHaveLength(0);
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "enabled: Off" }).props.onPress(),
  );
  await act(async () => tree.root.findByProps({ accessibilityLabel: "Done" }).props.onPress());
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("draft"));
  mockStart.mockResolvedValueOnce({ chat: { id: "c", generalChat: false } });
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.onPress(),
  );
  const request = mockStart.mock.calls[0][0] as {
    workflow: string;
    workflowParams: Record<string, Value>;
  };
  expect(request.workflow).toBe("custom-agent");
  expect(toJson(ValueSchema, request.workflowParams.enabled)).toBe(false);
  act(() => tree.unmount());
});

const scalarDefinition = () => ({
  workflow: {
    inputs: {
      count: createMessage(InputSchema, {
        type: "number",
        config: { case: "numberInput", value: {} },
      }),
      note: createMessage(InputSchema, {
        type: "string",
        config: { case: "stringInput", value: {} },
      }),
    },
  },
});

async function editScalars(tree: ReturnType<typeof create>) {
  await openContext(tree);
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Workflow settings" }).props.onPress(),
  );
  for (const [name, value] of [
    ["count", "0"],
    ["note", ""],
  ]) {
    await act(async () =>
      tree.root.findByProps({ accessibilityLabel: name }).props.onChangeText(value),
    );
    await act(async () =>
      tree.root.findByProps({ accessibilityLabel: `Apply ${name}` }).props.onPress(),
    );
  }
}

it.each([
  ["count", "10", "number", { max: 5 }],
  ["note", "🙂", "string", { maxLength: 3 }],
] as const)(
  "prunes %s when refreshed constraints invalidate an override",
  async (name, value, type, constraints) => {
    mockDefinition = scalarDefinition();
    let tree!: ReturnType<typeof create>;
    await act(async () => {
      tree = create(<NewChat initialProjectId="p" onStart={jest.fn()} />);
    });
    await openContext(tree);
    await act(async () =>
      tree.root.findByProps({ accessibilityLabel: "Workflow settings" }).props.onPress(),
    );
    await act(async () =>
      tree.root.findByProps({ accessibilityLabel: name }).props.onChangeText(value),
    );
    await act(async () =>
      tree.root.findByProps({ accessibilityLabel: `Apply ${name}` }).props.onPress(),
    );
    await act(async () => tree.root.findByProps({ accessibilityLabel: "Done" }).props.onPress());
    mockDefinition = {
      workflow: {
        inputs: {
          [name]: createMessage(
            InputSchema,
            type === "number"
              ? { type, config: { case: "numberInput", value: constraints as { max: number } } }
              : {
                  type,
                  config: { case: "stringInput", value: constraints as { maxLength: number } },
                },
          ),
        },
      },
    };
    await act(async () => tree.update(<NewChat initialProjectId="p" onStart={jest.fn()} />));
    await act(async () =>
      tree.root.findByProps({ accessibilityLabel: "First message" }).props.onChangeText("draft"),
    );
    mockStart.mockResolvedValueOnce({ chat: { id: "c", generalChat: false } });
    await act(async () =>
      tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.onPress(),
    );
    expect(mockStart.mock.calls[0][0]).toEqual(
      expect.objectContaining({ workflowParams: undefined }),
    );
    act(() => tree.unmount());
  },
);

it("retains scalar edits and retry identity through an equivalent metadata refresh during a request", async () => {
  mockDefinition = scalarDefinition();
  let reject!: (error: Error) => void;
  mockStart.mockImplementationOnce(
    () =>
      new Promise((_resolve, fail) => {
        reject = fail;
      }),
  );
  mockStart.mockRejectedValue(new Error("lost response"));
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat initialProjectId="p" onStart={jest.fn()} />);
  });
  await editScalars(tree);
  await act(async () => tree.root.findByProps({ accessibilityLabel: "Done" }).props.onPress());
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "First message" }).props.onChangeText("draft"),
  );
  await act(async () => {
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.onPress();
  });
  mockDefinition = scalarDefinition();
  await act(async () => tree.update(<NewChat initialProjectId="p" onStart={jest.fn()} />));
  await act(async () => reject(new Error("lost response")));
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.onPress(),
  );
  expect(mockStart.mock.calls[1][0]).toEqual(mockStart.mock.calls[0][0]);
  act(() => tree.unmount());
});

it("sends zero and empty overrides, retries the same snapshot, and changes ID on edit and revert", async () => {
  mockDefinition = scalarDefinition();
  mockUploads.attachmentIds = ["attachment"];
  mockUUID
    .mockReset()
    .mockReturnValueOnce("first")
    .mockReturnValueOnce("edited")
    .mockReturnValueOnce("reverted");
  mockStart.mockRejectedValue(new Error("lost response"));
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat initialProjectId="p" onStart={jest.fn()} />);
  });
  await editScalars(tree);
  await act(async () => tree.root.findByProps({ accessibilityLabel: "Done" }).props.onPress());
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "First message" }).props.onChangeText("draft"),
  );
  const send = async () =>
    act(async () => tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.onPress());
  await send();
  await send();
  const first = mockStart.mock.calls[0][0] as {
    clientMessageId: string;
    workflowParams: Record<string, Value>;
    attachments: string[];
  };
  expect(toJson(ValueSchema, first.workflowParams.count)).toBe(0);
  expect(toJson(ValueSchema, first.workflowParams.note)).toBe("");
  expect(first.attachments).toEqual(["attachment"]);
  expect(mockStart.mock.calls[1][0]).toEqual(first);
  await openContext(tree);
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Workflow settings" }).props.onPress(),
  );
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Clear count override" }).props.onPress(),
  );
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Clear note override" }).props.onPress(),
  );
  await act(async () => tree.root.findByProps({ accessibilityLabel: "Done" }).props.onPress());
  await send();
  expect(mockStart.mock.calls[2][0]).toEqual(
    expect.objectContaining({
      clientMessageId: "edited",
      workflowParams: undefined,
      attachments: ["attachment"],
    }),
  );
  await editScalars(tree);
  await act(async () => tree.root.findByProps({ accessibilityLabel: "Done" }).props.onPress());
  await send();
  expect(mockStart.mock.calls[3][0]).toEqual(
    expect.objectContaining({ clientMessageId: "reverted", workflowParams: first.workflowParams }),
  );
  act(() => tree.unmount());
});

it.each(["project", "workspace", "workflow"] as const)(
  "does not send scalar overrides after %s changes",
  async (scope) => {
    mockDefinition = scalarDefinition();
    mockProjectRows = [
      { id: "p", name: "Project", orgId: "o", noCheckout: false },
      { id: "q", name: "Other", orgId: "o", noCheckout: false },
    ];
    mockWorkspacePages = [
      {
        worktrees: [{ id: "w", projectId: "p", name: "Workspace", status: WorktreeStatus.ACTIVE }],
      },
    ];
    const ref = createRef<NewChatHandle>();
    let tree!: ReturnType<typeof create>;
    await act(async () => {
      tree = create(<NewChat ref={ref} initialProjectId="p" onStart={jest.fn()} />);
    });
    await editScalars(tree);
    await act(async () => tree.root.findByProps({ accessibilityLabel: "Done" }).props.onPress());
    if (scope === "project") await act(async () => ref.current?.changeProject("q"));
    if (scope === "workspace") {
      await openContext(tree);
      await act(async () => pressContext(tree, "button", "Workspace"));
      await act(async () => pressContext(tree, "radio", "Workspace"));
      await act(async () => tree.root.findByProps({ accessibilityLabel: "Done" }).props.onPress());
    }
    if (scope === "workflow") {
      await act(async () =>
        tree.root.findByProps({ accessibilityLabel: "Agent: Default agent" }).props.onPress(),
      );
      await act(async () => pressContext(tree, "radio", "Helper"));
    }
    await act(async () =>
      tree.root.findByProps({ accessibilityLabel: "First message" }).props.onChangeText("draft"),
    );
    mockStart.mockResolvedValueOnce({ chat: { id: "c", generalChat: false } });
    await act(async () =>
      tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.onPress(),
    );
    expect(mockStart.mock.calls[0][0]).toEqual(
      expect.objectContaining({ workflowParams: undefined }),
    );
    act(() => tree.unmount());
  },
);

it("rejects a stale settings callback after leaving and returning to its scope", async () => {
  mockDefinition = {
    workflow: {
      inputs: {
        enabled: createMessage(InputSchema, {
          type: "boolean",
          config: { case: "booleanInput", value: {} },
        }),
      },
    },
  };
  const ref = createRef<NewChatHandle>();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat ref={ref} initialProjectId="p" onStart={jest.fn()} />);
  });
  await openContext(tree);
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Workflow settings" }).props.onPress(),
  );
  const stalePress = tree.root.findByProps({ accessibilityLabel: "enabled: Off" }).props.onPress;
  await act(async () => ref.current?.changeProject("q"));
  await act(async () => ref.current?.changeProject("p"));
  await act(async () => stalePress());
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "First message" }).props.onChangeText("draft"),
  );
  mockStart.mockResolvedValueOnce({ chat: { id: "c", generalChat: false } });
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.onPress(),
  );
  expect(mockStart.mock.calls[0][0]).toEqual(
    expect.objectContaining({ workflowParams: undefined }),
  );
  act(() => tree.unmount());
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

it("selects a later-page workspace without discarding the draft and sends Plan there", async () => {
  mockProjectRows = [{ id: "p", name: "Project", orgId: "o", noCheckout: false }];
  const row = {
    id: "later",
    projectId: "p",
    name: "Later workspace",
    branch: "later",
    status: WorktreeStatus.ACTIVE,
  };
  mockWorkspacePages = [
    { worktrees: [] },
    { worktrees: [row, row, { ...row, id: "foreign", projectId: "q", name: "Foreign" }] },
  ];
  mockUploads.attachments = [{ id: "attachment" }];
  mockUploads.attachmentIds = ["attachment"];
  mockUploads.discard.mockClear();
  mockStart.mockResolvedValue({ chat: { id: "c", generalChat: false } });
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat initialProjectId="p" orgId="o" onStart={jest.fn()} />);
  });
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("draft"));
  await act(async () =>
    tree.root
      .findByProps({
        accessibilityLabel:
          "Change chat context, Project, Main workspace, Default agent, Agent decides",
      })
      .props.onPress(),
  );
  await act(async () => pressContext(tree, "button", "Workspace"));
  expect(tree.root.findAllByProps({ children: "Later workspace" }).length).toBeGreaterThan(0);
  expect(tree.root.findAllByProps({ children: "Foreign" })).toHaveLength(0);
  await act(async () => pressContext(tree, "radio", "Later workspace"));
  expect(mockUploads.discard).not.toHaveBeenCalled();
  await act(async () => tree.root.findByProps({ accessibilityLabel: "Done" }).props.onPress());
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Mode: Default" }).props.onPress(),
  );
  await act(async () => pressContext(tree, "radio", "Plan"));
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.onPress(),
  );
  expect(mockStart).toHaveBeenCalledWith(
    expect.objectContaining({
      projectId: "p",
      worktreeId: "later",
      workflow: "builtin://agent",
      attachments: ["attachment"],
      messages: [{ role: MessageRole.USER, content: "draft" }],
    }),
    expect.anything(),
  );
  const request = mockStart.mock.calls[0][0] as { workflowParams: { execution: Value } };
  expect(toJson(ValueSchema, request.workflowParams.execution)).toBe("plan");
  act(() => tree.unmount());
});

it("uses opaque cursor tokens and scopes workspace pages to project and organization", async () => {
  mockProjectRows = [{ id: "p", name: "Project", orgId: "o", noCheckout: false }];
  mockHasNextPage = true;
  mockListWorktrees.mockResolvedValue({ worktrees: [], nextPageToken: "" });
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat initialProjectId="p" orgId="o" onStart={jest.fn()} />);
  });
  expect(mockQuery).toHaveBeenCalledWith(["chat-worktrees", "p", "o"]);
  expect(mockPageOptions.getNextPageParam({ nextPageToken: "opaque" })).toBe("opaque");
  expect(mockPageOptions.getNextPageParam({ nextPageToken: "" })).toBeUndefined();
  const signal = new AbortController().signal;
  await mockPageOptions.queryFn({ signal, pageParam: "opaque" });
  expect(mockListWorktrees).toHaveBeenCalledWith(
    { projectId: "p", limit: 20, pageToken: "opaque" },
    { signal },
  );
  await act(async () =>
    tree.root
      .findByProps({
        accessibilityLabel:
          "Change chat context, Project, Main workspace, Default agent, Agent decides",
      })
      .props.onPress(),
  );
  await act(async () => pressContext(tree, "button", "Workspace"));
  await act(async () => tree.root.findByProps({ label: "Load more workspaces" }).props.onPress());
  expect(mockFetchNextPage).toHaveBeenCalledTimes(1);
  act(() => tree.unmount());
});

it("only adopts the exact created workspace after it becomes active and retires it on scope loss", async () => {
  mockProjectRows = [
    {
      id: "p",
      name: "Project",
      orgId: "o",
      noCheckout: false,
      isGitRepo: true,
    } as (typeof mockProjects)[0],
  ];
  const row = {
    id: "created",
    projectId: "p",
    name: "Created",
    branch: "created",
    status: WorktreeStatus.CREATING,
  };
  mockCreateWorkspace.mockResolvedValue({ worktree: row });
  mockReadiness = { worktree: row };
  mockUploads.attachments = [{ id: "attachment" }];
  mockUploads.attachmentIds = ["attachment"];
  mockUploads.discard.mockClear();
  let tree!: ReturnType<typeof create>;
  const render = (allowed: boolean) => (
    <NewChat initialProjectId="p" orgId="o" canCreateWorkspace={allowed} onStart={jest.fn()} />
  );
  await act(async () => {
    tree = create(render(true));
  });
  await act(async () =>
    tree.root
      .findByProps({
        accessibilityLabel:
          "Change chat context, Project, Main workspace, Default agent, Agent decides",
      })
      .props.onPress(),
  );
  await act(async () => pressContext(tree, "button", "Workspace"));
  await act(async () => tree.root.findByProps({ label: "New workspace" }).props.onPress());
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Workspace name" }).props.onChangeText("Created"),
  );
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Create workspace" }).props.onPress(),
  );
  expect(tree.root.findByProps({ label: "Check workspace status" })).toBeTruthy();
  expect(
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.accessibilityState.disabled,
  ).toBe(true);
  mockReadiness = { worktree: { ...row, status: WorktreeStatus.ACTIVE } };
  await act(async () => tree.update(render(true)));
  expect(
    tree.root.findAll(
      (node) =>
        typeof node.props.accessibilityLabel === "string" &&
        node.props.accessibilityLabel.includes("Project, Created"),
    ).length,
  ).toBeGreaterThan(0);
  expect(mockUploads.discard).not.toHaveBeenCalled();
  act(() => tree.unmount());

  mockReadiness = { worktree: row };
  await act(async () => {
    tree = create(render(true));
  });
  await act(async () =>
    tree.root
      .findByProps({
        accessibilityLabel:
          "Change chat context, Project, Main workspace, Default agent, Agent decides",
      })
      .props.onPress(),
  );
  await act(async () => pressContext(tree, "button", "Workspace"));
  await act(async () => tree.root.findByProps({ label: "New workspace" }).props.onPress());
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Workspace name" }).props.onChangeText("Created"),
  );
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Create workspace" }).props.onPress(),
  );
  await act(async () => tree.update(render(false)));
  mockReadiness = { worktree: { ...row, status: WorktreeStatus.ACTIVE } };
  await act(async () => tree.update(render(true)));
  expect(
    tree.root.findAll(
      (node) =>
        typeof node.props.accessibilityLabel === "string" &&
        node.props.accessibilityLabel.includes("Project, Created"),
    ),
  ).toHaveLength(0);
  act(() => tree.unmount());
});

it.each([
  { id: "wrong", projectId: "p", status: WorktreeStatus.ACTIVE },
  { id: "created", projectId: "q", status: WorktreeStatus.ACTIVE },
  {
    id: "created",
    projectId: "p",
    status: WorktreeStatus.FAILED,
    failureReason: "Creation failed",
  },
  { id: "created", projectId: "p", status: WorktreeStatus.ACTIVE, deletedAt: {} },
])("rejects an unusable readiness response %#", async (result) => {
  mockProjectRows = [
    {
      id: "p",
      name: "Project",
      orgId: "o",
      noCheckout: false,
      isGitRepo: true,
    } as (typeof mockProjects)[0],
  ];
  mockCreateWorkspace.mockResolvedValue({
    worktree: { id: "created", projectId: "p", status: WorktreeStatus.CREATING },
  });
  mockReadiness = { worktree: result };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <NewChat initialProjectId="p" orgId="o" canCreateWorkspace onStart={jest.fn()} />,
    );
  });
  await act(async () =>
    tree.root
      .findByProps({
        accessibilityLabel:
          "Change chat context, Project, Main workspace, Default agent, Agent decides",
      })
      .props.onPress(),
  );
  await act(async () => pressContext(tree, "button", "Workspace"));
  await act(async () => tree.root.findByProps({ label: "New workspace" }).props.onPress());
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Workspace name" }).props.onChangeText("Created"),
  );
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Create workspace" }).props.onPress(),
  );
  expect(tree.root.findAllByProps({ accessibilityRole: "alert" }).length).toBeGreaterThan(0);
  expect(
    tree.root.findAll(
      (node) =>
        typeof node.props.accessibilityLabel === "string" &&
        node.props.accessibilityLabel.includes("Project, Created"),
    ),
  ).toHaveLength(0);
  act(() => tree.unmount());
});

it("shows the inherited concrete workflow model without sending an override", async () => {
  mockDefinition = {
    workflow: {
      inputs: {
        model: createMessage(InputSchema, {
          type: "model",
          config: { case: "modelInput", value: { default: { id: "chosen" } } },
        }),
      },
    },
  };
  mockModels = {
    models: [
      { id: "first", name: "First" },
      { id: "chosen", name: "Chosen Model" },
    ],
    unavailableModels: [],
  };
  mockStart.mockResolvedValue({ chat: { id: "chat", generalChat: false } });
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat initialProjectId="p" onStart={jest.fn()} />);
  });
  expect(tree.root.findByProps({ accessibilityLabel: "Model: Chosen Model" })).toBeTruthy();
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Model: Chosen Model" }).props.onPress(),
  );
  expect(
    tree.root.findAllByProps({ children: "Agent default: Chosen Model" }).length,
  ).toBeGreaterThan(0);
  await act(async () => tree.root.findByProps({ accessibilityLabel: "Done" }).props.onPress());
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "First message" }).props.onChangeText("hello"),
  );
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.onPress(),
  );
  expect(
    (mockStart.mock.calls[0][0] as { workflowParams?: unknown }).workflowParams,
  ).toBeUndefined();
  act(() => tree.unmount());
});

it("shows unavailable model reasons without selecting them and prefers available duplicates", async () => {
  mockModels = {
    models: [{ id: "shared", name: "Available", provider: "Cloud" }],
    unavailableModels: [
      { id: "shared", name: "Duplicate", unavailableReason: "Duplicate reason" },
      { id: "blocked", name: "Blocked", unavailableReason: "Provider needs login" },
      { id: "daemon", name: "Daemon", local: { online: true, daemonId: "d" } },
      { id: "offline", name: "Offline", local: { online: false } },
      {
        id: "endpoint",
        name: "Endpoint",
        local: { online: true, endpointId: "e" },
        unavailableReason: "Endpoint unavailable",
      },
    ],
  };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat initialProjectId="p" onStart={jest.fn()} />);
  });
  await act(async () =>
    tree.root
      .findByProps({
        accessibilityLabel:
          "Change chat context, Project, No machine, Default agent, Agent decides",
      })
      .props.onPress(),
  );
  await act(async () => pressContext(tree, "button", "Model"));
  expect(tree.root.findAllByProps({ children: "Duplicate" })).toHaveLength(0);
  expect(tree.root.findAllByProps({ children: "Daemon" })).toHaveLength(0);
  expect(tree.root.findAllByProps({ children: "Offline" })).toHaveLength(0);
  expect(tree.root.findAllByProps({ children: "Endpoint unavailable" })).not.toHaveLength(0);
  expect(tree.root.findAllByProps({ children: "Provider needs login" })).not.toHaveLength(0);
  const blocked = tree.root.findAll(
    (node) =>
      node.props.accessibilityRole === "radio" &&
      node.findAllByProps({ children: "Blocked" }).length > 0,
  )[0];
  expect(blocked.props.accessibilityState).toEqual({ checked: false, disabled: true });
  expect(blocked.props.onPress).toBeUndefined();
  await act(async () => pressContext(tree, "radio", "Available · Cloud"));
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("draft"));
  mockStart.mockResolvedValueOnce({ chat: { id: "c", generalChat: false } });
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.onPress(),
  );
  const request = mockStart.mock.calls[0][0] as { workflowParams: Record<string, Value> };
  expect(toJson(ValueSchema, request.workflowParams.model)).toEqual({ id: "shared" });
  act(() => tree.unmount());
});

it("retains local models for machine projects and recovers if a selected model becomes unavailable", async () => {
  mockProjectRows = [{ id: "p", name: "Project", orgId: "o", noCheckout: false }];
  const local = {
    id: "local",
    name: "Local",
    local: { online: true, daemonId: "d", machineName: "Mac" },
  };
  mockModels = { models: [local], unavailableModels: [] };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat initialProjectId="p" onStart={jest.fn()} />);
  });
  await act(async () =>
    tree.root
      .findByProps({
        accessibilityLabel:
          "Change chat context, Project, Main workspace, Default agent, Agent decides",
      })
      .props.onPress(),
  );
  await act(async () => pressContext(tree, "button", "Model"));
  await act(async () => pressContext(tree, "radio", "Local · Mac"));
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("draft"));
  mockModels = {
    models: [],
    unavailableModels: [{ ...local, unavailableReason: "Not configured" }],
  };
  await act(async () => tree.update(<NewChat initialProjectId="p" onStart={jest.fn()} />));
  expect(
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.accessibilityState.disabled,
  ).toBe(true);
  await act(async () => pressContext(tree, "button", "Model"));
  expect(tree.root.findAllByProps({ children: "Not configured" })).not.toHaveLength(0);
  await act(async () => pressContext(tree, "radio", "Agent decides"));
  expect(
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.accessibilityState.disabled,
  ).toBe(false);
  expect(tree.root.findByType(TextInput).props.value).toBe("draft");
  act(() => tree.unmount());
});

it("keeps the default usable with no available models or a catalog error", async () => {
  mockModels.unavailableModels = [{ id: "blocked", name: "Blocked", unavailableReason: "Sign in" }];
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat initialProjectId="p" onStart={jest.fn()} />);
  });
  await act(async () =>
    tree.root
      .findByProps({
        accessibilityLabel:
          "Change chat context, Project, No machine, Default agent, Agent decides",
      })
      .props.onPress(),
  );
  await act(async () => pressContext(tree, "button", "Model"));
  expect(tree.root.findAllByProps({ children: "No available models." })).not.toHaveLength(0);
  expect(tree.root.findAllByProps({ children: "Sign in" })).not.toHaveLength(0);
  mockModelsError = true;
  await act(async () => tree.update(<NewChat initialProjectId="p" onStart={jest.fn()} />));
  expect(tree.root.findByProps({ label: "Retry loading models" })).toBeDefined();
  await act(async () => pressContext(tree, "radio", "Agent decides"));
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("draft"));
  mockStart.mockResolvedValueOnce({ chat: { id: "c", generalChat: false } });
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.onPress(),
  );
  expect(mockStart.mock.calls[0][0]).toEqual(
    expect.objectContaining({ workflowParams: undefined }),
  );
  act(() => tree.unmount());
});

it("opens default agent mode directly and pins its workflow when selected", async () => {
  mockPreferences = { defaultWorkflow: "custom-agent" };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat initialProjectId="p" onStart={jest.fn()} />);
  });
  expect(mockQuery).toHaveBeenCalledWith(["new-chat-workflow", "p", "", "custom-agent"], true);
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Mode: Default" }).props.onPress(),
  );
  expect(tree.root.findByType(Modal).props.visible).toBe(true);
  await act(async () => pressContext(tree, "radio", "Plan"));
  expect(tree.root.findByProps({ accessibilityLabel: "Mode: Plan" })).toBeTruthy();
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("draft"));
  mockStart.mockResolvedValueOnce({ chat: { id: "c", generalChat: false } });
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.onPress(),
  );
  const request = mockStart.mock.calls[0][0] as {
    workflow: string;
    workflowParams: Record<string, Value>;
  };
  expect(request.workflow).toBe("custom-agent");
  expect(toJson(ValueSchema, request.workflowParams.execution)).toBe("plan");
  act(() => tree.unmount());
});

it("opens agent and model choices directly without changing the draft", async () => {
  mockModels = {
    models: [{ id: "shared", name: "Available", provider: "Cloud" }],
    unavailableModels: [],
  };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat initialProjectId="p" onStart={jest.fn()} />);
  });
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("draft"));
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Agent: Default agent" }).props.onPress(),
  );
  await act(async () => pressContext(tree, "radio", "Helper"));
  expect(tree.root.findByProps({ accessibilityLabel: "Agent: Helper" })).toBeTruthy();
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Model: Agent decides" }).props.onPress(),
  );
  await act(async () => pressContext(tree, "radio", "Available · Cloud"));
  expect(tree.root.findByProps({ accessibilityLabel: "Model: Available · Cloud" })).toBeTruthy();
  expect(tree.root.findByType(TextInput).props.value).toBe("draft");
  act(() => tree.unmount());
});

it("offers recovery rather than guessing when default agent preferences fail", async () => {
  mockPreferences = undefined;
  mockPreferencesError = true;
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat initialProjectId="p" onStart={jest.fn()} />);
  });
  expect(mockQuery).toHaveBeenCalledWith(["new-chat-workflow", "p", "", ""], false);
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Mode: Unavailable" }).props.onPress(),
  );
  expect(tree.root.findByProps({ label: "Retry loading default agent" })).toBeTruthy();
  expect(tree.root.findByProps({ label: "Choose agent" })).toBeTruthy();
  act(() => tree.unmount());
});

it("retries the selected agent's failed definition and restores Mode without losing the draft", async () => {
  let tree!: ReturnType<typeof create>;
  const composer = <NewChat initialProjectId="p" onStart={jest.fn()} />;
  await act(async () => {
    tree = create(composer);
  });
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("draft"));
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Agent: Default agent" }).props.onPress(),
  );
  mockDefinition = undefined;
  mockDefinitionError = true;
  await act(async () => pressContext(tree, "radio", "Helper"));
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Mode: Unavailable" }).props.onPress(),
  );
  mockRefetch.mockImplementation(() => {
    mockDefinition = modeDefinition();
    mockDefinitionError = false;
    tree.update(<NewChat initialProjectId="p" onStart={jest.fn()} />);
  });
  await act(async () =>
    tree.root.findByProps({ label: "Retry loading execution modes" }).props.onPress(),
  );
  expect(mockRefetch.mock.calls).toEqual([[["new-chat-workflow", "p", "", "helper"]]]);
  await act(async () => pressContext(tree, "radio", "Plan"));
  expect(tree.root.findByProps({ accessibilityLabel: "Mode: Plan" })).toBeTruthy();
  expect(tree.root.findByProps({ accessibilityLabel: "Agent: Helper" })).toBeTruthy();
  expect(tree.root.findByType(TextInput).props.value).toBe("draft");
  act(() => tree.unmount());
});

it("shows a workflow with no execution modes as unavailable without a retry", async () => {
  mockDefinition = { workflow: { inputs: {} } };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat initialProjectId="p" onStart={jest.fn()} />);
  });
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Mode: Unavailable" }).props.onPress(),
  );
  expect(
    tree.root.findAllByProps({ children: "Execution modes are unavailable for this agent." }),
  ).not.toHaveLength(0);
  expect(tree.root.findAllByProps({ label: "Retry loading execution modes" })).toHaveLength(0);
  act(() => tree.unmount());
});

it("sends an explicit named agent mode on the first message and retries unchanged", async () => {
  mockStart
    .mockRejectedValueOnce(new Error("lost response"))
    .mockResolvedValueOnce({ chat: { id: "c", generalChat: false } });
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat initialProjectId="p" onStart={jest.fn()} />);
  });
  expect(mockQuery).toHaveBeenCalledWith(["new-chat-workflow", "p", "", "builtin://agent"], true);
  await act(async () =>
    tree.root
      .findByProps({
        accessibilityLabel:
          "Change chat context, Project, No machine, Default agent, Agent decides",
      })
      .props.onPress(),
  );
  await act(async () => pressContext(tree, "button", "Agent"));
  await act(async () => pressContext(tree, "radio", "Helper"));
  expect(mockQuery).toHaveBeenCalledWith(["new-chat-workflow", "p", "", "helper"], true);
  await act(async () => pressContext(tree, "button", "Execution Mode"));
  expect(tree.root.findAllByProps({ children: "auto" })).toHaveLength(0);
  await act(async () => pressContext(tree, "radio", "Plan"));
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("draft"));
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.onPress(),
  );
  expect(tree.root.findByType(TextInput).props.value).toBe("draft");
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.onPress(),
  );
  const first = mockStart.mock.calls[0][0] as {
    workflowParams: Record<string, Value>;
  };
  expect(toJson(ValueSchema, first.workflowParams.execution)).toBe("plan");
  expect(mockStart.mock.calls[1][0]).toEqual(first);
  expect(mockUUID).toHaveBeenCalledTimes(1);
  act(() => tree.unmount());
});

it("preserves mode when a destination change is cancelled and clears it on Default", async () => {
  const ref = createRef<NewChatHandle>();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat ref={ref} initialProjectId="p" onStart={jest.fn()} />);
  });
  await act(async () =>
    tree.root
      .findByProps({
        accessibilityLabel:
          "Change chat context, Project, No machine, Default agent, Agent decides",
      })
      .props.onPress(),
  );
  await act(async () => pressContext(tree, "button", "Agent"));
  await act(async () => pressContext(tree, "radio", "Helper"));
  await act(async () => pressContext(tree, "button", "Execution Mode"));
  await act(async () => pressContext(tree, "radio", "Manual"));
  mockUploads.attachments = [{}];
  const alert = jest.spyOn(Alert, "alert").mockImplementation(() => {});
  act(() => ref.current?.changeProject("q"));
  expect(alert).toHaveBeenCalled();
  await act(async () => pressContext(tree, "button", "Execution Mode"));
  expect(
    tree.root.findAll(
      (node) =>
        node.props.accessibilityRole === "radio" &&
        node.props.accessibilityState?.checked &&
        node.findAllByProps({ children: "Manual" }).length > 0,
    ),
  ).not.toHaveLength(0);
  await act(async () => pressContext(tree, "radio", "Default"));
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("draft"));
  mockStart.mockResolvedValueOnce({ chat: { id: "c", generalChat: false } });
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.onPress(),
  );
  expect(mockStart.mock.calls[0][0]).toEqual(
    expect.objectContaining({ workflowParams: undefined }),
  );
  alert.mockRestore();
  act(() => tree.unmount());
});

it("does not carry mode to a new project even when the same agent is selected", async () => {
  const ref = createRef<NewChatHandle>();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat ref={ref} initialProjectId="p" onStart={jest.fn()} />);
  });
  await act(async () =>
    tree.root
      .findByProps({
        accessibilityLabel:
          "Change chat context, Project, No machine, Default agent, Agent decides",
      })
      .props.onPress(),
  );
  await act(async () => pressContext(tree, "button", "Agent"));
  await act(async () => pressContext(tree, "radio", "Helper"));
  await act(async () => pressContext(tree, "button", "Execution Mode"));
  await act(async () => pressContext(tree, "radio", "Plan"));
  await act(async () => ref.current?.changeProject("q"));
  await act(async () => pressContext(tree, "button", "Agent"));
  await act(async () => pressContext(tree, "radio", "Helper"));
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("draft"));
  mockStart.mockResolvedValueOnce({ chat: { id: "c", generalChat: false } });
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.onPress(),
  );
  expect(mockStart.mock.calls[0][0]).toEqual(
    expect.objectContaining({ projectId: "q", workflowParams: undefined }),
  );
  act(() => tree.unmount());
});

it("lets a draft recover when the selected mode disappears from the refreshed definition", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat initialProjectId="p" onStart={jest.fn()} />);
  });
  await act(async () =>
    tree.root
      .findByProps({
        accessibilityLabel:
          "Change chat context, Project, No machine, Default agent, Agent decides",
      })
      .props.onPress(),
  );
  await act(async () => pressContext(tree, "button", "Agent"));
  await act(async () => pressContext(tree, "radio", "Helper"));
  await act(async () => pressContext(tree, "button", "Execution Mode"));
  await act(async () => pressContext(tree, "radio", "Plan"));
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("draft"));
  mockDefinition = { parseError: "invalid" };
  await act(async () => tree.update(<NewChat initialProjectId="p" onStart={jest.fn()} />));
  expect(
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.accessibilityState.disabled,
  ).toBe(true);
  expect(tree.root.findByType(TextInput).props.value).toBe("draft");
  await act(async () => pressContext(tree, "button", "Execution Mode"));
  await act(async () => pressContext(tree, "radio", "Default"));
  expect(
    tree.root.findByProps({ accessibilityLabel: "Start chat" }).props.accessibilityState.disabled,
  ).toBe(false);
  act(() => tree.unmount());
});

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
          "Change chat context, Project, No machine, Default agent, Agent decides",
      })
      .props.onPress(),
  );
  await act(async () => pressContext(tree, "button", "Agent"));
  await act(async () => pressContext(tree, "radio", "Helper"));
  expect(
    tree.root.findByProps({
      accessibilityLabel: "Change chat context, Project, No machine, Helper, Agent decides",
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
      accessibilityLabel: "Change chat context, Other, No machine, Default agent, Agent decides",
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
      accessibilityLabel: "Change chat context, Project, No machine, Default agent, Agent decides",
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
      accessibilityLabel: "Change chat context, Project, No machine, Default agent, Agent decides",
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
      accessibilityLabel: "Change chat context, Project, No machine, Default agent, Agent decides",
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

it("puts the rows above the destination and the message box, keeping the draft", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<NewChat initialProjectId="p" onStart={() => {}} />);
  });
  const draft = () => tree.root.findByType(TextInput);
  const destination = () =>
    tree.root
      .findAllByProps({ accessibilityRole: "button" })
      .find((node) => String(node.props.accessibilityLabel).startsWith("Change chat context"))!
      .parent!;
  /** The style of the view holding the destination: centred on an empty screen. */
  const holder = () => {
    let node = destination();
    while (typeof node.type !== "string") node = node.parent!;
    return StyleSheet.flatten(node.props.style);
  };
  expect(holder()).toMatchObject({ flex: 1, justifyContent: "center" });
  await act(async () => draft().props.onChangeText("Half a thought"));
  const input = draft().instance;

  // The rows arrive after the person has started typing.
  await act(async () =>
    tree.update(
      <NewChat initialProjectId="p" onStart={() => {}} overview={<Text>waiting rows</Text>} />,
    ),
  );
  const shown = JSON.stringify(tree.toJSON());
  expect(shown.indexOf("waiting rows")).toBeGreaterThan(-1);
  expect(shown.indexOf("waiting rows")).toBeLessThan(shown.indexOf("Change chat context"));
  expect(shown.indexOf("Change chat context")).toBeLessThan(shown.indexOf("First message"));
  // No longer centred: the destination sits on the message box it names.
  expect(holder().flex).toBeUndefined();
  // A short screen with the keyboard up takes height from it, not the box.
  expect(holder()).toMatchObject({ flexShrink: 1, minHeight: 0 });
  expect(draft().instance).toBe(input);
  expect(draft().props.value).toBe("Half a thought");
  await act(async () => tree.unmount());
});
