// The native Sign in with Apple binding (./person takes it as
// `appleCredential`, so the token exchange runs in Jest without a device).
import * as AppleAuthentication from "expo-apple-authentication";
import * as Crypto from "expo-crypto";

import { HandoffError } from "./handoff";
import { base64url } from "./pkce";

export interface AppleCredential {
  identityToken: string;
  /** The raw nonce; Apple only ever sees its SHA-256. */
  nonce: string;
}

export async function appleCredential(): Promise<AppleCredential> {
  const nonce = base64url(Crypto.getRandomBytes(32));
  // Supabase compares the token's nonce with the hex SHA-256 of the raw one.
  const hashed = await Crypto.digestStringAsync(Crypto.CryptoDigestAlgorithm.SHA256, nonce, {
    encoding: Crypto.CryptoEncoding.HEX,
  });
  let identityToken: string | null;
  try {
    ({ identityToken } = await AppleAuthentication.signInAsync({
      requestedScopes: [AppleAuthentication.AppleAuthenticationScope.EMAIL],
      nonce: hashed,
    }));
  } catch (err) {
    if ((err as { code?: unknown } | null)?.code === "ERR_REQUEST_CANCELED")
      throw new HandoffError("cancelled", "Sign-in was cancelled.");
    throw new HandoffError(
      "unavailable",
      "Couldn’t sign in with Apple. Try again, or use another method.",
    );
  }
  if (!identityToken)
    throw new HandoffError("invalid", "Apple didn’t return a sign-in token. Try again.");
  return { identityToken, nonce };
}
