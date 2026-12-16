// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import {
  signWebhook,
  verifyWebhook,
  verifyWebhookSignature,
  WebhookVerificationError,
  type WebhookVerificationReason,
} from "./webhooks.js";

// The Standard Webhooks reference library's published test vector, the same
// one internal/webhookout/signing/signing_test.go pins for the server's half
// (reliant#4134).
const VECTOR = {
  secret: "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw",
  msgId: "msg_p5jXN8AQM9LWM0D4loKWxJek",
  timestamp: 1614265330,
  payload: `{"test": 2432232314}`,
  signature: "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE=",
};
const AT_VECTOR = () => new Date(VECTOR.timestamp * 1000);

function vectorHeaders(signature = VECTOR.signature): Record<string, string> {
  return {
    "webhook-id": VECTOR.msgId,
    "webhook-timestamp": String(VECTOR.timestamp),
    "webhook-signature": signature,
  };
}

async function reason(p: Promise<unknown>): Promise<WebhookVerificationReason | undefined> {
  const err = await p.then(
    () => undefined,
    (e: unknown) => e,
  );
  expect(err).toBeInstanceOf(WebhookVerificationError);
  return (err as WebhookVerificationError).reason;
}

describe("verifyWebhookSignature", () => {
  it("accepts the spec's vector", async () => {
    const got = await verifyWebhookSignature(VECTOR.payload, vectorHeaders(), VECTOR.secret, { now: AT_VECTOR });
    expect(got).toEqual({ webhookId: VECTOR.msgId, signedAt: AT_VECTOR() });
  });

  it("falls back to node:crypto where there is no global WebCrypto (Node 18)", async () => {
    vi.stubGlobal("crypto", undefined);
    try {
      expect((globalThis as { crypto?: unknown }).crypto).toBeUndefined();
      await verifyWebhookSignature(VECTOR.payload, vectorHeaders(), VECTOR.secret, { now: AT_VECTOR });
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("signs the spec's vector exactly", async () => {
    const headers = await signWebhook(VECTOR.payload, VECTOR.secret, {
      webhookId: VECTOR.msgId,
      timestamp: AT_VECTOR(),
    });
    expect(headers).toEqual(vectorHeaders());
  });

  it("accepts the secret without its whsec_ prefix, the body as bytes, and fetch Headers", async () => {
    const body = new TextEncoder().encode(VECTOR.payload);
    await verifyWebhookSignature(body, new Headers(vectorHeaders()), VECTOR.secret.slice(6), { now: AT_VECTOR });
    await verifyWebhookSignature(body.buffer as ArrayBuffer, vectorHeaders(), VECTOR.secret, { now: AT_VECTOR });
  });

  it("reads Node's header record whatever its case", async () => {
    const h = vectorHeaders();
    const upper = Object.fromEntries(Object.entries(h).map(([k, v]) => [k.toUpperCase(), v]));
    await verifyWebhookSignature(VECTOR.payload, upper, VECTOR.secret, { now: AT_VECTOR });
  });

  it("verifies during a rotation: either secret, and either of two signatures", async () => {
    const next = "whsec_" + btoa("a-second-secret-of-32-bytes-long");
    const both = await signWebhook(VECTOR.payload, [next, VECTOR.secret], {
      webhookId: VECTOR.msgId,
      timestamp: AT_VECTOR(),
    });
    expect(both["webhook-signature"]).toMatch(/^v1,\S+ v1,\S+$/);
    expect(both["webhook-signature"].split(" ")[1]).toBe(VECTOR.signature);
    // A receiver that has the old secret only, the new one only, or both.
    for (const secrets of [[VECTOR.secret], [next], [next, VECTOR.secret]]) {
      await verifyWebhookSignature(VECTOR.payload, both, secrets, { now: AT_VECTOR });
    }
    // A receiver that switched to the new secret, for a delivery signed with the old one only.
    expect(await reason(verifyWebhookSignature(VECTOR.payload, vectorHeaders(), [next], { now: AT_VECTOR }))).toBe(
      "no_matching_signature",
    );
  });

  it("refuses a tampered body, a tampered id and a foreign secret", async () => {
    const opts = { now: AT_VECTOR };
    expect(await reason(verifyWebhookSignature(VECTOR.payload + " ", vectorHeaders(), VECTOR.secret, opts))).toBe(
      "no_matching_signature",
    );
    const h = { ...vectorHeaders(), "webhook-id": "msg_other" };
    expect(await reason(verifyWebhookSignature(VECTOR.payload, h, VECTOR.secret, opts))).toBe("no_matching_signature");
    const foreign = "whsec_" + btoa("someone-elses-secret-32-bytes-ok");
    expect(await reason(verifyWebhookSignature(VECTOR.payload, vectorHeaders(), foreign, opts))).toBe(
      "no_matching_signature",
    );
  });

  it("ignores signatures of other versions", async () => {
    const sig = VECTOR.signature.replace("v1,", "v1a,");
    expect(await reason(verifyWebhookSignature(VECTOR.payload, vectorHeaders(sig), VECTOR.secret, { now: AT_VECTOR }))).toBe(
      "no_matching_signature",
    );
  });

  it("refuses a timestamp outside the tolerance, either way", async () => {
    const late = () => new Date((VECTOR.timestamp + 301) * 1000);
    const early = () => new Date((VECTOR.timestamp - 301) * 1000);
    for (const now of [late, early]) {
      expect(await reason(verifyWebhookSignature(VECTOR.payload, vectorHeaders(), VECTOR.secret, { now }))).toBe(
        "timestamp_out_of_tolerance",
      );
    }
    // Inside it, and with a wider one.
    await verifyWebhookSignature(VECTOR.payload, vectorHeaders(), VECTOR.secret, {
      now: () => new Date((VECTOR.timestamp + 299) * 1000),
    });
    await verifyWebhookSignature(VECTOR.payload, vectorHeaders(), VECTOR.secret, { now: late, toleranceSeconds: 600 });
  });

  it("refuses missing headers, a bad timestamp and a bad secret", async () => {
    const opts = { now: AT_VECTOR };
    const { "webhook-signature": _sig, ...noSig } = vectorHeaders();
    void _sig;
    expect(await reason(verifyWebhookSignature(VECTOR.payload, noSig, VECTOR.secret, opts))).toBe("missing_headers");
    const badTs = { ...vectorHeaders(), "webhook-timestamp": "yesterday" };
    expect(await reason(verifyWebhookSignature(VECTOR.payload, badTs, VECTOR.secret, opts))).toBe("invalid_timestamp");
    expect(await reason(verifyWebhookSignature(VECTOR.payload, vectorHeaders(), "whsec_not base64!", opts))).toBe(
      "invalid_secret",
    );
    expect(await reason(verifyWebhookSignature(VECTOR.payload, vectorHeaders(), [], opts))).toBe("invalid_secret");
  });
});

describe("verifyWebhook", () => {
  const secret = VECTOR.secret;
  const body = JSON.stringify({
    type: "run.completed",
    timestamp: "2026-12-01T10:00:00.123456789Z",
    data: {
      run_id: "run_42",
      seq: 6,
      event_version: 1,
      workflow_id: "run_42",
      payload: { workflow_name: "triage", status: "completed", outcome: "success" },
    },
  });

  it("parses a delivery into the run event the stream yields", async () => {
    const now = new Date();
    const headers = await signWebhook(body, secret, { webhookId: "whd-whe_1-run_42-6", timestamp: now });
    const got = await verifyWebhook(body, headers, secret);
    expect(got.webhookId).toBe("whd-whe_1-run_42-6");
    expect(got.signedAt.getTime()).toBe(Math.floor(now.getTime() / 1000) * 1000);
    expect(got.event).toEqual({
      runId: "run_42",
      seq: 6,
      type: "run.completed",
      version: 1,
      workflowId: "run_42",
      payload: { workflow_name: "triage", status: "completed", outcome: "success" },
      occurredAt: new Date("2026-12-01T10:00:00.123Z"),
    });
  });

  it("refuses a verified body that is not an Engine delivery", async () => {
    const headers = await signWebhook(VECTOR.payload, secret, { webhookId: "msg_1" });
    expect(await reason(verifyWebhook(VECTOR.payload, headers, secret))).toBe("invalid_payload");
  });

  it("checks the signature before it reads the body", async () => {
    const headers = await signWebhook(body, secret, { webhookId: "msg_1" });
    expect(await reason(verifyWebhook("not json", headers, secret))).toBe("no_matching_signature");
  });

  it("refuses a parsed object: only the raw body verifies", async () => {
    const headers = await signWebhook(body, secret, { webhookId: "msg_1" });
    await expect(verifyWebhook(JSON.parse(body) as never, headers, secret)).rejects.toThrow(/raw body/);
  });
});
