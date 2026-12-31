import { beforeEach, expect, it, jest } from "@jest/globals";
import { fetch } from "expo/fetch";
import { getIdentityEpoch, getSessionToken } from "../src/lib/auth/session-token";
import { listForgeApps, listForgeEnvironments } from "../src/lib/forge-roster";

jest.mock("expo/fetch", () => ({ fetch: jest.fn() }));
jest.mock("../src/lib/auth/session-token", () => ({
  getSessionToken: jest.fn(),
  getIdentityEpoch: jest.fn(),
}));
jest.mock("../src/lib/events", () => ({ emitAuthExpired: jest.fn() }));
const request = jest.mocked(fetch);
const signal = new AbortController().signal;
const memberships = {
  organizations: [{ id: "org", name: "Org", isDefault: true }],
  defaultOrgId: "org",
};
const response = (body: unknown) =>
  ({ ok: true, redirected: false, json: async () => body }) as never;

beforeEach(() => {
  request.mockReset();
  jest.mocked(getSessionToken).mockReturnValue("token");
  jest.mocked(getIdentityEpoch).mockReturnValue(1);
});

it("uses registered apps and explicitly scoped live environment IDs", async () => {
  request.mockResolvedValueOnce(response({ apps: [{ name: "app" }, { name: "empty" }] }));
  const roster = await listForgeApps(memberships, "org", signal);
  expect(roster.apps).toEqual(["app", "empty"]);
  expect(request).toHaveBeenNthCalledWith(
    1,
    "https://admin.reliantapi.com/controlplane.v1.DeployService/ListApps",
    expect.objectContaining({
      body: JSON.stringify({ orgId: "org", includeScheduledForDeletion: false }),
      credentials: "omit",
      redirect: "error",
      headers: expect.objectContaining({ Authorization: "Bearer token" }),
    }),
  );
  request.mockResolvedValueOnce(
    response({ environments: [{ id: "id", name: "prod", project: "app" }] }),
  );
  expect(await listForgeEnvironments(roster, "app", signal)).toEqual([{ id: "id", name: "prod" }]);
  expect(request).toHaveBeenNthCalledWith(
    2,
    "https://admin.reliantapi.com/controlplane.v1.DeployService/ListEnvironments",
    expect.objectContaining({ body: JSON.stringify({ orgId: "org", project: "app" }) }),
  );
});

it("does not broaden unresolved selections or accept mismatched environment rows", async () => {
  await expect(listForgeApps(memberships, "other", signal)).rejects.toThrow(
    "Unresolved organization",
  );
  await expect(listForgeEnvironments({ orgId: "org", apps: ["app"] }, "", signal)).rejects.toThrow(
    "Unresolved app",
  );
  await expect(
    listForgeEnvironments({ orgId: "org", apps: ["app"] }, "other", signal),
  ).rejects.toThrow("Unresolved app");
  expect(request).not.toHaveBeenCalled();
  request.mockResolvedValueOnce(
    response({ environments: [{ id: "id", name: "prod", project: "other" }] }),
  );
  await expect(
    listForgeEnvironments({ orgId: "org", apps: ["app"] }, "app", signal),
  ).rejects.toThrow("Invalid environment");
});

it("preserves empty rosters, failures, and session changes", async () => {
  request.mockResolvedValueOnce(response({}));
  expect((await listForgeApps(memberships, "org", signal)).apps).toEqual([]);
  request.mockResolvedValueOnce(response({ apps: null }));
  await expect(listForgeApps(memberships, "org", signal)).rejects.toThrow("Invalid roster");
  request.mockResolvedValueOnce({ ok: false, status: 403 } as never);
  await expect(listForgeApps(memberships, "org", signal)).rejects.toMatchObject({ kind: "denied" });
  jest.mocked(getIdentityEpoch).mockReset().mockReturnValueOnce(1).mockReturnValue(2);
  request.mockResolvedValueOnce(response({ apps: [{ name: "app" }] }));
  await expect(listForgeApps(memberships, "org", signal)).rejects.toMatchObject({
    kind: "session-changed",
  });
});
