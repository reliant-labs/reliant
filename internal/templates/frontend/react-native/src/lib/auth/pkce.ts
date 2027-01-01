// Scaffolded by forge. Yours to own — forge will not overwrite this file.
//
// PKCE (RFC 7636, S256) and the sign-in `state`, from expo-crypto's secure
// random bytes. Kept apart from handoff.ts so the protocol can be tested with
// Node's crypto in Jest, where expo-crypto is a native stub.
import * as Crypto from "expo-crypto";

import type { Pkce } from "./handoff";

const B64URL = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_";

export function base64url(bytes: Uint8Array): string {
  let out = "";
  for (let i = 0; i < bytes.length; i += 3) {
    const n = (bytes[i] << 16) | ((bytes[i + 1] ?? 0) << 8) | (bytes[i + 2] ?? 0);
    out += B64URL[(n >> 18) & 63] + B64URL[(n >> 12) & 63];
    if (i + 1 < bytes.length) out += B64URL[(n >> 6) & 63];
    if (i + 2 < bytes.length) out += B64URL[n & 63];
  }
  return out;
}

/** A 43-character verifier (32 random bytes) and its S256 challenge. */
export async function newPkce(): Promise<Pkce> {
  const verifier = base64url(Crypto.getRandomBytes(32));
  const digest = await Crypto.digestStringAsync(Crypto.CryptoDigestAlgorithm.SHA256, verifier, {
    encoding: Crypto.CryptoEncoding.BASE64,
  });
  // The digest is standard base64; the challenge is the unpadded URL alphabet.
  const challenge = digest.replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  return { verifier, challenge };
}

export async function newState(): Promise<string> {
  return base64url(Crypto.getRandomBytes(16));
}
