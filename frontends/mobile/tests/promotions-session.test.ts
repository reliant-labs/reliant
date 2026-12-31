import { beforeEach, expect, it, jest } from "@jest/globals";
import { fetch } from "expo/fetch";
import { getIdentityEpoch, getSessionToken } from "../src/lib/auth/session-token";
import { emitAuthExpired } from "../src/lib/events";
import { listOrganizationPromotions } from "../src/lib/promotions";

jest.mock("expo/fetch", () => ({ fetch: jest.fn() }));
jest.mock("../src/lib/auth/session-token", () => ({
  getSessionToken: jest.fn(),
  getIdentityEpoch: jest.fn(),
}));
jest.mock("../src/lib/events", () => ({ emitAuthExpired: jest.fn() }));
const request = jest.mocked(fetch);
const epoch = jest.mocked(getIdentityEpoch);
const org = { id: "a", name: "A", isDefault: false };
beforeEach(() => {
  jest.clearAllMocks();
  epoch.mockReset().mockReturnValue(1);
  jest.mocked(getSessionToken).mockReturnValue("person");
});

it("does not expire a new session on a stale 401 or accept stale success", async () => {
  epoch.mockReturnValueOnce(1).mockReturnValue(2);
  request.mockResolvedValueOnce({ ok: false, status: 401 } as never);
  await expect(listOrganizationPromotions(org, new AbortController().signal)).rejects.toMatchObject(
    { kind: "session-changed" },
  );
  expect(emitAuthExpired).not.toHaveBeenCalled();
  epoch.mockReturnValue(1);
  let finish!: (value: unknown) => void;
  request.mockResolvedValueOnce({
    ok: true,
    json: () =>
      new Promise((resolve) => {
        finish = resolve;
      }),
  } as never);
  const result = listOrganizationPromotions(org, new AbortController().signal);
  await Promise.resolve();
  epoch.mockReturnValue(2);
  finish({ releases: [] });
  await expect(result).rejects.toMatchObject({ kind: "session-changed" });
});

it("interrupts a slow response body", async () => {
  jest.useFakeTimers();
  try {
    request.mockResolvedValueOnce({ ok: true, json: () => new Promise(() => {}) } as never);
    const result = listOrganizationPromotions(org, new AbortController().signal);
    await Promise.resolve();
    jest.advanceTimersByTime(10000);
    await expect(result).rejects.toThrow("interrupted");
  } finally {
    jest.useRealTimers();
  }
});
