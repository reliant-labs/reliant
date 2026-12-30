import { expect, it, jest } from "@jest/globals";
import { fetch } from "expo/fetch";
import { getIdentityEpoch, getSessionToken } from "../src/lib/auth/session-token";
import { emitAuthExpired } from "../src/lib/events";
import { listMachineOrganizations } from "../src/lib/control-plane-read";

jest.mock("expo/fetch", () => ({ fetch: jest.fn() }));
jest.mock("../src/lib/auth/session-token", () => ({
  getSessionToken: jest.fn(),
  getIdentityEpoch: jest.fn(),
}));
jest.mock("../src/lib/events", () => ({ emitAuthExpired: jest.fn() }));
const request = jest.mocked(fetch);
const epoch = jest.mocked(getIdentityEpoch);
const token = jest.mocked(getSessionToken);

it("reads all organizations with a person bearer and validates machine rows", async () => {
  token.mockReturnValue("token");
  epoch.mockReturnValue(1);
  request.mockResolvedValueOnce({
    ok: true,
    redirected: false,
    json: async () => ({ daemons: [{ id: "a", orgId: "org" }, { id: "b" }] }),
  } as never);
  expect(await listMachineOrganizations(new AbortController().signal)).toEqual(
    new Map([
      ["a", "org"],
      ["b", ""],
    ]),
  );
  expect(request).toHaveBeenCalledWith(
    "https://admin.reliantapi.com/controlplane.v1.DaemonService/ListDaemons",
    expect.objectContaining({
      body: "{}",
      redirect: "error",
      credentials: "omit",
      headers: expect.objectContaining({ Authorization: "Bearer token" }),
    }),
  );
  request.mockResolvedValueOnce({
    ok: true,
    json: async () => ({ daemons: [{ id: 1 }] }),
  } as never);
  await expect(listMachineOrganizations(new AbortController().signal)).rejects.toThrow(
    "Invalid machine",
  );
});

it("drops stale session bodies and never expires a newer session on stale 401", async () => {
  token.mockReturnValue("token");
  epoch.mockReset().mockReturnValueOnce(1).mockReturnValue(2);
  request.mockResolvedValueOnce({ ok: true, json: async () => ({ daemons: [] }) } as never);
  await expect(listMachineOrganizations(new AbortController().signal)).rejects.toThrow(
    "Session changed",
  );
  jest.mocked(emitAuthExpired).mockClear();
  epoch.mockReset().mockReturnValueOnce(1).mockReturnValue(2);
  request.mockResolvedValueOnce({ ok: false, status: 401 } as never);
  await expect(listMachineOrganizations(new AbortController().signal)).rejects.toThrow();
  expect(emitAuthExpired).not.toHaveBeenCalled();
});

it("aborts during response body consumption", async () => {
  token.mockReturnValue("token");
  epoch.mockReturnValue(1);
  request.mockResolvedValueOnce({ ok: true, json: () => new Promise(() => {}) } as never);
  const controller = new AbortController();
  const result = listMachineOrganizations(controller.signal);
  controller.abort();
  await expect(result).rejects.toThrow("interrupted");
});
