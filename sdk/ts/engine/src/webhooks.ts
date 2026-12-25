// Verifying the webhooks Engine sends, per the Standard Webhooks
// specification v1 (https://www.standardwebhooks.com): HMAC-SHA256 over
// "<webhook-id>.<webhook-timestamp>.<body>", sent as `webhook-signature:
// v1,<base64> [v1,<base64> ...]`, with secrets serialized "whsec_<base64>".
//
// WebCrypto only, so it runs in Node 18+, the edge runtimes and the browser.
// The server's half is internal/webhookout/signing; both are checked against
// the reference library's published test vector.

import type { RunEvent } from "./events.js";

/** The Standard Webhooks headers. */
export const WEBHOOK_ID_HEADER = "webhook-id";
export const WEBHOOK_TIMESTAMP_HEADER = "webhook-timestamp";
export const WEBHOOK_SIGNATURE_HEADER = "webhook-signature";

const SECRET_PREFIX = "whsec_";
const DEFAULT_TOLERANCE_SECONDS = 5 * 60;

/** Request headers, as a fetch Headers or a Node IncomingHttpHeaders-like record. */
export type WebhookHeaders = Headers | Record<string, string | string[] | undefined>;

/** The raw request body: the bytes as received, never a re-serialized object. */
export type WebhookPayload = string | Uint8Array | ArrayBuffer;

export interface VerifyWebhookOptions {
  /**
   * How far webhook-timestamp may be from now, either way, in seconds: a
   * replay older than this is refused. Default 300.
   */
  toleranceSeconds?: number;
  /** The clock; for tests. */
  now?: () => Date;
}

export type WebhookVerificationReason =
  | "missing_headers"
  | "invalid_timestamp"
  | "timestamp_out_of_tolerance"
  | "invalid_secret"
  | "no_matching_signature"
  | "invalid_payload";

/** A delivery that did not verify. Answer it 400 (or 401), and do not act on it. */
export class WebhookVerificationError extends Error {
  override name = "WebhookVerificationError";
  constructor(
    readonly reason: WebhookVerificationReason,
    message: string,
  ) {
    super(message);
  }
}

/** A verified delivery. */
export interface VerifiedWebhook {
  /** The webhook-id: the same on every attempt of one delivery. Dedupe on it. */
  webhookId: string;
  /** When this attempt was signed (webhook-timestamp). */
  signedAt: Date;
  /** The run event delivered: the same shape runs.events yields. */
  event: RunEvent;
}

/**
 * Verify a delivery's signature and parse its body into the run event it
 * carries. Throws a {@link WebhookVerificationError} for a delivery that does
 * not verify.
 *
 * `secrets` is every secret the endpoint may be signing with: during a
 * rotation's overlap, pass the new and the previous one, and a delivery signed
 * with either verifies.
 *
 * Pass the body exactly as received (`await request.text()`, Express's
 * `express.raw()`): a body parsed and re-serialized no longer matches its
 * signature.
 */
export async function verifyWebhook(
  payload: WebhookPayload,
  headers: WebhookHeaders,
  secrets: string | readonly string[],
  options: VerifyWebhookOptions = {},
): Promise<VerifiedWebhook> {
  const { webhookId, signedAt } = await verifyWebhookSignature(payload, headers, secrets, options);
  return { webhookId, signedAt, event: parseEnvelope(bytes(payload)) };
}

/**
 * The Standard Webhooks check alone: that one of the delivery's v1 signatures
 * is valid under one of `secrets`, with a timestamp within tolerance. It does
 * not read the body. {@link verifyWebhook} is this plus parsing.
 */
export async function verifyWebhookSignature(
  payload: WebhookPayload,
  headers: WebhookHeaders,
  secrets: string | readonly string[],
  options: VerifyWebhookOptions = {},
): Promise<{ webhookId: string; signedAt: Date }> {
  const id = header(headers, WEBHOOK_ID_HEADER);
  const ts = header(headers, WEBHOOK_TIMESTAMP_HEADER);
  const sigs = header(headers, WEBHOOK_SIGNATURE_HEADER);
  if (!id || !ts || !sigs) {
    throw new WebhookVerificationError(
      "missing_headers",
      "the request lacks webhook-id, webhook-timestamp or webhook-signature",
    );
  }
  if (!/^\d+$/.test(ts.trim())) {
    throw new WebhookVerificationError("invalid_timestamp", "webhook-timestamp is not a Unix time in seconds");
  }
  const seconds = Number(ts.trim());
  const now = Math.floor((options.now?.() ?? new Date()).getTime() / 1000);
  const tolerance = options.toleranceSeconds ?? DEFAULT_TOLERANCE_SECONDS;
  if (Math.abs(now - seconds) > tolerance) {
    throw new WebhookVerificationError(
      "timestamp_out_of_tolerance",
      `webhook-timestamp is more than ${tolerance}s from now: an old (replayed) or misdated delivery`,
    );
  }
  const list = typeof secrets === "string" ? [secrets] : secrets;
  if (list.length === 0) throw new WebhookVerificationError("invalid_secret", "no secret to verify with");
  const candidates = sigs
    .split(" ")
    .map((s) => s.trim())
    .filter((s) => s.startsWith("v1,"))
    .map((s) => decodeBase64(s.slice(3)))
    .filter((b): b is Uint8Array => b !== undefined);
  const signed = concat(utf8(`${id}.${seconds}.`), bytes(payload));
  const subtle = await webCrypto();
  for (const secret of list) {
    const key = await importKey(subtle, secret);
    for (const sig of candidates) {
      // subtle.verify compares in constant time.
      if (await subtle.verify("HMAC", key, sig as BufferSource, signed as BufferSource)) {
        return { webhookId: id, signedAt: new Date(seconds * 1000) };
      }
    }
  }
  throw new WebhookVerificationError(
    "no_matching_signature",
    "no webhook-signature matches the body under the given secrets",
  );
}

/**
 * Sign `payload` as Engine does, returning the three headers. For your tests:
 * build a delivery your webhook handler must accept.
 */
export async function signWebhook(
  payload: WebhookPayload,
  secrets: string | readonly string[],
  params: { webhookId: string; timestamp?: Date },
): Promise<Record<string, string>> {
  if (!params.webhookId || params.webhookId.includes(".")) {
    throw new TypeError("webhookId must be non-empty and contain no '.'");
  }
  const seconds = Math.floor((params.timestamp ?? new Date()).getTime() / 1000);
  const signed = concat(utf8(`${params.webhookId}.${seconds}.`), bytes(payload));
  const subtle = await webCrypto();
  const sigs: string[] = [];
  for (const secret of typeof secrets === "string" ? [secrets] : secrets) {
    const mac = await subtle.sign("HMAC", await importKey(subtle, secret), signed as BufferSource);
    sigs.push(`v1,${encodeBase64(new Uint8Array(mac))}`);
  }
  return {
    [WEBHOOK_ID_HEADER]: params.webhookId,
    [WEBHOOK_TIMESTAMP_HEADER]: String(seconds),
    [WEBHOOK_SIGNATURE_HEADER]: sigs.join(" "),
  };
}

// The delivery body: {"type", "timestamp", "data": {"run_id", "seq",
// "event_version", "workflow_id", "payload"}} (internal/webhookout/delivery).
function parseEnvelope(body: Uint8Array): RunEvent {
  let doc: unknown;
  try {
    doc = JSON.parse(new TextDecoder().decode(body));
  } catch {
    throw new WebhookVerificationError("invalid_payload", "the body is not JSON");
  }
  const env = doc as {
    type?: unknown;
    timestamp?: unknown;
    data?: { run_id?: unknown; seq?: unknown; event_version?: unknown; workflow_id?: unknown; payload?: unknown };
  };
  const data = env?.data;
  if (typeof env?.type !== "string" || typeof data !== "object" || data === null || typeof data.run_id !== "string") {
    throw new WebhookVerificationError("invalid_payload", "the body is not an Engine run event delivery");
  }
  const occurredAt = typeof env.timestamp === "string" ? new Date(env.timestamp) : undefined;
  return {
    runId: data.run_id,
    seq: Number(data.seq ?? 0),
    type: env.type,
    version: Number(data.event_version ?? 0),
    workflowId: typeof data.workflow_id === "string" ? data.workflow_id : "",
    payload:
      typeof data.payload === "object" && data.payload !== null && !Array.isArray(data.payload)
        ? (data.payload as RunEvent["payload"])
        : {},
    occurredAt: occurredAt && !Number.isNaN(occurredAt.getTime()) ? occurredAt : undefined,
  };
}

function header(headers: WebhookHeaders, name: string): string | undefined {
  if (typeof (headers as Headers).get === "function") return (headers as Headers).get(name) ?? undefined;
  const rec = headers as Record<string, string | string[] | undefined>;
  const key = Object.keys(rec).find((k) => k.toLowerCase() === name);
  const v = key === undefined ? undefined : rec[key];
  return Array.isArray(v) ? v.join(" ") : v;
}

async function importKey(subtle: SubtleCrypto, secret: string): Promise<CryptoKey> {
  const raw = decodeBase64(secret.startsWith(SECRET_PREFIX) ? secret.slice(SECRET_PREFIX.length) : secret);
  if (!raw || raw.length === 0) {
    throw new WebhookVerificationError("invalid_secret", 'a secret is not "whsec_" followed by base64');
  }
  return subtle.importKey("raw", raw as BufferSource, { name: "HMAC", hash: "SHA-256" }, false, ["sign", "verify"]);
}

// globalThis.crypto is WebCrypto everywhere but Node 18, where it is behind a
// flag: there it is node:crypto's webcrypto. The specifier is computed so a
// browser bundler never tries to resolve it.
async function webCrypto(): Promise<SubtleCrypto> {
  const subtle = (globalThis as { crypto?: Crypto }).crypto?.subtle;
  if (subtle) return subtle;
  const mod = "node:crypto";
  const nodeCrypto = (await import(/* @vite-ignore */ /* webpackIgnore: true */ mod)) as {
    webcrypto: { subtle: SubtleCrypto };
  };
  return nodeCrypto.webcrypto.subtle;
}

function bytes(payload: WebhookPayload): Uint8Array {
  if (typeof payload === "string") return utf8(payload);
  // Not instanceof: a Node Buffer, or bytes from another realm, is a view of
  // another global's Uint8Array.
  if (ArrayBuffer.isView(payload)) return new Uint8Array(payload.buffer, payload.byteOffset, payload.byteLength);
  if (Object.prototype.toString.call(payload) === "[object ArrayBuffer]") return new Uint8Array(payload);
  throw new TypeError("the webhook payload must be the raw body: a string, Uint8Array or ArrayBuffer");
}

function utf8(s: string): Uint8Array {
  return new TextEncoder().encode(s);
}

function concat(a: Uint8Array, b: Uint8Array): Uint8Array {
  const out = new Uint8Array(a.length + b.length);
  out.set(a, 0);
  out.set(b, a.length);
  return out;
}

function decodeBase64(s: string): Uint8Array | undefined {
  try {
    const bin = atob(s);
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out;
  } catch {
    return undefined;
  }
}

function encodeBase64(b: Uint8Array): string {
  let bin = "";
  for (const x of b) bin += String.fromCharCode(x);
  return btoa(bin);
}
