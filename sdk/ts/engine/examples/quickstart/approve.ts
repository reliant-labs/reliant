import { Engine } from "@reliantlabs/engine";

const app = new Engine({ apiKey: process.env.RELIANT_ENGINE_KEY });

// On your backend, from the route your UI calls when the signed-in user
// clicks "Send" on the drafted reply. Your app key cannot decide: an
// automated credential never approves its own run. So act as the user, with
// a session token that can read their runs and decide their approvals.
export async function approveReply(userId: string, runId: string): Promise<void> {
  const { token } = await app.endUsers.createSessionToken(userId, {
    scopes: ["runs:read", "approvals:decide"],
    ttlMs: 60_000,
  });
  const engine = new Engine({ sessionToken: token });

  const { items } = await engine.approvals.listPending({ runId });
  for (const item of items) {
    if (item.type !== "approval") continue;
    // Safe to retry: deciding again the same way changes nothing.
    const { decision } = await engine.approvals.decide(item.id, {
      decision: "approve",
      comment: "Reviewed in the support inbox",
    });
    console.log(`${decision}: ${item.title}`);
  }
}
