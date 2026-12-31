import { beforeEach, expect, it, jest } from "@jest/globals";
import { fetch } from "expo/fetch";
import { getIdentityEpoch, getSessionToken } from "../src/lib/auth/session-token";
import { listOrganizationPromotions } from "../src/lib/promotions";

jest.mock("expo/fetch", () => ({ fetch: jest.fn() }));
jest.mock("../src/lib/auth/session-token", () => ({
  getSessionToken: jest.fn(),
  getIdentityEpoch: jest.fn(),
}));
jest.mock("../src/lib/events", () => ({ emitAuthExpired: jest.fn() }));
const request = jest.mocked(fetch);
const org = { id: "org-1", name: "Org", isDefault: false };
const signal = () => new AbortController().signal;
const row = {
  promotionId: "p1",
  environmentId: "e",
  environmentName: "prod",
  version: "nightly",
  promotedAt: "2026-12-30T12:00:00Z",
  kind: "promote",
};
const response = (body: unknown) =>
  ({ ok: true, redirected: false, json: async () => body }) as never;
beforeEach(() => {
  jest.clearAllMocks();
  jest.mocked(getIdentityEpoch).mockReturnValue(1);
  jest.mocked(getSessionToken).mockReturnValue("person");
});

it("reads the fixed scoped ledger and reverses server order without sorting or collapsing", async () => {
  request.mockResolvedValueOnce(
    response({
      releases: [row, { ...row, promotionId: "p2", kind: "rollback", targets: ["api"] }],
      truncated: true,
    }),
  );
  const page = await listOrganizationPromotions(org, signal());
  expect(page.promotions.map((p) => p.id)).toEqual(["p2", "p1"]);
  expect(page.promotions[0]).toMatchObject({
    version: "nightly",
    kind: "rollback",
    targets: ["api"],
  });
  expect(page.truncated).toBe(true);
  expect(request).toHaveBeenCalledWith(
    "https://admin.reliantapi.com/controlplane.v1.DeliveryInsightsService/ListReleases",
    expect.objectContaining({
      method: "POST",
      credentials: "omit",
      redirect: "error",
      headers: expect.objectContaining({ Authorization: "Bearer person" }),
      body: JSON.stringify({
        scope: { orgId: "org-1", timeRange: { relative: { last: "2592000s" } } },
        limit: 50,
      }),
    }),
  );
});

it("rejects missing scope and malformed data, and accepts omitted defaults", async () => {
  await expect(listOrganizationPromotions(null, signal())).rejects.toThrow();
  expect(request).not.toHaveBeenCalled();
  request.mockResolvedValueOnce(response({}));
  expect(await listOrganizationPromotions(org, signal())).toEqual({
    promotions: [],
    truncated: false,
  });
  for (const body of [
    { releases: null },
    { truncated: "true" },
    { releases: Array(51).fill(row) },
    ...[
      { promotedAt: "2026-02-30T00:00:00Z" },
      { targets: null },
      { kind: "other" },
      { environmentId: "" },
    ].map((patch) => ({ releases: [{ ...row, ...patch }] })),
  ]) {
    request.mockResolvedValueOnce(response(body));
    await expect(listOrganizationPromotions(org, signal())).rejects.toThrow();
  }
});
