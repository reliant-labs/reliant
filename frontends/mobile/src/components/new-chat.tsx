import { fromJson } from "@bufbuild/protobuf";
import { ValueSchema } from "@bufbuild/protobuf/wkt";
import { useQuery } from "@tanstack/react-query";
import { randomUUID } from "expo-crypto";
import { useEffect, useImperativeHandle, useRef, useState, type Ref } from "react";
import { Alert, Keyboard, Pressable, StyleSheet, Text, TextInput, View } from "react-native";

import { MessageRole, type Chat } from "../gen/reliant/v1/chat_pb";
import { WorkflowDraftStatus } from "../gen/reliant/v1/workflow_pb";
import { WorktreeStatus } from "../gen/reliant/v1/worktree_pb";
import { SettingsService } from "../gen/reliant/v1/settings_pb";
import { connectClient } from "../lib/connect";
import { catalog, chats, projects, workflows, worktrees } from "../lib/chats";
import { modeInput } from "../lib/composer-options";
import { modelChoice, modelLabelForId } from "../lib/model-choice";
import { usePalette } from "../lib/theme";
import { useAttachments } from "../lib/use-attachments";
import { Action } from "./action";
import { AttachmentControls, useAttachmentPicker } from "./attachment-controls";
import { ChatSheet } from "./chat-sheet";
import { NativeIcon, NativeIconButton } from "./native-icon";

const settings = connectClient(SettingsService);

export type NewChatHandle = {
  changeProject: (id: string, onAccepted?: () => void) => void;
};

export function NewChat({
  onStart,
  initialProjectId = "",
  orgId,
  ref,
}: {
  onStart: (chat: Chat) => void;
  initialProjectId?: string;
  orgId?: string;
  ref?: Ref<NewChatHandle>;
}) {
  const colors = usePalette();
  const list = useQuery({
    queryKey: ["projects"],
    queryFn: ({ signal }) => projects.listProjects({ orgId, limit: 50 }, { signal }),
  });
  // null is an explicit general chat; "" means no destination has been chosen.
  const [projectId, setProjectId] = useState<string | null>(initialProjectId);
  const general = projectId === null;
  const ownedProjects =
    list.data?.projects.filter((item) => !item.viewerAccess && !item.systemGeneralChat) ?? [];
  const project = ownedProjects.find(({ id }) => id === projectId);
  const hasDestination = general || !!project;
  const [worktreeId, setWorktreeId] = useState("");
  const [workflow, setWorkflow] = useState("");
  const [showContext, setShowContext] = useState(false);
  const [shortcut, setShortcut] = useState<"agent" | "model" | "mode" | null>(null);
  const [section, setSection] = useState<
    "project" | "workspace" | "agent" | "model" | "mode" | null
  >(null);
  const [modelKey, setModelKey] = useState("");
  const [modeChoice, setModeChoice] = useState<{
    name: string;
    value: string;
    workflow: string;
  } | null>(null);
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const attempt = useRef<{ key: string; id: string }>(null);
  const inFlight = useRef<AbortController>(null);
  useEffect(() => () => inFlight.current?.abort(), []);
  const composerOrgId = project?.orgId || orgId;
  const uploads = useAttachments(composerOrgId);
  const openAttachments = useAttachmentPicker(uploads);
  function changeDestination(id: string | null, onAccepted?: () => void) {
    if (inFlight.current) return;
    if (id === projectId) {
      onAccepted?.();
      return;
    }
    if (id && !ownedProjects.some((item) => item.id === id)) return;
    const select = () => {
      if (inFlight.current) return;
      uploads.discard();
      setProjectId(id);
      setWorktreeId("");
      setWorkflow("");
      setModeChoice(null);
      setModelKey("");
      setError("");
      attempt.current = null;
      setSection(null);
      onAccepted?.();
    };
    if (uploads.attachments.length) {
      Alert.alert("Change chat destination?", "Attachments will be removed from this draft.", [
        { text: "Cancel", style: "cancel" },
        { text: "Change destination", style: "destructive", onPress: select },
      ]);
    } else select();
  }
  useImperativeHandle(ref, () => ({ changeProject: changeDestination }));
  const workspaceList = useQuery({
    queryKey: ["chat-worktrees", projectId],
    enabled: !!project && !project.noCheckout,
    queryFn: ({ signal }) =>
      worktrees.listWorktrees({ projectId: project?.id ?? "", limit: 20 }, { signal }),
    // Creation finishes asynchronously, after the creation modal may have closed.
    refetchInterval: (query) =>
      query.state.data?.worktrees.some((item) => item.status === WorktreeStatus.CREATING)
        ? 2_000
        : false,
  });
  const agentList = useQuery({
    queryKey: ["chat-agents", projectId, worktreeId, composerOrgId],
    enabled: !!project,
    queryFn: ({ signal }) =>
      workflows.listWorkflows(
        { projectId: project?.id, worktreeId: worktreeId || undefined, orgId: composerOrgId },
        { signal },
      ),
  });
  const visibleAgents =
    agentList.data?.workflows.filter(
      (item) =>
        !item.isHidden &&
        !item.automationOnly &&
        item.status !== WorkflowDraftStatus.DRAFT &&
        item.name,
    ) ?? [];
  const preferences = useQuery({
    queryKey: ["new-chat-preferences"],
    enabled: !!project && !workflow,
    queryFn: ({ signal }) => settings.getPreferences({}, { signal }),
  });
  const effectiveWorkflow =
    workflow || (preferences.data ? preferences.data.defaultWorkflow || "builtin://agent" : "");
  const definition = useQuery({
    queryKey: ["new-chat-workflow", projectId, worktreeId, effectiveWorkflow],
    enabled: !!project && !!effectiveWorkflow,
    queryFn: ({ signal }) =>
      workflows.getWorkflow(
        { projectId: project?.id ?? "", worktreeId, name: effectiveWorkflow },
        { signal },
      ),
  });
  const mode = definition.data?.parseError ? null : modeInput(definition.data?.workflow?.inputs);
  const selectedMode =
    mode &&
    modeChoice?.workflow === effectiveWorkflow &&
    modeChoice.name === mode.name &&
    mode.choices.includes(modeChoice.value)
      ? modeChoice.value
      : undefined;
  const modelList = useQuery({
    queryKey: ["chat-models", composerOrgId],
    enabled: !!project,
    queryFn: ({ signal }) => catalog.listModels({ orgId: composerOrgId }, { signal }),
  });
  const seen = new Set<string>();
  const models =
    modelList.data?.models.flatMap((item) => {
      const option = modelChoice(item, !!project?.noCheckout);
      if (!option || seen.has(option.key)) return [];
      seen.add(option.key);
      return [option];
    }) ?? [];
  const unavailableModels =
    modelList.data?.unavailableModels?.flatMap((item) => {
      const option = modelChoice(item, !!project?.noCheckout);
      if (!option || seen.has(option.key)) return [];
      seen.add(option.key);
      return [{ ...option, reason: item.unavailableReason }];
    }) ?? [];
  const selectedModel = models.find((item) => item.key === modelKey);
  const sendable = !!text.trim() || uploads.attachmentIds.length > 0;
  const disabled =
    !hasDestination ||
    busy ||
    uploads.isPending ||
    uploads.hasErrors ||
    !sendable ||
    (!!modelKey && !selectedModel) ||
    (!!modeChoice && !selectedMode);

  async function start() {
    if (disabled || inFlight.current || (!general && !project)) return;
    const attachments = uploads.attachmentIds;
    const content = text.trim();
    const params = {
      ...(selectedModel ? { model: fromJson(ValueSchema, selectedModel.selector) } : {}),
      ...(mode && selectedMode ? { [mode.name]: fromJson(ValueSchema, selectedMode) } : {}),
    };
    const destination = project
      ? {
          projectId: project.id,
          orgId: composerOrgId,
          worktreeId: worktreeId || undefined,
          noMachine: project.noCheckout,
          workflow: selectedMode ? effectiveWorkflow : workflow,
          workflowParams: Object.keys(params).length ? params : undefined,
        }
      : { generalChat: true, orgId };
    const key = JSON.stringify([destination, content, attachments]);
    const id = attempt.current?.key === key ? attempt.current.id : randomUUID();
    attempt.current = { key, id };
    const request = new AbortController();
    inFlight.current = request;
    setBusy(true);
    setError("");
    uploads.retain(attachments);
    try {
      const result = await chats.startChat(
        {
          ...destination,
          attachments,
          messages: [{ role: MessageRole.USER, content }],
          clientMessageId: id,
        },
        { signal: request.signal },
      );
      if (request.signal.aborted) return;
      if (!result.chat) throw new Error("No chat returned");
      uploads.clear();
      onStart(result.chat);
    } catch {
      if (!request.signal.aborted)
        setError(
          general
            ? "Couldn’t start the chat. Check that an AI model is available, then try again."
            : "Couldn’t start the chat. Check that the project’s machine and model are available, then try again.",
        );
    } finally {
      inFlight.current = null;
      if (!request.signal.aborted) setBusy(false);
    }
  }

  function finishChoice() {
    if (shortcut) setShowContext(false);
    setSection(null);
  }

  function choice(label: string, checked: boolean, select: () => void, key = label) {
    return (
      <ContextChoice key={key} label={label} checked={checked} disabled={busy} onPress={select} />
    );
  }

  const workspaces =
    workspaceList.data?.worktrees.filter(
      (item) => !item.isMain && item.status === WorktreeStatus.ACTIVE && !item.deletedAt,
    ) ?? [];
  const workspace = workspaces.find((item) => item.id === worktreeId);
  const workspaceName = project?.noCheckout
    ? "No machine"
    : worktreeId
      ? workspace?.name || workspace?.branch || "Selected workspace"
      : "Main workspace";
  const agent = visibleAgents.find((item) => item.name === workflow);
  const agentName = agent?.title || agent?.name || workflow || "Default agent";
  const modelInput = definition.data?.parseError
    ? undefined
    : definition.data?.workflow?.inputs?.model;
  const inheritedId =
    modelInput?.config.case === "modelInput" ? modelInput.config.value.default?.id : undefined;
  const inheritedLabel = modelLabelForId(inheritedId, [
    ...(modelList.data?.models ?? []),
    ...(modelList.data?.unavailableModels ?? []),
  ]);
  const modelName =
    selectedModel?.label ||
    (modelKey ? "Selected model unavailable" : inheritedLabel || "Agent decides");
  const modeName = selectedMode
    ? selectedMode === "plan"
      ? "Plan"
      : selectedMode === "manual"
        ? "Manual"
        : selectedMode
    : modeChoice
      ? "Unavailable"
      : mode
        ? mode.defaultValue === "plan"
          ? "Plan"
          : mode.defaultValue === "manual"
            ? "Manual"
            : "Default"
        : preferences.isPending && !workflow
          ? "Loading"
          : "Unavailable";
  const destinationName = project?.name || (general ? "No project" : "Choose a project");

  function openSetting(key: "agent" | "model" | "mode") {
    Keyboard.dismiss();
    setShortcut(key);
    setSection(key);
    setShowContext(true);
  }
  const chooseGeneral = () => changeDestination(null, () => setShowContext(false));

  function setting(key: NonNullable<typeof section>, label: string, value: string) {
    return (
      <Pressable
        accessibilityRole="button"
        accessibilityState={{ expanded: section === key }}
        onPress={() => setSection(section === key ? null : key)}
        style={styles.setting}
      >
        <Text style={[styles.settingLabel, { color: colors.ink }]}>{label}</Text>
        <Text numberOfLines={1} style={[styles.settingValue, { color: colors.quiet }]}>
          {value}
        </Text>
        <NativeIcon
          name={section === key ? "chevron.down" : "chevron.right"}
          size={12}
          color={colors.quiet}
        />
      </Pressable>
    );
  }

  return (
    <View style={styles.root}>
      <View style={styles.canvas}>
        <Pressable
          accessibilityRole="button"
          accessibilityLabel={
            project
              ? `Change chat context, ${project.name}, ${workspaceName}, ${agentName}, ${modelName}`
              : general
                ? "Change chat context, No project"
                : "Choose a project"
          }
          accessibilityState={{ disabled: busy }}
          disabled={busy}
          onPress={() => {
            Keyboard.dismiss();
            setShortcut(null);
            setSection(null);
            setShowContext(true);
          }}
          style={[styles.context, { backgroundColor: colors.surface, borderColor: colors.border }]}
        >
          <Text numberOfLines={1} style={[styles.contextValue, { color: colors.ink }]}>
            {project ? `${project.name} · ${workspaceName}` : destinationName}
          </Text>
          <NativeIcon name="chevron.down" size={12} color={colors.quiet} />
        </Pressable>
        {!hasDestination ? (
          <Action label="Chat without a project" colors={colors} onPress={chooseGeneral} />
        ) : null}
      </View>
      <ChatSheet
        visible={showContext}
        onClose={() => setShowContext(false)}
        title={
          shortcut === "mode"
            ? "Execution Mode"
            : shortcut === "model"
              ? "Model"
              : shortcut === "agent"
                ? "Agent"
                : "Chat context"
        }
      >
        <View style={styles.settings}>
          {!shortcut ? (
            <>
              <View style={[styles.choices, { backgroundColor: colors.surface }]}>
                {setting("project", "Project", destinationName)}
                {!project || section === "project" ? (
                  <>
                    <ContextChoice
                      label="Chat without a project"
                      checked={general}
                      disabled={busy}
                      onPress={chooseGeneral}
                    />
                    {ownedProjects.map((item) => (
                      <ContextChoice
                        key={item.id}
                        label={item.name}
                        checked={item.id === projectId}
                        disabled={busy}
                        onPress={() => changeDestination(item.id)}
                      />
                    ))}
                  </>
                ) : null}
              </View>
              {list.isPending ? (
                <Text style={{ color: colors.quiet }}>Loading projects…</Text>
              ) : null}
              {list.isError ? (
                <Action
                  label="Retry loading projects"
                  colors={colors}
                  onPress={() => void list.refetch()}
                />
              ) : null}
              {list.isSuccess && !ownedProjects.length ? (
                <Text style={{ color: colors.quiet }}>No projects available.</Text>
              ) : null}
            </>
          ) : null}
          {project ? (
            <>
              {!shortcut ? (
                <>
                  <View style={[styles.choices, { backgroundColor: colors.surface }]}>
                    {project.noCheckout ? (
                      <View style={styles.setting}>
                        <Text style={[styles.settingLabel, { color: colors.ink }]}>Workspace</Text>
                        <Text style={[styles.settingValue, { color: colors.quiet }]}>
                          No machine
                        </Text>
                      </View>
                    ) : (
                      setting("workspace", "Workspace", workspaceName)
                    )}
                    {section === "workspace" && !project.noCheckout
                      ? choice("Main workspace", !worktreeId, () => {
                          if (worktreeId) {
                            setWorktreeId("");
                            setWorkflow("");
                            setModeChoice(null);
                          }
                          finishChoice();
                        })
                      : null}
                    {section === "workspace"
                      ? workspaces.map((item) =>
                          choice(
                            item.name || item.branch,
                            worktreeId === item.id,
                            () => {
                              if (item.id !== worktreeId) {
                                setWorktreeId(item.id);
                                setWorkflow("");
                                setModeChoice(null);
                              }
                              finishChoice();
                            },
                            item.id,
                          ),
                        )
                      : null}
                  </View>
                  {section === "workspace" && workspaceList.isError ? (
                    <Action
                      label="Retry loading workspaces"
                      colors={colors}
                      onPress={() => void workspaceList.refetch()}
                    />
                  ) : null}
                </>
              ) : null}
              {!shortcut || shortcut === "agent" ? (
                <>
                  <View style={[styles.choices, { backgroundColor: colors.surface }]}>
                    {!shortcut ? setting("agent", "Agent", agentName) : null}
                    {section === "agent"
                      ? choice("Default agent", !workflow, () => {
                          if (workflow) setModeChoice(null);
                          setWorkflow("");
                          finishChoice();
                        })
                      : null}
                    {section === "agent"
                      ? visibleAgents.map((item) =>
                          choice(
                            item.title || item.name,
                            workflow === item.name,
                            () => {
                              if (workflow !== item.name) setModeChoice(null);
                              setWorkflow(item.name);
                              finishChoice();
                            },
                            item.name,
                          ),
                        )
                      : null}
                  </View>
                  {section === "agent" && agentList.isError ? (
                    <Action
                      label="Retry loading agents"
                      colors={colors}
                      onPress={() => void agentList.refetch()}
                    />
                  ) : null}
                </>
              ) : null}
              {!shortcut || shortcut === "mode" ? (
                <>
                  <View style={[styles.choices, { backgroundColor: colors.surface }]}>
                    {!shortcut ? setting("mode", "Execution Mode", modeName) : null}
                    {section === "mode" && !effectiveWorkflow && preferences.isError ? (
                      <View style={styles.modeHelp}>
                        <Text style={{ color: colors.quiet }}>
                          Couldn’t load your default agent. Retry or choose an agent.
                        </Text>
                        <Action
                          label="Retry loading default agent"
                          colors={colors}
                          onPress={() => void preferences.refetch()}
                        />
                        <Action
                          label="Choose agent"
                          colors={colors}
                          onPress={() => {
                            setShortcut("agent");
                            setSection("agent");
                          }}
                        />
                      </View>
                    ) : null}
                    {section === "mode" && effectiveWorkflow && definition.isError ? (
                      <View style={styles.modeHelp}>
                        <Text style={{ color: colors.quiet }}>
                          Couldn’t load execution modes for this agent.
                        </Text>
                        <Action
                          label="Retry loading execution modes"
                          colors={colors}
                          disabled={definition.isFetching}
                          onPress={() => void definition.refetch()}
                        />
                      </View>
                    ) : null}
                    {section === "mode" &&
                    !mode &&
                    !modeChoice &&
                    !(effectiveWorkflow ? definition.isError : preferences.isError) ? (
                      <Text style={[styles.modeHelp, { color: colors.quiet }]}>
                        {definition.isPending
                          ? "Loading execution modes…"
                          : "Execution modes are unavailable for this agent."}
                      </Text>
                    ) : null}
                    {section === "mode" && (mode || modeChoice)
                      ? choice("Default", !modeChoice, () => {
                          setModeChoice(null);
                          finishChoice();
                        })
                      : null}
                    {section === "mode" && mode
                      ? mode.choices.map((value) =>
                          choice(
                            value === "plan" ? "Plan" : value === "manual" ? "Manual" : value,
                            selectedMode === value,
                            () => {
                              setModeChoice({
                                name: mode.name,
                                value,
                                workflow: effectiveWorkflow,
                              });
                              finishChoice();
                            },
                            value,
                          ),
                        )
                      : null}
                  </View>
                </>
              ) : null}
              {!shortcut || shortcut === "model" ? (
                <>
                  <View style={[styles.choices, { backgroundColor: colors.surface }]}>
                    {!shortcut ? setting("model", "Model", modelName) : null}
                    {section === "model"
                      ? choice(
                          inheritedLabel ? `Agent default: ${inheritedLabel}` : "Agent decides",
                          !modelKey,
                          () => {
                            setModelKey("");
                            finishChoice();
                          },
                        )
                      : null}
                    {section === "model"
                      ? models.map((item) =>
                          choice(
                            item.label,
                            item.key === modelKey,
                            () => {
                              setModelKey(item.key);
                              finishChoice();
                            },
                            item.key,
                          ),
                        )
                      : null}
                    {section === "model"
                      ? unavailableModels.map((item) => (
                          <ContextChoice
                            key={item.key}
                            label={item.label}
                            description={item.reason}
                            checked={false}
                            disabled
                            onPress={() => {}}
                          />
                        ))
                      : null}
                  </View>
                  {section === "model" && modelList.isSuccess && models.length === 0 ? (
                    <Text style={{ color: colors.quiet }}>No available models.</Text>
                  ) : null}
                  {section === "model" && modelList.isError ? (
                    <Action
                      label="Retry loading models"
                      colors={colors}
                      onPress={() => void modelList.refetch()}
                    />
                  ) : null}
                </>
              ) : null}
            </>
          ) : null}
        </View>
      </ChatSheet>
      <View style={[styles.composerWrap, { backgroundColor: colors.background }]}>
        {project ? (
          <View style={styles.shortcuts}>
            {(
              [
                ["mode", "Mode", modeName],
                ["model", "Model", modelName],
                ["agent", "Agent", agentName],
              ] as const
            ).map(([key, label, value]) => (
              <Pressable
                key={key}
                accessibilityRole="button"
                accessibilityLabel={`${label}: ${value}`}
                disabled={busy}
                accessibilityState={{ disabled: busy }}
                onPress={() => openSetting(key)}
                style={[
                  styles.shortcut,
                  { borderColor: colors.border, backgroundColor: colors.surface },
                ]}
              >
                <Text numberOfLines={1} style={[styles.shortcutText, { color: colors.ink }]}>
                  {label}: {value}
                </Text>
                <NativeIcon name="chevron.down" size={12} color={colors.quiet} />
              </Pressable>
            ))}
          </View>
        ) : null}
        {hasDestination ? <AttachmentControls hidePicker state={uploads} disabled={busy} /> : null}
        {error ? (
          <Text accessibilityRole="alert" style={{ color: colors.danger }}>
            {error}
          </Text>
        ) : null}
        <View
          style={[styles.composer, { backgroundColor: colors.surface, borderColor: colors.border }]}
        >
          <TextInput
            accessibilityLabel="First message"
            multiline
            value={text}
            onChangeText={setText}
            editable={!busy}
            placeholder="Message Reliant…"
            placeholderTextColor={colors.quiet}
            style={[styles.draft, { color: colors.ink }]}
          />
          <View style={styles.composerActions}>
            <NativeIconButton
              name="plus"
              label="Add attachment"
              tone="quiet"
              disabled={busy || !hasDestination}
              onPress={openAttachments}
            />
            <View style={styles.composerSpacer} />
            <NativeIconButton
              name="arrow.up"
              label={busy ? "Starting chat" : "Start chat"}
              tone="accent"
              disabled={disabled}
              onPress={() => void start()}
            />
          </View>
        </View>
      </View>
    </View>
  );
}

function ContextChoice({
  label,
  description,
  checked,
  disabled,
  onPress,
}: {
  label: string;
  description?: string;
  checked: boolean;
  disabled: boolean;
  onPress: () => void;
}) {
  const colors = usePalette();
  return (
    <Pressable
      accessibilityRole="radio"
      accessibilityState={{ checked, disabled }}
      disabled={disabled}
      onPress={disabled ? undefined : onPress}
      style={[styles.choice, { borderBottomColor: colors.border }]}
    >
      <View style={styles.choiceText}>
        <Text style={[styles.option, { color: disabled ? colors.quiet : colors.ink }]}>
          {label}
        </Text>
        {description ? (
          <Text numberOfLines={4} style={{ color: colors.quiet }}>
            {description}
          </Text>
        ) : null}
      </View>
      {checked ? <NativeIcon name="checkmark" size={17} color={colors.action} /> : null}
    </Pressable>
  );
}

const styles = StyleSheet.create({
  root: { flex: 1, width: "100%", maxWidth: 640, alignSelf: "center" },
  canvas: {
    flex: 1,
    alignItems: "center",
    justifyContent: "center",
    paddingHorizontal: 24,
    gap: 18,
  },
  context: {
    flexDirection: "row",
    alignItems: "center",
    alignSelf: "center",
    gap: 7,
    borderWidth: StyleSheet.hairlineWidth,
    borderRadius: 18,
    paddingHorizontal: 12,
    minHeight: 44,
    maxWidth: "100%",
  },
  contextValue: { flexShrink: 1, fontSize: 13, fontWeight: "600" },
  settings: { gap: 8 },
  modeHelp: { paddingHorizontal: 14, paddingVertical: 10, gap: 8 },
  shortcuts: { flexDirection: "row", flexWrap: "wrap", gap: 6 },
  shortcut: {
    minHeight: 44,
    maxWidth: "100%",
    flexDirection: "row",
    alignItems: "center",
    gap: 6,
    borderWidth: StyleSheet.hairlineWidth,
    borderRadius: 18,
    paddingHorizontal: 12,
  },
  shortcutText: { flexShrink: 1, fontSize: 13, fontWeight: "600" },
  setting: {
    minHeight: 50,
    flexDirection: "row",
    alignItems: "center",
    gap: 10,
    paddingHorizontal: 14,
  },
  settingLabel: { fontSize: 16, fontWeight: "500" },
  settingValue: { flex: 1, textAlign: "right", fontSize: 15 },
  choices: { borderRadius: 12, overflow: "hidden" },
  choice: {
    minHeight: 48,
    flexDirection: "row",
    alignItems: "center",
    justifyContent: "space-between",
    gap: 12,
    paddingHorizontal: 12,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  choiceText: { flex: 1, gap: 3, paddingVertical: 8 },
  option: { fontSize: 16, flexShrink: 1 },
  composerWrap: { paddingHorizontal: 16, paddingBottom: 12, paddingTop: 6, gap: 8 },
  composer: {
    borderWidth: StyleSheet.hairlineWidth,
    borderRadius: 22,
    padding: 3,
  },
  composerActions: { flexDirection: "row", alignItems: "center" },
  composerSpacer: { flex: 1 },
  draft: {
    minHeight: 44,
    maxHeight: 140,
    paddingTop: 11,
    paddingHorizontal: 12,
    fontSize: 16,
  },
});
