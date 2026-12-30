import { beforeEach, expect, it, jest } from "@jest/globals";
import {
  defaultOrganization,
  listMyOrganizations,
  movedOrganization,
} from "../src/lib/organizations";
import { getSessionToken } from "../src/lib/auth/session-token";
import { fetch } from "expo/fetch";

jest.mock("expo/fetch", () => ({ fetch: jest.fn() }));
jest.mock("../src/lib/auth/session-token", () => ({
  getSessionToken: jest.fn(),
  getIdentityEpoch: jest.fn(() => 1),
}));
const request = jest.mocked(fetch);
const token = jest.mocked(getSessionToken);

beforeEach(() => {
  request.mockReset();
  token.mockReturnValue("person-token");
});

it("reads the first-party memberships and uses only a valid default", async () => {
  request.mockResolvedValue({
    ok: true,
    redirected: false,
    json: async () => ({
      organizations: [
        { id: "a", name: "Acme" },
        { id: "b", name: "Beta", isDefault: true },
      ],
      defaultOrgId: "b",
    }),
  } as unknown as Awaited<ReturnType<typeof fetch>>);
  const result = await listMyOrganizations(new AbortController().signal);
  expect(request).toHaveBeenCalledWith(
    "https://admin.reliantapi.com/controlplane.v1.OrganizationService/ListMyOrganizations",
    expect.objectContaining({
      redirect: "error",
      credentials: "omit",
      headers: expect.objectContaining({ Authorization: "Bearer person-token" }),
    }),
  );
  expect(defaultOrganization(result)).toBe("b");
  expect(
    defaultOrganization({
      ...result,
      defaultOrgId: "unknown",
      organizations: [{ id: "a", name: "Acme", isDefault: false }],
    }),
  ).toBeUndefined();
});

it("bounds a membership response whose body never resolves", async () => {
  jest.useFakeTimers();
  try {
    request.mockResolvedValueOnce({
      ok: true,
      redirected: false,
      json: () => new Promise(() => {}),
    } as unknown as Awaited<ReturnType<typeof fetch>>);
    const result = listMyOrganizations(new AbortController().signal);
    const rejected = expect(result).rejects.toThrow("interrupted");
    await jest.advanceTimersByTimeAsync(10_000);
    await rejected;
  } finally {
    jest.useRealTimers();
  }
});

it("does not use malformed or redirected membership responses", async () => {
  request.mockResolvedValueOnce({ ok: true, redirected: true } as unknown as Awaited<
    ReturnType<typeof fetch>
  >);
  await expect(listMyOrganizations(new AbortController().signal)).rejects.toThrow();
  request.mockResolvedValueOnce({
    ok: true,
    redirected: false,
    json: async () => ({ organizations: [{ id: 1 }] }),
  } as unknown as Awaited<ReturnType<typeof fetch>>);
  await expect(listMyOrganizations(new AbortController().signal)).rejects.toThrow();
});

it("offers the moved notice only to the owner and a member of the destination", () => {
  const orgs = [{ id: "b", name: "Beta", isDefault: false }];
  expect(movedOrganization(orgs, "a", { userId: "me", orgId: "b" }, "me")).toEqual(orgs[0]);
  expect(movedOrganization(orgs, "a", { userId: "other", orgId: "b" }, "me")).toBeUndefined();
  expect(movedOrganization([], "a", { userId: "me", orgId: "b" }, "me")).toBeUndefined();
  expect(movedOrganization(orgs, "b", { userId: "me", orgId: "b" }, "me")).toBeUndefined();
});
