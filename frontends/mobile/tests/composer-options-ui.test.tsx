import { expect, it, jest } from "@jest/globals";
import { Modal } from "react-native";
import { act, create } from "react-test-renderer";
import type { Chat } from "../src/gen/reliant/v1/chat_pb";
import { ComposerOptions } from "../src/components/composer-options";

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
  modelChoice: (model: { id: string }) => ({
    key: JSON.stringify({ id: model.id }),
    selector: { id: model.id },
    label: model.id,
  }),
}));
jest.mock("@tanstack/react-query", () => ({
  useQuery: ({ queryKey }: { queryKey: string[] }) => ({
    data:
      queryKey[0] === "composer-workflow"
        ? { workflow: { presets: { tag: "agent" } } }
        : queryKey[0] === "composer-presets"
          ? { presets: [{ name: "reviewer", tag: "agent", description: "Review changes" }] }
          : { models: [{ id: "model-a" }] },
  }),
}));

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
  expect(change).toHaveBeenCalledWith({ mode: "plan" }, { "": "reviewer" }, false);
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Model, Default" }).props.onPress(),
  );
  await act(async () =>
    tree.root.findAllByProps({ accessibilityRole: "radio" })[0].props.onPress(),
  );
  expect(select).toHaveBeenCalledWith({ path: ["model"], value: { id: "model-a" } });
  expect(modal.props.visible).toBe(false);
  act(() => tree.unmount());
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
  expect(tree.root.findAllByProps({ accessibilityLabel: "Model, Default" })).toHaveLength(0);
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
