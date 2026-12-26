/** The default project's folder is one the machine holding it can have. */
import { beforeEach, describe, expect, it, vi } from "vitest";

import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";

const state = vi.hoisted(() => ({
  listing: vi.fn(),
  create: vi.fn(),
  daemons: [] as unknown[],
}));

vi.mock("@/hooks/file-system-queries", () => ({ fetchDirectoryListing: state.listing }));
vi.mock("@/hooks/daemon-registry-queries", () => ({ fetchDaemonList: async () => state.daemons }));
vi.mock("@/lib/query-client", () => ({ queryClient: {} }));
vi.mock("@/hooks/project-queries", () => ({ fetchProjects: async () => [] }));
vi.mock("@/store/projectStore", () => ({
  useProjectStore: { getState: () => ({ currentProject: null, createProject: state.create, selectProject: vi.fn() }) },
}));

import { ensureDefaultProject, HOME_UNREADABLE_MESSAGE } from "../defaultProject";

beforeEach(() => {
  state.listing.mockReset();
  state.create.mockReset();
  state.create.mockResolvedValue({ id: "p" });
  state.daemons = [{ daemonId: "laptop", daemonType: "self_hosted", status: DaemonStatus.ACTIVE }];
});

describe("ensureDefaultProject", () => {
  it.each([
    ["/Users/sam", "/Users/sam/Projects/my-project"],
    ["C:\\Users\\sam", "C:\\Users\\sam\\Projects\\my-project"],
  ])("goes under the home folder %s", async (home, path) => {
    state.listing.mockResolvedValue({ path: home });
    await ensureDefaultProject({ cloud: false });
    expect(state.create).toHaveBeenCalledWith(expect.objectContaining({ path }));
  });

  it("goes in the projects folder on a cloud machine", async () => {
    await ensureDefaultProject({ cloud: true });
    expect(state.create).toHaveBeenCalledWith(expect.objectContaining({ path: "/home/workspace/projects/my-project" }));
    expect(state.listing).not.toHaveBeenCalled();
  });

  it("knows a sleeping cloud machine the caller took for a local one", async () => {
    state.daemons = [{ daemonId: "box", daemonType: "managed", status: DaemonStatus.SUSPENDED }];
    await ensureDefaultProject({ cloud: false });
    expect(state.create).toHaveBeenCalledWith(expect.objectContaining({ path: "/home/workspace/projects/my-project" }));
  });

  it.each([
    ["the listing fails", () => state.listing.mockRejectedValue(new Error("offline"))],
    ["no home is reported", () => state.listing.mockResolvedValue({ path: "" })],
  ])("makes nothing when %s, rather than send a cloud path to a local machine", async (_name, arrange) => {
    arrange();
    await expect(ensureDefaultProject({ cloud: false })).rejects.toThrow(HOME_UNREADABLE_MESSAGE);
    expect(state.create).not.toHaveBeenCalled();
  });
});
