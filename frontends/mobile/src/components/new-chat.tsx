import { fromJson } from "@bufbuild/protobuf";
import { ValueSchema } from "@bufbuild/protobuf/wkt";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { randomUUID } from "expo-crypto";
import {
  useCallback,
  useEffect,
  useImperativeHandle,
  useLayoutEffect,
  useRef,
  useState,
  type Ref,
} from "react";
import { Alert, Keyboard, Pressable, StyleSheet, Text, TextInput, View } from "react-native";

import type { ProjectGroup } from "../gen/reliant/v1/project_group_pb";
import { MessageRole, type Chat } from "../gen/reliant/v1/chat_pb";
import { WorkflowDraftStatus } from "../gen/reliant/v1/workflow_pb";
import { WorktreeStatus } from "../gen/reliant/v1/worktree_pb";
import { SettingsService } from "../gen/reliant/v1/settings_pb";
import { connectClient } from "../lib/connect";
import { catalog, chats, projects, workflows, worktrees } from "../lib/chats";
import { modeInput } from "../lib/composer-options";
import {
  nativeWorkflowSettings,
  validWorkflowScalar,
  type WorkflowScalarValue,
} from "../lib/workflow-settings";
import { modelChoice, modelLabelForId } from "../lib/model-choice";
import { usePalette } from "../lib/theme";
import { useAttachments } from "../lib/use-attachments";
import { Action } from "./action";
import { AttachmentControls, useAttachmentPicker } from "./attachment-controls";
import { ChatSheet } from "./chat-sheet";
import { CreateWorkspace } from "./create-workspace";
import { ComposerWorkflowSettings } from "./composer-workflow-settings";
import { NativeIcon, NativeIconButton } from "./native-icon";
import { useShell } from "../shell/context";

// Keep in sync with workflow.RuntimeInjectedInputs; underscore-prefixed keys are reserved.
const protectedInputs = new Set([
  "project_path",
  "worktree_path",
  "worktree_branch",
  "chat_id",
  "workflow_id",
  "unique_activity_id",
  "spawned_by",
  "session_daemon_id",
  "machine_pool",
  "unattended",
]);

const settings = connectClient(SettingsService);

export type NewChatHandle = {
  changeProject: (id: string, onAccepted?: () => void) => void;
  changeGroup: (id: string, onAccepted?: () => void) => void;
};

export function NewChat({
  onStart,
  initialProjectId = "",
  initialGroupId,
  groups,
  orgId,
  canCreateWorkspace = false,
  ref,
}: {
  onStart: (chat: Chat) => void;
  initialProjectId?: string;
  initialGroupId?: string;
  /** The project groups a chat can start on; undefined while loading. */
  groups?: readonly ProjectGroup[];
  orgId?: string;
  canCreateWorkspace?: boolean;
  ref?: Ref<NewChatHandle>;
}) {
  const colors = usePalette();
  const list = useQuery({
    queryKey: ["projects"],
    queryFn: ({ signal }) => projects.listProjects({ orgId, limit: 50 }, { signal }),
  });
  // null is an explicit general chat; "" means no destination has been chosen.
  const [chosenProjectId, setProjectId] = useState<string | null>(initialProjectId);
  const [groupId, setGroupId] = useState(initialGroupId);
  const ownedProjects =
    list.data?.projects.filter((item) => !item.viewerAccess && !item.systemGeneralChat) ?? [];
  // A group the person can work in: its first project of theirs is the chat's
  // primary one, as the server picks it, so agents and models are that project's.
  const primaryOf = (item: ProjectGroup) =>
    item.memberProjectIds.find((id) => ownedProjects.some((owned) => owned.id === id));
  const workGroups = groups?.filter(primaryOf) ?? [];
  const group = workGroups.find(({ id }) => id === groupId);
  const projectId = group ? (primaryOf(group) ?? "") : chosenProjectId;
  const general = projectId === null;
  const project = ownedProjects.find(({ id }) => id === projectId);
  const hasDestination = general || !!project;
  const [worktreeId, setWorktreeId] = useState("");
  const [workspaceLabel, setWorkspaceLabel] = useState("");
  const [workflow, setWorkflow] = useState("");
  const [showContext, setShowContext] = useState(false);
  const [showWorkflowSettings, setShowWorkflowSettings] = useState(false);
  const [scalarDraft, setScalarDraft] = useState<{
    scope: string;
    values: Record<string, WorkflowScalarValue>;
  }>({ scope: "", values: {} });
  const scalarDraftRef = useRef(scalarDraft);
  const [creatingWorkspace, setCreatingWorkspace] = useState(false);
  const [pendingWorkspace, setPendingWorkspace] = useState<{
    id: string;
    projectId: string;
    orgId?: string;
    startedAt: number;
    lifetime: string;
  } | null>(null);
  const [workspaceError, setWorkspaceError] = useState("");
  const [creationKeys] = useState(() => new Map<string, string>());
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
  const eligibleWorkspaceCreation =
    !!project &&
    canCreateWorkspace &&
    !list.isError &&
    project.isGitRepo &&
    !project.noCheckout &&
    (!orgId || !project.orgId || project.orgId === orgId);
  const uploads = useAttachments(composerOrgId);
  const openAttachments = useAttachmentPicker(uploads);
  function changeDestination(id: string | null, onAccepted?: () => void, nextGroup?: string) {
    if (inFlight.current) return;
    if (nextGroup ? nextGroup === group?.id : !group && id === projectId) {
      onAccepted?.();
      return;
    }
    if (id && !ownedProjects.some((item) => item.id === id)) return;
    const select = () => {
      if (inFlight.current) return;
      uploads.discard();
      setProjectId(id);
      setGroupId(nextGroup);
      setCreatingWorkspace(false);
      setPendingWorkspace(null);
      setWorkspaceError("");
      setWorktreeId("");
      setWorkspaceLabel("");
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
  useImperativeHandle(ref, () => ({
    changeProject: (id, onAccepted) => changeDestination(id, onAccepted),
    // A group with no project of the person's still narrows the list: it only
    // leaves the new chat without a destination.
    changeGroup: (id, onAccepted) => changeDestination("", onAccepted, id),
  }));
  // Workspace creation is not watched while another tab is showing.
  const agentsVisible = useShell()?.agentsVisible !== false;
  const workspaceList = useInfiniteQuery({
    queryKey: ["chat-worktrees", projectId, composerOrgId],
    enabled: !!project && !project.noCheckout,
    initialPageParam: "",
    queryFn: ({ signal, pageParam }) =>
      worktrees.listWorktrees(
        { projectId: project?.id ?? "", limit: 20, pageToken: pageParam },
        { signal },
      ),
    getNextPageParam: (page) => page.nextPageToken || undefined,
    // Sidebar creation can settle after its modal is dismissed; update loaded pages.
    refetchInterval: (query) =>
      agentsVisible &&
      query.state.data?.pages.some((page) =>
        page.worktrees.some(
          (item) =>
            item.projectId === project?.id &&
            !item.deletedAt &&
            item.status === WorktreeStatus.CREATING,
        ),
      )
        ? 2_000
        : false,
  });
  const selectWorkspace = useCallback(
    (id: string, label = "") => {
      if (busy) return;
      if (id !== worktreeId) {
        setWorktreeId(id);
        setWorkspaceLabel(label);
        setWorkflow("");
        setModeChoice(null);
      }
    },
    [busy, worktreeId],
  );
  const readiness = useQuery({
    queryKey: [
      "new-chat-workspace-ready",
      pendingWorkspace?.orgId,
      pendingWorkspace?.projectId,
      pendingWorkspace?.id,
      pendingWorkspace?.lifetime,
    ],
    enabled:
      !!pendingWorkspace &&
      eligibleWorkspaceCreation &&
      !!project &&
      pendingWorkspace.projectId === project.id &&
      pendingWorkspace.orgId === composerOrgId,
    queryFn: ({ signal }) => {
      if (!pendingWorkspace) throw new Error("No pending workspace");
      return worktrees.getWorktree(
        { worktreeId: pendingWorkspace.id },
        { signal, timeoutMs: 8_000 },
      );
    },
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    refetchInterval: (query) => {
      const item = query.state.data?.worktree;
      return agentsVisible &&
        !!pendingWorkspace &&
        query.state.status === "success" &&
        Date.now() - pendingWorkspace.startedAt < 120_000 &&
        item?.id === pendingWorkspace.id &&
        item.projectId === pendingWorkspace.projectId &&
        !item.deletedAt &&
        item.status === WorktreeStatus.CREATING
        ? 3000
        : false;
    },
    retry: false,
  });
  /* Query results and eligibility are external lifecycle events that retire pending creation. */
  useEffect(() => {
    if (!eligibleWorkspaceCreation) {
      // The external eligibility boundary permanently retires this pending request.
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setPendingWorkspace(null);
      setCreatingWorkspace(false);
      return;
    }
    if (
      !pendingWorkspace ||
      pendingWorkspace.projectId !== project?.id ||
      pendingWorkspace.orgId !== composerOrgId
    )
      return;
    if (!readiness.isSuccess) return;
    const item = readiness.data?.worktree;
    const exact = item?.id === pendingWorkspace.id && item.projectId === pendingWorkspace.projectId;
    if (
      !exact ||
      item.deletedAt ||
      (item.status !== WorktreeStatus.CREATING && item.status !== WorktreeStatus.ACTIVE)
    ) {
      setWorkspaceError(
        (exact && !item.deletedAt && item.status === WorktreeStatus.FAILED && item.failureReason) ||
          "Workspace is not ready. Check its status and try again.",
      );
      setPendingWorkspace(null);
      return;
    }
    if (item.status === WorktreeStatus.ACTIVE) {
      selectWorkspace(item.isMain ? "" : item.id, item.name || item.branch);
      setPendingWorkspace(null);
      setCreatingWorkspace(false);
      setWorkspaceError("");
    }
  }, [
    pendingWorkspace,
    eligibleWorkspaceCreation,
    project?.id,
    composerOrgId,
    readiness.data,
    readiness.isSuccess,
    selectWorkspace,
  ]);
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
  const scalarInputs = Object.fromEntries(
    Object.entries(definition.data?.workflow?.inputs ?? {}).filter(
      ([name, input]) =>
        !name.includes(".") &&
        !name.startsWith("_") &&
        !protectedInputs.has(name) &&
        name !== "model" &&
        name !== "mode" &&
        name !== mode?.name &&
        input.type !== "group",
    ),
  );
  const eligibleScalars =
    !!project && !list.isError && (!orgId || !project.orgId || project.orgId === orgId);
  const scalarGroups =
    definition.isError || definition.data?.parseError || !eligibleScalars
      ? []
      : nativeWorkflowSettings(scalarInputs, []);
  const scalarScope = JSON.stringify([
    composerOrgId,
    projectId,
    worktreeId,
    effectiveWorkflow,
    !!project && !list.isError && (!orgId || !project.orgId || project.orgId === orgId),
    !!definition.data?.workflow && !definition.isError && !definition.data?.parseError,
  ]);
  const scalarSchema = JSON.stringify(scalarGroups);
  const scalarScopeToken = useRef<object | null>(null);
  const currentScalarGroups = useRef(scalarGroups);
  useLayoutEffect(() => {
    currentScalarGroups.current = scalarGroups;
    scalarScopeToken.current = {};
    // External schema changes retire the page and its callbacks; reopening renders fresh controls.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setShowWorkflowSettings(false);
    const values = Object.fromEntries(
      Object.entries(scalarDraftRef.current.values).filter(([name, value]) =>
        scalarGroups.some((group) =>
          group.params.some(([key, field]) => key === name && validWorkflowScalar(field, value)),
        ),
      ),
    );
    if (Object.keys(values).length !== Object.keys(scalarDraftRef.current.values).length) {
      scalarDraftRef.current = { ...scalarDraftRef.current, values };
      setScalarDraft(scalarDraftRef.current);
    }
    // Only changes to the eligible schema should retire edits.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [scalarSchema]);
  useLayoutEffect(() => {
    const token = {};
    scalarScopeToken.current = token;
    // A committed external scope change retires the page and its draft.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setShowWorkflowSettings(false);
    scalarDraftRef.current = { scope: scalarScope, values: {} };
    setScalarDraft(scalarDraftRef.current);
    return () => {
      scalarScopeToken.current = null;
    };
  }, [scalarScope]);
  const scalarToken = scalarScopeToken.current;
  function changeScalar(name: string, value: WorkflowScalarValue | undefined) {
    if (
      !scalarToken ||
      scalarToken !== scalarScopeToken.current ||
      !currentScalarGroups.current.some((group) =>
        group.params.some(
          ([key, field]) =>
            key === name && (value === undefined || validWorkflowScalar(field, value)),
        ),
      )
    )
      return;
    const values =
      scalarDraftRef.current.scope === scalarScope ? { ...scalarDraftRef.current.values } : {};
    if (value === undefined) delete values[name];
    else values[name] = value;
    const next = { scope: scalarScope, values };
    scalarDraftRef.current = next;
    setScalarDraft(next);
  }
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
    !!pendingWorkspace ||
    uploads.isPending ||
    uploads.hasErrors ||
    !sendable ||
    (!!modelKey && !selectedModel) ||
    (!!modeChoice && !selectedMode);

  async function start() {
    if (disabled || inFlight.current || (!general && !project)) return;
    const attachments = uploads.attachmentIds;
    const content = text.trim();
    const scalarValues =
      scalarDraftRef.current.scope === scalarScope ? scalarDraftRef.current.values : {};
    const validScalars = Object.fromEntries(
      scalarGroups.flatMap(({ params }) =>
        params.flatMap(([name, field]) => {
          const value = scalarValues[name];
          return value !== undefined && validWorkflowScalar(field, value)
            ? [[name, fromJson(ValueSchema, value)]]
            : [];
        }),
      ),
    );
    const params = {
      ...validScalars,
      ...(selectedModel ? { model: fromJson(ValueSchema, selectedModel.selector) } : {}),
      ...(mode && selectedMode ? { [mode.name]: fromJson(ValueSchema, selectedMode) } : {}),
    };
    const destination = project
      ? {
          projectId: project.id,
          // The server attaches the group's other projects.
          projectGroupId: group?.id,
          orgId: composerOrgId,
          worktreeId: worktreeId || undefined,
          noMachine: project.noCheckout,
          workflow: selectedMode || Object.keys(validScalars).length ? effectiveWorkflow : workflow,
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
            : group
              ? "Couldn’t start the chat. Every project in the group must be set up on the machine it runs on. Check that on the web, then try again."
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

  const seenWorkspaces = new Set<string>();
  const workspaces =
    workspaceList.data?.pages.flatMap((page) =>
      page.worktrees.filter((item) => {
        if (
          !item.id ||
          seenWorkspaces.has(item.id) ||
          item.projectId !== project?.id ||
          item.isMain ||
          item.status !== WorktreeStatus.ACTIVE ||
          item.deletedAt
        )
          return false;
        seenWorkspaces.add(item.id);
        return true;
      }),
    ) ?? [];
  const workspace = workspaces.find((item) => item.id === worktreeId);
  const workspaceName = project?.noCheckout
    ? "No machine"
    : worktreeId
      ? workspace?.name || workspace?.branch || workspaceLabel || "Selected workspace"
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
    selectedModel?.name ||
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
  const destinationName =
    group?.name || project?.name || (general ? "No project" : "Choose a project");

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
              ? `Change chat context, ${group ? group.name : `${project.name}, ${workspaceName}`}, ${agentName}, ${modelName}`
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
            {project && !group ? `${project.name} · ${workspaceName}` : destinationName}
          </Text>
          <NativeIcon name="chevron.down" size={12} color={colors.quiet} />
        </Pressable>
        {!hasDestination ? (
          <Action label="Chat without a project" colors={colors} onPress={chooseGeneral} />
        ) : null}
      </View>
      <ChatSheet
        visible={showContext}
        onClose={() => {
          setShowContext(false);
          setShowWorkflowSettings(false);
          setCreatingWorkspace(false);
          setPendingWorkspace(null);
        }}
        scroll={!creatingWorkspace}
        onBack={showWorkflowSettings ? () => setShowWorkflowSettings(false) : undefined}
        title={
          showWorkflowSettings
            ? "Workflow settings"
            : creatingWorkspace
              ? "New workspace"
              : shortcut === "mode"
                ? "Execution Mode"
                : shortcut === "model"
                  ? "Model"
                  : shortcut === "agent"
                    ? "Agent"
                    : "Chat context"
        }
      >
        {showWorkflowSettings ? (
          scalarGroups.length > 0 ? (
            <ComposerWorkflowSettings
              key={scalarScope}
              inputs={scalarInputs}
              excludedNames={[]}
              values={scalarDraft.scope === scalarScope ? scalarDraft.values : {}}
              onValueChange={changeScalar}
            />
          ) : null
        ) : creatingWorkspace && eligibleWorkspaceCreation && project ? (
          <View style={{ flex: 1 }}>
            <CreateWorkspace
              key={project.id}
              embedded
              projectId={project.id}
              attemptKeys={creationKeys}
              onClose={() => {
                setCreatingWorkspace(false);
                setPendingWorkspace(null);
              }}
              onCreated={(item) => {
                if (!item.id || item.projectId !== project.id) {
                  setWorkspaceError("Workspace identity did not match this project.");
                  return;
                }
                setWorkspaceError("");
                setPendingWorkspace({
                  id: item.id,
                  projectId: project.id,
                  orgId: composerOrgId,
                  // Timestamp is captured by the creation callback, not during render.
                  // eslint-disable-next-line react-hooks/purity
                  startedAt: Date.now(),
                  lifetime: randomUUID(),
                });
              }}
            />
            {pendingWorkspace ? (
              <Action
                label={
                  readiness.isFetching
                    ? "Checking workspace…"
                    : readiness.isError
                      ? "Retry checking workspace status"
                      : "Check workspace status"
                }
                colors={colors}
                disabled={readiness.isFetching}
                onPress={() => void readiness.refetch()}
              />
            ) : null}
            {workspaceError || (pendingWorkspace && readiness.isError) ? (
              <Text accessibilityRole="alert" style={{ color: colors.quiet }}>
                {workspaceError ||
                  "Couldn’t check this workspace. Retry to check the same workspace again."}
              </Text>
            ) : null}
          </View>
        ) : (
          <View style={styles.settings}>
            {!shortcut ? (
              <>
                <View style={[styles.choices, { backgroundColor: colors.surface }]}>
                  {setting("project", group ? "Group" : "Project", destinationName)}
                  {!project || section === "project" ? (
                    <>
                      <ContextChoice
                        label="Chat without a project"
                        checked={general}
                        disabled={busy}
                        onPress={chooseGeneral}
                      />
                      {workGroups.map((item) => (
                        <ContextChoice
                          key={item.id}
                          label={item.name}
                          description="Project group"
                          checked={item.id === group?.id}
                          disabled={busy}
                          onPress={() => changeDestination("", undefined, item.id)}
                        />
                      ))}
                      {ownedProjects.map((item) => (
                        <ContextChoice
                          key={item.id}
                          label={item.name}
                          checked={!group && item.id === projectId}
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
                    {/* A group chat runs in its projects' main checkouts. */}
                    {group ? null : (
                      <View style={[styles.choices, { backgroundColor: colors.surface }]}>
                        {project.noCheckout ? (
                          <View style={styles.setting}>
                            <Text style={[styles.settingLabel, { color: colors.ink }]}>
                              Workspace
                            </Text>
                            <Text style={[styles.settingValue, { color: colors.quiet }]}>
                              No machine
                            </Text>
                          </View>
                        ) : (
                          setting("workspace", "Workspace", workspaceName)
                        )}
                        {section === "workspace" && !project.noCheckout
                          ? choice("Main workspace", !worktreeId, () => {
                              selectWorkspace("");
                              finishChoice();
                            })
                          : null}
                        {section === "workspace"
                          ? workspaces.map((item) =>
                              choice(
                                item.name || item.branch,
                                worktreeId === item.id,
                                () => {
                                  selectWorkspace(item.id, item.name || item.branch);
                                  finishChoice();
                                },
                                item.id,
                              ),
                            )
                          : null}
                      </View>
                    )}
                    {section === "workspace" &&
                    canCreateWorkspace &&
                    !list.isError &&
                    project.isGitRepo &&
                    !project.noCheckout &&
                    (!orgId || !project.orgId || project.orgId === orgId) ? (
                      <Action
                        label="New workspace"
                        colors={colors}
                        onPress={() => {
                          setWorkspaceError("");
                          setCreatingWorkspace(true);
                        }}
                      />
                    ) : null}
                    {section === "workspace" && workspaceError ? (
                      <Text accessibilityRole="alert" style={{ color: colors.quiet }}>
                        {workspaceError}
                      </Text>
                    ) : null}
                    {section === "workspace" && workspaceList.isPending ? (
                      <Text style={{ color: colors.quiet }}>Loading workspaces…</Text>
                    ) : null}
                    {section === "workspace" && workspaceList.isError ? (
                      <Action
                        label="Retry loading workspaces"
                        colors={colors}
                        onPress={() =>
                          void (workspaceList.isFetchNextPageError
                            ? workspaceList.fetchNextPage()
                            : workspaceList.refetch())
                        }
                      />
                    ) : null}
                    {section === "workspace" &&
                    workspaceList.hasNextPage &&
                    !workspaceList.isError ? (
                      <Action
                        label={
                          workspaceList.isFetchingNextPage
                            ? "Loading workspaces…"
                            : "Load more workspaces"
                        }
                        colors={colors}
                        disabled={workspaceList.isFetchingNextPage}
                        onPress={() => void workspaceList.fetchNextPage()}
                      />
                    ) : null}
                  </>
                ) : null}
                {!shortcut && scalarGroups.length > 0 ? (
                  <Pressable
                    accessibilityRole="button"
                    accessibilityLabel="Workflow settings"
                    onPress={() => setShowWorkflowSettings(true)}
                    style={[styles.setting, styles.choices, { backgroundColor: colors.surface }]}
                  >
                    <Text style={[styles.settingLabel, { color: colors.ink }]}>
                      Workflow settings
                    </Text>
                    <NativeIcon name="chevron.right" size={12} color={colors.quiet} />
                  </Pressable>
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
        )}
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
