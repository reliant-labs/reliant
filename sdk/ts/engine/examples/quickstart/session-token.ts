import { Engine } from "@reliantlabs/engine";

const engine = new Engine({ apiKey: process.env.RELIANT_ENGINE_KEY });

// On your backend, from a route behind your own sign-in, once it has told you
// who the user is: a token that lets their browser read their own runs for
// 15 minutes, and nothing else.
export async function sessionTokenFor(userId: string): Promise<string> {
  const { token } = await engine.endUsers.createSessionToken(userId, {
    scopes: ["runs:read"],
    ttlMs: 15 * 60_000,
  });
  return token;
}
