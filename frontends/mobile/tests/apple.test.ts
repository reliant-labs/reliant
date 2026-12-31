import { beforeEach, expect, it, jest } from "@jest/globals";
import { signInAsync } from "expo-apple-authentication";
import { CryptoDigestAlgorithm, CryptoEncoding, digestStringAsync } from "expo-crypto";
import { appleCredential } from "../src/lib/auth/apple";

jest.mock("expo-apple-authentication", () => ({
  AppleAuthenticationScope: { FULL_NAME: 0, EMAIL: 1 },
  signInAsync: jest.fn(),
}));
jest.mock("expo-crypto", () => {
  // eslint-disable-next-line @typescript-eslint/no-require-imports -- mock factories cannot reference imports
  const crypto = require("node:crypto");
  return {
    CryptoDigestAlgorithm: { SHA256: "sha256" },
    CryptoEncoding: { HEX: "hex" },
    getRandomBytes: (size: number) => new Uint8Array(crypto.randomBytes(size)),
    digestStringAsync: async (algorithm: string, data: string, options: { encoding: string }) =>
      crypto.createHash(algorithm).update(data).digest(options.encoding),
  };
});

const signIn = jest.mocked(signInAsync);
const credential = (identityToken: string | null) =>
  ({ identityToken }) as Awaited<ReturnType<typeof signInAsync>>;

beforeEach(() => {
  signIn.mockReset();
});

it("gives Apple the hashed nonce, keeps the raw one, and asks only for the email", async () => {
  signIn.mockResolvedValue(credential("apple-jwt"));
  const first = await appleCredential();
  const second = await appleCredential();
  expect(first.identityToken).toBe("apple-jwt");
  expect(first.nonce).toHaveLength(43);
  expect(second.nonce).not.toBe(first.nonce);
  expect(signIn.mock.calls[0][0]).toEqual({
    requestedScopes: [1],
    nonce: await digestStringAsync(CryptoDigestAlgorithm.SHA256, first.nonce, {
      encoding: CryptoEncoding.HEX,
    }),
  });
  expect(signIn.mock.calls[0][0]?.nonce).toMatch(/^[0-9a-f]{64}$/);
});

it("separates a cancelled sheet from a failure", async () => {
  signIn.mockRejectedValueOnce(Object.assign(new Error("x"), { code: "ERR_REQUEST_CANCELED" }));
  await expect(appleCredential()).rejects.toMatchObject({ code: "cancelled" });
  signIn.mockRejectedValueOnce(Object.assign(new Error("x"), { code: "ERR_REQUEST_UNKNOWN" }));
  await expect(appleCredential()).rejects.toMatchObject({ code: "unavailable" });
  signIn.mockResolvedValueOnce(credential(null));
  await expect(appleCredential()).rejects.toMatchObject({ code: "invalid" });
});
