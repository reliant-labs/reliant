import { expect, it, jest } from "@jest/globals";
import {
  notifyManager,
  QueryClient,
  QueryClientProvider,
  QueryObserver,
} from "@tanstack/react-query";
import { create as createMessage } from "@bufbuild/protobuf";
import { act, create, type ReactTestRenderer } from "react-test-renderer";
import { ChatActivity, ChatSchema } from "../src/gen/reliant/v1/chat_pb";
import { DaemonStatus } from "../src/gen/reliant/v1/daemon_registry_pb";
import { NO_MACHINE } from "@reliantlabs/app-core/machine-filter";
import { useRecentMachineFilter } from "../src/lib/recent-machine-filter";
import { WorkspaceSidebar } from "../src/components/workspace-sidebar";
import { Text } from "react-native";
import type { WorktreeSummary } from "../src/gen/reliant/v1/worktree_pb";

const mockRegistry = jest.fn<() => Promise<unknown>>();
const mockOrgs = jest.fn<() => Promise<ReadonlyMap<string, string>>>();
const mockLoadPreference = jest
  .fn<(key: string) => Promise<readonly string[] | null>>()
  .mockResolvedValue(null);
const mockSavePreference = jest.fn();
jest.mock("../src/lib/recent-machine-filter-preference", () => ({
  recentMachinePreferenceKey: (subject: string, org: string) => `${subject}:${org}`,
  loadRecentMachinePreference: (key: string) => mockLoadPreference(key),
  saveRecentMachinePreference: (...args: unknown[]) => mockSavePreference(...args),
}));
jest.mock("../src/lib/connect", () => ({
  connectClient: () => ({ listDaemons: mockRegistry }),
  transportForIdentity: jest.fn(),
}));
notifyManager.setScheduler((callback) => callback());
jest.mock("../src/lib/control-plane-read", () => ({ listMachineOrganizations: () => mockOrgs() }));
jest.mock("../src/lib/auth/person", () => ({ PERSON_MODE: true }));

type Result = ReturnType<typeof useRecentMachineFilter>;
const machines = [
  { daemonId: "a", status: DaemonStatus.IDLE, daemonType: "self_hosted" },
  { daemonId: "b", status: DaemonStatus.ACTIVE, isDefault: true },
  { daemonId: "c", status: DaemonStatus.ACTIVE },
];
const chats = [
  createMessage(ChatSchema, { id: "general", generalChat: true, activeDaemonId: "b" }),
  createMessage(ChatSchema, { id: "branch", worktreeId: "branch", activity: ChatActivity.ERROR }),
  createMessage(ChatSchema, { id: "implicit", unread: true }),
  createMessage(ChatSchema, { id: "none", noMachine: true }),
];

async function mount(enabled = true) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  let result!: Result;
  let renders = 0;
  function Probe() {
    renders++;
    result = useRecentMachineFilter({
      enabled,
      subject: "person",
      activeOrgId: "org-a",
      defaultOrgId: "org-a",
      multiOrg: true,
      chats,
    });
    return null;
  }
  let tree!: ReactTestRenderer;
  await act(async () => {
    tree = create(
      <QueryClientProvider client={client}>
        <Probe />
      </QueryClientProvider>,
    );
  });
  return { client, tree, result: () => result, renders: () => renders };
}

it("ignores late reads and callbacks even after returning to the same scope", async () => {
  mockRegistry.mockResolvedValue({ daemons: machines });
  let resolveOld!: (value: readonly string[] | null) => void;
  mockLoadPreference.mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        resolveOld = resolve;
      }),
  );
  mockLoadPreference.mockResolvedValueOnce(["b"]).mockResolvedValueOnce(["c"]);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  let result!: Result;
  function Probe({ subject, org }: { subject: string; org: string }) {
    result = useRecentMachineFilter({
      enabled: true,
      subject,
      activeOrgId: org,
      multiOrg: false,
      chats,
    });
    return null;
  }
  const renderOrg = (org: string) => (
    <QueryClientProvider client={client}>
      <Probe subject="one" org={org} />
    </QueryClientProvider>
  );
  let tree!: ReactTestRenderer;
  await act(async () => {
    tree = create(renderOrg("a"));
  });
  try {
    const staleSet = result.menu!.setFilter;
    await act(async () => tree.update(renderOrg("b")));
    expect(result.menu?.filter).toEqual(["b"]);
    const saves = mockSavePreference.mock.calls.length;
    await act(async () => staleSet(["a"]));
    expect(result.menu?.filter).toEqual(["b"]);
    expect(mockSavePreference).toHaveBeenCalledTimes(saves);

    await act(async () => tree.update(renderOrg("a")));
    expect(result.menu?.filter).toEqual(["c"]);
    await act(async () => {
      resolveOld(["a"]);
      staleSet(["a"]);
    });
    expect(result.menu?.filter).toEqual(["c"]);
    expect(mockSavePreference).toHaveBeenCalledTimes(saves);
    await act(async () => result.menu?.setFilter(["b"]));
    expect(result.menu?.filter).toEqual(["b"]);
    expect(mockSavePreference).toHaveBeenLastCalledWith("one:a", ["b"]);
  } finally {
    await act(async () => tree.unmount());
    client.clear();
  }
});

it("reacts to worktree data changes, not the composer's observer options", async () => {
  mockRegistry.mockResolvedValue({ daemons: machines });
  mockOrgs.mockResolvedValue(
    new Map([
      ["a", "org-a"],
      ["c", "org-a"],
    ]),
  );
  const { client, tree, result, renders } = await mount();
  const queryKey = ["chat-worktrees", "project"];
  const options = () => ({
    queryKey: [...queryKey],
    enabled: false,
    queryFn: async () => ({ worktrees: [] }),
  });
  const makeObserver = () => new QueryObserver(client, options());
  let observer!: ReturnType<typeof makeObserver>;
  await act(async () => {
    observer = makeObserver();
  });
  const cache = client.getQueryCache();
  const seen = jest.fn();
  const unsubscribe = cache.subscribe(seen);
  try {
    const beforeOptions = renders();
    await act(async () => {
      observer.setOptions(options());
      observer.setOptions(options());
    });
    expect(seen).toHaveBeenCalledWith(expect.objectContaining({ type: "observerOptionsUpdated" }));
    expect(renders()).toBe(beforeOptions);

    const branchData = { worktrees: [{ id: "branch", isMain: false, daemonId: "a" }] };
    await act(async () => {
      client.setQueryData(queryKey, branchData);
      result().menu?.setFilter(["a"]);
    });
    expect(result().chats.map((chat) => chat.id)).toEqual(["general", "branch"]);
    await act(async () => {
      await client.resetQueries({ queryKey });
    });
    expect(result().chats.map((chat) => chat.id)).toEqual(["general"]);

    const seedKey = ["chat-worktrees", "seed"];
    await act(async () => {
      cache.build(client, { queryKey: seedKey, initialData: branchData });
    });
    expect(result().chats.map((chat) => chat.id)).toEqual(["general", "branch"]);
    await act(async () => {
      client.removeQueries({ queryKey: seedKey });
    });
    expect(result().chats.map((chat) => chat.id)).toEqual(["general"]);
  } finally {
    unsubscribe();
    observer.destroy();
    await act(async () => {
      tree.unmount();
    });
    client.clear();
  }
});

it("uses all-org ownership, full-registry default, cached full worktrees and keeps general chats", async () => {
  mockRegistry.mockResolvedValue({ daemons: machines });
  mockOrgs.mockResolvedValue(
    new Map([
      ["a", "org-a"],
      ["b", "org-b"],
      ["c", "org-a"],
    ]),
  );
  const { client, tree, result } = await mount();
  await act(async () => {
    client.setQueryData(["chat-worktrees", "project"], {
      worktrees: [{ id: "branch", isMain: false, daemonId: "a" }],
    });
  });
  expect(result().menu?.machines.map((d) => d.daemonId)).toEqual(["a", "c"]);
  expect(result().menu?.includeNoMachine).toBe(true);
  expect(result().menu?.counts.get("a")).toBe(1);
  expect(result().menu?.counts.get("b")).toBe(1);
  await act(async () => {
    result().menu?.setFilter(["a"]);
  });
  expect(result().chats.map((c) => c.id)).toEqual(["general", "branch"]);
  await act(async () => {
    result().menu?.setFilter([NO_MACHINE]);
  });
  expect(result().chats.map((c) => c.id)).toEqual(["general", "none"]);
  await act(async () => {
    tree.unmount();
  });
  client.clear();
});

it("groups filtered branch chats while keeping general chats and search independent", async () => {
  mockRegistry.mockResolvedValue({ daemons: machines });
  const branch = {
    id: "branch",
    projectId: "p",
    name: "Feature",
    branch: "feature",
    isMain: false,
  } as WorktreeSummary;
  const main = {
    id: "main",
    projectId: "p",
    name: "Main",
    branch: "main",
    isMain: true,
  } as WorktreeSummary;
  const all = [
    createMessage(ChatSchema, {
      id: "general",
      title: "General",
      generalChat: true,
      activeDaemonId: "b",
    }),
    createMessage(ChatSchema, {
      id: "branch",
      title: "Feature chat",
      projectId: "p",
      worktreeId: "branch",
      worktree: branch,
    }),
    createMessage(ChatSchema, {
      id: "hidden",
      title: "Other machine",
      projectId: "p",
      activeDaemonId: "b",
    }),
  ];
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(["chat-worktrees", "p"], {
    worktrees: [{ id: "branch", isMain: false, daemonId: "a" }],
  });
  let result!: Result;
  const search = jest.fn();
  function Fixture() {
    result = useRecentMachineFilter({
      enabled: true,
      subject: "person",
      activeOrgId: "org-a",
      multiOrg: false,
      chats: all,
    });
    return (
      <WorkspaceSidebar
        chats={result.chats}
        mainWorktrees={[main]}
        projectNames={new Map([["p", "Project P"]])}
        machineMenu={result.menu}
        onSearch={search}
        open={() => {}}
      />
    );
  }
  let tree!: ReactTestRenderer;
  await act(async () => {
    tree = create(
      <QueryClientProvider client={client}>
        <Fixture />
      </QueryClientProvider>,
    );
  });
  await act(async () => {
    result.menu?.setFilter(["a"]);
  });
  const labels = tree.root.findAllByType(Text).map((node) => node.props.children);
  expect(labels).toEqual(
    expect.arrayContaining([
      "General",
      "Project P",
      "Main",
      "No chats shown",
      "Feature",
      "Feature chat",
    ]),
  );
  expect(labels).not.toContain("Other machine");
  act(() => tree.root.findByProps({ accessibilityLabel: "Search chats" }).props.onPress());
  expect(search).toHaveBeenCalledTimes(1);
  await act(async () => {
    tree.unmount();
  });
  client.clear();
});

it("never reads either source in preview and hides menu on unavailable mapping", async () => {
  mockRegistry.mockClear();
  mockOrgs.mockClear();
  const preview = await mount(false);
  expect(mockRegistry).not.toHaveBeenCalled();
  expect(mockOrgs).not.toHaveBeenCalled();
  expect(preview.result().menu).toBeUndefined();
  expect(preview.result().chats).toBe(chats);
  await act(async () => {
    preview.tree.unmount();
  });
  preview.client.clear();
  mockRegistry.mockResolvedValue({ daemons: machines });
  mockOrgs.mockRejectedValue(new Error("offline"));
  const failed = await mount();
  expect(failed.result().menu).toBeUndefined();
  expect(failed.result().chats).toBe(chats);
  await act(async () => {
    failed.tree.unmount();
  });
  failed.client.clear();
});
