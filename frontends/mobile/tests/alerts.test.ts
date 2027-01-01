import { expect, it, jest } from "@jest/globals";
import { fetch } from "expo/fetch";
import { listAlerts, alertsBrowserUrl } from "../src/lib/alerts";
import { AlertingService } from "../src/gen-controlplane/services/alerting/v1/alerting_pb";
import { getIdentityEpoch, getSessionToken } from "../src/lib/auth/session-token";
import { emitAuthExpired } from "../src/lib/events";

jest.mock("expo/fetch", () => ({ fetch: jest.fn() }));
jest.mock("../src/lib/auth/session-token", () => ({
  getSessionToken: jest.fn(),
  getIdentityEpoch: jest.fn(),
}));
jest.mock("../src/lib/events", () => ({ emitAuthExpired: jest.fn() }));
const request = jest.mocked(fetch);
const epoch = jest.mocked(getIdentityEpoch);
const token = jest.mocked(getSessionToken);
const signal = () => new AbortController().signal;
const success = (body: unknown) => ({ ok: true, json: async () => body }) as never;
const failure = (status: number, code = "", reason = "") =>
  ({ ok: false, status, headers: { get: () => reason }, json: async () => ({ code }) }) as never;

it("sends only an org-scoped fixed-origin read and validates responses", async () => {
  expect(Object.keys(AlertingService.method)).toEqual(["listAlerts"]);
  token.mockReturnValue("person");
  epoch.mockReturnValue(1);
  request.mockResolvedValueOnce(
    success({
      alerts: [
        { rule: "CPU", fingerprint: "fp", state: "pending", lastValue: 0 },
        { rule: "Memory", fingerprint: "fp2", state: "firing", envId: "env" },
      ],
    }),
  );
  expect(await listAlerts("org-a", signal())).toEqual([
    { rule: "CPU", fingerprint: "fp", state: "pending", envId: "" },
    { rule: "Memory", fingerprint: "fp2", state: "firing", envId: "env" },
  ]);
  expect(request).toHaveBeenLastCalledWith(
    "https://admin.reliantapi.com/controlplane.v1.AlertingService/ListAlerts",
    expect.objectContaining({
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "Connect-Protocol-Version": "1",
        Authorization: "Bearer person",
      },
      body: '{"orgId":"org-a"}',
      credentials: "omit",
      redirect: "error",
    }),
  );
  request.mockResolvedValueOnce(success({}));
  expect(await listAlerts("org-a", signal())).toEqual([]);
  for (const body of [
    { alerts: null },
    { alerts: [{}] },
    { alerts: [{ rule: "x", fingerprint: "f", state: "resolved" }] },
  ]) {
    request.mockResolvedValueOnce(success(body));
    await expect(listAlerts("org-a", signal())).rejects.toThrow("Invalid alert");
  }
  await expect(listAlerts("", signal())).rejects.toThrow();
});

it("distinguishes denial, configuration, unavailable, and stale identity", async () => {
  token.mockReturnValue("person");
  epoch.mockReturnValue(1);
  for (const [response, kind] of [
    [failure(403, "", "observability_not_configured"), "denied"],
    [failure(500, "permission_denied"), "denied"],
    [failure(503, "unavailable", "observability_not_configured"), "not-configured"],
    [failure(503), "unavailable"],
    [failure(429), "unavailable"],
  ] as const) {
    request.mockResolvedValueOnce(response);
    await expect(listAlerts("org-a", signal())).rejects.toMatchObject({ kind });
  }
  jest.mocked(emitAuthExpired).mockClear();
  request.mockResolvedValueOnce(failure(401));
  await expect(listAlerts("org-a", signal())).rejects.toMatchObject({ kind: "unauthenticated" });
  expect(emitAuthExpired).toHaveBeenCalledTimes(1);
  jest.mocked(emitAuthExpired).mockClear();
  epoch.mockReset().mockReturnValueOnce(1).mockReturnValue(2);
  request.mockResolvedValueOnce(failure(401));
  await expect(listAlerts("org-a", signal())).rejects.toThrow("Session changed");
  expect(emitAuthExpired).not.toHaveBeenCalled();
  epoch.mockReset().mockReturnValueOnce(1).mockReturnValue(2);
  request.mockResolvedValueOnce(success({}));
  await expect(listAlerts("org-a", signal())).rejects.toThrow("Session changed");
  epoch.mockReset().mockReturnValueOnce(1).mockReturnValue(2);
  request.mockRejectedValueOnce(new Error("offline"));
  await expect(listAlerts("org-a", signal())).rejects.toMatchObject({ kind: "session-changed" });
  token.mockReturnValue(null);
  await expect(listAlerts("org-a", signal())).rejects.toMatchObject({ kind: "unauthenticated" });
});

it("bounds body consumption and only builds safe canonical browser links", async () => {
  token.mockReturnValue("person");
  epoch.mockReturnValue(1);
  jest.useFakeTimers();
  request.mockResolvedValueOnce({ ok: true, json: () => new Promise(() => {}) } as never);
  try {
    const assertion = expect(listAlerts("org-a", signal())).rejects.toThrow("interrupted");
    await jest.advanceTimersByTimeAsync(10_000);
    await assertion;
  } finally {
    jest.useRealTimers();
  }
  expect(alertsBrowserUrl({ id: "org-a", name: "", slug: "acme", isDefault: false })).toBe(
    "https://app.reliantlabs.io/o/org-a/observability/alerts",
  );
  expect(alertsBrowserUrl({ id: "../evil", name: "", isDefault: false })).toBeUndefined();
});
