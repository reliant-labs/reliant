import { expect, it, jest } from "@jest/globals";
import { Modal, Text } from "react-native";
import { act, create } from "react-test-renderer";
import type { Chat } from "../src/gen/reliant/v1/chat_pb";
import { ComposerOptions } from "../src/components/composer-options";
import { create as createMessage } from "@bufbuild/protobuf";
import { InputSchema } from "../src/gen/reliant/v1/workflow_v2_pb";

jest.mock("react-native-safe-area-context", () => ({
  SafeAreaProvider: ({ children }: { children: React.ReactNode }) => children,
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
}));
jest.mock("../src/lib/theme", () => ({
  usePalette: () => ({
    ink: "black",
    quiet: "gray",
    background: "white",
    surface: "white",
    border: "gray",
    action: "blue",
  }),
}));
jest.mock("../src/components/native-icon", () => ({ NativeIcon: () => null }));
jest.mock("../src/lib/chats", () => ({ workflows: {}, catalog: {}, presets: {} }));
jest.mock("../src/lib/composer-options", () => ({
  modeInput: () => ({ name: "mode", choices: ["manual", "plan"], defaultValue: "auto" }),
  modelInputPath: () => ["model"],
  presetParams: () => ({ mode: "plan" }),
  selectedModelValue: (_old: unknown, selector: unknown) => selector,
}));
jest.mock("../src/lib/model-choice", () => ({
  ...jest.requireActual<typeof import("../src/lib/model-choice")>("../src/lib/model-choice"),
  modelChoice: (model: { id: string }) => ({
    key: JSON.stringify({ id: model.id }),
    selector: { id: model.id },
    label: model.id,
  }),
}));
let mockModelsQuery: Record<string, unknown> = { data: { models: [{ id: "model-a" }] } };
jest.mock("@tanstack/react-query", () => ({
  useQuery: ({ queryKey }: { queryKey: string[] }) =>
    queryKey[0] === "composer-workflow"
      ? { data: { workflow: { presets: { tag: "agent" } } } }
      : queryKey[0] === "composer-presets"
        ? { data: { presets: [{ name: "reviewer", tag: "agent", description: "Review changes" }] } }
        : mockModelsQuery,
}));

it("shows Extra settings in the existing sheet with saved values", async () => {
  const count = createMessage(InputSchema, { type: "number", config: { case: "numberInput", value: {} } });
  let tree!: ReturnType<typeof create>;
  await act(async () => { tree = create(<ComposerOptions chat={{ projectId: "p", workflowName: "w", selection: { params: { count: 7 } } } as unknown as Chat} disabled={false} selected={null} params={{}} selectedPresets={{}} onOptionsChange={jest.fn()} onSelect={jest.fn()} scalarInputs={{ count }} scalarDraft={{}} onScalarChange={jest.fn()} />); });
  await act(async () => tree.root.findByProps({ accessibilityLabel: "Chat options" }).props.onPress());
  await act(async () => tree.root.findByProps({ accessibilityLabel: "Extra settings, " }).props.onPress());
  expect(tree.root.findByProps({ accessibilityLabel: "count" }).props.value).toBe("7");
  expect(tree.root.findAllByProps({ accessibilityLabel: "Clear count override" })).toHaveLength(0);
  act(() => tree.unmount());
});

it("retires unapplied text when the mounted settings scope or schema changes", async () => {
  const count = (max: number) => createMessage(InputSchema, {
    type: "number", config: { case: "numberInput", value: { max } },
  });
  const changeA = jest.fn();
  const changeB = jest.fn();
  const props = {
    chat: { projectId: "p", workflowName: "a" } as Chat,
    disabled: false, selected: null, params: {}, selectedPresets: {},
    onOptionsChange: jest.fn(), onSelect: jest.fn(),
    scalarInputs: { count: count(10) }, scalarScopeKey: "a", onScalarChange: changeA,
  };
  let tree!: ReturnType<typeof create>;
  try {
    await act(async () => { tree = create(<ComposerOptions {...props} />); });
    await act(async () => tree.root.findByProps({ accessibilityLabel: "Chat options" }).props.onPress());
    await act(async () => tree.root.findByProps({ accessibilityLabel: "Extra settings, " }).props.onPress());
    const editor = () => tree.root.findByProps({ accessibilityLabel: "count" });
    await act(async () => editor().props.onChangeText("8"));
    expect(tree.root.findAllByProps({ accessibilityLabel: "Apply count" }).length).toBeGreaterThan(0);
    const next = { ...props, chat: { ...props.chat, workflowName: "b" } as Chat,
      scalarScopeKey: "b", onScalarChange: changeB };
    await act(async () => tree.update(<ComposerOptions {...next} />));
    expect(editor().props.value).toBe("");
    expect(tree.root.findAllByProps({ accessibilityLabel: "Apply count" })).toHaveLength(0);
    await act(async () => editor().props.onSubmitEditing());
    expect(changeA).not.toHaveBeenCalled();
    expect(changeB).not.toHaveBeenCalled();

    await act(async () => editor().props.onChangeText("invalid"));
    await act(async () => editor().props.onSubmitEditing());
    expect(tree.root.findAllByProps({ accessibilityRole: "alert" }).length).toBeGreaterThan(0);
    await act(async () => tree.update(<ComposerOptions {...next} scalarInputs={{ count: count(5) }} />));
    expect(editor().props.value).toBe("");
    expect(tree.root.findAllByProps({ accessibilityLabel: "Apply count" })).toHaveLength(0);
    expect(tree.root.findAllByProps({ accessibilityRole: "alert" })).toHaveLength(0);
    await act(async () => editor().props.onSubmitEditing());
    expect(changeB).not.toHaveBeenCalled();
  } finally {
    if (tree) await act(async () => tree.unmount());
  }
});

it("keeps mode and model in the chat options menu, not under the message box", async () => {
  const change = jest.fn();
  const props = {
    chat: {
      projectId: "p",
      workflowName: "w",
      selection: { params: { mode: "manual", model: { id: "model-a" } } },
    } as unknown as Chat,
    disabled: false,
    selected: null,
    params: {},
    selectedPresets: {},
    onOptionsChange: change,
    onSelect: jest.fn(),
  };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<ComposerOptions {...props} />);
  });
  const press = (label: string) =>
    act(async () => tree.root.findByProps({ accessibilityLabel: label }).props.onPress());
  const buttons = tree.root.findAll((node) => node.props.accessibilityRole === "button");
  expect([...new Set(buttons.map((node) => node.props.accessibilityLabel))]).toEqual([
    "Chat options",
  ]);
  await press("Chat options");
  expect(tree.root.findByType(Modal).props.visible).toBe(true);
  expect(tree.root.findByProps({ accessibilityLabel: "Model, model-a" })).toBeTruthy();
  await press("Mode, Manual");
  const radios = () =>
    tree.root.findAll(
      (node) => node.props.accessibilityRole === "radio" && node.props.disabled !== undefined,
    );
  expect(radios()).toHaveLength(3);
  await act(async () => radios()[2].props.onPress());
  expect(change).toHaveBeenCalledWith({ mode: "plan" }, {}, false);
  await act(async () => tree.update(<ComposerOptions {...props} params={{ mode: "plan" }} />));
  expect(tree.root.findByProps({ accessibilityLabel: "Mode, Plan" })).toBeTruthy();
  await press("Model, model-a");
  expect(radios()).toHaveLength(1);
  await act(async () => tree.update(<ComposerOptions {...props} canConfigure={false} />));
  expect(tree.root.findAllByType(Modal)).toHaveLength(0);
  act(() => tree.unmount());
});

it("shows a server-known model name when selector has extra settings", async () => {
  mockModelsQuery = { data: { models: [{ id: "model-a", name: "Human model" }] } };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <ComposerOptions
        chat={
          {
            projectId: "p",
            workflowName: "w",
            selection: { params: { model: { id: "model-a", thinking_level: "high" } } },
          } as unknown as Chat
        }
        disabled={false}
        selected={null}
        params={{}}
        selectedPresets={{}}
        onOptionsChange={jest.fn()}
        onSelect={jest.fn()}
      />,
    );
  });
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Chat options" }).props.onPress(),
  );
  expect(tree.root.findByProps({ accessibilityLabel: "Model, Human model" })).toBeTruthy();
  act(() => tree.unmount());
  mockModelsQuery = { data: { models: [{ id: "model-a" }] } };
});

it("navigates bounded options pages and preserves selection payloads", async () => {
  const change = jest.fn();
  const select = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <ComposerOptions
        chat={{ projectId: "p", workflowName: "w" } as Chat}
        disabled={false}
        selected={null}
        params={{}}
        selectedPresets={{}}
        onOptionsChange={change}
        onSelect={select}
      />,
    );
  });
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Chat options" }).props.onPress(),
  );
  const modal = tree.root.findByType(Modal);
  expect(modal.props.visible).toBe(true);
  expect(tree.root.findAllByProps({ accessibilityRole: "radio" })).toHaveLength(0);
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Mode, Default" }).props.onPress(),
  );
  expect(tree.root.findAllByProps({ accessibilityRole: "radio" }).length).toBeGreaterThan(0);
  await act(async () => tree.root.findByProps({ accessibilityLabel: "Back" }).props.onPress());
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Preset, None" }).props.onPress(),
  );
  await act(async () =>
    tree.root.findAllByProps({ accessibilityRole: "radio" })[0].props.onPress(),
  );
  expect(change).toHaveBeenCalledWith({ mode: "plan" }, { "": "reviewer" }, false, ["mode"]);
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Model, Agent decides" }).props.onPress(),
  );
  await act(async () =>
    tree.root.findAllByProps({ accessibilityRole: "radio" })[0].props.onPress(),
  );
  expect(select).toHaveBeenCalledWith({ path: ["model"], value: { id: "model-a" } });
  expect(modal.props.visible).toBe(false);
  act(() => tree.unmount());
});

it("shows unavailable reasons without allowing selection and prefers available duplicates", async () => {
  const select = jest.fn();
  mockModelsQuery = {
    data: {
      models: [{ id: "model-a" }],
      unavailableModels: [
        { id: "model-a", unavailableReason: "stale" },
        { id: "model-b", unavailableReason: "A server-provided reason" },
        { id: "model-b", unavailableReason: "duplicate" },
      ],
    },
  };
  const props = {
    chat: { projectId: "p", workflowName: "w" } as Chat,
    disabled: false,
    selected: null,
    params: {},
    selectedPresets: {},
    onOptionsChange: jest.fn(),
    onSelect: select,
  };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<ComposerOptions {...props} />);
  });
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Chat options" }).props.onPress(),
  );
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Model, Agent decides" }).props.onPress(),
  );
  const modelRadios = () =>
    tree.root.findAll(
      (node) => node.props.accessibilityRole === "radio" && node.props.disabled !== undefined,
    );
  let radios = modelRadios();
  expect(radios).toHaveLength(2);
  expect(radios[1].props.disabled).toBe(true);
  expect(radios[1].props.accessibilityState.disabled).toBe(true);
  expect(radios[1].props.onPress).toBeUndefined();
  expect(
    tree.root
      .findAllByType(Text)
      .some((node) => node.props.children === "A server-provided reason"),
  ).toBe(true);
  expect(select).not.toHaveBeenCalled();
  mockModelsQuery = {
    data: { models: [{ id: "model-a" }, { id: "model-b" }], unavailableModels: [] },
  };
  await act(async () => tree.update(<ComposerOptions {...props} />));
  radios = modelRadios();
  expect(radios[1].props.disabled).toBe(false);
  await act(async () => radios[1].props.onPress());
  expect(select).toHaveBeenCalledWith({ path: ["model"], value: { id: "model-b" } });
  act(() => tree.unmount());
  mockModelsQuery = { data: { models: [{ id: "model-a" }] } };
});

it("distinguishes empty, loading and error model states", async () => {
  const props = {
    chat: { projectId: "p", workflowName: "w" } as Chat,
    disabled: false,
    selected: null,
    params: {},
    selectedPresets: {},
    onOptionsChange: jest.fn(),
    onSelect: jest.fn(),
  };
  mockModelsQuery = {
    data: { models: [], unavailableModels: [{ id: "model-b", unavailableReason: "Not eligible" }] },
  };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<ComposerOptions {...props} />);
  });
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Chat options" }).props.onPress(),
  );
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Model, Agent decides" }).props.onPress(),
  );
  const text = () => tree.root.findAllByType(Text).map((node) => node.props.children);
  expect(text()).toContain("No available models.");
  expect(text()).toContain("Not eligible");
  mockModelsQuery = { isLoading: true };
  await act(async () => tree.update(<ComposerOptions {...props} />));
  expect(text()).toContain("Loading models…");
  expect(text()).not.toContain("No available models.");
  mockModelsQuery = { isError: true, refetch: jest.fn() };
  await act(async () => tree.update(<ComposerOptions {...props} />));
  expect(text()).toContain("Couldn’t load models. Tap to retry.");
  expect(text()).not.toContain("No available models.");
  act(() => tree.unmount());
  mockModelsQuery = { data: { models: [{ id: "model-a" }] } };
});

it("offers files without workflow settings and respects disabled access", async () => {
  const addAttachment = jest.fn();
  const props = {
    chat: { projectId: "p", workflowName: "w" } as Chat,
    disabled: false,
    canConfigure: false,
    onAddAttachment: addAttachment,
    selected: null,
    params: {},
    selectedPresets: {},
    onOptionsChange: jest.fn(),
    onSelect: jest.fn(),
  };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<ComposerOptions {...props} />);
  });
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Chat options" }).props.onPress(),
  );
  expect(tree.root.findAllByProps({ accessibilityLabel: "Model, Agent decides" })).toHaveLength(0);
  await act(async () => tree.root.findByProps({ accessibilityLabel: "Files" }).props.onPress());
  const modal = tree.root.findByType(Modal);
  expect(modal.props.visible).toBe(false);
  expect(addAttachment).not.toHaveBeenCalled();
  await act(async () => modal.props.onDismiss());
  expect(addAttachment).toHaveBeenCalledTimes(1);
  await act(async () => tree.update(<ComposerOptions {...props} disabled />));
  expect(tree.root.findByProps({ accessibilityLabel: "Chat options" }).props.disabled).toBe(true);
  act(() => tree.unmount());
});
