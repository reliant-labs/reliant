import { beforeEach, expect, it, jest } from "@jest/globals";
import { fetch } from "expo/fetch";
import { getIdentityEpoch, getSessionToken } from "../src/lib/auth/session-token";
import { emitAuthExpired } from "../src/lib/events";
import { listOrganizationIssues } from "../src/lib/issues";

jest.mock("expo/fetch", () => ({ fetch: jest.fn() }));
jest.mock("../src/lib/auth/session-token", () => ({
  getSessionToken: jest.fn(),
  getIdentityEpoch: jest.fn(),
}));
jest.mock("../src/lib/events", () => ({ emitAuthExpired: jest.fn() }));
const request = jest.mocked(fetch);
const epoch = jest.mocked(getIdentityEpoch);
const token = jest.mocked(getSessionToken);
const org = { id: "org-1", name: "Org", isDefault: false };
const signal = () => new AbortController().signal;
const row = {
  id: "i",
  title: "Error",
  status: "ISSUE_STATUS_NEW",
  platform: "ISSUE_PLATFORM_SERVER",
  service: "api",
  envName: "prod",
  lastSeenAt: "2026-12-30T12:00:00Z",
  culprit: "secret",
  events: "999999999999999999",
};
const response = (body: unknown) =>
  ({ ok: true, redirected: false, json: async () => body }) as never;

beforeEach(() => {
  jest.clearAllMocks();
  epoch.mockReset().mockReturnValue(1);
  token.mockReset().mockReturnValue("person");
});

it("sends only the fixed org-wide 24-hour request and projects safe fields", async () => {
  request.mockResolvedValueOnce(response({ issues: [row], nextPageToken: "opaque" }));
  expect(await listOrganizationIssues(org, signal())).toEqual({
    issues: [
      {
        id: "i",
        title: "Error",
        status: "new",
        platform: "server",
        service: "api",
        environment: "prod",
        lastSeenAt: row.lastSeenAt,
      },
    ],
    hasMore: true,
  });
  expect(request).toHaveBeenCalledWith(
    "https://admin.reliantapi.com/controlplane.v1.IssuesService/ListIssues",
    expect.objectContaining({
      method: "POST",
      credentials: "omit",
      redirect: "error",
      headers: expect.objectContaining({
        Authorization: "Bearer person",
        "Connect-Protocol-Version": "1",
      }),
      body: JSON.stringify({
        scope: { orgId: "org-1", timeRange: { relative: { last: "86400s" } } },
        sort: "ISSUE_SORT_LAST_SEEN_DESC",
        pageSize: 50,
      }),
    }),
  );
});

it("tells an organization with nothing deployed apart from a failed read", async () => {
  const refused = (status: number, code: string) =>
    ({ ok: false, status, headers: { get: () => null }, json: async () => ({ code }) }) as never;
  request.mockResolvedValueOnce(refused(400, "failed_precondition"));
  await expect(listOrganizationIssues(org, signal())).rejects.toMatchObject({ kind: "not-set-up" });
  request.mockResolvedValueOnce(refused(503, "unavailable"));
  await expect(listOrganizationIssues(org, signal())).rejects.toMatchObject({
    kind: "unavailable",
  });
});

it("does not read without an explicitly selected organization", async () => {
  await expect(listOrganizationIssues(null, signal())).rejects.toThrow("Organization not ready");
  await expect(listOrganizationIssues({ ...org, id: " " }, signal())).rejects.toThrow(
    "Organization not ready",
  );
  expect(request).not.toHaveBeenCalled();
});

it("accepts empty proto JSON and numeric enums, but rejects malformed data", async () => {
  request.mockResolvedValueOnce(response({}));
  expect(await listOrganizationIssues(org, signal())).toEqual({ issues: [], hasMore: false });
  request.mockResolvedValueOnce(response({ issues: [{ ...row, status: 4, platform: 1 }] }));
  expect((await listOrganizationIssues(org, signal())).issues[0]).toMatchObject({
    status: "regressed",
    platform: "browser",
  });
  for (const body of [
    null,
    { issues: null },
    { nextPageToken: 1 },
    { issues: Array(51).fill(row) },
    ...[
      { id: "" },
      { title: null },
      { status: 0 },
      { platform: "other" },
      { lastSeenAt: "yesterday" },
      { envName: 4 },
    ].map((patch) => ({ issues: [{ ...row, ...patch }] })),
  ]) {
    request.mockResolvedValueOnce(response(body));
    await expect(listOrganizationIssues(org, signal())).rejects.toThrow();
  }
});

it("distinguishes denial, current and stale sessions, and unavailable", async () => {
  request.mockResolvedValueOnce({ ok: false, status: 403 } as never);
  await expect(listOrganizationIssues(org, signal())).rejects.toMatchObject({ kind: "denied" });
  request.mockResolvedValueOnce({ ok: false, status: 401 } as never);
  await expect(listOrganizationIssues(org, signal())).rejects.toMatchObject({
    kind: "unauthenticated",
  });
  expect(emitAuthExpired).toHaveBeenCalledTimes(1);
  jest.mocked(emitAuthExpired).mockClear();
  epoch.mockReset().mockReturnValueOnce(1).mockReturnValue(2);
  request.mockResolvedValueOnce({ ok: false, status: 401 } as never);
  await expect(listOrganizationIssues(org, signal())).rejects.toMatchObject({
    kind: "session-changed",
  });
  expect(emitAuthExpired).not.toHaveBeenCalled();
  epoch.mockReturnValue(1);
  request.mockResolvedValueOnce({
    ok: false,
    status: 503,
    json: async () => ({ code: "unavailable" }),
  } as never);
  await expect(listOrganizationIssues(org, signal())).rejects.toMatchObject({
    kind: "unavailable",
  });
});

it("rejects a response body after the identity changes", async () => {
  let finish!: (value: unknown) => void;
  request.mockResolvedValueOnce({
    ok: true,
    json: () =>
      new Promise((resolve) => {
        finish = resolve;
      }),
  } as never);
  const result = listOrganizationIssues(org, signal());
  await Promise.resolve();
  epoch.mockReturnValue(2);
  finish({ issues: [row] });
  await expect(result).rejects.toMatchObject({ kind: "session-changed" });
});

it("interrupts body reads on deadline and discards late completion", async () => {
  jest.useFakeTimers();
  try {
    let finish!: (value: unknown) => void;
    request.mockResolvedValueOnce({
      ok: true,
      json: () =>
        new Promise((resolve) => {
          finish = resolve;
        }),
    } as never);
    const result = listOrganizationIssues(org, signal());
    await Promise.resolve();
    jest.advanceTimersByTime(10_000);
    await expect(result).rejects.toThrow("interrupted");
    finish({ issues: [row] });
  } finally {
    jest.useRealTimers();
  }
});
