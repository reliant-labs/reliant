import { fromJson } from "@bufbuild/protobuf";
import { ValueSchema } from "@bufbuild/protobuf/wkt";
import { useQuery } from "@tanstack/react-query";
import { randomUUID } from "expo-crypto";
import { useEffect, useRef, useState } from "react";
import {
  Alert,
  Modal,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  View,
} from "react-native";

import { MessageRole, type Chat } from "../gen/reliant/v1/chat_pb";
import { WorkflowDraftStatus } from "../gen/reliant/v1/workflow_pb";
import { WorktreeStatus } from "../gen/reliant/v1/worktree_pb";
import { catalog, chats, projects, workflows, worktrees } from "../lib/chats";
import { modelChoice } from "../lib/model-choice";
import { usePalette } from "../lib/theme";
import { useAttachments } from "../lib/use-attachments";
import { Action } from "./action";
import { AttachmentControls, useAttachmentPicker } from "./attachment-controls";
import { NativeIcon, NativeIconButton } from "./native-icon";

export function NewChat({
  onStart,
  initialProjectId = "",
}: {
  onStart: (chat: Chat) => void;
  initialProjectId?: string;
}) {
  const colors = usePalette();
  const list = useQuery({
    queryKey: ["projects"],
    queryFn: ({ signal }) => projects.listProjects({ limit: 50 }, { signal }),
  });
  const [projectId, setProjectId] = useState(initialProjectId);
  const ownedProjects = list.data?.projects.filter((item) => !item.viewerAccess) ?? [];
  const project = ownedProjects.find(({ id }) => id === projectId);
  const [worktreeId, setWorktreeId] = useState("");
  const [workflow, setWorkflow] = useState("");
  const [showContext, setShowContext] = useState(false);
  const [section, setSection] = useState<"project" | "workspace" | "agent" | "model" | null>(null);
  const [modelKey, setModelKey] = useState("");
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const attempt = useRef<{ key: string; id: string }>(null);
  const inFlight = useRef<AbortController>(null);
  useEffect(() => () => inFlight.current?.abort(), []);
  const uploads = useAttachments(project?.orgId);
  const openAttachments = useAttachmentPicker(uploads);
  const workspaceList = useQuery({
    queryKey: ["chat-worktrees", projectId],
    enabled: !!project && !project.noCheckout,
    queryFn: ({ signal }) => worktrees.listWorktrees({ projectId, limit: 20 }, { signal }),
  });
  const agentList = useQuery({
    queryKey: ["chat-agents", projectId, worktreeId, project?.orgId],
    enabled: !!projectId,
    queryFn: ({ signal }) =>
      workflows.listWorkflows(
        { projectId, worktreeId: worktreeId || undefined, orgId: project?.orgId },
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
  const modelList = useQuery({
    queryKey: ["chat-models", project?.orgId],
    enabled: !!project,
    queryFn: ({ signal }) => catalog.listModels({ orgId: project?.orgId }, { signal }),
  });
  const models =
    modelList.data?.models.flatMap((item) => {
      const option = modelChoice(item, !!project?.noCheckout);
      return option ? [option] : [];
    }) ?? [];
  const selectedModel = models.find((item) => item.key === modelKey);
  const sendable = !!text.trim() || uploads.attachmentIds.length > 0;
  const disabled =
    !project ||
    busy ||
    uploads.isPending ||
    uploads.hasErrors ||
    !sendable ||
    (!!modelKey && !selectedModel);

  async function start() {
    if (!project || disabled || inFlight.current) return;
    const attachments = uploads.attachmentIds;
    const content = text.trim();
    const key = JSON.stringify([project.id, worktreeId, workflow, modelKey, content, attachments]);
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
          projectId: project.id,
          orgId: project.orgId || undefined,
          worktreeId: worktreeId || undefined,
          noMachine: project.noCheckout,
          workflow,
          workflowParams: selectedModel
            ? { model: fromJson(ValueSchema, selectedModel.selector) }
            : undefined,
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
          "Couldn’t start the chat. Check that the project’s machine and model are available, then try again.",
        );
    } finally {
      inFlight.current = null;
      if (!request.signal.aborted) setBusy(false);
    }
  }

  function choice(label: string, checked: boolean, select: () => void, key = label) {
    return (
      <Pressable
        key={key}
        accessibilityRole="radio"
        accessibilityState={{ checked, disabled: busy }}
        disabled={busy}
        onPress={select}
        style={[styles.choice, { borderBottomColor: colors.border }]}
      >
        <Text style={[styles.option, { color: colors.ink }]}>{label}</Text>
        {checked ? <NativeIcon name="checkmark" size={17} color={colors.action} /> : null}
      </Pressable>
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
  const modelName =
    selectedModel?.label || (modelKey ? "Selected model unavailable" : "Default model");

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
        <View accessible={false} style={[styles.brand, { backgroundColor: colors.ink }]}>
          <Text style={[styles.brandLetter, { color: colors.background }]}>R</Text>
        </View>
        <Text accessibilityRole="header" style={[styles.title, { color: colors.ink }]}>
          What are we working on?
        </Text>
        <Pressable
          accessibilityRole="button"
          accessibilityLabel={
            project
              ? `Change chat context, ${project.name}, ${workspaceName}, ${agentName}, ${modelName}`
              : "Choose a project, required"
          }
          accessibilityState={{ disabled: busy }}
          disabled={busy}
          onPress={() => setShowContext(true)}
          style={[styles.context, { backgroundColor: colors.surface, borderColor: colors.border }]}
        >
          <Text numberOfLines={1} style={[styles.contextValue, { color: colors.ink }]}>
            {project ? `${project.name} · ${workspaceName}` : "Choose a project to start"}
          </Text>
          <NativeIcon name="chevron.down" size={12} color={colors.quiet} />
        </Pressable>
      </View>
      <Modal
        visible={showContext}
        animationType="slide"
        presentationStyle="pageSheet"
        onRequestClose={() => setShowContext(false)}
      >
        <View style={[styles.sheet, { backgroundColor: colors.background }]}>
          <View style={styles.sheetHeader}>
            <Text accessibilityRole="header" style={[styles.sheetTitle, { color: colors.ink }]}>
              Chat context
            </Text>
            <Pressable
              accessibilityRole="button"
              accessibilityLabel="Done"
              onPress={() => setShowContext(false)}
              hitSlop={12}
            >
              <Text style={[styles.done, { color: colors.action }]}>Done</Text>
            </Pressable>
          </View>
          <ScrollView keyboardShouldPersistTaps="handled" contentContainerStyle={styles.settings}>
            <View style={[styles.choices, { backgroundColor: colors.surface }]}>
              {setting("project", "Project", project?.name || "Required")}
              {!project || section === "project"
                ? ownedProjects.map((item) =>
                    choice(
                      item.name,
                      item.id === projectId,
                      () => {
                        if (item.id === projectId) return;
                        const select = () => {
                          uploads.discard();
                          setProjectId(item.id);
                          setWorktreeId("");
                          setWorkflow("");
                          setModelKey("");
                          setSection(null);
                        };
                        if (uploads.attachments.length) {
                          Alert.alert(
                            "Change project?",
                            "Attachments will be removed from this draft.",
                            [
                              { text: "Cancel", style: "cancel" },
                              { text: "Change project", style: "destructive", onPress: select },
                            ],
                          );
                        } else select();
                      },
                      item.id,
                    ),
                  )
                : null}
            </View>
            {list.isPending ? <Text style={{ color: colors.quiet }}>Loading projects…</Text> : null}
            {list.isError ? (
              <Action
                label="Retry loading projects"
                colors={colors}
                onPress={() => void list.refetch()}
              />
            ) : null}
            {list.isSuccess && !ownedProjects.length ? (
              <Text style={{ color: colors.quiet }}>
                Add a project in Reliant before starting an agent chat.
              </Text>
            ) : null}
            {project ? (
              <>
                <View style={[styles.choices, { backgroundColor: colors.surface }]}>
                  {project.noCheckout ? (
                    <View style={styles.setting}>
                      <Text style={[styles.settingLabel, { color: colors.ink }]}>Workspace</Text>
                      <Text style={[styles.settingValue, { color: colors.quiet }]}>No machine</Text>
                    </View>
                  ) : (
                    setting("workspace", "Workspace", workspaceName)
                  )}
                  {section === "workspace" && !project.noCheckout
                    ? choice("Main workspace", !worktreeId, () => {
                        if (worktreeId) {
                          setWorktreeId("");
                          setWorkflow("");
                        }
                        setSection(null);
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
                            }
                            setSection(null);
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
                <View style={[styles.choices, { backgroundColor: colors.surface }]}>
                  {setting("agent", "Agent", agentName)}
                  {section === "agent"
                    ? choice("Default agent", !workflow, () => {
                        setWorkflow("");
                        setSection(null);
                      })
                    : null}
                  {section === "agent"
                    ? visibleAgents.map((item) =>
                        choice(
                          item.title || item.name,
                          workflow === item.name,
                          () => {
                            setWorkflow(item.name);
                            setSection(null);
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
                <View style={[styles.choices, { backgroundColor: colors.surface }]}>
                  {setting("model", "Model", modelName)}
                  {section === "model"
                    ? choice("Workflow default model", !modelKey, () => {
                        setModelKey("");
                        setSection(null);
                      })
                    : null}
                  {section === "model"
                    ? models.map((item) =>
                        choice(
                          item.label,
                          item.key === modelKey,
                          () => {
                            setModelKey(item.key);
                            setSection(null);
                          },
                          item.key,
                        ),
                      )
                    : null}
                </View>
                {section === "model" && modelList.isError ? (
                  <Action
                    label="Retry loading models"
                    colors={colors}
                    onPress={() => void modelList.refetch()}
                  />
                ) : null}
              </>
            ) : null}
          </ScrollView>
        </View>
      </Modal>
      <View style={[styles.composerWrap, { backgroundColor: colors.background }]}>
        {project ? <AttachmentControls hidePicker state={uploads} disabled={busy} /> : null}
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
              disabled={busy || !project}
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

const styles = StyleSheet.create({
  root: { flex: 1, width: "100%", maxWidth: 640, alignSelf: "center" },
  canvas: {
    flex: 1,
    alignItems: "center",
    justifyContent: "center",
    paddingHorizontal: 24,
    gap: 18,
  },
  brand: {
    width: 48,
    height: 48,
    borderRadius: 14,
    alignItems: "center",
    justifyContent: "center",
  },
  brandLetter: { fontSize: 25, fontWeight: "700" },
  title: {
    fontSize: 28,
    lineHeight: 34,
    fontWeight: "600",
    letterSpacing: -0.6,
    textAlign: "center",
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
  sheet: { flex: 1 },
  sheetHeader: {
    width: "100%",
    maxWidth: 640,
    alignSelf: "center",
    minHeight: 56,
    flexDirection: "row",
    alignItems: "center",
    justifyContent: "space-between",
    paddingHorizontal: 20,
  },
  sheetTitle: { fontSize: 17, fontWeight: "600" },
  done: { fontSize: 17, fontWeight: "600" },
  settings: {
    width: "100%",
    maxWidth: 640,
    alignSelf: "center",
    paddingHorizontal: 20,
    paddingBottom: 32,
    gap: 8,
  },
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
