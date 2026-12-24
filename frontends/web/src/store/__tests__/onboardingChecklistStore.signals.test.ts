/**
 * The Setup Guide's items complete on real signals: what the app already
 * caches, written as any other reader's refetch would write it. Nothing here
 * clicks the guide, and a click is never what completes an item.
 *
 * A REAL QueryClient (the app's singleton), so the cache subscriptions in
 * subscribeToStoreChanges are exercised end to end.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";

vi.mock("../../lib/settingsPersistence", () => ({
  readSetting: vi.fn(async () => ({ status: "missing" })),
  upsertStringSetting: vi.fn(async () => undefined),
  deleteSettingIfExists: vi.fn(async () => undefined),
  safeGetSetting: vi.fn(async () => null),
}));
vi.mock("../../lib/logger", () => ({
  logger: { info: vi.fn(), warn: vi.fn(), error: vi.fn(), debug: vi.fn() },
}));
vi.mock("../projectStore", () => ({
  useProjectStore: {
    getState: () => ({ currentProject: { id: "project-1" } }),
    subscribe: vi.fn(() => () => undefined),
  },
}));
vi.mock("../../lib/events", () => {
  const bus = { on: vi.fn(() => () => undefined), emit: vi.fn() };
  return { getEventBus: () => bus, initEventBus: () => bus };
});
vi.mock("../../hooks/chat-queries", () => ({
  chatKeys: { all: ["chats"] },
  getCachedChatList: () => [],
}));
const auth = vi.hoisted(() => ({ session: null as object | null }));
const listDomains = vi.hoisted(() => vi.fn(async () => [] as unknown[]));
vi.mock("../../services/forge/domains", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../services/forge/domains")>()),
  listDomains,
}));
vi.mock("../../services/controlPlane/members", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../services/controlPlane/members")>()),
  orgMembershipAvailable: true,
}));
vi.mock("../../lib/orgScope", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../lib/orgScope")>()),
  getOrgScope: () => ({ ready: true, orgId: "org-1" }),
}));
vi.mock("../authStore", () => {
  const state = {
    get session() {
      return auth.session;
    },
  };
  const useAuthStore = <T,>(selector: (s: typeof state) => T): T => selector(state);
  useAuthStore.getState = () => state;
  return { useAuthStore };
});
vi.mock("../../lib/analytics", () => ({ trackEvent: vi.fn() }));

import { queryClient } from "../../lib/query-client";
import { DAEMON_LIST_QUERY_KEY } from "../../hooks/daemon-registry-queries";
import { projectServiceKeys } from "../../hooks/project-service-hooks_gen";
import {
  DaemonInfoSchema,
  DaemonStatus,
  ListDaemonsResponseSchema,
} from "../../gen/reliant/v1/daemon_registry_pb";
import {
  HostedAppSchema,
  HostedAppsState,
  ListProjectsWithAppsResponseSchema,
  ProjectSchema,
  ProjectWithAppsSchema,
  ProjectRepoSummarySchema,
} from "../../gen/reliant/v1/project_pb";
import {
  ListInvitationsResponseSchema,
  ListMembersResponseSchema,
} from "../../gen/controlplane/services/organization/v1/organization_pb";
import { organizationServiceKeys } from "../../hooks/controlplane/organization-service-hooks_gen";
import { trackEvent } from "../../lib/analytics";
import { domainKeys } from "../../hooks/forge-domain-keys";
import { useOnboardingChecklistStore } from "../onboardingChecklistStore";

let unsubscribe: () => void = () => undefined;

beforeEach(() => {
  queryClient.clear();
  vi.mocked(trackEvent).mockClear();
  auth.session = null;
  listDomains.mockReset().mockResolvedValue([]);
  useOnboardingChecklistStore.getState().reset();
  useOnboardingChecklistStore.setState({ completedItems: new Set(), panelState: "collapsed", isInitialized: true } as never);
  unsubscribe = useOnboardingChecklistStore.getState().subscribeToStoreChanges();
});
afterEach(() => unsubscribe());

const done = () => useOnboardingChecklistStore.getState().completedItems;

function catalog(init: Parameters<typeof create<typeof ListProjectsWithAppsResponseSchema>>[1]) {
  queryClient.setQueryData(
    projectServiceKeys.listProjectsWithApps({}),
    create(ListProjectsWithAppsResponseSchema, init),
  );
}

describe("Setup Guide signals", () => {
  it("merges pending detection with achievements earned while it awaited reads", async () => {
    unsubscribe();
    catalog({
      hostedAppsState: HostedAppsState.OK,
      unlinkedApps: [create(HostedAppSchema, { name: "site", lastDeployedAt: "2026-11-20T10:00:00Z" })],
    });
    // Detection finds the app and then yields at its tour import.
    const pending = useOnboardingChecklistStore.getState().detectCompletedItems();
    await useOnboardingChecklistStore.getState().markComplete("start-chat");
    await pending;
    expect(done()).toEqual(new Set(["deploy-app", "start-chat"]));
  });

  it("connect-machine: the daemon list holds a usable machine, not a disconnected one", () => {
    queryClient.setQueryData(DAEMON_LIST_QUERY_KEY, create(ListDaemonsResponseSchema, {
      daemons: [create(DaemonInfoSchema, { status: DaemonStatus.DISCONNECTED })],
    }));
    expect(done().has("connect-machine")).toBe(false);

    queryClient.setQueryData(DAEMON_LIST_QUERY_KEY, create(ListDaemonsResponseSchema, {
      daemons: [create(DaemonInfoSchema, { status: DaemonStatus.ACTIVE })],
    }));
    expect(done().has("connect-machine")).toBe(true);
    expect(trackEvent).toHaveBeenCalledWith("checklist_step_completed", expect.objectContaining({ stepId: "connect-machine" }));
  });

  it("add-repo: a project of your own with a git remote; a local folder or a shared project is not one", () => {
    catalog({
      hostedAppsState: HostedAppsState.OK,
      projects: [
        create(ProjectWithAppsSchema, { project: create(ProjectSchema, { id: "p1", name: "my-project" }) }),
        create(ProjectWithAppsSchema, {
          project: create(ProjectSchema, { id: "p2", name: "theirs", viewerAccess: true }),
          repos: [create(ProjectRepoSummarySchema, { id: "r", name: "theirs", remote: "github.com/acme/theirs" })],
        }),
      ],
    });
    expect(done().has("add-repo")).toBe(false);

    catalog({
      hostedAppsState: HostedAppsState.OK,
      projects: [
        create(ProjectWithAppsSchema, {
          project: create(ProjectSchema, { id: "p3", name: "shop" }),
          repos: [create(ProjectRepoSummarySchema, { id: "r3", name: "shop", remote: "github.com/me/shop" })],
        }),
      ],
    });
    expect(done().has("add-repo")).toBe(true);
  });

  it("deploy-app: an app in the catalog has been deployed", () => {
    catalog({ hostedAppsState: HostedAppsState.OK, unlinkedApps: [create(HostedAppSchema, { name: "site" })] });
    expect(done().has("deploy-app")).toBe(false);

    catalog({
      hostedAppsState: HostedAppsState.OK,
      unlinkedApps: [create(HostedAppSchema, { name: "site", lastDeployedAt: "2026-11-20T10:00:00Z" })],
    });
    expect(done().has("deploy-app")).toBe(true);
  });

  it("invite-teammate: a second member or a pending invitation, as the Members page caches them", () => {
    queryClient.setQueryData(organizationServiceKeys.listMembersInfinite({ orgId: "org-1", pageSize: 200 }), {
      pages: [create(ListMembersResponseSchema, { seats: { members: 1, pendingInvitations: 0, limit: -1 } })],
      pageParams: [""],
    });
    expect(done().has("invite-teammate")).toBe(false);

    queryClient.setQueryData(
      organizationServiceKeys.listInvitations({ orgId: "org-1", pageSize: 200 }),
      create(ListInvitationsResponseSchema, { invitations: [{ id: "i1", email: "sam@acme.dev", status: "pending" }] }),
    );
    expect(done().has("invite-teammate")).toBe(true);
  });

  it.each([
    ["a platform hostname", { origin: "platform", state: "live" }],
    ["a domain still waiting on DNS", { origin: "external", state: "pending-dns" }],
  ])("add-domain: %s is not a live domain of your own", (_why, domain) => {
    queryClient.setQueryData(domainKeys.list("org-1"), { availability: "available", domains: [domain], detail: "" });
    expect(done().has("add-domain")).toBe(false);
  });

  it("add-domain: a live domain of your own, as the Domains page caches it", () => {
    queryClient.setQueryData(domainKeys.list("org-1"), {
      availability: "available",
      domains: [{ origin: "external", state: "live" }],
      detail: "",
    });
    expect(done().has("add-domain")).toBe(true);
  });

  /** A session, with the other items that would read over the network already done. */
  function signIn() {
    auth.session = {};
    useOnboardingChecklistStore.setState({
      completedItems: new Set(["connect-machine", "add-api-key", "invite-teammate"]),
    } as never);
  }

  it("add-domain: read once when signed in, for a domain no page has listed", async () => {
    // Signed out, nothing is read.
    useOnboardingChecklistStore.setState({ completedItems: new Set(["connect-machine", "add-api-key"]) } as never);
    await useOnboardingChecklistStore.getState().detectCompletedItems();
    expect(listDomains).not.toHaveBeenCalled();

    signIn();
    await useOnboardingChecklistStore.getState().detectCompletedItems();
    await useOnboardingChecklistStore.getState().detectCompletedItems();
    expect(listDomains).toHaveBeenCalledTimes(1);
    expect(done().has("add-domain")).toBe(false);
  });

  it("add-domain: completes from that read", async () => {
    signIn();
    listDomains.mockResolvedValue([{ origin: "external", state: "live" }]);
    await useOnboardingChecklistStore.getState().detectCompletedItems();
    expect(done().has("add-domain")).toBe(true);
  });

  it("add-domain: a failed read leaves the item open and the rest detected", async () => {
    signIn();
    listDomains.mockRejectedValue(new Error("no registry"));
    catalog({
      hostedAppsState: HostedAppsState.OK,
      unlinkedApps: [create(HostedAppSchema, { name: "site", lastDeployedAt: "2026-11-20T10:00:00Z" })],
    });
    await useOnboardingChecklistStore.getState().detectCompletedItems();
    expect(done().has("add-domain")).toBe(false);
    expect(done().has("deploy-app")).toBe(true);
  });
});
