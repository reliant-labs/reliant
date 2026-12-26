// Copyright (c) 2026 Reliant Labs

/**
 * This browser as a push notification device: whether it can be one, and
 * turning it on and off. The server keeps the list (PushService); this module
 * holds only the browser's half, a subscription at its push service.
 *
 * Nothing here runs until the person presses "Turn on", except letting go when
 * they sign out or someone else signs in. Nor does anything register this
 * browser again by itself: a person who removed it from another device's list
 * meant it.
 */

import { create } from "@bufbuild/protobuf";
import { RegisterPushDeviceRequestSchema, type RegisterPushDeviceRequest } from "@/gen/reliant/v1/push_pb";
import { isElectron } from "./constants";
import { logger } from "./logger";

const WORKER_URL = "/push-notifications/sw.js";
/** No page of the app is under it, so the worker controls none (see the worker's header). */
const WORKER_SCOPE = "/push-notifications/";
const RECORD_KEY = "reliant-push-device";
const RELEASE_KEY = "reliant-push-release";
/** A worker that has not started by now is not going to. */
const ACTIVATE_MS = 15_000;
/** The longest a sign-out waits for this device to be forgotten. */
const SIGN_OUT_MS = 2_000;
/** An attempt to let go that has not ended by now counts as failed. */
const RELEASE_MS = 10_000;

/**
 * Whether this browser can get push notifications.
 *   install  an iPhone or iPad browser tab: iOS gives push only to a web app
 *            opened from the Home Screen (iOS 16.4 and later)
 *   desktop  the desktop app, which raises its own alerts
 */
export type PushSupport = "yes" | "install" | "desktop" | "no";

type Nav = Navigator & { standalone?: boolean };

export function isIOS(): boolean {
  // An iPad reports itself as a Mac, with a touch screen no Mac has.
  return /iPhone|iPad|iPod/.test(navigator.userAgent) || (/Macintosh/.test(navigator.userAgent) && navigator.maxTouchPoints > 1);
}

export function pushSupport(): PushSupport {
  if (isElectron()) return "desktop";
  if (isIOS() && (navigator as Nav).standalone !== true && !window.matchMedia?.("(display-mode: standalone)").matches) return "install";
  return "serviceWorker" in navigator && "PushManager" in window && "Notification" in window ? "yes" : "no";
}

const BROWSERS: [RegExp, string][] = [
  [/Edg(e|A|iOS)?\//, "Edge"],
  [/OPR\/|OPiOS\//, "Opera"],
  [/SamsungBrowser\//, "Samsung Internet"],
  [/Firefox\/|FxiOS\//, "Firefox"],
  [/Chrome\/|CriOS\//, "Chrome"],
  [/Safari\//, "Safari"],
];

/** What the person knows this browser by: "Chrome on Android". */
export function deviceLabel(): string {
  const ua = navigator.userAgent;
  const system = /iPhone|iPod/.test(ua) ? "iPhone"
    : isIOS() ? "iPad"
    : /Android/.test(ua) ? "Android"
    : /Macintosh/.test(ua) ? "Mac"
    : /Windows/.test(ua) ? "Windows"
    : /CrOS/.test(ua) ? "ChromeOS"
    : /Linux/.test(ua) ? "Linux" : "";
  // An installed iOS web app names no browser, and is Reliant itself to the person.
  const browser = isIOS() && (navigator as Nav).standalone ? "Reliant" : (BROWSERS.find(([re]) => re.test(ua))?.[1] ?? "Browser");
  return system ? `${browser} on ${system}` : browser;
}

// ── What this browser remembers ─────────────────────────────────────────────

/** Whose device this browser is, and which one in their list. */
export interface PushRecord {
  userId: string;
  deviceId: string;
}

const listeners = new Set<() => void>();
let snapshot: { raw: string | null; record: PushRecord | null } = { raw: null, record: null };

export function readPushRecord(): PushRecord | null {
  let raw: string | null = null;
  try {
    raw = localStorage.getItem(RECORD_KEY);
  } catch {
    // Storage is unavailable: nothing is remembered.
  }
  if (raw !== snapshot.raw) {
    let record: PushRecord | null = null;
    try {
      const value = raw ? (JSON.parse(raw) as Partial<PushRecord>) : null;
      if (value?.userId && value.deviceId) record = value as PushRecord;
    } catch {
      // Not ours, or damaged: as if absent.
    }
    snapshot = { raw, record };
  }
  return snapshot.record;
}

export function writePushRecord(record: PushRecord | null): void {
  try {
    if (record) localStorage.setItem(RECORD_KEY, JSON.stringify(record));
    else localStorage.removeItem(RECORD_KEY);
  } catch {
    // The device still works; this browser just will not recognise itself in the list.
  }
  listeners.forEach((listener) => listener());
}

/** For useSyncExternalStore; another tab's change counts too. */
export function subscribePushRecord(listener: () => void): () => void {
  const onStorage = (event: StorageEvent) => {
    if (event.key === RECORD_KEY || event.key === null) listener();
  };
  listeners.add(listener);
  window.addEventListener("storage", onStorage);
  return () => {
    listeners.delete(listener);
    window.removeEventListener("storage", onStorage);
  };
}

// ── The subscription ────────────────────────────────────────────────────────

function fromBase64Url(text: string): Uint8Array<ArrayBuffer> {
  const binary = atob(text.replace(/-/g, "+").replace(/_/g, "/"));
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
  return bytes;
}

function toBase64Url(buffer: ArrayBuffer | null): string {
  let binary = "";
  for (const byte of new Uint8Array(buffer ?? new ArrayBuffer(0))) binary += String.fromCharCode(byte);
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

/**
 * Registers the worker and waits until it runs. Not navigator.serviceWorker.ready:
 * that waits for a worker controlling this page, and ours controls none.
 */
async function startWorker(): Promise<ServiceWorkerRegistration> {
  const registration = await navigator.serviceWorker.register(WORKER_URL, { scope: WORKER_SCOPE, updateViaCache: "none" });
  const worker = registration.active ?? registration.waiting ?? registration.installing;
  if (!worker || worker.state === "activated") return registration;
  await new Promise<void>((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error("The notification worker did not start. Reload the page and try again.")), ACTIVATE_MS);
    const check = () => {
      if (worker.state !== "activated" && worker.state !== "redundant") return;
      clearTimeout(timer);
      worker.removeEventListener("statechange", check);
      if (worker.state === "activated") resolve();
      else reject(new Error("The notification worker could not be installed. Reload the page and try again."));
    };
    worker.addEventListener("statechange", check);
    check();
  });
  return registration;
}

const currentRegistration = () => navigator.serviceWorker.getRegistration(WORKER_SCOPE);

/** What the server stores about `subscription`. */
export function registrationRequest(subscription: PushSubscription, vapidPublicKey: string): RegisterPushDeviceRequest {
  return create(RegisterPushDeviceRequestSchema, {
    endpoint: subscription.endpoint,
    p256dh: toBase64Url(subscription.getKey("p256dh")),
    auth: toBase64Url(subscription.getKey("auth")),
    vapidPublicKey,
    label: deviceLabel(),
  });
}

/**
 * Asks for permission and subscribes this browser. Call it from a click: the
 * permission request is its first step, before anything is awaited, because
 * browsers show it only in answer to one. Null when the person said no. Throws
 * while an earlier person's notifications could still arrive here.
 */
export async function subscribeThisBrowser(vapidPublicKey: string): Promise<PushSubscription | null> {
  if ((await Notification.requestPermission()) !== "granted") return null;
  if (releasing || releasePending()) {
    const tooLong = new Promise<boolean>((resolve) => setTimeout(() => resolve(false), ACTIVATE_MS));
    if (!(await Promise.race([finishRelease(), tooLong]))) {
      throw new Error(
        "Notifications set up here earlier could not be removed yet. Check your connection and try again. If it keeps failing, clear this site's data in the browser's settings, then sign in again.",
      );
    }
  }
  const { pushManager } = await startWorker();
  // Never kept: messages for whoever made it may be waiting at the push service.
  await (await pushManager.getSubscription())?.unsubscribe();
  await silenceWorker(false);
  return pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: fromBase64Url(vapidPublicKey) });
}

// ── Letting go ──────────────────────────────────────────────────────────────
//
// Until this browser's subscription has ended, notifications can still arrive
// for a person who left: even with the device off the server's list, a push
// service holds a message for up to a day. So a release is noted before it is
// tried and stays noted until the subscription is gone: it is tried again at
// startup, on reconnecting and when someone signs in, and nobody can turn
// notifications on here before it is done.

function releasePending(): boolean {
  try {
    return localStorage.getItem(RELEASE_KEY) !== null;
  } catch {
    return false;
  }
}

function setReleasePending(pending: boolean): void {
  try {
    if (pending) localStorage.setItem(RELEASE_KEY, "1");
    else localStorage.removeItem(RELEASE_KEY);
  } catch {
    // Storage is unavailable: this page still tries, a later one will not know to.
  }
}

/**
 * Tells the worker to show nothing that arrives, or to show it again. The
 * worker reads IndexedDB because it cannot read localStorage (sw.js, `silenced`).
 */
function silenceWorker(silent: boolean): Promise<void> {
  if (typeof indexedDB === "undefined") return Promise.resolve();
  return new Promise((resolve, reject) => {
    const open = indexedDB.open("reliant-push", 1);
    open.onupgradeneeded = () => open.result.createObjectStore("state");
    open.onerror = () => reject(open.error ?? new Error("IndexedDB is unavailable"));
    open.onsuccess = () => {
      const change = open.result.transaction("state", "readwrite");
      if (silent) change.objectStore("state").put(true, "silent");
      else change.objectStore("state").delete("silent");
      change.oncomplete = () => {
        open.result.close();
        resolve();
      };
      change.onabort = () => {
        open.result.close();
        reject(change.error ?? new Error("IndexedDB refused a write"));
      };
    };
  });
}

/**
 * Throws while the subscription may still stand. Once `signal` is aborted it
 * goes no further: what it would end by then may be the next person's.
 */
async function endSubscription(signal: AbortSignal): Promise<void> {
  const registration = await currentRegistration();
  if (!registration || signal.aborted) return;
  let failure: unknown;
  try {
    const subscription = await registration.pushManager?.getSubscription();
    if (signal.aborted) return;
    await subscription?.unsubscribe();
  } catch (error) {
    failure = error ?? new Error("unsubscribe failed");
  }
  if (signal.aborted) return;
  // A subscription ends with its worker's registration too (Push API, 3.4.3).
  const gone = await registration.unregister().catch(() => false);
  if (failure !== undefined && !gone) throw failure;
}

/** One attempt; whether nothing of an earlier person is left here. */
async function attemptRelease(): Promise<boolean> {
  const abort = new AbortController();
  const timer = setTimeout(() => abort.abort(), RELEASE_MS);
  const tooLong = new Promise<void>((resolve) => abort.signal.addEventListener("abort", () => resolve(), { once: true }));
  // Silent until someone turns notifications on again. Before the attempt: the page may not live to see it fail.
  const silence = () => Promise.race([silenceWorker(true).catch(() => {}), tooLong]);
  const silenced = releasePending() ? silence() : undefined;
  let done = true;
  try {
    await Promise.race([
      endSubscription(abort.signal),
      tooLong.then(() => {
        throw new Error("the browser did not answer");
      }),
    ]);
    setReleasePending(false);
  } catch (error) {
    done = false;
    setReleasePending(true);
    await (silenced ?? silence());
    logger.warn("[Push] could not end this browser's subscription; it is tried again later", { error });
  }
  await silenced;
  clearTimeout(timer);
  return done;
}

let releasing: Promise<boolean> | null = null;
let askedAgain = false;

/**
 * Whether nothing of an earlier person is left here. One attempt at a time,
 * shared by its callers. Whoever asks during an attempt may come from the very
 * change it was too early for (the browser reconnected), so if it fails there
 * is one more.
 */
function finishRelease(): Promise<boolean> {
  if (releasing) {
    askedAgain = true;
    return releasing;
  }
  releasing = (async () => {
    try {
      let done: boolean;
      do {
        askedAgain = false;
        done = await attemptRelease();
      } while (!done && askedAgain);
      return done;
    } finally {
      releasing = null;
    }
  })();
  return releasing;
}

/**
 * Ends this browser's subscription and removes the worker. The push service
 * then refuses the old address, so nothing more can arrive here even if the
 * server was never told. Never throws; what fails is tried again later.
 */
export async function releaseThisDevice(): Promise<void> {
  const supported = typeof navigator !== "undefined" && !!navigator.serviceWorker && !isElectron();
  if (readPushRecord() !== null) {
    if (supported) setReleasePending(true);
    writePushRecord(null);
  }
  if (supported) await finishRelease();
}

/** Finishes a release that failed: now, as the app starts, and whenever the browser reconnects. Returns the undo. */
export function resumePushRelease(): () => void {
  if (typeof navigator === "undefined" || !navigator.serviceWorker || isElectron()) return () => {};
  const retry = () => {
    if (releasePending()) void finishRelease();
  };
  retry();
  window.addEventListener("online", retry);
  return () => window.removeEventListener("online", retry);
}

/**
 * Before this browser signs out, while its credential still works: takes the
 * device off the server's list and ends the subscription. Bounded, and never
 * throws, so it cannot hold up a sign-out; it does nothing in a browser that is
 * not a device.
 */
export async function signOutThisDevice(remove: (deviceId: string, signal: AbortSignal) => Promise<unknown>): Promise<void> {
  const record = readPushRecord();
  if (!record) return;
  const abort = new AbortController();
  let timer: ReturnType<typeof setTimeout> | undefined;
  const tooLong = new Promise<void>((resolve) => {
    timer = setTimeout(() => {
      abort.abort();
      resolve();
    }, SIGN_OUT_MS);
  });
  const forgotten = Promise.all([remove(record.deviceId, abort.signal).catch(() => {}), releaseThisDevice()]);
  await Promise.race([forgotten, tooLong]);
  clearTimeout(timer);
}

/** `userId` is signed in here now: a browser that is still someone else's device, or was not let go of, stops being one. */
export function releaseDeviceOfOthers(userId: string): void {
  const record = readPushRecord();
  if ((record && record.userId !== userId) || releasePending()) void releaseThisDevice();
}
