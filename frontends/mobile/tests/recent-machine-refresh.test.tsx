import { expect, it, jest } from "@jest/globals";
import { notifyManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, create } from "react-test-renderer";
import { useRecentMachineFilter } from "../src/lib/recent-machine-filter";

const mockRegistry = jest.fn<() => Promise<unknown>>();
const mockOrgs = jest.fn<() => Promise<ReadonlyMap<string, string>>>();
jest.mock("../src/lib/connect", () => ({
  connectClient: () => ({ listDaemons: mockRegistry }),
  transportForIdentity: jest.fn(),
}));
jest.mock("../src/lib/control-plane-read", () => ({ listMachineOrganizations: () => mockOrgs() }));
jest.mock("../src/lib/auth/person", () => ({ PERSON_MODE: true }));
notifyManager.setScheduler((callback) => callback());

it("recovers an unavailable mapping and reconciles updated machine ownership", async () => {
  mockRegistry.mockResolvedValue({
    daemons: [{ daemonId: "a" }, { daemonId: "b" }, { daemonId: "c" }],
  });
  mockOrgs.mockRejectedValueOnce(new Error("offline"));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  let result!: ReturnType<typeof useRecentMachineFilter>;
  function Probe() {
    result = useRecentMachineFilter({
      enabled: true,
      subject: "person",
      multiOrg: true,
      activeOrgId: "one",
      defaultOrgId: "one",
      chats: [],
    });
    return null;
  }
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <QueryClientProvider client={client}>
        <Probe />
      </QueryClientProvider>,
    );
  });
  expect(result.menu).toBeUndefined();
  mockOrgs.mockResolvedValueOnce(
    new Map([
      ["a", "one"],
      ["b", "one"],
      ["c", "two"],
    ]),
  );
  await act(async () => {
    await client.refetchQueries({ queryKey: ["recent-machine-orgs"] });
  });
  expect(result.menu?.machines.map((d) => d.daemonId)).toEqual(["a", "b"]);
  mockOrgs.mockResolvedValueOnce(
    new Map([
      ["a", "one"],
      ["b", "two"],
      ["c", "one"],
    ]),
  );
  await act(async () => {
    await client.refetchQueries({ queryKey: ["recent-machine-orgs"] });
  });
  expect(result.menu?.machines.map((d) => d.daemonId)).toEqual(["a", "c"]);
  await act(async () => {
    tree.unmount();
  });
  client.clear();
});
