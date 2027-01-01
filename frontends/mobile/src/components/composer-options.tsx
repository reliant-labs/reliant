import type { JsonValue } from "@bufbuild/protobuf";
import { useQuery } from "@tanstack/react-query";
import { useRef, useState, type ReactNode } from "react";
import { Keyboard, Platform, Pressable, StyleSheet, Text, View } from "react-native";
import type { Chat } from "../gen/reliant/v1/chat_pb";
import type { ModelInfo } from "../gen/reliant/v1/catalog_pb";
import { catalog, presets, workflows } from "../lib/chats";
import {
  modeInput,
  modelInputPath,
  presetParams,
  selectedModelValue,
} from "../lib/composer-options";
import { modelChoice, modelLabelForId } from "../lib/model-choice";
import { usePalette } from "../lib/theme";
import { ChatSheet } from "./chat-sheet";
import { NativeIcon } from "./native-icon";
import { ComposerWorkflowSettings } from "./composer-workflow-settings";
import { eligibleWorkflowScalars, type WorkflowScalarValue } from "../lib/workflow-settings";
import type { Input } from "../gen/reliant/v1/workflow_v2_pb";

export type ModelSelection = { path: string[]; value: JsonValue };

type Page = "root" | "mode" | "preset" | "model" | "settings";

export function ComposerOptions({
  chat,
  disabled,
  canConfigure = true,
  onAddAttachment,
  onAddPhotos,
  selected,
  params,
  selectedPresets,
  onOptionsChange,
  onSelect,
  scalarInputs,
  scalarScopeKey,
  scalarDraft,
  onScalarChange,
  children,
}: {
  chat: Chat;
  disabled: boolean;
  canConfigure?: boolean;
  onAddAttachment?: () => void;
  onAddPhotos?: () => void;
  selected: ModelSelection | null;
  params: Record<string, JsonValue>;
  selectedPresets: Record<string, string>;
  onOptionsChange: (
    params: Record<string, JsonValue>,
    presets: Record<string, string>,
    replacesModel: boolean,
    presetKeys?: readonly string[],
  ) => void;
  onSelect: (selection: ModelSelection) => void;
  scalarInputs?: Record<string, Input>;
  scalarScopeKey?: string;
  scalarDraft?: Readonly<Record<string, WorkflowScalarValue>>;
  onScalarChange?: (name: string, value: WorkflowScalarValue | undefined) => void;
  children?: ReactNode;
}) {
  const colors = usePalette();
  const [open, setOpen] = useState(false);
  const [page, setPage] = useState<Page>("root");
  const afterDismiss = useRef<(() => void) | null>(null);
  const [access, setAccess] = useState({ disabled, canConfigure });
  if (access.disabled !== disabled || access.canConfigure !== canConfigure) {
    setAccess({ disabled, canConfigure });
    setOpen(false);
    setPage("root");
  }
  const name = chat.selection?.workflowName || chat.workflowName || "";
  const definition = useQuery({
    queryKey: ["composer-workflow", chat.projectId, chat.worktreeId, name],
    enabled: !disabled && canConfigure && !!chat.projectId && !!name,
    queryFn: ({ signal }) =>
      workflows.getWorkflow(
        { projectId: chat.projectId, worktreeId: chat.worktreeId, name },
        { signal },
      ),
  });
  const path = definition.data?.parseError
    ? null
    : modelInputPath(definition.data?.workflow?.inputs);
  const models = useQuery({
    queryKey: ["chat-models", chat.orgId],
    enabled: !disabled && canConfigure && !!path,
    queryFn: ({ signal }) => catalog.listModels({ orgId: chat.orgId || undefined }, { signal }),
  });
  const workflow = definition.data?.parseError ? undefined : definition.data?.workflow;
  const mode = modeInput(workflow?.inputs);
  const tag = workflow?.presets?.tag;
  const presetList = useQuery({
    queryKey: ["composer-presets", chat.projectId],
    enabled: !disabled && canConfigure && !!tag && !!chat.projectId,
    queryFn: ({ signal }) => presets.listPresets({ projectId: chat.projectId }, { signal }),
  });
  const hasScalarSettings =
    canConfigure &&
    !!onScalarChange &&
    Object.keys(eligibleWorkflowScalars(scalarInputs ?? {})).length > 0;
  const hasSettings = canConfigure && !!(path || mode || tag || hasScalarSettings);
  if (!onAddAttachment && !onAddPhotos && !hasSettings) return <>{children}</>;
  const seen = new Set<string>();
  const toChoices = (items: ModelInfo[], unavailable: boolean) =>
    items.flatMap((model) => {
      if (model.local) return [];
      const choice = modelChoice(model, chat.noMachine);
      if (!choice || seen.has(choice.key)) return [];
      seen.add(choice.key);
      return [{ ...choice, model, unavailable }];
    });
  // Available entries win when the catalog returns the same selector in both lists.
  const choices = models.data ? toChoices(models.data.models, false) : [];
  const unavailableChoices = models.data
    ? toChoices(models.data.unavailableModels ?? [], true)
    : [];
  let current: JsonValue | undefined = chat.selection?.params;
  for (const part of path ?? []) {
    current =
      current && typeof current === "object" && !Array.isArray(current) ? current[part] : undefined;
  }
  const currentMode = mode
    ? mode.name in params
      ? params[mode.name] === null
        ? mode.defaultValue
        : params[mode.name]
      : (chat.selection?.params?.[mode.name] ?? mode.defaultValue)
    : undefined;
  const chosen =
    selected && JSON.stringify(selected.path) === JSON.stringify(path)
      ? selected.value
      : path?.length === 1 && path[0] in params
        ? params[path[0]]
        : current;
  const modeLabel = (value: string) =>
    value === "plan" ? "Plan" : value === "manual" ? "Manual" : value;
  const chosenId =
    chosen && typeof chosen === "object" && !Array.isArray(chosen) ? chosen.id : chosen;
  const modelValue =
    choices.find((c) => JSON.stringify(chosen) === c.key)?.label ||
    modelLabelForId(chosenId, [
      ...(models.data?.models ?? []),
      ...(models.data?.unavailableModels ?? []),
    ]) ||
    (chosen == null ? "Agent decides" : "Selected model");
  const modeValue = mode?.choices.includes(String(currentMode))
    ? modeLabel(String(currentMode))
    : "Default";
  const openPage = (target: Page) => {
    Keyboard.dismiss();
    setPage(target);
    setOpen(true);
  };
  const close = () => {
    setOpen(false);
    setPage("root");
  };
  const attachmentTile = (label: string, pick: () => void) => (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={label}
      disabled={disabled}
      onPress={() => {
        if (disabled) return;
        // UIKit cannot present the picker from a still-dismissing form sheet.
        if (Platform.OS === "ios") afterDismiss.current = pick;
        close();
        if (Platform.OS !== "ios") pick();
      }}
      style={[styles.attachment, { backgroundColor: colors.surface, borderColor: colors.border }]}
    >
      <NativeIcon
        name={label === "Photos" ? "photo" : "paperclip"}
        size={20}
        color={colors.quiet}
      />
      <Text style={[styles.label, { color: colors.ink }]}>{label}</Text>
    </Pressable>
  );
  const setting = (target: Page, label: string, value: string) => (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={`${label}, ${value}`}
      onPress={() => setPage(target)}
      style={[styles.row, { borderBottomColor: colors.border }]}
    >
      <Text style={[styles.label, { color: colors.ink }]}>{label}</Text>
      <Text numberOfLines={1} style={[styles.value, { color: colors.quiet }]}>
        {value}
      </Text>
      <NativeIcon name="chevron.right" size={12} color={colors.quiet} />
    </Pressable>
  );
  const choice = (
    label: string,
    checked: boolean,
    select: () => void,
    description?: string,
    key = label,
    unavailable = false,
  ) => (
    <Pressable
      key={key}
      accessibilityRole="radio"
      accessibilityState={{ checked, disabled: unavailable }}
      disabled={unavailable}
      onPress={unavailable ? undefined : select}
      style={[styles.row, { borderBottomColor: colors.border }]}
    >
      <View style={styles.choiceText}>
        <Text style={[styles.label, { color: unavailable ? colors.quiet : colors.ink }]}>
          {label}
        </Text>
        {description ? (
          <Text numberOfLines={unavailable ? 4 : 2} style={{ color: colors.quiet }}>
            {description}
          </Text>
        ) : null}
      </View>
      {checked ? <NativeIcon name="checkmark" size={17} color={colors.action} /> : null}
    </Pressable>
  );
  return (
    <>
      <View style={styles.composerRow}>
        <Pressable
          accessibilityRole="button"
          accessibilityLabel="Chat options"
          accessibilityState={{ disabled, expanded: open }}
          disabled={disabled}
          onPress={() => openPage("root")}
          style={styles.button}
        >
          <NativeIcon name="plus" size={20} color={colors.quiet} />
        </Pressable>
        {children}
      </View>
      {canConfigure && (mode || path) ? (
        <View style={styles.quickSettings}>
          {mode ? (
            <Pressable
              accessibilityRole="button"
              accessibilityLabel={`Mode: ${modeValue}`}
              accessibilityState={{ disabled }}
              disabled={disabled}
              onPress={() => openPage("mode")}
              style={[styles.quickSetting, { borderColor: colors.border }]}
            >
              <Text style={[styles.quickText, { color: colors.quiet }]}>Mode: {modeValue}</Text>
            </Pressable>
          ) : null}
          {path ? (
            <Pressable
              accessibilityRole="button"
              accessibilityLabel={`Model: ${modelValue}`}
              accessibilityState={{ disabled }}
              disabled={disabled}
              onPress={() => openPage("model")}
              style={[styles.quickSetting, { borderColor: colors.border }]}
            >
              <Text style={[styles.quickText, { color: colors.quiet }]}>Model: {modelValue}</Text>
            </Pressable>
          ) : null}
        </View>
      ) : null}
      <ChatSheet
        visible={open && !disabled}
        onClose={close}
        onDismiss={() => {
          const pick = afterDismiss.current;
          afterDismiss.current = null;
          if (!disabled) pick?.();
        }}
        onBack={page === "root" ? undefined : () => setPage("root")}
        title={
          page === "root"
            ? "Chat options"
            : page === "mode"
              ? "Mode"
              : page === "preset"
                ? "Preset"
                : page === "settings"
                  ? "Extra settings"
                  : "Model"
        }
      >
        {page === "root" ? (
          <View style={styles.root}>
            {onAddAttachment || onAddPhotos ? (
              <View style={styles.attachments}>
                {onAddPhotos ? attachmentTile("Photos", onAddPhotos) : null}
                {onAddAttachment ? attachmentTile("Files", onAddAttachment) : null}
              </View>
            ) : null}
            {hasSettings ? (
              <View
                style={[
                  styles.group,
                  { backgroundColor: colors.surface, borderColor: colors.border },
                ]}
              >
                {path ? setting("model", "Model", modelValue) : null}
                {tag ? setting("preset", "Preset", selectedPresets[""] || "None") : null}
                {mode ? setting("mode", "Mode", modeValue) : null}
                {hasScalarSettings ? setting("settings", "Extra settings", "") : null}
              </View>
            ) : null}
          </View>
        ) : null}
        {page === "settings" && hasScalarSettings && scalarInputs && onScalarChange ? (
          <ComposerWorkflowSettings
            key={scalarScopeKey}
            inputs={scalarInputs}
            values={{ ...chat.selection?.params, ...params, ...scalarDraft }}
            resettableNames={Object.keys(scalarDraft ?? {})}
            excludedNames={[]}
            onValueChange={onScalarChange}
          />
        ) : null}
        {page === "mode" && mode ? (
          <View style={[styles.group, { backgroundColor: colors.surface }]}>
            {choice("Default", !mode.choices.includes(String(currentMode)), () => {
              onOptionsChange({ ...params, [mode.name]: null }, selectedPresets, false);
              setPage("root");
            })}
            {mode.choices.map((value) =>
              choice(
                modeLabel(value),
                currentMode === value,
                () => {
                  onOptionsChange(
                    { ...params, [mode.name]: currentMode === value ? null : value },
                    selectedPresets,
                    false,
                  );
                  setPage("root");
                },
                undefined,
                value,
              ),
            )}
          </View>
        ) : null}
        {page === "preset" && tag ? (
          <>
            {presetList.isLoading ? (
              <Text style={{ color: colors.quiet }}>Loading presets…</Text>
            ) : null}
            {presetList.isError ? (
              <Pressable accessibilityRole="button" onPress={() => void presetList.refetch()}>
                <Text style={{ color: colors.danger }}>Couldn’t load presets. Tap to retry.</Text>
              </Pressable>
            ) : null}
            {selectedPresets[""]?.includes("{{") ? (
              <Text style={{ color: colors.quiet }}>
                This preset uses an expression. Change it on the web.
              </Text>
            ) : (
              <View style={[styles.group, { backgroundColor: colors.surface }]}>
                {presetList.data?.presets
                  .filter((preset) => preset.tag === tag && !preset.isHidden)
                  .map((preset) =>
                    choice(
                      preset.name,
                      selectedPresets[""] === preset.name,
                      () => {
                        const additions = presetParams(preset);
                        onOptionsChange(
                          { ...params, ...additions },
                          { ...selectedPresets, "": preset.name },
                          "model" in additions,
                          Object.keys(additions),
                        );
                        setPage("root");
                      },
                      preset.description,
                      preset.name,
                    ),
                  )}
              </View>
            )}
          </>
        ) : null}
        {page === "model" && path ? (
          <>
            {models.isLoading ? <Text style={{ color: colors.quiet }}>Loading models…</Text> : null}
            {models.isError ? (
              <Pressable accessibilityRole="button" onPress={() => void models.refetch()}>
                <Text style={{ color: colors.danger }}>Couldn’t load models. Tap to retry.</Text>
              </Pressable>
            ) : null}
            {!models.isLoading && !models.isError && choices.length === 0 ? (
              <Text style={{ color: colors.quiet }}>No available models.</Text>
            ) : null}
            <View style={[styles.group, { backgroundColor: colors.surface }]}>
              {[...choices, ...unavailableChoices].map((item) =>
                choice(
                  item.label,
                  JSON.stringify(chosen) === item.key,
                  () => {
                    onSelect({
                      path,
                      value: selectedModelValue(chosen, item.selector, item.model),
                    });
                    close();
                  },
                  item.unavailable ? item.model.unavailableReason : undefined,
                  item.key,
                  item.unavailable,
                ),
              )}
            </View>
          </>
        ) : null}
      </ChatSheet>
    </>
  );
}

const styles = StyleSheet.create({
  composerRow: { flexDirection: "row", alignItems: "flex-end", gap: 2 },
  quickSettings: { flexDirection: "row", flexWrap: "wrap", paddingHorizontal: 4, gap: 4 },
  quickSetting: {
    minHeight: 44,
    minWidth: 44,
    maxWidth: "100%",
    justifyContent: "center",
    paddingHorizontal: 10,
    borderWidth: StyleSheet.hairlineWidth,
    borderRadius: 12,
  },
  quickText: { fontSize: 13 },
  button: { minWidth: 44, minHeight: 44, alignItems: "center", justifyContent: "center" },
  root: { gap: 12 },
  attachments: { flexDirection: "row", flexWrap: "wrap", gap: 10 },
  attachment: {
    flexGrow: 1,
    paddingHorizontal: 12,
    minHeight: 72,
    borderWidth: StyleSheet.hairlineWidth,
    borderRadius: 12,
    alignItems: "center",
    justifyContent: "center",
    gap: 6,
  },
  group: { borderRadius: 12, borderWidth: StyleSheet.hairlineWidth, overflow: "hidden" },
  row: {
    minHeight: 50,
    paddingHorizontal: 14,
    paddingVertical: 10,
    flexDirection: "row",
    alignItems: "center",
    gap: 10,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  label: { fontSize: 16, fontWeight: "500" },
  value: { flex: 1, textAlign: "right", fontSize: 15 },
  choiceText: { flex: 1, gap: 3 },
});
