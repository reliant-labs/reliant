import { Code } from "@connectrpc/connect";
import { describe, expect, it, jest } from "@jest/globals";

import {
  CLOUD_ISSUER,
  MOBILE_REDIRECT,
  MOBILE_SCOPE,
  fetchCloudIdentity,
  revokeCloudSession,
  signInWithCloud,
} from "../src/lib/auth/cloud";
import { connectClient, createTransport, setAuthTokenGetter } from "../src/lib/connect";
import { ChatService } from "../src/gen/reliant/v1/chat_pb";

type TestFetch = (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>;

const TOKEN = `rlat_${"x".repeat(32)}`;
const NOW = Date.UTC(2026, 11, 28);
const redirect = `${MOBILE_REDIRECT}?code=one-time&state=pending`;
const grant = {
  access_token: TOKEN,
  token_type: "Bearer",
  expires_in: 86_400,
  scope: MOBILE_SCOPE,
  org_id: "org-a",
};
const session = {
  session: TOKEN,
  expiresAt: new Date(NOW + 86_400_000).toISOString(),
  orgId: "org-a",
};
const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json" },
  });

function flow(url = redirect, body: unknown = grant, type = "success") {
  const fetch = jest.fn<TestFetch>().mockResolvedValue(json(body));
  const openAuthSession = jest.fn(async (_url: string, _redirect: string) => ({ type, url }));
  return {
    openAuthSession,
    fetch,
    newPkce: async () => ({ verifier: "private-verifier", challenge: "s256" }),
    newState: async () => "pending",
    now: () => NOW,
  };
}

it("starts one first-party OAuth request and only sends the verifier to the pinned token endpoint", async () => {
  const deps = flow();
  await expect(signInWithCloud(deps)).resolves.toEqual(session);
  const [auth, callback] = deps.openAuthSession.mock.calls[0];
  expect(callback).toBe(MOBILE_REDIRECT);
  const url = new URL(auth);
  expect(`${url.origin}${url.pathname}`).toBe(`${CLOUD_ISSUER}/oauth/authorize`);
  expect(Object.fromEntries(url.searchParams)).toEqual({
    client_id: "reliant-mobile",
    redirect_uri: MOBILE_REDIRECT,
    response_type: "code",
    code_challenge_method: "S256",
    code_challenge: "s256",
    state: "pending",
    scope: MOBILE_SCOPE,
  });
  const [target, init] = deps.fetch.mock.calls[0];
  expect(target).toBe(`${CLOUD_ISSUER}/oauth/token`);
  expect(init).toMatchObject({ credentials: "omit", redirect: "error", method: "POST" });
  expect(Object.fromEntries(new URLSearchParams(init?.body as string))).toEqual({
    client_id: "reliant-mobile",
    redirect_uri: MOBILE_REDIRECT,
    grant_type: "authorization_code",
    code: "one-time",
    code_verifier: "private-verifier",
  });
});

it.each([
  [`${MOBILE_REDIRECT}/extra?code=c&state=pending`, "state_mismatch"],
  [`${MOBILE_REDIRECT}?code=c&state=other`, "state_mismatch"],
  [`${redirect}&s%74ate=pending`, "state_mismatch"],
  [`${redirect}#fragment`, "state_mismatch"],
  [`${MOBILE_REDIRECT}?error=access_denied&state=other`, "state_mismatch"],
  [`${MOBILE_REDIRECT}?error=access_denied&state=pending`, "denied"],
])("does not exchange callback %s (%s)", async (url, code) => {
  const deps = flow(url);
  await expect(signInWithCloud(deps)).rejects.toMatchObject({ code });
  expect(deps.fetch).not.toHaveBeenCalled();
});

it("treats browser cancellation as a no-op", async () => {
  const deps = flow(redirect, grant, "cancel");
  await expect(signInWithCloud(deps)).rejects.toMatchObject({ code: "cancelled" });
  expect(deps.fetch).not.toHaveBeenCalled();
});

describe("credential boundaries", () => {
  it.each([
    { access_token: "fs_local" },
    { scope: "reliant:api" },
    { all_scopes: true },
    { expires_in: 86_401 },
    { expires_in: 0 },
    { org_id: "" },
  ])("rejects replies outside the preview grant: %o", async (change) => {
    await expect(signInWithCloud(flow(redirect, { ...grant, ...change }))).rejects.toMatchObject({
      code: "invalid",
    });
  });

  it("uses the authority for identity, distinguishes offline from revoked, and signs out without cookies", async () => {
    const fetch = jest
      .fn<TestFetch>()
      .mockResolvedValueOnce(json({ subject: "owner", org_id: "org-a" }))
      .mockResolvedValueOnce(json({ subject: "owner", org_id: "org-b" }))
      .mockResolvedValueOnce(json({}, 503))
      .mockResolvedValueOnce(json({}, 401))
      .mockResolvedValueOnce(new Response(null, { status: 204 }));
    const who = () => fetchCloudIdentity(session, fetch, () => NOW);
    await expect(who()).resolves.toMatchObject({
      authenticated: true,
      subject: "owner",
      orgId: "org-a",
      readOnly: true,
    });
    await expect(who()).resolves.toBeNull();
    await expect(who()).resolves.toBeUndefined();
    await expect(who()).resolves.toBeNull();
    await revokeCloudSession(TOKEN, fetch);
    expect(fetch).toHaveBeenLastCalledWith(
      `${CLOUD_ISSUER}/oauth/mobile/revoke`,
      expect.objectContaining({
        method: "POST",
        credentials: "omit",
        redirect: "error",
        headers: { Authorization: `Bearer ${TOKEN}` },
      }),
    );
    await expect(
      fetchCloudIdentity(session, fetch, () => Date.parse(session.expiresAt)),
    ).resolves.toBeNull();
    expect(fetch).toHaveBeenCalledTimes(5);
  });
});

it("can make a real Connect read with the redeemed bearer against a mock API", async () => {
  const deps = flow();
  const result = await signInWithCloud(deps);
  const api = jest.fn<TestFetch>(async (input, init) => {
    expect(new Headers(init?.headers).get("Authorization")).toBe(`Bearer ${TOKEN}`);
    if (String(input).endsWith("/ListChats")) return json({ chats: [{ id: "existing" }] });
    return json({ code: "permission_denied", message: "read-only" }, 403);
  });
  setAuthTokenGetter(async () => result.session);
  try {
    const client = connectClient(ChatService, createTransport(api));
    await expect(client.listChats({ limit: 2 })).resolves.toMatchObject({
      chats: [{ id: "existing" }],
    });
    await expect(client.startChat({})).rejects.toMatchObject({ code: Code.PermissionDenied });
  } finally {
    setAuthTokenGetter(async () => null);
  }
});
