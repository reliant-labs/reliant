import { Code, ConnectError } from "@connectrpc/connect";
import { navigation as destinations } from "@reliantlabs/app-core/navigation";
import {
  scopeListsGroupChat,
  type GroupSectionScope,
} from "@reliantlabs/app-core/project-group-chats";
import { QueryClientProvider, useQuery, useQueryClient } from "@tanstack/react-query";
import { isDevice, modelId } from "expo-device";
import { Stack } from "expo-router";
import {
  useCallback,
  useEffect,
  useEffectEvent,
  useMemo,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import {
  AccessibilityInfo,
  Animated,
  BackHandler,
  Keyboard,
  KeyboardAvoidingView,
  Platform,
  Pressable,
  ScrollView,
  Share,
  StyleSheet,
  Text,
  View,
  useWindowDimensions,
} from "react-native";
import { SafeAreaView, useSafeAreaInsets } from "react-native-safe-area-context";
import { chatSearchResults, MOBILE_CHAT_SEARCH_POLICY } from "@reliantlabs/app-core/chat-search";

import { Action } from "../src/components/action";
import { useActionMenu } from "../src/components/action-menu";
import { AgentThread } from "../src/components/agent-thread";
import { ChatHeader } from "../src/components/chat-header";
import { ChatNoticeBar } from "../src/components/chat-notice-bar";
import { ChatRenameForm } from "../src/components/chat-rename-form";
import { ChatSheet } from "../src/components/chat-sheet";
import { ChatSearch } from "../src/components/chat-search";
import { Conversation, type TranscriptNavigation } from "../src/components/conversation";
import { CreateWorkspace } from "../src/components/create-workspace";
import { ChatInbox, useChatInbox } from "../src/components/inbox";
import { NativeIconButton } from "../src/components/native-icon";
import { NewChat, type NewChatHandle } from "../src/components/new-chat";
import { ReadOnlyLanding } from "../src/components/read-only-landing";
import { RunDetailPanel } from "../src/components/run-detail-panel";
import { ShareChatSheet } from "../src/components/share-chat-sheet";
import { TranscriptJumpControls } from "../src/components/transcript-jump-controls";
import { ProjectPicker, RunsPanel } from "../src/components/workspace-panels";
import { WorkspaceSidebar } from "../src/components/workspace-sidebar";
import { useRecentMachineFilter } from "../src/lib/recent-machine-filter";
import { useHeaderHeight } from "expo-router/react-navigation";
import { ChatState, type Chat } from "../src/gen/reliant/v1/chat_pb";
import { useAuth } from "../src/lib/auth/use-auth";
import { PERSON_MODE } from "../src/lib/auth/person";
import {
  defaultOrganization,
  listMyOrganizations,
  movedOrganization,
  organizationForSegment,
  type Organization,
} from "../src/lib/organizations";
import { createQueryClient } from "../src/lib/query-client";
import { onAuthRecovered } from "../src/lib/events";
import {
  loadOrganizationPreference,
  saveOrganizationPreference,
} from "../src/lib/organization-preference";
import { chatWebUrl } from "../src/lib/chat-action-link";
import { webBaseUrl } from "../src/lib/chat-web-origin";
import { useAgentThreads } from "../src/lib/use-agent-threads";
import { useChatCommands } from "../src/lib/use-chat-commands";
import { chatLayout, isDuoDisplay } from "../src/lib/chat-layout";
import { chats, projects, type openConversation } from "../src/lib/chats";
import { ControlPlaneReadError } from "../src/lib/control-plane-read";
import type { ReviewFocus } from "../src/lib/inbox-item";
import {
  forgetLastConversation,
  loadLastConversation,
  saveLastConversation,
} from "../src/lib/last-conversation";
import {
  subscribeNotificationTarget,
  type NotificationTarget,
} from "../src/lib/notification-routing";
import { useSidebarEdgeSwipe } from "../src/lib/sidebar-edge-swipe";
import { usePollInterval, usePublishShellSession, useShell } from "../src/shell/context";
import { useListedChats, useSidebarProjectPrefs } from "../src/lib/chat-list";
import {
  chatScopeKey,
  listScopeChats,
  searchScopeChats,
  useProjectGroups,
} from "../src/lib/project-groups";
import { useSidebarView } from "../src/lib/sidebar-view";
import { usePalette } from "../src/lib/theme";
import { formatDestination, parseDestination } from "../src/lib/destinations";

type RoutePath = "/" | "/inbox" | "/workflows/runs" | `/workflows/runs/${string}` | `/c/${string}`;
type Route = "chats" | "inbox" | "runs" | `run:${string}` | `chat:${string}`;

function routeScreen(pathname: string): Route | null {
  const destination = parseDestination(pathname);
  if (!destination || destination.orgSegment) return null;
  if (destination.kind === "chat") return `chat:${destination.chatId}`;
  if (destination.kind === "run") return `run:${destination.runId}`;
  return destination.kind === "chats" || destination.kind === "inbox" || destination.kind === "runs"
    ? destination.kind
    : null;
}

type Screen = "conversation" | "new" | "inbox" | "runs" | "run-detail";

/** A view still laid out beneath another: not to be touched or read out. */
const underneath = {
  pointerEvents: "none",
  accessibilityElementsHidden: true,
  importantForAccessibility: "no-hide-descendants",
} as const;

// Centered in the side rail's gutter, above its four tabs.
const JUMP_IN_RAIL = { right: 24, width: 48, bottom: 252 };

export default function HomeScreen({
  pathname,
  navigate,
  replace,
}: {
  pathname?: string;
  navigate?: (path: RoutePath) => void;
  replace?: (path: "/") => void;
}) {
  const { isAuthenticated, identity, logout } = useAuth();
  const colors = usePalette();
  if (!isAuthenticated) return <View style={{ flex: 1, backgroundColor: colors.background }} />;
  const subject = identity.subject ?? "";
  const readOnly = !!identity.readOnly;
  const scope = readOnly ? JSON.stringify([subject, identity.orgId ?? ""]) : subject;
  return (
    <Organizations
      key={scope}
      subject={scope}
      email={identity.email}
      readOnly={readOnly}
      route={pathname ? routeScreen(pathname) : null}
      navigate={navigate}
      replace={replace}
      logout={() => void logout()}
    />
  );
}

function Organizations({
  subject,
  email,
  readOnly,
  route,
  navigate,
  replace,
  logout,
}: {
  subject: string;
  email?: string;
  readOnly: boolean;
  route: Route | null;
  navigate?: (path: RoutePath) => void;
  replace?: (path: "/") => void;
  logout: () => void;
}) {
  const c = usePalette();
  const [chosen, setChosen] = useState<string>();
  const [preferenceReady, setPreferenceReady] = useState(!PERSON_MODE || readOnly);
  const [switched, setSwitched] = useState(false);
  const [currentScreen, setCurrentScreen] = useState<Screen>("new");
  const [switchDestination, setSwitchDestination] = useState<Screen>();
  const [pendingRoute, setPendingRoute] = useState<"inbox" | "chats">();
  const [runScope, setRunScope] = useState<{ route: Route; orgId: string; retired?: true }>();
  // An open chat left behind while the Agents tab was hidden: another
  // organization's, or one just archived or deleted.
  const [retiredRoute, setRetiredRoute] = useState<Route>();
  const agentsVisible = useShell()?.agentsVisible ?? true;
  useEffect(() => {
    if (!retiredRoute) return;
    // Router moved on, or Agents is showing again and can be sent home.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    if (route !== retiredRoute) setRetiredRoute(undefined);
    else if (agentsVisible) replace?.("/");
  }, [agentsVisible, replace, retiredRoute, route]);
  useEffect(() => {
    if (pendingRoute && route === pendingRoute) {
      // Router acknowledged the cross-organization intent.
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setPendingRoute(undefined);
    }
  }, [pendingRoute, route]);
  const [lastOrg, setLastOrg] = useState<{
    id?: string;
    restore: boolean;
    initialScreen: Screen;
  } | null>(null);
  useEffect(() => {
    if (!PERSON_MODE || readOnly) return;
    let live = true;
    let settled = false;
    const timer = setTimeout(() => {
      if (live) {
        settled = true;
        setPreferenceReady(true);
      }
    }, 1000);
    void loadOrganizationPreference(subject).then((id) => {
      if (!live || settled) return;
      settled = true;
      clearTimeout(timer);
      setChosen((current) => current ?? id ?? undefined);
      setPreferenceReady(true);
    });
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [subject, readOnly]);
  const orgs = useQuery({
    queryKey: ["my-organizations", subject],
    queryFn: ({ signal }) => listMyOrganizations(signal),
    enabled: PERSON_MODE && !readOnly,
    refetchOnWindowFocus: true,
  });
  useEffect(() => {
    if (orgs.isSuccess && chosen && !orgs.data.organizations.some((org) => org.id === chosen)) {
      saveOrganizationPreference(subject, null);
      queueMicrotask(() => setChosen((current) => (current === chosen ? undefined : current)));
    }
  }, [orgs.isSuccess, orgs.data, chosen, subject]);
  const organizations = orgs.data?.organizations ?? [];
  const orgId = organizations.some((org) => org.id === chosen)
    ? chosen
    : orgs.data
      ? defaultOrganization(orgs.data)
      : undefined;
  const activeRoute = pendingRoute ?? (route && route === retiredRoute ? "chats" : route);
  const membershipDenied =
    orgs.error instanceof ControlPlaneReadError &&
    (orgs.error.kind === "denied" ||
      orgs.error.kind === "unauthenticated" ||
      orgs.error.kind === "session-changed");
  const verifiedOrgId = subject && !readOnly && !membershipDenied ? orgId : undefined;
  // A still-open URL only belongs to the scope in which it was observed.
  // Retire it on lost membership or an org switch, without touching history.
  let detailScope = runScope;
  if (activeRoute?.startsWith("run:")) {
    if (detailScope?.route !== activeRoute) {
      detailScope = verifiedOrgId ? { route: activeRoute, orgId: verifiedOrgId } : undefined;
    } else if (!detailScope.retired && detailScope.orgId !== verifiedOrgId) {
      detailScope = { ...detailScope, retired: true };
    }
  } else {
    detailScope = undefined;
  }
  if (detailScope !== runScope) setRunScope(detailScope);
  const switchOrg = (id: string, destination: Screen) => {
    if (id === orgId || !organizations.some((org) => org.id === id)) return;
    setSwitchDestination(destination === "conversation" ? "new" : destination);
    if (destination === "inbox" && route && route !== "inbox" && navigate) {
      // An explicit Inbox intent wins over a chat held in the hidden Agents tab.
      setPendingRoute("inbox");
      navigate("/inbox");
    } else if (!agentsVisible) {
      // Navigating now would pull the person over to Agents.
      if (route?.startsWith("chat:")) setRetiredRoute(route);
    } else if (route?.startsWith("chat:") && navigate) {
      setPendingRoute("chats");
      navigate("/");
    }
    setSwitched(true);
    setChosen(id);
    saveOrganizationPreference(subject, id);
  };
  const chooseOrg = (id: string) => {
    setSwitched(true);
    setChosen(id);
    saveOrganizationPreference(subject, id);
  };
  const loading = PERSON_MODE && !readOnly && (orgs.isPending || !preferenceReady);
  const unavailable = PERSON_MODE && !readOnly && orgs.isError && !orgs.data;
  const mustChoose = PERSON_MODE && !readOnly && organizations.length > 0 && !orgId;
  usePublishShellSession({
    status: loading ? "loading" : unavailable ? "unavailable" : mustChoose ? "choose" : "ready",
    readOnly,
    email,
    orgId,
    organizations,
    organization:
      PERSON_MODE && !readOnly && !loading && !unavailable
        ? organizations.find((org) => org.id === verifiedOrgId)
        : undefined,
    selectOrg: (id) => (mustChoose ? chooseOrg(id) : switchOrg(id, currentScreen)),
    retry: () => void orgs.refetch(),
    logout,
  });
  if (loading)
    return (
      <View style={styles.root}>
        <Text style={{ color: c.ink }}>Loading organizations…</Text>
        <Action colors={c} label="Sign out" onPress={logout} />
      </View>
    );
  if (unavailable)
    return (
      <View style={styles.root}>
        <Text style={{ color: c.ink }}>Organizations unavailable.</Text>
        <Action colors={c} label="Retry" onPress={() => void orgs.refetch()} />
        <Action colors={c} label="Sign out" onPress={logout} />
      </View>
    );
  if (mustChoose)
    return (
      <ScrollView style={styles.root}>
        <Text style={{ color: c.ink }}>Choose an organization</Text>
        {organizations.map((org) => (
          <Action
            key={org.id}
            colors={c}
            label={org.name || org.id}
            onPress={() => chooseOrg(org.id)}
          />
        ))}
      </ScrollView>
    );
  let transition = lastOrg;
  if (transition === null || transition.id !== orgId) {
    const initial = transition === null;
    transition = {
      id: orgId,
      restore: initial && !switched,
      initialScreen:
        switchDestination ?? (!initial && currentScreen !== "conversation" ? currentScreen : "new"),
    };
    setLastOrg(transition);
    if (switchDestination) setSwitchDestination(undefined);
  }
  return (
    <ScopedAgents
      key={JSON.stringify([subject, orgId])}
      subject={subject}
      readOnly={readOnly}
      orgId={orgId}
      verifiedOrgId={verifiedOrgId}
      verifiedRunOrgId={detailScope?.retired ? undefined : detailScope?.orgId}
      defaultOrgId={orgs.data ? defaultOrganization(orgs.data) : undefined}
      organizations={organizations}
      selectOrg={switchOrg}
      initialScreen={
        pendingRoute === "inbox"
          ? pendingRoute
          : activeRoute === "inbox" || activeRoute === "runs"
            ? readOnly
              ? "new"
              : activeRoute
            : transition.initialScreen
      }
      onScreenChange={setCurrentScreen}
      route={activeRoute}
      navigate={navigate}
      replace={replace}
      retireRoute={(open) => {
        if (open?.startsWith("chat:")) setRetiredRoute(open);
      }}
      restore={transition.restore}
    />
  );
}

function ScopedAgents(props: Parameters<typeof Agents>[0]) {
  const [client] = useState(createQueryClient);
  useEffect(
    () =>
      onAuthRecovered(() => {
        void client.invalidateQueries();
      }),
    [client],
  );
  useEffect(
    () => () => {
      void client.cancelQueries();
      client.clear();
    },
    [client],
  );
  return (
    <QueryClientProvider client={client}>
      <Agents {...props} />
    </QueryClientProvider>
  );
}

function Agents({
  subject,
  readOnly,
  orgId,
  verifiedOrgId,
  verifiedRunOrgId,
  defaultOrgId,
  organizations,
  selectOrg,
  initialScreen,
  onScreenChange,
  route,
  navigate,
  replace,
  retireRoute,
  restore,
}: {
  subject: string;
  readOnly: boolean;
  orgId?: string;
  verifiedOrgId?: string;
  verifiedRunOrgId?: string;
  defaultOrgId?: string;
  organizations: Organization[];
  selectOrg: (id: string, screen: Screen) => void;
  initialScreen: Screen;
  onScreenChange: (screen: Screen) => void;
  route: Route | null;
  navigate?: (path: RoutePath) => void;
  replace?: (path: "/") => void;
  /** Leave the open chat's address without navigating to Agents. */
  retireRoute: (open: Route | null) => void;
  restore: boolean;
}) {
  const { width, height } = useWindowDimensions();
  const { left, right, top, bottom } = useSafeAreaInsets();
  const shell = useShell();
  const agentsVisible = shell?.agentsVisible ?? true;
  const railInset = shell?.trailingInset ?? 0;
  const usableWidth = width - left - right - railInset - (shell?.leadingInset ?? 0);
  const { split, listWidth } = chatLayout(usableWidth);
  const c = usePalette();
  const nativeHeader = Platform.OS === "ios";
  const duo = nativeHeader && isDuoDisplay(modelId, isDevice, width, height);
  const duoPortrait = duo && split && height > width;
  // No tab bar is down there on the Duo, so a message box can rest as low as
  // the rail beside it: 24 points up, 12 of them the box's own margin.
  const bottomEdge = duo ? Math.min(bottom, 12) : bottom;
  const headerHeight = useHeaderHeight();
  const [screen, setScreen] = useState<Screen>(initialScreen);
  const restoreInitial = useRef(restore && (route === "chats" || route === null));
  const routeState = useRef({ route, navigate });
  useLayoutEffect(() => {
    routeState.current = { route, navigate };
  }, [route, navigate]);
  useEffect(() => {
    onScreenChange(screen);
  }, [screen, onScreenChange]);
  const [splitSidebar, setSplitSidebar] = useState(true);
  const [drawer, setDrawer] = useState(false);
  const [pickingProject, setPickingProject] = useState(false);
  const [pickingOrg, setPickingOrg] = useState(false);
  const [searching, setSearching] = useState(false);
  const [query, setQuery] = useState("");
  const [lookup, setLookup] = useState("");
  const [projectId, setProjectId] = useState<string>();
  const [groupId, setGroupId] = useState<string>();
  const [creatingWorkspace, setCreatingWorkspace] = useState<string>();
  const [workspaceAttemptKeys] = useState(() => new Map<string, string>());
  const [selected, setSelected] = useState<Chat>();
  const [conversationSession, setConversationSession] = useState<ReturnType<
    typeof openConversation
  > | null>(null);
  const showSession = useCallback(
    (chatId: string, session: ReturnType<typeof openConversation> | null) => {
      setConversationSession((current) => session ?? (current?.chatId === chatId ? null : current));
    },
    [],
  );
  const {
    path: threadPath,
    parent: threadParent,
    openThread: showThread,
    back: leaveThread,
    close: closeThreads,
  } = useAgentThreads(screen === "conversation" ? selected?.id : undefined);
  const openThreadId = threadPath.at(-1)?.id;
  // By chat or thread: a chat stays mounted under its agents' threads.
  const [transcriptNavigation, setTranscriptNavigation] = useState<
    Record<string, TranscriptNavigation | undefined>
  >({});
  const showTranscriptNavigation = useCallback(
    (id: string, navigation: TranscriptNavigation | null) => {
      setTranscriptNavigation(({ [id]: _, ...others }) =>
        navigation ? { ...others, [id]: navigation } : others,
      );
    },
    [],
  );
  const [contextUsage, setContextUsage] = useState<{
    chatId: string;
    usage: { used: number; limit: number } | null;
  }>();
  const showContextUsage = useCallback(
    (chatId: string, usage: { used: number; limit: number } | null) => {
      setContextUsage({ chatId, usage });
    },
    [],
  );
  const [review, setReview] = useState<{ focus: ReviewFocus }>();
  const [newForm, setNewForm] = useState(0);
  const newChat = useRef<NewChatHandle>(null);
  const [opening, setOpening] = useState(false);
  const [openError, setOpenError] = useState<string>();
  const intent = useRef(0);
  const pending = useRef<AbortController>(null);
  const client = useQueryClient();
  const projectList = useQuery({
    queryKey: ["projects"],
    queryFn: ({ signal }) => projects.listProjects({ orgId, limit: 50 }, { signal }),
  });
  const visibleProjects = useMemo(
    () => projectList.data?.projects?.filter((project) => !project.systemGeneralChat) ?? [],
    [projectList.data?.projects],
  );
  const projectNames = useMemo(
    () => new Map(visibleProjects.map(({ id, name }) => [id, name])),
    [visibleProjects],
  );
  const groups = useProjectGroups({ enabled: !readOnly, orgId });
  // A group that is gone, or no longer the person's to see, is every project.
  const group = groupId ? groups?.find(({ id }) => id === groupId) : undefined;
  const projectName = group?.name || (projectId && projectNames.get(projectId)) || "All projects";
  const chatScope = { orgId, projectId, group };
  const scopeProjectIds = group?.memberProjectIds ?? (projectId ? [projectId] : undefined);
  const groupScope: GroupSectionScope = group
    ? { mode: "many", projectIds: group.memberProjectIds, lensGroupId: group.id }
    : { mode: projectId ? "one" : "all" };
  // ListProjects is owner-scoped. Use the selected project row, not the open chat,
  // and retain server-scoped legacy rows that do not declare an organization.
  const workspaceProjectId =
    !readOnly &&
    (!PERSON_MODE || (!!verifiedOrgId && verifiedOrgId === orgId)) &&
    !projectList.isError
      ? visibleProjects.find(
          (p) =>
            p.id === projectId &&
            p.isGitRepo &&
            !p.noCheckout &&
            !p.viewerAccess &&
            (!orgId || !p.orgId || p.orgId === orgId),
        )?.id
      : undefined;
  const recentPoll = usePollInterval(15_000);
  const recent = useQuery({
    queryKey: ["recent-chats", chatScopeKey(chatScope)],
    // The server's own default: the list rules leave chats out of this page.
    queryFn: ({ signal }) => listScopeChats({ ...chatScope, limit: 100 }, { signal }),
    refetchInterval: recentPoll,
    refetchOnWindowFocus: true,
  });
  const term = query.trim();
  useEffect(() => {
    if (!searching || !term || readOnly) return;
    const timer = setTimeout(() => setLookup(term), 200);
    return () => clearTimeout(timer);
  }, [readOnly, searching, term]);
  const search = useQuery({
    queryKey: ["search-chats", chatScopeKey(chatScope), lookup],
    queryFn: ({ signal }) =>
      searchScopeChats({ ...chatScope, query: lookup, limit: 50 }, { signal }),
    // The cloud preview grant deliberately lacks SearchChats. Never attempt it there.
    enabled: searching && !readOnly && !!term && term === lookup,
  });
  const recentChats = recent.data?.chats ?? [];
  const recentMachineFilter = useRecentMachineFilter({
    enabled: !readOnly,
    subject,
    activeOrgId: orgId,
    defaultOrgId,
    multiOrg: organizations.length > 1,
    chats: recentChats,
  });
  const listedChats = useListedChats({
    chats: recentMachineFilter.chats,
    mainWorktrees: recent.data?.mainWorktrees,
    enabled: !readOnly,
    orgId,
    projectId: group?.id ?? projectId,
    currentProjectId: selected?.projectId,
  });
  const sidebarView = useSidebarView(subject, orgId);
  const { pinned } = useSidebarProjectPrefs({ enabled: !readOnly, orgId });
  // The server searches by project: a group's chat is not its primary project's.
  const inGroupScope = (chat: Chat) => scopeListsGroupChat(chat, groups, groupScope);
  const searchResults = chatSearchResults({
    term,
    chats: recentChats.filter(inGroupScope),
    hits: term === lookup ? search.data?.chats.filter(inGroupScope) : undefined,
    serverSearch: !readOnly,
    failed: search.isError,
    policy: MOBILE_CHAT_SEARCH_POLICY,
  });
  const searchLoading = term && !readOnly ? term !== lookup || search.isPending : recent.isPending;
  const searchFailed = term && !readOnly ? term === lookup && search.isError : recent.isError;
  const inbox = useChatInbox(!readOnly, orgId);
  const attentionCount = readOnly
    ? 0
    : (inbox.data?.items.filter((item) => item.chatId).length ?? 0);
  // Catch up at once on return; the intervals only restart their clocks.
  const wasVisible = useRef(agentsVisible);
  useEffect(() => {
    if (agentsVisible && !wasVisible.current) {
      void client.invalidateQueries({ queryKey: ["recent-chats"] });
      if (!readOnly) void client.invalidateQueries({ queryKey: ["chat-inbox"] });
    }
    wasVisible.current = agentsVisible;
  }, [agentsVisible, client, readOnly]);

  const stopOpening = useCallback(() => {
    intent.current++;
    pending.current?.abort();
    pending.current = null;
    setOpening(false);
    setOpenError(undefined);
  }, []);
  const leaveOverlays = useCallback(() => {
    Keyboard.dismiss();
    setSearching(false);
    setDrawer(false);
    setPickingProject(false);
    setPickingOrg(false);
  }, []);
  const openThread = useCallback<typeof showThread>(
    (...agent) => {
      stopOpening();
      Keyboard.dismiss();
      showThread(...agent);
    },
    [showThread, stopOpening],
  );
  const showChat = useCallback(
    (chat: Chat, focus?: ReviewFocus, restore = false) => {
      stopOpening();
      leaveOverlays();
      closeThreads();
      setSelected(chat);
      setReview(focus ? { focus } : undefined);
      setScreen("conversation");
      if (!restore && routeState.current.route && routeState.current.route !== `chat:${chat.id}`)
        routeState.current.navigate?.(
          formatDestination({ kind: "chat", chatId: chat.id }) as RoutePath,
        );
      if (subject)
        void saveLastConversation(orgId ? JSON.stringify([subject, orgId]) : subject, chat.id);
    },
    [closeThreads, leaveOverlays, stopOpening, subject, orgId],
  );
  const openChat = useCallback(
    (chatId: string, options?: { quietly?: boolean; focus?: ReviewFocus }) => {
      const { quietly = false, focus } = options ?? {};
      stopOpening();
      if (!quietly) leaveOverlays();
      const request = new AbortController();
      pending.current = request;
      setOpening(!quietly);
      void chats
        .getChat({ chatId }, { signal: request.signal })
        .then(({ chat }) => {
          if (request.signal.aborted) return;
          if (!chat || chat.id !== chatId) throw new Error("Chat unavailable");
          // Restoring the last chat on launch must not insert a history entry.
          showChat(chat, focus, quietly);
        })
        .catch(() => {
          if (!request.signal.aborted && !quietly)
            setOpenError("Couldn’t open that chat. It may no longer be available.");
        })
        .finally(() => {
          if (pending.current === request) {
            pending.current = null;
            setOpening(false);
          }
        });
    },
    [leaveOverlays, showChat, stopOpening],
  );
  const showScreen = useCallback(
    (next: Screen) => {
      stopOpening();
      leaveOverlays();
      setScreen(next);
      const kind =
        next === "inbox" || next === "runs"
          ? next
          : next === "new" || next === "conversation"
            ? "chats"
            : null;
      const { route: current, navigate } = routeState.current;
      if (kind && current && current !== kind) {
        navigate?.(formatDestination({ kind }) as RoutePath);
      }
    },
    [leaveOverlays, stopOpening],
  );
  const previousRoute = useRef<Route | null>(null);
  const applyRoute = useEffectEvent((next: Route, previous: Route | null) => {
    if (next.startsWith("chat:")) {
      const chatId = next.slice(5);
      if (selected?.id === chatId && screen === "conversation") {
        stopOpening();
        return;
      }
      if (selected?.id === chatId) {
        stopOpening();
        leaveOverlays();
        setScreen("conversation");
      } else {
        setScreen("new");
        openChat(chatId);
      }
      return;
    }
    stopOpening();
    leaveOverlays();
    if (next.startsWith("run:")) {
      setScreen("run-detail");
      return;
    }
    if (next === "chats") {
      if (previous !== null) setScreen("new");
      else
        setScreen((current) =>
          current === "conversation" || current === "new"
            ? current
            : selected
              ? "conversation"
              : "new",
        );
    } else setScreen(next as "inbox" | "runs");
  });
  useEffect(() => {
    if (!route) return;
    const previous = previousRoute.current;
    previousRoute.current = route;
    // Synchronize external Router history into the existing mounted shell.
    const restricted =
      readOnly && (route === "inbox" || route === "runs" || route.startsWith("run:"));
    if (restricted) replace?.("/");
    applyRoute(restricted ? "chats" : route, previous);
  }, [route, readOnly, replace]);
  const closeSearch = useCallback(() => {
    Keyboard.dismiss();
    setSearching(false);
    if (!split) setDrawer(true);
  }, [split]);
  const closeDrawer = useCallback(() => {
    Keyboard.dismiss();
    setDrawer(false);
    setPickingProject(false);
    setPickingOrg(false);
  }, []);
  useEffect(() => {
    if (!agentsVisible || (!pickingOrg && !searching && (split || !drawer))) return;
    const sub = BackHandler.addEventListener("hardwareBackPress", () => {
      if (searching) closeSearch();
      else if (pickingOrg) setPickingOrg(false);
      else if (pickingProject) setPickingProject(false);
      else closeDrawer();
      return true;
    });
    return () => sub.remove();
  }, [
    agentsVisible,
    closeDrawer,
    closeSearch,
    drawer,
    pickingOrg,
    pickingProject,
    searching,
    split,
  ]);
  useEffect(() => {
    if (!openThreadId || !agentsVisible || pickingOrg || searching || (!split && drawer)) return;
    const sub = BackHandler.addEventListener("hardwareBackPress", () => {
      leaveThread();
      return true;
    });
    return () => sub.remove();
  }, [agentsVisible, drawer, leaveThread, openThreadId, pickingOrg, searching, split]);
  const openNotification = useEffectEvent((target: NotificationTarget) => {
    // The target lives in Agents, whichever tab the tap arrived on.
    if (!agentsVisible) shell?.revealAgents();
    if (target.kind === "chat") {
      openChat(target.chatId);
    } else if (!readOnly) {
      const named = target.orgSegment;
      const targetOrg = named ? organizationForSegment(organizations, named) : undefined;
      if (named && !targetOrg && PERSON_MODE) {
        stopOpening();
        setOpenError("Couldn’t open that Inbox. The organization may no longer be available.");
        return;
      }
      if (targetOrg && targetOrg.id !== orgId) {
        stopOpening();
        selectOrg(targetOrg.id, "inbox");
      } else {
        showScreen("inbox");
      }
    }
  });
  useEffect(() => {
    let disposed = false;
    const initialIntent = intent.current;
    const unsubscribe = subscribeNotificationTarget((target) => openNotification(target));
    if (subject && restoreInitial.current)
      void loadLastConversation(orgId ? JSON.stringify([subject, orgId]) : subject).then((id) => {
        if (!disposed && id && initialIntent === intent.current) openChat(id, { quietly: true });
      });
    return () => {
      disposed = true;
      unsubscribe();
      pending.current?.abort();
    };
  }, [openChat, showScreen, subject, readOnly, orgId, restore]);

  const startSearch = useCallback(() => {
    stopOpening();
    setQuery("");
    setLookup("");
    setSearching(true);
  }, [stopOpening]);
  const toggleSidebar = useCallback(() => {
    stopOpening();
    Keyboard.dismiss();
    if (split) {
      setSplitSidebar((current) => !current);
      setDrawer(false);
      setPickingProject(false);
      setPickingOrg(false);
    } else if (drawer) closeDrawer();
    else setDrawer(true);
  }, [closeDrawer, drawer, split, stopOpening]);
  const showNew = useCallback(() => showScreen("new"), [showScreen]);
  function started(chat: Chat) {
    showChat(chat);
    // A general chat must be findable in recents even if the drawer was filtered.
    if (chat.generalChat) {
      setProjectId(undefined);
      setGroupId(undefined);
    }
    setNewForm((n) => n + 1);
    void client.invalidateQueries({ queryKey: ["recent-chats"] });
  }

  // Read after a server call answers, when the screen or the tab may have changed since.
  const onScreen = useRef<{
    chatId?: string;
    threadId?: string;
    screen?: Screen;
    visible: boolean;
  }>({
    visible: agentsVisible,
  });
  useLayoutEffect(() => {
    onScreen.current = {
      chatId: screen === "conversation" ? selected?.id : undefined,
      threadId: openThreadId,
      screen,
      visible: agentsVisible,
    };
    // Another organization's workspace may be showing once this one is gone.
    return () => {
      onScreen.current = { visible: false };
    };
  }, [screen, selected?.id, openThreadId, agentsVisible]);
  const commands = useChatCommands({
    orgId,
    isOpen: (chatId) =>
      onScreen.current.visible && onScreen.current.chatId === chatId && !onScreen.current.threadId,
    place: () => JSON.stringify(onScreen.current),
    leave: (chatId, gone) => {
      if (onScreen.current.chatId === chatId) {
        if (onScreen.current.visible) showScreen("new");
        else {
          // Navigating now would pull the person over to Agents.
          setScreen("new");
          retireRoute(routeState.current.route);
        }
      }
      if (!gone) return;
      setSelected((current) => (current?.id === chatId ? undefined : current));
      if (subject)
        void forgetLastConversation(orgId ? JSON.stringify([subject, orgId]) : subject, chatId);
    },
    show: (chat) => {
      if (onScreen.current.visible) showChat(chat);
    },
  });
  function renamed(chat: Chat) {
    client.setQueryData<Chat>(["chat-detail", chat.id], (current) =>
      current ? { ...current, title: chat.title } : current,
    );
    setSelected((current) =>
      current?.id === chat.id ? { ...current, title: chat.title } : current,
    );
    client.setQueriesData<{ chats: Chat[] }>({ queryKey: ["recent-chats"] }, (data) =>
      data
        ? {
            ...data,
            chats: data.chats.map((item) =>
              item.id === chat.id ? { ...item, title: chat.title } : item,
            ),
          }
        : data,
    );
    void client.invalidateQueries({ queryKey: ["recent-chats"] });
    void client.invalidateQueries({ queryKey: ["search-chats"] });
  }
  const chatMenu = useActionMenu();
  const [renaming, setRenaming] = useState<Chat>();
  function showChatMenu(chat: Chat, anchor?: number) {
    Keyboard.dismiss();
    const url = chatWebUrl(webBaseUrl, chat.id);
    const archived = chat.state === ChatState.ARCHIVED;
    chatMenu.show({
      title: chat.title || "Untitled chat",
      anchor,
      items: [
        ...(archived
          ? []
          : [
              {
                label: "Rename chat",
                icon: "pencil" as const,
                onPress: () => setRenaming(chat),
              },
            ]),
        ...(url && !archived
          ? [
              {
                label: "Share chat link",
                icon: "square.and.arrow.up" as const,
                onPress: () => void Share.share({ message: url }).catch(() => undefined),
              },
            ]
          : []),
        ...commands.manageItems(chat),
      ],
    });
  }
  const notice = commands.notice ? (
    <ChatNoticeBar notice={commands.notice} onDismiss={commands.dismissNotice} />
  ) : null;

  const sidebarVisible = split ? splitSidebar : drawer;
  const openSidebar = useCallback(() => {
    stopOpening();
    Keyboard.dismiss();
    if (split) setSplitSidebar(true);
    else setDrawer(true);
  }, [split, stopOpening]);
  // Over an agent's thread the same swipe goes back, as it does elsewhere on iOS.
  const edgeSwipe = useSidebarEdgeSwipe(
    openThreadId
      ? !searching && (split || !drawer)
      : !sidebarVisible && !searching && !pickingProject,
    openThreadId ? leaveThread : openSidebar,
  );
  const transcriptId = openThreadId ?? selected?.id;
  const navigation =
    screen === "conversation" && transcriptId ? transcriptNavigation[transcriptId] : undefined;
  const transcriptJumps = useMemo(
    () =>
      navigation
        ? {
            canJumpToBottom: navigation.canJumpToBottom,
            onJumpToBottom: navigation.jumpToBottom,
          }
        : undefined,
    [navigation],
  );
  // Both the cover and the landscape inner display can put UIKit's controls
  // in a trailing safe-area gutter. Upright unfolded uses a horizontal bar.
  const useSystemGutter = duo && !duoPortrait && right >= 48;
  const sidebar = (onClose?: () => void) =>
    pickingOrg ? (
      <ScrollView style={{ flex: 1 }} contentContainerStyle={{ padding: 16, gap: 12 }}>
        <Text accessibilityRole="header" style={{ color: c.ink }}>
          Organizations
        </Text>
        {organizations.map((org) => (
          <Action
            key={org.id}
            colors={c}
            label={org.name || org.id}
            onPress={() => {
              if (org.id === orgId) setPickingOrg(false);
              else selectOrg(org.id, screen);
            }}
          />
        ))}
        <Action colors={c} label="Cancel" onPress={() => setPickingOrg(false)} />
      </ScrollView>
    ) : pickingProject ? (
      <ProjectPicker
        projects={visibleProjects}
        groups={groups}
        selected={projectId}
        selectedGroup={group?.id}
        loading={projectList.isPending}
        failed={projectList.isError}
        onRetry={() => void projectList.refetch()}
        onCancel={() => setPickingProject(false)}
        onPick={(id) => {
          const accept = () => {
            setProjectId(id);
            setGroupId(undefined);
            setCreatingWorkspace(undefined);
            setPickingProject(false);
          };
          if (!readOnly) newChat.current?.changeProject(id ?? "", accept);
          else accept();
        }}
        onPickGroup={({ id }) =>
          newChat.current?.changeGroup(id, () => {
            setProjectId(undefined);
            setGroupId(id);
            setCreatingWorkspace(undefined);
            setPickingProject(false);
          })
        }
      />
    ) : (
      <View style={{ flex: 1 }}>
        {organizations.length > 1 ? (
          <Action
            colors={c}
            label={organizations.find((org) => org.id === orgId)?.name || "Organizations"}
            onPress={() => setPickingOrg(true)}
          />
        ) : null}
        <WorkspaceSidebar
          chats={listedChats}
          machineMenu={recentMachineFilter.menu}
          // The preview grant cannot read the archive, and has no list to keep.
          controls={readOnly ? undefined : sidebarView}
          groups={groups}
          scope={groupScope}
          scopeProjectIds={scopeProjectIds}
          pinned={pinned}
          orgId={orgId}
          onMenu={readOnly ? undefined : showChatMenu}
          mainWorktrees={recent.data?.mainWorktrees}
          selected={screen === "conversation" ? selected?.id : undefined}
          loading={recent.isPending}
          failed={recent.isError}
          open={showChat}
          onSearch={nativeHeader ? undefined : startSearch}
          onNew={readOnly || nativeHeader ? undefined : showNew}
          onClose={nativeHeader ? undefined : onClose}
          projectName={projectName}
          projectNames={projectNames}
          onProjects={() => setPickingProject(true)}
          onNewWorkspace={
            workspaceProjectId ? () => setCreatingWorkspace(workspaceProjectId) : undefined
          }
          onInbox={readOnly ? undefined : () => showScreen("inbox")}
          unreadCount={attentionCount}
          onRuns={readOnly ? undefined : () => showScreen("runs")}
          onRetry={() => void recent.refetch()}
        />
        {!split && !searching ? notice : null}
      </View>
    );
  // Share the Conversation query so details follow refreshed access and run metadata.
  const selectedId = selected?.id;
  const chatDetails = useQuery({
    queryKey: ["chat-detail", selectedId],
    enabled: screen === "conversation" && !!selectedId,
    placeholderData: selected,
    queryFn: async ({ signal }) => {
      if (!selectedId) throw new Error("No chat selected");
      const { chat } = await chats.getChat({ chatId: selectedId }, { signal });
      if (chat?.id !== selectedId) throw new ConnectError("Chat unavailable", Code.NotFound);
      return chat;
    },
  });
  const headerChat = chatDetails.data ?? selected;
  const chatError = chatDetails.error ? ConnectError.from(chatDetails.error).code : undefined;
  const chatUnavailable = chatError === Code.NotFound || chatError === Code.PermissionDenied;
  const moved = headerChat && movedOrganization(organizations, orgId, headerChat, subject);
  const currentTitle = recentChats.find(({ id }) => id === selectedId)?.title || headerChat?.title;
  const title =
    screen === "conversation"
      ? currentTitle || "Conversation"
      : screen === "new"
        ? readOnly
          ? "Projects"
          : "Reliant"
        : screen === "inbox"
          ? destinations.inbox.label
          : screen === "runs"
            ? destinations.runs.label
            : "Run";
  const subtitle =
    screen === "conversation" && selected?.projectId
      ? projectNames.get(selected.projectId)
      : undefined;
  const covered = searching || (!split && drawer);
  const sidebarLabel = sidebarVisible ? "Hide sidebar" : split ? "Show sidebar" : "Open sidebar";
  const sidebarHint =
    attentionCount && !sidebarVisible ? `${attentionCount} pending in Inbox` : undefined;
  const showBackAction = screen === "new" && !!selected;
  // Expo reports the UIKit header's height including the status region.
  const chromeTop = nativeHeader ? Math.max(headerHeight, top) : 0;
  const sidebarToolbar = duoPortrait && sidebarVisible && !searching;
  const alignChatHeader = sidebarToolbar && screen === "conversation";
  const headerClearance = alignChatHeader ? Math.max(0, 116 - right - 54) : undefined;
  const contentInsets = nativeHeader
    ? {
        // The status cluster sits at the far right in Duo portrait, so the
        // chat header can share the toolbar row instead of starting below it.
        paddingTop: alignChatHeader ? Math.max(0, chromeTop - 60) : chromeTop,
        paddingLeft: left,
        // The app's rail is a gutter the jump controls share, as UIKit's is.
        paddingRight:
          right + (railInset || (duo && !useSystemGutter && screen === "conversation" ? 54 : 0)),
        paddingBottom: bottomEdge,
      }
    : undefined;

  const inlineJumps =
    // Over the text, so only when there is somewhere to go.
    !duo && !covered && transcriptJumps?.canJumpToBottom ? (
      <TranscriptJumpControls {...transcriptJumps} />
    ) : undefined;

  // Expo Router registers toolbar options by element identity. Recreating
  // children while the native stack applies those options can make it
  // unregister/re-register them on every render (and crash on startup).
  const nativeChrome = useMemo(
    () =>
      nativeHeader ? (
        <>
          <Stack.Screen
            options={{
              // Keep UIKit's bar visible during search too: it reserves the
              // cover camera and moves items beside the system status region.
              headerShown: true,
              headerTransparent: true,
              headerBackVisible: false,
              headerShadowVisible: false,
              headerStyle: { backgroundColor: "transparent" },
              headerTintColor: c.action,
              headerTitleStyle: { color: c.ink },
              title: searching
                ? "Search"
                : (!split && drawer) || screen === "conversation" || screen === "new"
                  ? ""
                  : title,
            }}
          />
          {searching ? (
            <Stack.Toolbar placement="right">
              <Stack.Toolbar.Button accessibilityLabel="Cancel search" onPress={closeSearch}>
                Cancel
              </Stack.Toolbar.Button>
            </Stack.Toolbar>
          ) : (
            <>
              <Stack.Toolbar placement="left">
                <Stack.Toolbar.Button
                  icon="sidebar.leading"
                  accessibilityLabel={sidebarLabel}
                  accessibilityHint={sidebarHint}
                  onPress={toggleSidebar}
                  separateBackground={sidebarToolbar}
                />
                {sidebarToolbar ? (
                  <Stack.Toolbar.Button
                    icon="magnifyingglass"
                    accessibilityLabel="Search chats"
                    onPress={startSearch}
                  />
                ) : null}
                {sidebarToolbar && !readOnly ? (
                  <Stack.Toolbar.Button
                    icon="square.and.pencil"
                    accessibilityLabel="New chat"
                    onPress={showNew}
                  />
                ) : null}
              </Stack.Toolbar>
              <Stack.Toolbar placement="right">
                {showBackAction && !sidebarVisible ? (
                  <Stack.Toolbar.Button
                    icon="chevron.left"
                    accessibilityLabel="Back to conversation"
                    onPress={() => {
                      if (selected) showChat(selected);
                    }}
                  />
                ) : null}
                {!sidebarToolbar ? (
                  <Stack.Toolbar.Button
                    icon="magnifyingglass"
                    accessibilityLabel="Search chats"
                    onPress={startSearch}
                  />
                ) : null}
                {!sidebarToolbar && !readOnly ? (
                  <Stack.Toolbar.Button
                    icon="square.and.pencil"
                    accessibilityLabel="New chat"
                    onPress={showNew}
                  />
                ) : null}
                {useSystemGutter && !covered && transcriptJumps ? (
                  <Stack.Toolbar.Button
                    icon="arrow.down.to.line"
                    accessibilityLabel="Scroll to bottom"
                    disabled={!transcriptJumps.canJumpToBottom}
                    onPress={transcriptJumps.onJumpToBottom}
                  />
                ) : null}
              </Stack.Toolbar>
            </>
          )}
        </>
      ) : null,
    [
      nativeHeader,
      c.action,
      c.ink,
      searching,
      split,
      drawer,
      screen,
      title,
      closeSearch,
      sidebarLabel,
      sidebarHint,
      toggleSidebar,
      sidebarToolbar,
      startSearch,
      readOnly,
      showNew,
      showBackAction,
      sidebarVisible,
      selected,
      showChat,
      useSystemGutter,
      covered,
      transcriptJumps,
    ],
  );

  return (
    // Extend the pane surfaces beneath UIKit's transparent chrome. Only the
    // content takes insets, so the drawer spans the full height without
    // placing an interactive element under the status bar or cover camera.
    <SafeAreaView
      // An Android tab sits above the bar and beside the rail, which already
      // cover those insets; the window insets would be added a second time.
      edges={nativeHeader ? [] : shell?.leadingInset ? ["top", "right"] : ["top", "left", "right"]}
      style={[styles.root, { backgroundColor: c.background }]}
      {...edgeSwipe}
    >
      {nativeChrome}
      {creatingWorkspace && creatingWorkspace === workspaceProjectId ? (
        <CreateWorkspace
          projectId={creatingWorkspace}
          attemptKeys={workspaceAttemptKeys}
          onClose={() => setCreatingWorkspace(undefined)}
        />
      ) : null}
      {chatMenu.element}
      {commands.sheets}
      <ShareChatSheet
        chat={commands.sharingChat}
        orgName={organizations.find((org) => org.id === commands.sharingChat?.orgId)?.name}
        onClose={commands.closeSharing}
        onConfirm={commands.setShared}
      />
      <ChatSheet
        visible={!!renaming}
        onClose={() => setRenaming(undefined)}
        title="Rename chat"
        closeLabel="Cancel"
      >
        {renaming ? (
          <ChatRenameForm
            chat={renaming}
            title={renaming.title}
            onRenamed={renamed}
            onDone={() => setRenaming(undefined)}
          />
        ) : null}
      </ChatSheet>
      <KeyboardAvoidingView
        style={styles.shell}
        // Android draws edge to edge, so its window does not resize either.
        behavior={nativeHeader || Platform.OS === "android" ? "padding" : undefined}
        // Inside a tab the bottom safe area includes the tab bar, which the
        // keyboard covers: without this the composer would float that far up.
        keyboardVerticalOffset={nativeHeader ? -bottomEdge : 0}
      >
        <View style={styles.content}>
          {split ? (
            <View
              style={[
                styles.sidebar,
                {
                  width: listWidth + (nativeHeader ? left : 0),
                  paddingLeft: nativeHeader ? left : 0,
                  paddingTop: chromeTop,
                  paddingBottom: nativeHeader ? bottomEdge : 0,
                  backgroundColor: c.rail,
                  borderColor: c.border,
                },
                !splitSidebar && styles.hidden,
              ]}
              accessibilityElementsHidden={searching}
              importantForAccessibility={searching ? "no-hide-descendants" : "auto"}
            >
              {sidebar()}
            </View>
          ) : null}
          <View
            style={[
              styles.pane,
              contentInsets,
              // A chat scrolls on under its message box, to the edge of the screen.
              screen === "conversation" && styles.toBottomEdge,
              nativeHeader && splitSidebar && split && { paddingLeft: 0 },
            ]}
            accessibilityElementsHidden={covered}
            importantForAccessibility={covered ? "no-hide-descendants" : "auto"}
          >
            {!nativeHeader && screen !== "conversation" ? (
              <View style={styles.appBar}>
                <NativeIconButton
                  name="sidebar.leading"
                  label={sidebarLabel}
                  expanded={sidebarVisible}
                  hint={sidebarHint}
                  onPress={toggleSidebar}
                />
                <View style={styles.heading}>
                  <Text
                    numberOfLines={2}
                    accessibilityRole="header"
                    style={[styles.title, { color: c.ink }]}
                  >
                    {title}
                  </Text>
                  {subtitle ? (
                    <Text numberOfLines={1} style={[styles.subtitle, { color: c.quiet }]}>
                      {subtitle}
                    </Text>
                  ) : null}
                </View>
                {!readOnly && !sidebarVisible && screen !== "new" ? (
                  <NativeIconButton name="square.and.pencil" label="New chat" onPress={showNew} />
                ) : screen === "new" && selected ? (
                  <NativeIconButton
                    name="chevron.left"
                    label="Back to conversation"
                    onPress={() => showChat(selected)}
                  />
                ) : (
                  <View style={styles.barBalance} />
                )}
              </View>
            ) : null}
            {screen === "conversation" && headerChat && !openThreadId ? (
              <ChatHeader
                key={headerChat.id}
                trailingClearance={headerClearance}
                chat={headerChat}
                title={title}
                projectName={subtitle}
                session={
                  !readOnly &&
                  !headerChat.viewerAccess &&
                  !chatDetails.isError &&
                  conversationSession?.chatId === headerChat.id
                    ? conversationSession
                    : undefined
                }
                onOpenThread={openThread}
                contextUsage={
                  contextUsage &&
                  contextUsage.chatId === headerChat.id &&
                  !headerChat.viewerAccess &&
                  !readOnly &&
                  !chatDetails.isError
                    ? contextUsage.usage
                    : null
                }
                onCompact={
                  headerChat.state === ChatState.ARCHIVED
                    ? undefined
                    : () => void commands.compact(headerChat.id)
                }
                readOnly={readOnly || chatDetails.isError}
                onRenamed={renamed}
                manage={
                  readOnly || headerChat.viewerAccess || chatDetails.isError
                    ? undefined
                    : commands.manageItems(headerChat)
                }
                onToggleSidebar={nativeHeader ? undefined : toggleSidebar}
                sidebarVisible={sidebarVisible}
              />
            ) : null}
            {covered ? null : notice}
            {screen === "conversation" && moved ? (
              <View style={[styles.banner, { borderColor: c.border }]}>
                <Text style={{ flex: 1, color: c.ink }}>
                  This project is now in {moved.name}. Switch to see it with the rest of that
                  organization’s work.
                </Text>
                <Action
                  colors={c}
                  label={`Switch to ${moved.name}`}
                  onPress={() => selectOrg(moved.id, screen)}
                />
              </View>
            ) : null}
            {opening || openError ? (
              <View style={[styles.banner, { borderColor: c.border }]}>
                <Text
                  accessibilityLiveRegion="polite"
                  style={{ flex: 1, color: openError ? c.danger : c.quiet }}
                >
                  {openError ?? "Opening chat…"}
                </Text>
                {openError ? (
                  <Action label="Dismiss" colors={c} onPress={() => setOpenError(undefined)} />
                ) : null}
              </View>
            ) : null}
            {/* Keep both composers mounted across drawer/search and width changes. */}
            <View style={[styles.pane, screen !== "new" && styles.hidden]}>
              {readOnly ? (
                <ReadOnlyLanding />
              ) : (
                <NewChat
                  key={newForm}
                  ref={newChat}
                  onStart={started}
                  initialProjectId={projectId}
                  initialGroupId={group?.id}
                  groups={groups}
                  orgId={orgId}
                  canCreateWorkspace={!PERSON_MODE || (!!verifiedOrgId && verifiedOrgId === orgId)}
                />
              )}
            </View>
            {selected ? (
              <View style={[styles.pane, screen !== "conversation" && styles.hidden]}>
                {/* Under an agent's thread the chat keeps its layout, and so its place. */}
                <View style={styles.pane} {...(openThreadId ? underneath : undefined)}>
                  <Conversation
                    key={selected.id}
                    chat={selected}
                    review={review}
                    readOnly={readOnly}
                    active={screen === "conversation" && !openThreadId && !covered && agentsVisible}
                    preservePositionOnResize={duo}
                    bottomInset={nativeHeader ? bottomEdge : 0}
                    onContextUsage={showContextUsage}
                    onSessionChange={showSession}
                    onBranch={
                      readOnly
                        ? undefined
                        : (_, messageId) => commands.branch(headerChat ?? selected, messageId)
                    }
                    onTranscriptNavigationChange={showTranscriptNavigation}
                    onOpenThread={openThread}
                    transcriptJumpControls={openThreadId ? undefined : inlineJumps}
                  />
                </View>
                {headerChat && conversationSession?.chatId === headerChat.id
                  ? threadPath.map((agent, index) => {
                      const showing = agent.id === openThreadId;
                      return (
                        <View
                          key={agent.id}
                          style={[styles.cover, { backgroundColor: c.background }]}
                          {...(showing ? undefined : underneath)}
                        >
                          <AgentThread
                            agent={agent}
                            parent={threadPath[index - 1] ?? (showing ? threadParent : undefined)}
                            chat={headerChat}
                            session={conversationSession}
                            readOnly={readOnly}
                            verified={!chatDetails.isError && !chatDetails.isPlaceholderData}
                            unavailable={chatUnavailable}
                            active={showing && !covered && agentsVisible}
                            preservePositionOnResize={duo}
                            bottomInset={nativeHeader ? bottomEdge : 0}
                            trailingClearance={headerClearance}
                            onBack={leaveThread}
                            onOpenThread={openThread}
                            onNavigationChange={showTranscriptNavigation}
                            transcriptJumpControls={showing ? inlineJumps : undefined}
                          />
                        </View>
                      );
                    })
                  : null}
              </View>
            ) : null}
            {screen === "inbox" && !readOnly ? (
              <ChatInbox query={inbox} openChat={(id, focus) => openChat(id, { focus })} />
            ) : null}
            {screen === "runs" && !readOnly ? (
              <RunsPanel
                orgId={orgId}
                projectId={projectId}
                projectNames={projectNames}
                openChat={openChat}
                openRunDetails={
                  verifiedOrgId && navigate
                    ? (sessionId) => {
                        stopOpening();
                        leaveOverlays();
                        navigate(formatDestination({ kind: "run", runId: sessionId }) as RoutePath);
                      }
                    : undefined
                }
              />
            ) : null}
            {screen === "run-detail" && !readOnly && route?.startsWith("run:") ? (
              <RunDetailPanel key={route} runId={route.slice(4)} orgId={verifiedRunOrgId} />
            ) : null}
          </View>
          {duo && !useSystemGutter && !covered && transcriptJumps ? (
            <View
              testID="duo-transcript-rail"
              style={[
                styles.jumpRail,
                railInset
                  ? { right: right + JUMP_IN_RAIL.right, bottom: JUMP_IN_RAIL.bottom }
                  : { right: right + 5, bottom: bottom + 80 },
              ]}
            >
              <TranscriptJumpControls
                glassWidth={railInset ? JUMP_IN_RAIL.width : undefined}
                {...transcriptJumps}
              />
            </View>
          ) : null}
          {searching ? (
            <View
              style={[styles.search, contentInsets, { backgroundColor: c.background }]}
              accessibilityViewIsModal
            >
              <ChatSearch
                query={query}
                onChange={setQuery}
                chats={searchResults}
                open={showChat}
                onCancel={nativeHeader ? undefined : closeSearch}
                loading={!!searchLoading}
                failed={!!searchFailed}
                onRetry={() => void (term && !readOnly ? search.refetch() : recent.refetch())}
                projectNames={projectNames}
                scopeLabel={readOnly ? "Recent chats only" : projectName}
                onMenu={readOnly ? undefined : showChatMenu}
              />
              {notice}
            </View>
          ) : null}
        </View>
      </KeyboardAvoidingView>
      {!split && drawer && !searching ? (
        <Drawer
          width={Math.min(342, Math.round(usableWidth * 0.9)) + (nativeHeader ? left : 0)}
          chromeTop={chromeTop}
          // With the toolbar in the side gutter, nothing above needs to stay undimmed.
          scrimTop={useSystemGutter ? 0 : chromeTop}
          safeLeft={nativeHeader ? left : 0}
          safeRight={nativeHeader ? right : 0}
          safeBottom={nativeHeader ? bottom : 0}
          onClose={closeDrawer}
        >
          {sidebar(closeDrawer)}
        </Drawer>
      ) : null}
    </SafeAreaView>
  );
}

function Drawer({
  width,
  chromeTop,
  scrimTop,
  safeLeft,
  safeRight,
  safeBottom,
  onClose,
  children,
}: {
  width: number;
  chromeTop: number;
  scrimTop: number;
  safeLeft: number;
  safeRight: number;
  safeBottom: number;
  onClose: () => void;
  children: ReactNode;
}) {
  const c = usePalette();
  const [progress] = useState(() => new Animated.Value(0));
  const translateX = useMemo(
    () => progress.interpolate({ inputRange: [0, 1], outputRange: [-width, 0] }),
    [progress, width],
  );
  useEffect(() => {
    let active = true;
    // Do not start a motion until the accessibility setting is known.
    void AccessibilityInfo.isReduceMotionEnabled()
      .catch(() => true)
      .then((reduce) => {
        if (!active) return;
        if (reduce) progress.setValue(1);
        else
          Animated.timing(progress, {
            toValue: 1,
            duration: 210,
            useNativeDriver: Platform.OS !== "web",
          }).start();
      });
    return () => {
      active = false;
      progress.stopAnimation();
    };
  }, [progress]);
  return (
    <View style={styles.overlay} pointerEvents="box-none" testID="workspace-drawer">
      <Pressable
        accessibilityRole="button"
        accessibilityLabel="Dismiss sidebar"
        onPress={onClose}
        style={[styles.scrim, { top: scrimTop, right: safeRight }]}
      />
      <Animated.View
        style={[
          styles.drawer,
          {
            width,
            paddingTop: chromeTop,
            paddingLeft: safeLeft,
            paddingBottom: safeBottom,
            backgroundColor: c.rail,
            borderColor: c.border,
            transform: [{ translateX }],
          },
        ]}
      >
        {children}
      </Animated.View>
    </View>
  );
}

const styles = StyleSheet.create({
  root: { flex: 1 },
  shell: { flex: 1 },
  content: { flex: 1, flexDirection: "row" },
  sidebar: { minHeight: 0, borderRightWidth: StyleSheet.hairlineWidth },
  pane: { flex: 1, minWidth: 0, minHeight: 0 },
  hidden: { display: "none" },
  cover: { ...StyleSheet.absoluteFill },
  toBottomEdge: { paddingBottom: 0 },
  jumpRail: { position: "absolute", zIndex: 2 },
  appBar: {
    minHeight: 53,
    flexDirection: "row",
    alignItems: "center",
    paddingHorizontal: 12,
    gap: 6,
  },
  heading: { flex: 1, minWidth: 0, alignItems: "center", paddingVertical: 5 },
  title: { fontSize: 17, fontWeight: "600", textAlign: "center" },
  subtitle: { fontSize: 12, marginTop: 1 },
  barBalance: { width: 44 },
  banner: {
    minHeight: 44,
    flexDirection: "row",
    alignItems: "center",
    gap: 8,
    paddingHorizontal: 14,
    paddingVertical: 6,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  overlay: { ...StyleSheet.absoluteFill, zIndex: 3 },
  scrim: { ...StyleSheet.absoluteFill, backgroundColor: "rgba(12, 14, 24, 0.32)" },
  drawer: {
    height: "100%",
    borderRightWidth: StyleSheet.hairlineWidth,
    overflow: "hidden",
  },
  search: { ...StyleSheet.absoluteFill, zIndex: 4 },
});
